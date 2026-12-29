package hobmemory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The browser is driven by Hob's schema rather than a fixed list of queries, so new tables and
// columns show up without a change here. Every identifier put into SQL comes from that schema.

const (
	PageSize    = 100
	previewSize = 160
	redacted    = "[redacted]"
)

// ErrNotFound is returned for a table or row that doesn't exist.
var ErrNotFound = sql.ErrNoRows

// Storage behind the messages view, which shows the same data joined up.
var hiddenTables = []string{"message_events", "message_bodies"}

// Columns shown in a table's list, in order. Other tables list their first columns.
var listColumns = map[string][]string{
	"approvals":         {"id", "status", "tool", "summary", "session_id", "created_at", "answered_at"},
	"automations":       {"id", "name", "slug", "kind", "backend", "model", "enabled", "instructions"},
	"automation_runs":   {"id", "automation_id", "job_id", "status", "started_at", "finished_at", "note", "reply", "error"},
	"graph_definitions": {"id", "name", "version", "status", "automation_id", "created_at"},
	"graph_runs":        {"id", "name", "status", "node", "error", "created_at", "finished_at"},
	"jobs":              {"id", "automation_id", "name", "cron", "run_at", "enabled", "last_run_at", "next_run_at", "prompt"},
	"memories":          {"id", "kind", "scope", "subject", "text", "pinned", "audience", "updated_at"},
	"messages":          {"id", "session_id", "role", "text", "created_at"},
	"projects":          {"id", "slug", "name", "summary", "desks", "updated_at"},
	"sessions":          {"id", "title", "kind", "backend", "model", "automation_id", "updated_at", "closed_at"},
	"tasks":             {"id", "kind", "status", "priority", "title", "automation_id", "due_at", "updated_at"},
	"tool_calls":        {"id", "session_id", "tool", "outcome", "args", "created_at"},
}

// Columns that point at another table's key.
var references = map[string]string{
	"session_id": "sessions", "main_session_id": "sessions", "notify_session": "sessions",
	"automation_id": "automations", "job_id": "jobs", "task_id": "tasks",
	"memory_id": "memories", "from_id": "memories", "to_id": "memories", "superseded_by": "memories",
	"definition_id": "graph_definitions", "reminder_outbox_id": "outbox",
	"source_message": "messages", "last_extracted_message_id": "messages",
}

func referenceTarget(table, column string) string {
	if column == "run_id" {
		if strings.HasPrefix(table, "graph_") {
			return "graph_runs"
		}
		return "automation_runs"
	}
	return references[column]
}

type table struct {
	name    string
	columns []string
	key     string // column identifying a row, or rowid
}

func quote(ident string) string { return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"` }

func (s *Store) table(ctx context.Context, name string) (*table, error) {
	names, err := s.tableNames(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(names, name) {
		return nil, ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name, pk FROM pragma_table_info(?) ORDER BY cid`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	t := &table{name: name}
	var pks []string
	for rows.Next() {
		var col string
		var pk int
		if err := rows.Scan(&col, &pk); err != nil {
			return nil, err
		}
		t.columns = append(t.columns, col)
		if pk > 0 {
			pks = append(pks, col)
		}
	}
	switch {
	case len(pks) == 1:
		t.key = pks[0]
	case len(pks) == 0 && slices.Contains(t.columns, "id"): // views
		t.key = "id"
	default:
		t.key = "rowid"
	}
	return t, rows.Err()
}

// tableNames lists tables and views, without virtual (full text) tables and their shadow tables.
func (s *Store) tableNames(ctx context.Context) ([]string, error) {
	all, err := s.distinct(ctx, `SELECT name FROM pragma_table_list WHERE schema = 'main' AND type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(n string) bool { return slices.Contains(hiddenTables, n) }), nil
}

type TableInfo struct {
	Name string
	Rows int
}

func (s *Store) Tables(ctx context.Context) ([]TableInfo, error) {
	names, err := s.tableNames(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TableInfo, 0, len(names))
	for _, n := range names {
		info := TableInfo{Name: n}
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quote(n)).Scan(&info.Rows); err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

type Cell struct {
	Column string
	Value  string
	Null   bool
	// RefTable is set when the value is the key of a row in another table.
	RefTable string
}

type ListRow struct {
	Key   string
	Cells []Cell
}

type ListQuery struct {
	Search        string
	Column, Value string // exact match on one column
	Page          int    // from 0
}

type Listing struct {
	Table   string
	Columns []string
	Rows    []ListRow
	Total   int
}

// Columns that can hold credentials. They're never searched or filtered on, which would leak them.
func sensitive(table, column string) bool {
	switch table {
	case "mcp_servers":
		return column == "env" || column == "headers" || column == "url" || column == "args"
	case "settings", "index_state":
		return column == "value"
	}
	return false
}

func (s *Store) Browse(ctx context.Context, name string, q ListQuery) (*Listing, error) {
	t, err := s.table(ctx, name)
	if err != nil {
		return nil, err
	}
	cols := slices.DeleteFunc(slices.Clone(listColumns[name]), func(c string) bool { return !slices.Contains(t.columns, c) })
	if len(cols) == 0 {
		cols = t.columns[:min(len(t.columns), 8)]
	}
	var where []string
	var args []any
	if q.Column != "" {
		if !slices.Contains(t.columns, q.Column) || sensitive(name, q.Column) {
			return nil, ErrNotFound
		}
		where = append(where, quote(q.Column)+` = ?`)
		args = append(args, q.Value)
	}
	if q.Search != "" {
		var or []string
		for _, c := range t.columns {
			if !sensitive(name, c) {
				or = append(or, quote(c)+` LIKE ? ESCAPE '\'`)
				args = append(args, like(q.Search))
			}
		}
		where = append(where, "("+strings.Join(or, " OR ")+")")
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	out := &Listing{Table: name, Columns: cols}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quote(name)+cond, args...).Scan(&out.Total); err != nil {
		return nil, err
	}

	// The whole row is read so redaction can see it; only previews are kept.
	sel := t.key
	if sel != "rowid" {
		sel = quote(sel)
	}
	query := fmt.Sprintf(`SELECT %s AS _key, * FROM %s%s ORDER BY _key DESC LIMIT %d OFFSET %d`,
		sel, quote(name), cond, PageSize, max(q.Page, 0)*PageSize)
	if slices.Contains(t.columns, "created_at") {
		query = strings.Replace(query, "ORDER BY _key DESC", "ORDER BY created_at DESC, _key DESC", 1)
	}
	err = s.scan(ctx, t, query, args, func(key string, cells map[string]Cell) {
		row := ListRow{Key: key}
		for _, c := range cols {
			cell := cells[c]
			if r := []rune(cell.Value); len(r) > previewSize {
				cell.Value = string(r[:previewSize]) + "…"
			}
			row.Cells = append(row.Cells, cell)
		}
		out.Rows = append(out.Rows, row)
	})
	return out, err
}

// scan runs a query whose first column is the row key and the rest are the table's columns.
func (s *Store) scan(ctx context.Context, t *table, query string, args []any, each func(string, map[string]Cell)) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		vals := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		cells := map[string]Cell{}
		for i, c := range names[1:] {
			cell := Cell{Column: c, Value: text(vals[i+1]), Null: vals[i+1] == nil}
			if target := referenceTarget(t.name, c); target != "" && cell.Value != "" && cell.Value != "0" {
				cell.RefTable = target
			}
			cells[c] = cell
		}
		redact(t.name, cells)
		each(text(vals[0]), cells)
	}
	return rows.Err()
}

func text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case []byte:
		return string(v)
	}
	return fmt.Sprint(v)
}

var (
	secretName = regexp.MustCompile(`(?i)(secret|passw|token$|api[_-]?key|[_.-]key$|authorization|credential)`)
	secretArg  = regexp.MustCompile(`(?i)(secret|passw|token|api[_-]?key|auth|bearer|credential|header|^--?key$)`)
)

func redact(table string, cells map[string]Cell) {
	mask := func(column string, f func(string) string) {
		if c, ok := cells[column]; ok && c.Value != "" {
			c.Value = f(c.Value)
			cells[column] = c
		}
	}
	switch table {
	case "mcp_servers":
		mask("env", redactMap)
		mask("headers", redactMap)
		mask("url", redactURL)
		mask("args", redactArgs)
	case "settings", "index_state":
		if secretName.MatchString(cells["key"].Value) {
			mask("value", func(string) string { return redacted })
		}
	}
}

// redactMap keeps the names of a JSON object and hides its values.
func redactMap(v string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(v), &m); err != nil {
		if v == "null" {
			return v
		}
		return redacted
	}
	for k := range m {
		m[k] = redacted
	}
	out, _ := json.Marshal(m)
	return string(out)
}

func redactURL(v string) string {
	u, err := url.Parse(v)
	if err != nil {
		return redacted
	}
	if u.User != nil {
		u.User = url.User("redacted")
	}
	if u.RawQuery != "" {
		u.RawQuery = "redacted"
	}
	return u.String()
}

func redactArgs(v string) string {
	var args []string
	if err := json.Unmarshal([]byte(v), &args); err != nil {
		if v == "null" {
			return v
		}
		return redacted
	}
	next := false
	for i, a := range args {
		switch {
		case next:
			args[i], next = redacted, false
		case secretArg.MatchString(a):
			if name, _, ok := strings.Cut(a, "="); ok {
				args[i] = name + "=" + redacted
			} else if strings.HasPrefix(a, "-") {
				next = true
			} else {
				args[i] = redacted
			}
		case strings.Contains(a, "://"):
			args[i] = redactURL(a)
		}
	}
	out, _ := json.Marshal(args)
	return string(out)
}

// Related is a set of rows in another table that point at this one.
type Related struct {
	Table, Column, Value string
	Rows                 int
}

type Record struct {
	Table   string
	Key     string
	Cells   []Cell
	Related []Related
}

// Record reads one row in full, with JSON values indented.
func (s *Store) Record(ctx context.Context, name, key string) (*Record, error) {
	t, err := s.table(ctx, name)
	if err != nil {
		return nil, err
	}
	sel := t.key
	if sel != "rowid" {
		sel = quote(sel)
	}
	var out *Record
	var values map[string]Cell
	err = s.scan(ctx, t, fmt.Sprintf(`SELECT %s, * FROM %s WHERE %[1]s = ? LIMIT 1`, sel, quote(name)), []any{key},
		func(key string, cells map[string]Cell) {
			out, values = &Record{Table: name, Key: key}, cells
		})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, ErrNotFound
	}
	for _, c := range t.columns {
		cell := values[c]
		cell.Value = indentJSON(cell.Value)
		out.Cells = append(out.Cells, cell)
	}
	out.Related, err = s.related(ctx, name, key, values)
	return out, err
}

func indentJSON(v string) string {
	if !strings.HasPrefix(v, "{") && !strings.HasPrefix(v, "[") {
		return v
	}
	var out strings.Builder
	var raw json.RawMessage
	if json.Unmarshal([]byte(v), &raw) != nil {
		return v
	}
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if enc.Encode(raw) != nil {
		return v
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func (s *Store) related(ctx context.Context, name, key string, values map[string]Cell) ([]Related, error) {
	names, err := s.tableNames(ctx)
	if err != nil {
		return nil, err
	}
	var out []Related
	add := func(table, column, value string) error {
		r := Related{Table: table, Column: column, Value: value}
		q := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE %s = ?`, quote(table), quote(column))
		if err := s.db.QueryRowContext(ctx, q, value).Scan(&r.Rows); err != nil {
			return err
		}
		if r.Rows > 0 {
			out = append(out, r)
		}
		return nil
	}
	for _, n := range names {
		t, err := s.table(ctx, n)
		if err != nil {
			return nil, err
		}
		for _, c := range t.columns {
			if referenceTarget(n, c) == name {
				if err := add(n, c, key); err != nil {
					return nil, err
				}
			}
		}
	}
	// A project's history is kept by slug, so it survives removal.
	if name == "projects" && slices.Contains(names, "project_revisions") {
		if err := add("project_revisions", "slug", values["slug"].Value); err != nil {
			return nil, err
		}
	}
	return out, nil
}

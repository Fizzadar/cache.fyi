// Package hobmemory reads Hob's memories table. It is strictly read-only: the
// database is opened with mode=ro and nothing here issues anything but SELECT.
package hobmemory

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"

	_ "modernc.org/sqlite"
)

type Memory struct {
	ID           int64
	Kind         string
	Text         string
	Pinned       bool
	Source       string
	SessionID    string
	CreatedAt    string
	UpdatedAt    string
	SupersededBy sql.NullInt64
	// Structured fields exist from Hob schema 33; they are empty on older databases.
	Scope, Subject, Key, Body string
	AccessCount               int
	LastAccessed              string
}

type Filter struct {
	Query      string
	Kind       string
	Superseded bool // include superseded memories
	Sort       string
	Scope      string
	Subject    string // exact, or a type ending in a colon such as person:
	RulesOnly  bool   // preferences and pinned memories: what Hob injects into every prompt
}

type Store struct {
	db         *sql.DB
	structured bool // memories has scope, subject, key, body (Hob schema 33+)
	deletions  bool // memory_deletions exists (Hob schema 34+)
}

var requiredColumns = []string{"id", "kind", "text", "pinned", "source", "session_id", "created_at", "updated_at", "superseded_by"}

func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?" + url.Values{"mode": {"ro"}, "_busy_timeout": {"5000"}}.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := s.checkSchema(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// checkSchema fails loudly if Hob's schema has drifted from what we query.
func (s *Store) checkSchema(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM pragma_table_info('memories')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	have := map[string]bool{}
	defer func() {
		s.structured = have["scope"] && have["subject"] && have["key"] && have["body"] && have["access_count"]
		var n int
		s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'memory_deletions'`).Scan(&n)
		s.deletions = n > 0
	}()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		have[n] = true
	}
	var missing []string
	for _, c := range requiredColumns {
		if !have[c] {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("hob memories schema changed: missing columns %s", strings.Join(missing, ", "))
	}
	return rows.Err()
}

var sortColumns = map[string]string{
	"id": "id", "kind": "kind", "pinned": "pinned",
	"created": "created_at", "updated": "updated_at", "access": "access_count",
}

func escapeLike(q string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
}

func like(q string) string { return "%" + escapeLike(q) + "%" }

func (s *Store) List(ctx context.Context, f Filter) ([]Memory, error) {
	var where []string
	var args []any
	if !f.Superseded {
		where = append(where, "superseded_by IS NULL")
	}
	if f.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.RulesOnly {
		where = append(where, "(kind = 'preference' OR pinned = 1)")
	}
	extra := `'', '', '', '', 0, ''`
	if f.Query != "" {
		if s.structured {
			where = append(where, `(text LIKE ? ESCAPE '\' OR subject LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\')`)
			args = append(args, like(f.Query), like(f.Query), like(f.Query))
		} else {
			where = append(where, `text LIKE ? ESCAPE '\'`)
			args = append(args, like(f.Query))
		}
	}
	if s.structured {
		extra = `COALESCE(scope,''), COALESCE(subject,''), COALESCE("key",''), COALESCE(body,''), access_count, COALESCE(last_accessed,'')`
		if f.Scope != "" {
			where = append(where, "(scope = ? OR scope = 'all' OR scope IS NULL)")
			args = append(args, f.Scope)
		}
		if strings.HasSuffix(f.Subject, ":") {
			where = append(where, `subject LIKE ? ESCAPE '\'`)
			args = append(args, escapeLike(f.Subject)+"%")
		} else if f.Subject != "" {
			where = append(where, "subject = ?")
			args = append(args, f.Subject)
		}
	}
	q := `SELECT id, kind, text, pinned, source, COALESCE(session_id,''), created_at, updated_at, superseded_by, ` + extra + ` FROM memories`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	col, ok := sortColumns[strings.TrimPrefix(f.Sort, "-")]
	if !ok {
		col, f.Sort = "updated_at", "-updated"
	}
	dir := "ASC"
	if strings.HasPrefix(f.Sort, "-") {
		dir = "DESC"
	}
	q += " ORDER BY " + col + " " + dir + ", id DESC"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Memory
	for rows.Next() {
		var m Memory
		var pinned int
		if err := rows.Scan(&m.ID, &m.Kind, &m.Text, &pinned, &m.Source, &m.SessionID, &m.CreatedAt, &m.UpdatedAt, &m.SupersededBy, &m.Scope, &m.Subject, &m.Key, &m.Body, &m.AccessCount, &m.LastAccessed); err != nil {
			return nil, err
		}
		m.Pinned = pinned != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

// Facets returns the distinct kinds, scopes and subjects for the filter dropdowns.
func (s *Store) Facets(ctx context.Context) (kinds, scopes, subjects []string, err error) {
	if kinds, err = s.distinct(ctx, `SELECT DISTINCT kind FROM memories ORDER BY 1`); err != nil || !s.structured {
		return
	}
	if scopes, err = s.distinct(ctx, `SELECT DISTINCT scope FROM memories WHERE scope IS NOT NULL ORDER BY 1`); err != nil {
		return
	}
	subjects, err = s.distinct(ctx, `SELECT DISTINCT subject FROM memories WHERE subject IS NOT NULL AND superseded_by IS NULL ORDER BY 1`)
	return
}

// Structured reports whether the database has Hob's scope, subject, key and body columns.
func (s *Store) Structured() bool { return s.structured }

type Deletion struct {
	ID        int64
	MemoryID  int64
	Text      string
	Subject   string
	Key       string
	Caller    string
	Reason    string
	DeletedAt string
	Restored  bool
}

// Deletions lists audited memory deletions, newest first. Empty before Hob schema 34.
func (s *Store) Deletions(ctx context.Context) ([]Deletion, error) {
	if !s.deletions {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, memory_id, COALESCE(json_extract(record, '$.text'), ''), COALESCE(json_extract(record, '$.subject'), ''), COALESCE(json_extract(record, '$.key'), ''), caller, reason, deleted_at, restored_at IS NOT NULL FROM memory_deletions ORDER BY id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Deletion
	for rows.Next() {
		var d Deletion
		if err := rows.Scan(&d.ID, &d.MemoryID, &d.Text, &d.Subject, &d.Key, &d.Caller, &d.Reason, &d.DeletedAt, &d.Restored); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) distinct(ctx context.Context, q string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type Automation struct {
	ID        int64
	Name      string
	Kind      string
	Schedule  string
	Prompt    string
	Enabled   bool
	Quiet     bool
	CreatedBy string
	LastRunAt string
	NextRunAt string
	CreatedAt string
}

// Automations lists Hob's scheduled automations, read-only.
func (s *Store) Automations(ctx context.Context) ([]Automation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, kind, schedule_type, COALESCE(cron,''), COALESCE(run_at,''), COALESCE(prompt,''), enabled, quiet, created_by, COALESCE(last_run_at,''), COALESCE(next_run_at,''), created_at FROM automations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Automation
	for rows.Next() {
		var a Automation
		var cron, runAt string
		var enabled, quiet int
		if err := rows.Scan(&a.ID, &a.Name, &a.Kind, &a.Schedule, &cron, &runAt, &a.Prompt, &enabled, &quiet, &a.CreatedBy, &a.LastRunAt, &a.NextRunAt, &a.CreatedAt); err != nil {
			return nil, err
		}
		if cron != "" {
			a.Schedule = cron + " (UTC)"
		} else if runAt != "" {
			a.Schedule = "once at " + runAt
		}
		a.Enabled, a.Quiet = enabled != 0, quiet != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

type Session struct {
	ID           string
	Kind         string
	Origin       string
	Title        string
	Model        string
	AutomationID sql.NullInt64
	Messages     int
	CreatedAt    string
	UpdatedAt    string
}

type Message struct {
	ID        int64
	Role      string
	Text      string
	CreatedAt string
}

type SessionFilter struct {
	Query        string
	AutomationID int64
	Limit        int
}

// Sessions lists sessions newest first, read-only.
func (s *Store) Sessions(ctx context.Context, f SessionFilter) ([]Session, error) {
	var where []string
	var args []any
	if f.AutomationID > 0 {
		where = append(where, "s.automation_id = ?")
		args = append(args, f.AutomationID)
	}
	if f.Query != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query)
		where = append(where, "(s.title LIKE ? ESCAPE '\\' OR s.id LIKE ? ESCAPE '\\')")
		args = append(args, "%"+esc+"%", "%"+esc+"%")
	}
	q := `SELECT s.id, s.kind, s.origin, COALESCE(s.title,''), COALESCE(s.model,''), s.automation_id,
		(SELECT COUNT(*) FROM messages m WHERE m.session_id = s.id), s.created_at, s.updated_at FROM sessions s`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	q += " ORDER BY s.created_at DESC LIMIT ?"
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.ID, &x.Kind, &x.Origin, &x.Title, &x.Model, &x.AutomationID, &x.Messages, &x.CreatedAt, &x.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// Session returns one session and its messages in order.
func (s *Store) Session(ctx context.Context, id string) (*Session, []Message, error) {
	var x Session
	err := s.db.QueryRowContext(ctx, `SELECT id, kind, origin, COALESCE(title,''), COALESCE(model,''), automation_id, 0, created_at, updated_at FROM sessions WHERE id = ?`, id).
		Scan(&x.ID, &x.Kind, &x.Origin, &x.Title, &x.Model, &x.AutomationID, &x.Messages, &x.CreatedAt, &x.UpdatedAt)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, role, text, created_at FROM messages WHERE session_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var msgs []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.Role, &m.Text, &m.CreatedAt); err != nil {
			return nil, nil, err
		}
		msgs = append(msgs, m)
	}
	x.Messages = len(msgs)
	return &x, msgs, rows.Err()
}

type Task struct {
	ID        int64
	Kind      string
	Title     string
	Notes     string
	Status    string
	Priority  string
	DueAt     string
	RemindAt  string
	Pinned    bool
	Source    string
	SessionID string
	CreatedAt string
	UpdatedAt string
	ClosedAt  string
}

type TaskFilter struct {
	Query  string
	Status string // open (default), suggested, done, cancelled, all
	Kind   string
	Sort   string
}

var taskSorts = map[string]string{
	"id": "id", "due": "due_at IS NULL, due_at", "updated": "updated_at", "created": "created_at",
}

// Tasks lists Hob's tasks, read-only. Pinned open items come first by default.
func (s *Store) Tasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	var where []string
	var args []any
	if f.Status == "" {
		f.Status = "open"
	}
	if f.Status != "all" {
		where = append(where, "status = ?")
		args = append(args, f.Status)
	}
	if f.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.Query != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query)
		where = append(where, "(title LIKE ? ESCAPE '\\' OR notes LIKE ? ESCAPE '\\' OR source LIKE ? ESCAPE '\\')")
		l := "%" + esc + "%"
		args = append(args, l, l, l)
	}
	q := `SELECT id, kind, title, notes, status, priority, COALESCE(due_at,''), COALESCE(remind_at,''), pinned, source, session_id, created_at, updated_at, COALESCE(closed_at,'') FROM tasks`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	if col, ok := taskSorts[strings.TrimPrefix(f.Sort, "-")]; ok {
		dir := " ASC"
		if strings.HasPrefix(f.Sort, "-") {
			dir = " DESC"
		}
		q += " ORDER BY " + col + dir + ", id DESC"
	} else {
		q += " ORDER BY pinned DESC, due_at IS NULL, due_at, id DESC"
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		var pinned int
		if err := rows.Scan(&t.ID, &t.Kind, &t.Title, &t.Notes, &t.Status, &t.Priority, &t.DueAt, &t.RemindAt, &pinned, &t.Source, &t.SessionID, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt); err != nil {
			return nil, err
		}
		t.Pinned = pinned != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

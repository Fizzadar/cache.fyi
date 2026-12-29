package hobmemory_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fizzadar/cache.fyi/internal/hobmemory"
)

const browseSchema = schema + `
CREATE TABLE automations (id INTEGER PRIMARY KEY, name TEXT, instructions TEXT);
CREATE TABLE jobs (id INTEGER PRIMARY KEY, automation_id INTEGER, prompt TEXT, created_at TEXT);
CREATE TABLE mcp_servers (name TEXT PRIMARY KEY, args TEXT, env TEXT, headers TEXT, url TEXT);
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE links (a INTEGER, b INTEGER, PRIMARY KEY (a, b));
CREATE TABLE message_events (id INTEGER PRIMARY KEY);
CREATE TABLE message_bodies (id INTEGER PRIMARY KEY);
CREATE VIEW messages AS SELECT id, text FROM memories;
CREATE VIRTUAL TABLE memories_fts USING fts5(text, content='memories', content_rowid='id');
INSERT INTO automations VALUES (7, 'Dev', 'brief');
INSERT INTO jobs VALUES (1, 7, printf('%.1000c', 'p'), '2026-12-01');
INSERT INTO mcp_servers VALUES ('x', '["--token","hunter2","--api-key=hunter2","ok"]', '{"A":"hunter2"}', '{"Authorization":"Bearer hunter2"}', 'https://u:hunter2@h/p?k=hunter2');
INSERT INTO settings VALUES ('index.signing_secret', 'hunter2'), ('pi.max_output_tokens', '4096');
INSERT INTO links VALUES (1, 2);
`

func TestBrowse(t *testing.T) {
	ctx := context.Background()
	s, err := hobmemory.Open(fixture(t, browseSchema))
	if err != nil {
		t.Fatal(err)
	}
	tables, err := s.Tables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range tables {
		names = append(names, x.Name)
		l, err := s.Browse(ctx, x.Name, hobmemory.ListQuery{})
		if err != nil {
			t.Fatal(x.Name, err)
		}
		for _, row := range l.Rows {
			r, err := s.Record(ctx, x.Name, row.Key)
			if err != nil {
				t.Fatal(x.Name, row.Key, err)
			}
			for _, c := range append(r.Cells, row.Cells...) {
				if strings.Contains(c.Value, "hunter2") {
					t.Fatal("leaked", x.Name, c.Column, c.Value)
				}
			}
		}
	}
	if got := strings.Join(names, " "); got != "automations jobs links mcp_servers memories messages settings" {
		t.Fatal(got)
	}

	// Secrets can't be probed through search or filters.
	for _, name := range []string{"mcp_servers", "settings"} {
		if l, err := s.Browse(ctx, name, hobmemory.ListQuery{Search: "hunter2"}); err != nil || l.Total != 0 {
			t.Fatal(name, l, err)
		}
	}
	if _, err := s.Browse(ctx, "settings", hobmemory.ListQuery{Column: "value", Value: "hunter2"}); !errors.Is(err, hobmemory.ErrNotFound) {
		t.Fatal(err)
	}
	if r, err := s.Record(ctx, "settings", "pi.max_output_tokens"); err != nil || r.Cells[1].Value != "4096" {
		t.Fatal(r, err)
	}

	l, err := s.Browse(ctx, "jobs", hobmemory.ListQuery{Column: "automation_id", Value: "7"})
	if err != nil || l.Total != 1 {
		t.Fatal(l, err)
	}
	for _, c := range l.Rows[0].Cells {
		if c.Column == "prompt" && len([]rune(c.Value)) > 200 {
			t.Fatal("list value not truncated")
		}
	}
	r, err := s.Record(ctx, "automations", "7")
	if err != nil || len(r.Related) != 1 || r.Related[0].Table != "jobs" {
		t.Fatal(r, err)
	}
	for _, bad := range []string{"nope", `jobs"; DROP TABLE jobs; --`, "message_bodies", "memories_fts"} {
		if _, err := s.Browse(ctx, bad, hobmemory.ListQuery{}); !errors.Is(err, hobmemory.ErrNotFound) {
			t.Fatal(bad, err)
		}
	}
	if _, err := s.Record(ctx, "jobs", "99"); !errors.Is(err, hobmemory.ErrNotFound) {
		t.Fatal(err)
	}
}

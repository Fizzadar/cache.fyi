package hobmemory_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fizzadar/cache.fyi/internal/hobmemory"
	_ "modernc.org/sqlite"
)

// Hob's memories table after migration 0005 (no context column).
const schema = `CREATE TABLE memories (
  id INTEGER PRIMARY KEY, kind TEXT NOT NULL, text TEXT NOT NULL,
  pinned INTEGER NOT NULL DEFAULT 0, source TEXT NOT NULL, session_id TEXT,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL, superseded_by INTEGER REFERENCES memories(id));`

func fixture(t *testing.T, ddl string) string {
	path := filepath.Join(t.TempDir(), "hob.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ddl, "superseded_by") {
		_, err = db.Exec(`INSERT INTO memories(id,kind,text,pinned,source,created_at,updated_at,superseded_by) VALUES
		 (1,'fact','old 100% fact',0,'agent','2026-11-01','2026-11-01',2),
		 (2,'fact','new fact',1,'agent','2026-11-02','2026-11-02',NULL),
		 (3,'preference','global pref',0,'user','2026-11-03','2026-11-03',NULL)`)
		if err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestListFiltersAndReadOnly(t *testing.T) {
	s, err := hobmemory.Open(fixture(t, schema))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	got, _ := s.List(ctx, hobmemory.Filter{})
	if len(got) != 2 {
		t.Fatalf("live memories = %d, want 2", len(got))
	}
	got, _ = s.List(ctx, hobmemory.Filter{Superseded: true})
	if len(got) != 3 {
		t.Fatalf("with superseded = %d, want 3", len(got))
	}
	got, _ = s.List(ctx, hobmemory.Filter{Query: "100%", Superseded: true})
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("literal %% search: %+v", got)
	}
	if _, err := s.List(ctx, hobmemory.Filter{Sort: "text; DROP TABLE memories"}); err != nil {
		t.Fatal(err)
	}
	kinds, _, _, err := s.Facets(ctx)
	if err != nil || len(kinds) != 2 {
		t.Fatalf("facets %v %v", kinds, err)
	}
}

func TestOpenFailsOnSchemaDrift(t *testing.T) {
	_, err := hobmemory.Open(fixture(t, `CREATE TABLE memories (id INTEGER PRIMARY KEY, body TEXT)`))
	if err == nil || !strings.Contains(err.Error(), "schema changed") {
		t.Fatalf("err = %v", err)
	}
}

func TestTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hob.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(schema + `CREATE TABLE tasks (id INTEGER PRIMARY KEY, kind TEXT, title TEXT, notes TEXT DEFAULT '', status TEXT, due_at TEXT, remind_at TEXT, pinned INTEGER DEFAULT 0, source TEXT DEFAULT '', session_id TEXT DEFAULT '', created_at TEXT, updated_at TEXT, closed_at TEXT, priority TEXT DEFAULT 'brief');
	INSERT INTO tasks(id,kind,title,status,due_at,pinned,created_at,updated_at) VALUES
	 (1,'task','100% done thing','done',NULL,0,'a','a'),
	 (2,'task','later','open','2026-12-01',0,'a','a'),
	 (3,'reminder','soon','open','2026-11-24',0,'a','a'),
	 (4,'task','pinned','open',NULL,1,'a','a');`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := hobmemory.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	got, err := s.Tasks(ctx, hobmemory.TaskFilter{})
	if err != nil || len(got) != 3 || got[0].ID != 4 || got[1].ID != 3 {
		t.Fatalf("open default order: %+v %v", got, err)
	}
	got, _ = s.Tasks(ctx, hobmemory.TaskFilter{Status: "all"})
	if len(got) != 4 {
		t.Fatalf("all = %d", len(got))
	}
	got, _ = s.Tasks(ctx, hobmemory.TaskFilter{Status: "all", Query: "100%"})
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("literal search: %+v", got)
	}
	got, _ = s.Tasks(ctx, hobmemory.TaskFilter{Kind: "reminder"})
	if len(got) != 1 {
		t.Fatalf("kind: %+v", got)
	}
	if _, err := s.Tasks(ctx, hobmemory.TaskFilter{Sort: "x; DROP TABLE tasks"}); err != nil {
		t.Fatal(err)
	}
}

func TestStructuredFieldsAndDeletions(t *testing.T) {
	path := fixture(t, schema)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`ALTER TABLE memories ADD COLUMN scope TEXT; ALTER TABLE memories ADD COLUMN subject TEXT; ALTER TABLE memories ADD COLUMN key TEXT;
		ALTER TABLE memories ADD COLUMN body TEXT; ALTER TABLE memories ADD COLUMN last_accessed TEXT; ALTER TABLE memories ADD COLUMN access_count INTEGER NOT NULL DEFAULT 0;
		UPDATE memories SET scope='life', subject='person:kristina', key='likes', body='saw her point at them', access_count=3 WHERE id=2;
		UPDATE memories SET scope='work' WHERE id=3;
		CREATE TABLE memory_deletions (id INTEGER PRIMARY KEY, memory_id INTEGER, record TEXT, unlinked TEXT, caller TEXT, reason TEXT, deleted_at TEXT, restored_at TEXT);
		INSERT INTO memory_deletions VALUES (1, 9, '{"text":"gone","subject":"project:x","key":"status"}', '[]', 'nick', 'dupe', '2026-12-25', NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := hobmemory.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if !s.Structured() {
		t.Fatal("structured columns not detected")
	}
	if got, _ := s.List(ctx, hobmemory.Filter{Subject: "person:"}); len(got) != 1 || got[0].Key != "likes" || got[0].Body == "" || got[0].AccessCount != 3 {
		t.Fatalf("subject prefix: %+v", got)
	}
	if got, _ := s.List(ctx, hobmemory.Filter{Query: "point"}); len(got) != 1 {
		t.Fatalf("body search: %+v", got)
	}
	if got, _ := s.List(ctx, hobmemory.Filter{Scope: "work"}); len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("scope: %+v", got)
	}
	if got, _ := s.List(ctx, hobmemory.Filter{RulesOnly: true}); len(got) != 2 {
		t.Fatalf("rules: %+v", got)
	}
	_, scopes, subjects, _ := s.Facets(ctx)
	if len(scopes) != 2 || len(subjects) != 1 {
		t.Fatalf("facets %v %v", scopes, subjects)
	}
	ds, err := s.Deletions(ctx)
	if err != nil || len(ds) != 1 || ds[0].Text != "gone" || ds[0].Subject != "project:x" || ds[0].Caller != "nick" {
		t.Fatalf("deletions %+v %v", ds, err)
	}
}

func TestOldSchemaHasNoDeletions(t *testing.T) {
	s, err := hobmemory.Open(fixture(t, schema))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Structured() {
		t.Fatal("old schema reported structured")
	}
	if ds, err := s.Deletions(context.Background()); err != nil || len(ds) != 0 {
		t.Fatalf("%v %v", ds, err)
	}
	if got, err := s.List(context.Background(), hobmemory.Filter{Scope: "work", Subject: "x", Query: "fact"}); err != nil || len(got) != 1 {
		t.Fatalf("filters must be ignored on old schema: %v %v", got, err)
	}
}

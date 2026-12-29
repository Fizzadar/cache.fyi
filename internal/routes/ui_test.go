package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fizzadar/cache.fyi/internal/config"
	"github.com/fizzadar/cache.fyi/internal/database"
	"github.com/fizzadar/cache.fyi/internal/types"
	"github.com/rs/zerolog"
)

func TestPagesRender(t *testing.T) {
	ctx := context.Background()
	cfg := config.CachefyiConfig{
		Database:   "file:" + filepath.Join(t.TempDir(), "test.db") + "?_pragma=foreign_keys(1)",
		AuthHeader: "key",
	}
	db := database.NewDatabase(cfg, zerolog.Nop())
	rt := NewRoutes(cfg, zerolog.Nop(), db)

	if err := db.UpsertPage(ctx, "/secret/devlog", "Secret Devlog", "# 2026-01-02\n\n- [x] done", true); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPage(ctx, "/tomorrow", "Tomorrow", "- [ ] thing", true); err != nil {
		t.Fatal(err)
	}
	tag, err := db.EnsureTag(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := db.CreateURLContent(ctx, "https://example.com/a", "Parent link", []int64{tag}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateURLContent(ctx, "javascript:alert(1)", "Child link", nil, &parent); err != nil {
		t.Fatal(err)
	}

	get := func(path string, authed bool) (int, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if authed {
			req.Header.Set(authHeaderKey, "key")
		}
		rec := httptest.NewRecorder()
		rt.server.Handler.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	for path, want := range map[string]string{
		"/":                 "thing",
		"/pages":            "Secret Devlog",
		"/pages/autotags":   "Page auto tags",
		"/p/secret/devlog":  `class="date"`,
		"/p/not/there":      "New page",
		"/content":          "Child link",
		"/content?tag=demo": "Parent link",
		"/content/autotags": "Content auto tags",
		"/tags":             "#demo",
		"/t/demo":           "Parent link",
		"/search?q=example": "Parent link",
		"/stats":            "Schema Version",
	} {
		code, body := get(path, true)
		// A template that fails part way through never reaches the closing tag.
		if code != http.StatusOK || !strings.Contains(body, want) || !strings.Contains(body, "</html>") {
			t.Errorf("%s: status %d, want %q in:\n%s", path, code, want, body)
		}
		if strings.Contains(body, `href="javascript:`) {
			t.Errorf("%s: unsafe link rendered", path)
		}
	}

	// The sidebar lists private pages, so it must never reach the login page.
	code, body := get("/", false)
	if code != http.StatusForbidden || strings.Contains(body, "Secret Devlog") {
		t.Errorf("unauthenticated: status %d:\n%s", code, body)
	}
}

func TestTreeItems(t *testing.T) {
	roots := treeItems([]*types.Content{{ID: 1}, {ID: 2, Depth: 1}, {ID: 3, Depth: 2}, {ID: 4, Depth: 1}, {ID: 5}})
	if len(roots) != 2 || len(roots[0].Children) != 2 || len(roots[0].Children[0].Children) != 1 {
		t.Fatalf("unexpected tree: %+v", roots)
	}
}

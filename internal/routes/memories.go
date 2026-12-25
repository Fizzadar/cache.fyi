package routes

import (
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"github.com/fizzadar/cache.fyi/internal/hobmemory"
)

func (rt *Routes) initMemoriesTemplates() error {
	var err error
	rt.listMemoriesTemplate, err = template.ParseFS(templates, "templates/memories.html", "templates/base.html")
	if err != nil {
		return err
	}
	rt.listDeletedMemoriesTemplate, err = template.ParseFS(templates, "templates/memories_deleted.html", "templates/base.html")
	if err != nil {
		return err
	}
	rt.listAutomationsTemplate, err = template.ParseFS(templates, "templates/automations.html", "templates/base.html")
	if err != nil {
		return err
	}
	rt.listTasksTemplate, err = template.ParseFS(templates, "templates/tasks.html", "templates/base.html")
	if err != nil {
		return err
	}
	rt.listSessionsTemplate, err = template.ParseFS(templates, "templates/sessions.html", "templates/base.html")
	if err != nil {
		return err
	}
	rt.getSessionTemplate, err = template.ParseFS(templates, "templates/session.html", "templates/base.html")
	return err
}

// ListMemories shows Hob's memories, read-only. Only registered when hobDatabase is configured.
func (rt *Routes) ListMemories(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := hobmemory.Filter{
		Query:      q.Get("q"),
		Kind:       q.Get("kind"),
		Superseded: q.Get("superseded") == "1",
		Sort:       q.Get("sort"),
		Scope:      q.Get("scope"),
		Subject:    q.Get("subject"),
		RulesOnly:  q.Get("rules") == "1",
	}
	memories, err := rt.memories.List(r.Context(), f)
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob memories", err)
		return
	}
	kinds, scopes, subjects, err := rt.memories.Facets(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob memories", err)
		return
	}
	rules := 0
	for _, m := range memories {
		if m.SupersededBy.Valid {
			continue
		}
		if m.Pinned || m.Kind == "preference" {
			rules++
		}
	}
	templateResponse(w, http.StatusOK, rt.listMemoriesTemplate, struct {
		Section  string
		Memories []hobmemory.Memory
		Filter   hobmemory.Filter
		Kinds    []string
		Scopes   []string
		Subjects []string
		Rules    int
	}{"memories", memories, f, kinds, scopes, subjects, rules})
}

// ListDeletedMemories shows the audit of memories Hob deleted, read-only.
func (rt *Routes) ListDeletedMemories(w http.ResponseWriter, r *http.Request) {
	ds, err := rt.memories.Deletions(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob memory deletions", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.listDeletedMemoriesTemplate, struct {
		Section   string
		Deletions []hobmemory.Deletion
	}{"memories", ds})
}

// ListAutomations shows Hob's automations and their prompts, read-only.
func (rt *Routes) ListAutomations(w http.ResponseWriter, r *http.Request) {
	autos, err := rt.memories.Automations(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob automations", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.listAutomationsTemplate, struct {
		Section     string
		Automations []hobmemory.Automation
	}{"automations", autos})
}

// ListSessions shows Hob sessions, read-only.
func (rt *Routes) ListSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	aid, _ := strconv.ParseInt(q.Get("automation"), 10, 64)
	f := hobmemory.SessionFilter{Query: q.Get("q"), AutomationID: aid}
	sessions, err := rt.memories.Sessions(r.Context(), f)
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob sessions", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.listSessionsTemplate, struct {
		Section  string
		Sessions []hobmemory.Session
		Filter   hobmemory.SessionFilter
	}{"sessions", sessions, f})
}

// GetSession shows one session transcript, read-only.
func (rt *Routes) GetSession(w http.ResponseWriter, r *http.Request) {
	s, msgs, err := rt.memories.Session(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob session", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.getSessionTemplate, struct {
		Section  string
		Session  *hobmemory.Session
		Messages []hobmemory.Message
	}{"sessions", s, msgs})
}

// ListTasks shows Hob's tasks, reminders and suggestions, read-only.
func (rt *Routes) ListTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := hobmemory.TaskFilter{Query: q.Get("q"), Status: q.Get("status"), Kind: q.Get("kind"), Sort: q.Get("sort")}
	if f.Status == "" {
		f.Status = "open"
	}
	tasks, err := rt.memories.Tasks(r.Context(), f)
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob tasks", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.listTasksTemplate, struct {
		Section string
		Tasks   []hobmemory.Task
		Filter  hobmemory.TaskFilter
		Kinds   []string
	}{"tasks", tasks, f, []string{"task", "reminder", "fyi"}})
}

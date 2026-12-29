package routes

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"

	"github.com/fizzadar/cache.fyi/internal/hobmemory"
)

func (rt *Routes) initHobTemplates() error {
	for file, dest := range map[string]**template.Template{
		"templates/hob_tables.html": &rt.hobTablesTemplate,
		"templates/hob_list.html":   &rt.hobListTemplate,
		"templates/hob_record.html": &rt.hobRecordTemplate,
	} {
		t, err := rt.parse(file)
		if err != nil {
			return err
		}
		*dest = t
	}
	return nil
}

// ListHobTables lists everything in Hob's database, read-only.
func (rt *Routes) ListHobTables(w http.ResponseWriter, r *http.Request) {
	tables, err := rt.memories.Tables(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob tables", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.hobTablesTemplate, struct {
		Section string
		Tables  []hobmemory.TableInfo
	}{"hob", tables})
}

// ListHobRows lists one table's rows, read-only.
func (rt *Routes) ListHobRows(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	page, _ := strconv.Atoi(params.Get("page"))
	q := hobmemory.ListQuery{
		Search: params.Get("q"),
		Column: params.Get("column"),
		Value:  params.Get("value"),
		Page:   min(max(page, 0), 1_000_000),
	}
	listing, err := rt.memories.Browse(r.Context(), r.PathValue("table"), q)
	if errors.Is(err, hobmemory.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob table", err)
		return
	}
	pageURL := func(p int) string {
		params.Set("page", strconv.Itoa(p))
		return "?" + params.Encode()
	}
	var prev, next string
	if q.Page > 0 {
		prev = pageURL(q.Page - 1)
	}
	if (q.Page+1)*hobmemory.PageSize < listing.Total {
		next = pageURL(q.Page + 1)
	}
	templateResponse(w, http.StatusOK, rt.hobListTemplate, struct {
		Section    string
		Listing    *hobmemory.Listing
		Query      hobmemory.ListQuery
		Prev, Next string
	}{"hob", listing, q, prev, next})
}

// GetHobRow shows one row in full, read-only.
func (rt *Routes) GetHobRow(w http.ResponseWriter, r *http.Request) {
	record, err := rt.memories.Record(r.Context(), r.PathValue("table"), r.PathValue("key"))
	if errors.Is(err, hobmemory.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error reading Hob row", err)
		return
	}
	templateResponse(w, http.StatusOK, rt.hobRecordTemplate, struct {
		Section string
		Record  *hobmemory.Record
	}{"hob", record})
}

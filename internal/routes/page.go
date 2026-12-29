package routes

import (
	"net/http"
	"strconv"
	"strings"

	"html/template"

	"github.com/fizzadar/cache.fyi/internal/types"
	"github.com/rs/zerolog/hlog"
)

func (rt *Routes) initPageTemplates() error {
	var err error

	rt.getPageTemplate, err = rt.parse("templates/page/get.html")
	if err != nil {
		return err
	}

	rt.listAllPagesPageTemplate, err = rt.parse("templates/page/list.html")
	if err != nil {
		return err
	}

	rt.listPageAutoTagsTemplate, err = rt.parse("templates/page/autotags.html")
	if err != nil {
		return err
	}

	return nil
}

type pageGroup struct {
	Name  string
	Pages []*types.Page
}

// groupPages groups path-sorted pages by their first path segment; loners go last.
func groupPages(pages []*types.Page) []pageGroup {
	var groups []pageGroup
	byName := map[string]int{}
	for _, p := range pages {
		name, _, _ := strings.Cut(strings.TrimPrefix(p.Path, "/"), "/")
		n, ok := byName[name]
		if !ok {
			n = len(groups)
			byName[name] = n
			groups = append(groups, pageGroup{Name: name})
		}
		groups[n].Pages = append(groups[n].Pages, p)
	}
	other := pageGroup{Name: "other"}
	out := groups[:0]
	for _, g := range groups {
		if len(g.Pages) == 1 {
			other.Pages = append(other.Pages, g.Pages[0])
		} else {
			out = append(out, g)
		}
	}
	if len(other.Pages) > 0 {
		out = append(out, other)
	}
	return out
}

func (rt *Routes) ListAllPages(w http.ResponseWriter, r *http.Request) {
	pages, err := rt.db.ListPages(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching pages", err)
		return
	}

	templateResponse(w, http.StatusOK, rt.listAllPagesPageTemplate, struct {
		Section string
		Count   int
		Groups  []pageGroup
	}{"pages", len(pages), groupPages(pages)})
}

func (rt *Routes) RedirectToPageByID(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		rt.errorResponse(w, r, "Invalid page ID", http.StatusBadRequest)
		return
	}

	path, err := rt.db.GetPagePathFromID(r.Context(), int64(id))
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching page", err)
		return
	}

	http.Redirect(w, r, "/p"+path, http.StatusSeeOther)
}

func (rt *Routes) GetPage(w http.ResponseWriter, r *http.Request) {
	path := getPagePathFromRequest(r)

	if path == "/" {
		http.Redirect(w, r, "/pages", http.StatusSeeOther)
		return
	}

	page, err := rt.db.GetPage(r.Context(), path)
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching page", err)
		return
	} else if page == nil {
		hlog.FromRequest(r).Warn().Str("path", path).Msg("Page not found")
	}

	var html template.HTML
	if page != nil {
		html, err = rt.getPageContent(r.Context(), page)
		if err != nil {
			rt.unknownErrorResponse(w, r, "Error getting page html", err)
			return
		}
	}

	tags, err := rt.db.ListTags(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error getting tags", err)
		return
	}

	otherPagesByTag := make(map[string][]*types.Page, 10)
	if page != nil {
		for _, tagName := range page.Tags {
			tagID, err := rt.db.TagIDForName(r.Context(), tagName)
			if err != nil {
				rt.unknownErrorResponse(w, r, "Error fetching tag", err)
				return
			}
			pages, err := rt.db.ListPagesForTagID(r.Context(), tagID)
			if err != nil {
				rt.unknownErrorResponse(w, r, "Error fetching pages", err)
				return
			}
			otherPages := make([]*types.Page, 0, len(pages))
			for _, p := range pages {
				otherPages = append(otherPages, p)
			}
			if len(otherPages) > 0 {
				otherPagesByTag[tagName] = otherPages
			}
		}
	}

	html, toc := outline(html)
	all, err := rt.db.ListPages(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching pages", err)
		return
	}

	templateResponse(w, http.StatusOK, rt.getPageTemplate, struct {
		Section         string
		Path            string
		Page            *types.Page
		HTMLContent     template.HTML
		Tags            []types.Tag
		OtherPagesByTag map[string][]*types.Page
		Crumbs          []crumb
		Contents        []heading
		Nearby          []nearbyPage
	}{"page", path, page, html, tags, otherPagesByTag, crumbs(path), toc, nearby(all, path)})
}

func (rt *Routes) CreateOrUpsertPage(w http.ResponseWriter, r *http.Request) {
	path := getPagePathFromRequest(r)

	// Parse the form data
	if err := r.ParseForm(); err != nil {
		rt.errorResponse(w, r, "Error parsing form", http.StatusBadRequest)
		return
	}

	title := r.PostForm.Get("title")
	content := r.PostForm.Get("content")
	pinned := r.PostForm.Get("pinned") != ""

	if err := rt.db.UpsertPage(r.Context(), path, title, content, pinned); err != nil {
		rt.unknownErrorResponse(w, r, "Error updating page", err)
		return
	}

	// Redirect back to the GetPage route
	http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
}

func (rt *Routes) AddPageTag(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		rt.errorResponse(w, r, "Error pasing form", http.StatusBadRequest)
		return
	}

	pageIDStr := r.PostForm.Get("pageID")
	pageID, err := strconv.Atoi(pageIDStr)
	if err != nil {
		rt.errorResponse(w, r, "Invalid page ID", http.StatusBadRequest)
		return
	}

	tag := r.PostForm.Get("tag")
	var tagID int64
	if tag == "NEW" {
		tagName := r.PostForm.Get("tagName")
		tagID, err = rt.db.EnsureTag(r.Context(), tagName)
		if err != nil {
			rt.unknownErrorResponse(w, r, "Error getting tag ID", err)
			return
		}
	} else {
		if tid, err := strconv.Atoi(tag); err != nil {
			rt.errorResponse(w, r, "Invalid tag ID", http.StatusBadRequest)
			return
		} else {
			tagID = int64(tid)
		}
	}

	if err := rt.db.AddPageTag(r.Context(), int64(pageID), tagID); err != nil {
		rt.unknownErrorResponse(w, r, "Error adding page tag", err)
		return
	}

	// Redirect back to the GetPage route
	http.Redirect(w, r, "/pages/"+pageIDStr, http.StatusSeeOther)
}

func (rt *Routes) DeletePageTag(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		rt.errorResponse(w, r, "Error pasing form", http.StatusBadRequest)
		return
	}

	pageIDStr := r.PostForm.Get("pageID")
	pageID, err := strconv.Atoi(pageIDStr)
	if err != nil {
		rt.errorResponse(w, r, "Invalid page ID", http.StatusBadRequest)
		return
	}

	tagName := r.PostForm.Get("tag")
	tagID, err := rt.db.TagIDForName(r.Context(), tagName)
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error getting tag ID", err)
		return
	}

	if err := rt.db.DeletePageTag(r.Context(), int64(pageID), tagID); err != nil {
		rt.unknownErrorResponse(w, r, "Error deleting page tag", err)
		return
	}

	// Redirect back to the GetPage route
	http.Redirect(w, r, "/pages/"+pageIDStr, http.StatusSeeOther)
}

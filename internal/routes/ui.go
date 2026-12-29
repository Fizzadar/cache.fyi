package routes

import (
	"context"
	"html"
	"html/template"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // the home greeting uses UK time wherever the server is

	"github.com/fizzadar/cache.fyi/internal/hobmemory"
	"github.com/fizzadar/cache.fyi/internal/types"
)

// parse builds a page template with the shared layout and helpers.
func (rt *Routes) parse(file string) (*template.Template, error) {
	funcs := template.FuncMap{
		"nav": rt.nav,
		"rowURL": func(table, key string) string {
			return "/hob/" + url.PathEscape(table) + "/" + url.PathEscape(key)
		},
		"items": flatItems,
	}
	return template.New(path.Base(file)).Funcs(funcs).ParseFS(templates, file, "templates/base.html")
}

// navData is what the sidebar shows. Only call it from pages behind auth.
type navData struct {
	Pages, Pinned            []*types.Page
	Library, Tags, OpenTasks int
	Hob                      bool
}

// nav is best effort: a failed count shouldn't take the page down.
func (rt *Routes) nav() navData {
	ctx := context.Background()
	n := navData{Hob: rt.memories != nil}
	var err error
	if n.Pages, err = rt.db.ListPages(ctx); err != nil {
		rt.log.Err(err).Msg("Failed to list pages for navigation")
	}
	for _, p := range n.Pages {
		if p.Pinned {
			n.Pinned = append(n.Pinned, p)
		}
	}
	if n.Library, n.Tags, err = rt.db.Counts(ctx); err != nil {
		rt.log.Err(err).Msg("Failed to count for navigation")
	}
	if n.Hob {
		tasks, err := rt.memories.Tasks(ctx, hobmemory.TaskFilter{Status: "open"})
		if err != nil {
			rt.log.Err(err).Msg("Failed to count tasks for navigation")
		}
		n.OpenTasks = len(tasks)
	}
	return n
}

// libItem is a saved link or file, with anything saved from it nested underneath.
type libItem struct {
	*types.Content
	Children []*libItem
}

func (i *libItem) Title() string {
	if i.Filename != nil && *i.Filename != "" {
		return *i.Filename
	}
	if i.URL != "" {
		return strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(i.URL, "https://"), "http://"), "www.")
	}
	return "Untitled file"
}

func (i *libItem) Href() template.URL {
	if i.Type == types.ContentTypeURL {
		// Keep html/template's scheme filtering for saved URLs.
		u, err := url.Parse(i.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return "#"
		}
		return template.URL(u.String())
	}
	return template.URL("/c/f/" + itoa(i.ID))
}

func (i *libItem) Host() string {
	if u, err := url.Parse(i.URL); err == nil && u.Host != "" {
		return strings.TrimPrefix(u.Host, "www.")
	}
	if i.ContentType != nil {
		return *i.ContentType
	}
	return string(i.Type)
}

func (i *libItem) Initial() string {
	s := i.Host()
	if i.Type == types.ContentTypeFile {
		s = "F"
	}
	for _, r := range s {
		return strings.ToUpper(string(r))
	}
	return "?"
}

func (i *libItem) Month() string { return i.CreatedAt.Format("January 2006") }
func (i *libItem) Day() string   { return i.CreatedAt.Format("2 Jan") }

func flatItems(contents []*types.Content) []*libItem {
	out := make([]*libItem, len(contents))
	for n, c := range contents {
		out[n] = &libItem{Content: c}
	}
	return out
}

// treeItems rebuilds the tree from groupContentsByParent's depth-first list.
func treeItems(contents []*types.Content) []*libItem {
	var roots, stack []*libItem
	for _, c := range contents {
		item := &libItem{Content: c}
		stack = stack[:min(c.Depth, len(stack))]
		if len(stack) == 0 {
			roots = append(roots, item)
		} else {
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, item)
		}
		stack = append(stack, item)
	}
	return roots
}

var (
	headingRE     = regexp.MustCompile(`(?s)<h([1-3]) id="([^"]*)">(.*?)</h[1-3]>`)
	dateHeadingRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	htmlTagRE     = regexp.MustCompile(`<[^>]*>`)
)

type heading struct {
	ID, Text string
}

// outline marks dated (devlog) headings and returns the headings for the contents list.
func outline(body template.HTML) (template.HTML, []heading) {
	var toc []heading
	out := headingRE.ReplaceAllStringFunc(string(body), func(s string) string {
		m := headingRE.FindStringSubmatch(s)
		text := html.UnescapeString(htmlTagRE.ReplaceAllString(m[3], ""))
		toc = append(toc, heading{m[2], text})
		if dateHeadingRE.MatchString(text) {
			return strings.Replace(s, `<h`+m[1]+` `, `<h`+m[1]+` class="date" `, 1)
		}
		return s
	})
	return template.HTML(out), toc
}

type crumb struct {
	Name, Path string
}

func crumbs(p string) []crumb {
	var out []crumb
	var at string
	for _, part := range strings.Split(strings.Trim(p, "/"), "/") {
		at += "/" + part
		out = append(out, crumb{part, at})
	}
	return out
}

type nearbyPage struct {
	Name, Path string
	Current    bool
}

// nearby lists the pages next to and directly below p.
func nearby(pages []*types.Page, p string) []nearbyPage {
	parent := path.Dir(p)
	var out []nearbyPage
	for _, other := range pages {
		switch {
		case path.Dir(other.Path) == parent:
			out = append(out, nearbyPage{path.Base(other.Path), other.Path, other.Path == p})
		case path.Dir(other.Path) == p:
			out = append(out, nearbyPage{path.Base(p) + "/" + path.Base(other.Path), other.Path, false})
		}
	}
	return out
}

func greeting(now time.Time) string {
	switch h := now.Hour(); {
	case h >= 5 && h < 12:
		return "Good morning"
	case h >= 12 && h < 18:
		return "Good afternoon"
	default:
		return "Good evening"
	}
}

package routes

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/fizzadar/cache.fyi/internal/types"
	"github.com/rs/zerolog/hlog"
)

func (rt *Routes) initContentTemplates() error {
	var err error

	rt.listContentPageTemplate, err = rt.parse("templates/content/list.html")
	if err != nil {
		return err
	}

	rt.listContentAutoTagsTemplate, err = rt.parse("templates/content/autotags.html")
	if err != nil {
		return err
	}

	return nil
}

const libraryPageSize = 50

// matches reports whether an item, or anything nested under it, passes the filter.
func matches(i *libItem, kind, tag string) bool {
	if (kind == "" || string(i.Type) == kind) && (tag == "" || slices.Contains(i.Tags, tag)) {
		return true
	}
	return slices.ContainsFunc(i.Children, func(c *libItem) bool { return matches(c, kind, tag) })
}

func (rt *Routes) ListContent(w http.ResponseWriter, r *http.Request) {
	contents, err := rt.db.ListContent(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching content", err)
		return
	}

	tags, err := rt.db.ListTags(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error getting tags", err)
		return
	}

	q := r.URL.Query()
	kind, tag := q.Get("type"), q.Get("tag")
	items := slices.DeleteFunc(treeItems(groupContentsByParent(contents)), func(i *libItem) bool {
		return !matches(i, kind, tag)
	})

	last := max(0, (len(items)-1)/libraryPageSize)
	page, _ := strconv.Atoi(q.Get("page"))
	page = min(max(page, 0), last)
	link := func(key, value string) string {
		v := url.Values{}
		for k, val := range map[string]string{"type": kind, "tag": tag} {
			if val != "" {
				v.Set(k, val)
			}
		}
		if value == "" {
			v.Del(key)
		} else {
			v.Set(key, value)
		}
		return "/content?" + v.Encode()
	}
	var newer, older string
	if page > 0 {
		newer = link("page", strconv.Itoa(page-1))
	}
	if page < last {
		older = link("page", strconv.Itoa(page+1))
	}

	type chip struct {
		Name, URL string
		On        bool
	}
	kinds := []chip{
		{"All", "/content", kind == "" && tag == ""},
		{"Links", link("type", "url"), kind == "url"},
		{"Files", link("type", "file"), kind == "file"},
	}
	var tagChips []chip
	for _, t := range tags {
		if t.Name == tag {
			tagChips = append(tagChips, chip{t.Name, link("tag", ""), true})
		} else {
			tagChips = append(tagChips, chip{t.Name, link("tag", t.Name), false})
		}
	}

	shown := items[page*libraryPageSize : min((page+1)*libraryPageSize, len(items))]
	templateResponse(w, http.StatusOK, rt.listContentPageTemplate, struct {
		Section      string
		Items        []*libItem
		Total        int
		Tags         []types.Tag
		Kinds        []chip
		TagChips     []chip
		Newer, Older string
	}{"content", shown, len(items), tags, kinds, tagChips, newer, older})
}

// groupContentsByParent organizes content items in a hierarchical structure with full nesting
func groupContentsByParent(contents []*types.Content) []*types.Content {
	// Create maps for quick lookup
	contentMap := make(map[int64]*types.Content)
	childrenMap := make(map[int64][]*types.Content)
	var roots []*types.Content

	// First pass: build maps and identify root items
	for _, content := range contents {
		contentMap[content.ID] = content
		if content.ParentID != nil {
			parentID := *content.ParentID
			childrenMap[parentID] = append(childrenMap[parentID], content)
		} else {
			roots = append(roots, content)
		}
	}

	// Second pass: mark items that have children and build nested structure
	var result []*types.Content

	var appendWithChildren func(item *types.Content, depth int)
	appendWithChildren = func(item *types.Content, depth int) {
		// Mark if this item has children
		if _, hasChildren := childrenMap[item.ID]; hasChildren {
			item.HasChildren = true
		}

		// Set depth for indentation
		item.Depth = depth
		result = append(result, item)

		// Recursively append children
		if children, hasChildren := childrenMap[item.ID]; hasChildren {
			for _, child := range children {
				appendWithChildren(child, depth+1)
			}
		}
	}

	// Build the result starting from roots
	for _, root := range roots {
		appendWithChildren(root, 0)
	}

	return result
}

func (rt *Routes) ListContentURLs(w http.ResponseWriter, r *http.Request) {
	contents, err := rt.db.ListContent(r.Context())
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching content", err)
		return
	}

	urls := make([]string, 0)

	for _, content := range contents {
		if content.URL != "" {
			urls = append(urls, content.URL)
		}
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(strings.Join(urls, "\n")))
}

func (rt *Routes) CreateContent(w http.ResponseWriter, r *http.Request) {
	r.ParseMultipartForm(1024 * 1024 * 10) // 10MB max in memory

	cType := types.ContentType(r.PostForm.Get("type"))
	rawType := r.PostForm.Get("type_raw")

	log := hlog.FromRequest(r).With().
		Str("type", string(cType)).
		Str("type_raw", rawType).
		Logger()
	log.Info().Msg("Creating content")

	autoTags, err := rt.db.ListContentAutoTags()
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error fetching auto tags", err)
		return
	}

	tagsStr := r.PostForm.Get("tags")
	tagIDs := make([]int64, 0)

	if tagsStr != "" {
		for _, tagName := range strings.Split(tagsStr, ",") {
			tagID, err := rt.db.EnsureTag(r.Context(), tagName)
			if err != nil {
				rt.unknownErrorResponse(w, r, "Error ensuring tag", err)
				return
			}
			tagIDs = append(tagIDs, tagID)
		}
	}

	urlStr := r.PostForm.Get("url")
	var title string

	if urlStr != "" {
		// Safari shares include a bunch of additional text from the webpage (no idea why), so ensure
		// we strip any of that away before checking the URL is valid.
		urlParts := strings.Split(strings.ReplaceAll(urlStr, "\r\n", "\n"), "\n")
		for _, urlS := range urlParts {
			if u, err := url.Parse(urlS); err == nil && u.Scheme != "" {
				urlStr = urlS
				break
			} else if title == "" {
				title = urlS
			}
		}

		url, err := url.Parse(urlStr)
		if err != nil || url.Scheme == "" {
			rt.errorResponse(w, r, fmt.Sprintf("Invalid URL: %s", urlStr), http.StatusBadRequest)
			return
		}

		// Find matching tag IDs
		for _, autoTag := range autoTags {
			if matched, err := regexp.MatchString(autoTag.URLRegex, urlStr); err != nil {
				rt.unknownErrorResponse(w, r, "Error parsing regex", err)
				return
			} else if matched {
				tagIDs = append(tagIDs, autoTag.TagID)
			}
		}
		// Remove duplicates
		slices.Sort(tagIDs)
		tagIDs = slices.Compact(tagIDs)
	}

	switch cType {
	case types.ContentTypeURL:
		if urlStr == "" {
			rt.errorResponse(w, r, "URL is required", http.StatusBadRequest)
			return
		}
		if id, err := rt.db.CreateURLContent(r.Context(), urlStr, title, tagIDs, nil); err != nil {
			rt.unknownErrorResponse(w, r, "Error creating content", err)
			return
		} else {
			log.Info().Int64("id", id).Str("url", urlStr).Msg("Created content")
			if r.PostForm.Has("redirect") {
				http.Redirect(w, r, "/content", http.StatusSeeOther)
				return
			} else {
				w.Write([]byte("Shared: " + urlStr))
				return
			}
		}

	case types.ContentTypeFile:
		file, header, err := r.FormFile("file")
		if err != nil {
			rt.unknownErrorResponse(w, r, "Error parsing file", err)
			return
		} else if file == nil {
			rt.errorResponse(w, r, "No file included in request", http.StatusBadRequest)
			return
		} else if header == nil {
			rt.errorResponse(w, r, "No file header included in request", http.StatusBadRequest)
			return
		}

		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			rt.unknownErrorResponse(w, r, "Error reading file", err)
			return
		}

		hashB := sha256.Sum256(data)
		hash := base64.RawURLEncoding.EncodeToString(hashB[:])
		contentType := header.Header.Get("Content-Type")

		if id, err := rt.db.CreateContent(r.Context(), types.ContentTypeFile, hash, urlStr, data, &contentType, &header.Filename, tagIDs, nil); err != nil {
			rt.unknownErrorResponse(w, r, "Error creating content", err)
			return
		} else {
			log.Info().Int64("id", id).Msg("Created content")
			if r.PostForm.Has("redirect") {
				http.Redirect(w, r, "/content", http.StatusSeeOther)
				return
			} else {
				w.Write([]byte(strconv.Itoa(int(id))))
				return
			}
		}

	default:
		rt.errorResponse(w, r, fmt.Sprintf("Invalid content type: %s", cType), http.StatusBadRequest)
		return
	}
}

func (rt *Routes) GetContentFile(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, _ := strconv.Atoi(idStr)

	content, err := rt.db.GetContent(r.Context(), int64(id))
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error getting content", err)
		return
	} else if content == nil {
		rt.errorResponse(w, r, "No content found", http.StatusNotFound)
		return
	}

	sizeBytes := content.SizeBytes

	contentType := "application/octet-stream"
	if content.ContentType != nil {
		contentType = *content.ContentType
	}

	filename := "unknown"
	if content.Filename != nil {
		filename = *content.Filename
	}

	data, err := rt.db.GetContentData(r.Context(), int64(id))
	if err != nil {
		rt.unknownErrorResponse(w, r, "Error getting content data", err)
		return
	} else if data == nil {
		data = []byte(content.URL)
		sizeBytes = len(data)
		contentType = "text/plain"
	}

	w.Header().Add("Content-Type", contentType)
	w.Header().Add("Content-Length", strconv.Itoa(sizeBytes))
	w.Header().Add("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)

	w.Write(data)
}

func (rt *Routes) DeleteContent(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		rt.errorResponse(w, r, "Error parsing form", http.StatusBadRequest)
		return
	}

	id, err := strconv.Atoi(r.PostForm.Get("id"))
	if err != nil || id == 0 {
		rt.errorResponse(w, r, "Invalid content ID", http.StatusBadRequest)
		return
	}

	if err := rt.db.DeleteContent(r.Context(), int64(id)); err != nil {
		rt.unknownErrorResponse(w, r, "Error deleting content", err)
		return
	}

	http.Redirect(w, r, "/content", http.StatusSeeOther)
}

func (rt *Routes) AddContentTags(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		rt.errorResponse(w, r, "Error pasing form", http.StatusBadRequest)
		return
	}

	contentIDs := []int64{}
	for _, cidStr := range r.PostForm["content-id"] {
		id, err := strconv.Atoi(cidStr)
		if err != nil {
			rt.errorResponse(w, r, "Invalid content ID", http.StatusBadRequest)
			return
		}
		contentIDs = append(contentIDs, int64(id))
	}

	tag := r.PostForm.Get("tag")
	var tagID int64
	var err error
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

	for _, cid := range contentIDs {
		if err := rt.db.AddContentTag(r.Context(), cid, tagID); err != nil {
			rt.unknownErrorResponse(w, r, "Error setting content tag", err)
		}
	}

	http.Redirect(w, r, "/content", http.StatusSeeOther)
}

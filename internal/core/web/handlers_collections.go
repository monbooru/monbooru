package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/plugin"
)

const CollectionsPerPage = 60

// Generous on purpose: the template clips the strip to one line.
const collectionPreviewSamples = 16

const collectionOrderWindow = 200

const collectionOrderMax = 25 * collectionOrderWindow

type collectionsPageData struct {
	BaseData
	Collections []collections.CollectionSummary
	Total       int
	Page        int
	TotalPages  int
	Prefix      string
	Sort        string
	Plugins     PluginSlotView
}

func (s *Library[C]) CollectionsHandler(w http.ResponseWriter, r *http.Request) {
	// A rename or dissolve job changes the listing a reload must show.
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	prefix := strings.TrimSpace(q.Get("q"))
	sortStr := q.Get("sort")
	if sortStr != "name" {
		sortStr = "size"
	}
	page := 1
	if p, err := strconv.Atoi(q.Get("page")); err == nil && p > 0 {
		page = p
	}
	ceiling := s.ResolveCeiling(r, s.Active()).RankFilter()

	total, err := collections.CountCollections(s.Db(), prefix, ceiling)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	totalPages := (total + CollectionsPerPage - 1) / CollectionsPerPage
	if total > 0 && page > totalPages {
		page = totalPages
	}

	list, err := collections.ListCollections(s.Db(), prefix, sortStr, CollectionsPerPage, (page-1)*CollectionsPerPage, ceiling)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	names := make([]string, len(list))
	for i := range list {
		names[i] = list[i].Name
	}
	samples, err := collections.CollectionSamples(s.Db(), names, collectionPreviewSamples, ceiling)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	for i := range list {
		list[i].Samples = samples[strings.ToLower(list[i].Name)]
	}

	s.RenderTemplate(w, "collections.html", collectionsPageData{
		BaseData:    s.Base(r, "collections", "Collections - "+s.AppName()),
		Collections: list,
		Total:       total,
		Page:        page,
		TotalPages:  totalPages,
		Prefix:      prefix,
		Sort:        sortStr,
		Plugins:     s.PluginSlots(r, plugins.Place{}, plugin.SlotCollectionActions),
	})
}

// Renaming onto an existing label merges the two.
func (s *Library[C]) RenameCollectionPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	oldName := strings.TrimSpace(r.FormValue("prev"))
	newName := strings.TrimSpace(r.FormValue("name"))
	if oldName == "" || newName == "" {
		shell.FlashStatus(w, http.StatusBadRequest, "Both the current and the new collection name are required.")
		return
	}
	if utf8.RuneCountInString(newName) > loader.MaxCollection {
		shell.FlashStatus(w, http.StatusBadRequest, "Collection label too long.")
		return
	}
	if oldName == newName {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	s.startCollectionJob(w, oldName, func(ids []int64) {
		s.RunRenameCollection(ids, oldName, newName)
	})
}

func (s *Library[C]) CollectionFindRelationsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name, ok := shell.RequiredFormFlash(w, r, "collection", "Collection label required.")
	if !ok {
		return
	}
	enabled := r.FormValue("enabled") == "1"
	if err := s.Active().Edit(func(d *db.DB) error { return collections.SetCollectionFindRelations(d, name, enabled) }); err != nil {
		shell.FlashStatus(w, http.StatusInternalServerError, "Could not update the collection.")
		return
	}
	verb := "enabled"
	if !enabled {
		verb = "disabled"
	}
	shell.SetFlashHeader(w, "Find relations "+verb+" for "+name+".", "ok", nil)
	s.RenderTemplate(w, "partials/collection_find_relations.html", map[string]any{
		"Name":          name,
		"FindRelations": enabled,
	})
}

func (s *Library[C]) CollectionOrderDialog(w http.ResponseWriter, r *http.Request) {
	if !shell.IsHTMXRequest(r) {
		http.Redirect(w, r, "/collections", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "collection required", http.StatusBadRequest)
		return
	}
	limit := collectionOrderWindow
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, collectionOrderMax)
	}
	ceiling := s.ResolveCeiling(r, s.Active()).RankFilter()
	members, err := collections.CollectionMembers(s.Db(), name, ceiling, limit+1, 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	hasMore := len(members) > limit
	if hasMore {
		members = members[:limit]
	}
	ceilingHidden, _ := collections.CollectionCeilingHidden(s.Db(), name, ceiling)
	s.RenderTemplate(w, "partials/collection_order.html", map[string]any{
		"Name":          name,
		"Members":       members,
		"Gallery":       s.ActiveGallery(),
		"HasMore":       hasMore,
		"CanGrow":       limit < collectionOrderMax,
		"NextLimit":     limit + collectionOrderWindow,
		"CeilingHidden": ceilingHidden,
	})
}

func (s *Library[C]) ReorderCollectionPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name, ok := shell.RequiredFormFlash(w, r, "collection", "Collection label required.")
	if !ok {
		return
	}
	if r.FormValue("mode") == "filename" {
		if err := s.Active().Edit(func(d *db.DB) error { return collections.SortCollectionByFilename(d, name) }); err != nil {
			shell.FlashStatus(w, http.StatusInternalServerError, "Could not reorder the collection.")
			return
		}
		shell.WriteInlineFlash(w, "ok", "Ordered by filename.")
		return
	}
	raw, ok := shell.RequiredFormFlash(w, r, "ids", "Click at least one image first.")
	if !ok {
		return
	}
	var ids []int64
	for _, part := range strings.Split(raw, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			shell.FlashStatus(w, http.StatusBadRequest, "Bad image id list.")
			return
		}
		ids = append(ids, id)
	}
	clicked := len(ids)
	hidden, err := collections.CollectionHiddenOrderedIDs(s.Db(), name, s.ResolveCeiling(r, s.Active()).RankFilter())
	if err != nil {
		shell.FlashStatus(w, http.StatusInternalServerError, "Could not reorder the collection.")
		return
	}
	ids = append(ids, hidden...)
	if err := s.Active().Edit(func(d *db.DB) error { return collections.ReorderCollection(d, name, ids) }); err != nil {
		shell.FlashStatus(w, http.StatusInternalServerError, "Could not reorder the collection.")
		return
	}
	shell.WriteInlineFlash(w, "ok", fmt.Sprintf("Ordered %d image%s.", clicked, webui.Plural(clicked, "", "s")))
}

func (s *Library[C]) startCollectionJob(w http.ResponseWriter, name string, run func([]int64)) {
	ids, err := collections.CollectionMemberIDs(s.Db(), name)
	if err != nil {
		shell.FlashStatus(w, http.StatusInternalServerError, "Could not read the collection.")
		return
	}
	if len(ids) == 0 {
		shell.FlashStatus(w, http.StatusBadRequest, "That collection no longer exists.")
		return
	}
	s.startIDsJob(w, jobs.JobTypeTag, ids, run)
}

func (s *Library[C]) DissolveCollectionPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name, ok := shell.RequiredFormFlash(w, r, "collection", "Collection label required.")
	if !ok {
		return
	}
	s.startCollectionJob(w, name, func(ids []int64) { s.RunDissolveCollection(ids, name) })
}

func (s *Library[C]) RunRenameCollection(ids []int64, oldName, newName string) {
	processed, cancelled, err := s.Active().RenameCollection(s.Jobs.Context(), s.Jobs, ids, oldName, newName)
	s.Jobs.Finish(err, cancelled, fmt.Sprintf("rename cancelled (%d/%d processed)", processed, len(ids)), fmt.Sprintf("Renamed collection across %d image%s.", processed, webui.Plural(processed, "", "s")))
}

func (s *Library[C]) RunDissolveCollection(ids []int64, name string) {
	processed, cancelled, err := s.Active().DissolveCollection(s.Jobs.Context(), s.Jobs, ids, name)
	s.Jobs.Finish(err, cancelled, fmt.Sprintf("collection cancelled (%d/%d processed)", processed, len(ids)), fmt.Sprintf("Removed %d image%s from collection.", processed, webui.Plural(processed, "", "s")))
}

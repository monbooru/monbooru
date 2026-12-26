package api

import (
	"net/http"
	"strings"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/send"
)

func (h *Handler) listGalleries(w http.ResponseWriter, r *http.Request) {
	activeName := ""
	if active, ok := h.Resolver(""); ok {
		activeName = active.Name
	}
	configured := h.cfg().Galleries
	out := make([]send.Gallery, 0, len(configured))
	for _, gc := range configured {
		g, ok := h.Resolver(gc.Name)
		if !ok {
			continue
		}
		images, imagesOK := g.VisibleCount()
		tags, tagsOK := g.TagCount()
		if !imagesOK || !tagsOK {
			httpx.WriteError(w, http.StatusInternalServerError, monwire.CodeInternal, "could not count gallery "+gc.Name)
			return
		}
		out = append(out, send.Gallery{Name: gc.Name, Images: images, Tags: tags, Active: gc.Name == activeName})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Folders come from the images, so an empty folder on disk is not listed;
// a send to a folder that does not exist yet still creates it.
func (h *Handler) folderTree(w http.ResponseWriter, r *http.Request) ([]files.FolderNode, bool) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return nil, false
	}
	tree, err := g.FolderTreeUnder(nil)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, monwire.CodeInternal, "could not read the folders of gallery "+g.Name)
		return nil, false
	}
	return tree, true
}

func folderOf(n *files.FolderNode) send.Folder {
	return send.Folder{Path: n.Path, Name: n.Name, Images: n.Count, Folders: len(n.Children)}
}

func (h *Handler) listFolders(w http.ResponseWriter, r *http.Request) {
	tree, ok := h.folderTree(w, r)
	if !ok {
		return
	}
	path := strings.Trim(r.URL.Query().Get("path"), "/")
	node := files.FindFolder(tree, path)
	if node == nil {
		httpx.WriteError(w, http.StatusNotFound, send.CodeFolderNotFound, "folder not found: "+path)
		return
	}
	offset, limit := api.ParsePage(r, send.FolderPageSize, send.FolderPageSize)
	page := node.ChildrenPage(offset, limit)
	out := make([]send.Folder, len(page))
	for i := range page {
		out[i] = folderOf(&page[i])
	}
	api.WritePage(w, offset/limit+1, limit, len(node.Children), out)
}

func (h *Handler) searchFolders(w http.ResponseWriter, r *http.Request) {
	tree, ok := h.folderTree(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	_, limit := httpx.PageParams("", q.Get("limit"), send.FolderSearchLimit, send.FolderSearchMax)
	found := files.SearchFolders(tree, q.Get("q"), limit)
	out := make([]send.Folder, len(found))
	for i, n := range found {
		out[i] = folderOf(n)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": out})
}

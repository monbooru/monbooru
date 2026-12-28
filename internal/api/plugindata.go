package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire"
)

const maxDataValues = 10000

// dataKey names the plugin whose token made the call and the key it writes.
func dataKey(w http.ResponseWriter, r *http.Request) (plugin, key string, ok bool) {
	if plugin = plugins.Of(r); plugin == "" {
		httpx.WriteError(w, http.StatusForbidden, "no_plugin", "plugin data is a plugin's: this token is not one")
		return "", "", false
	}
	if key = r.PathValue("key"); !item.ValidDataKey(key) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, "a key is a lower-case letter, then up to 31 of a-z, 0-9 and _")
		return "", "", false
	}
	return plugin, key, true
}

func writePluginData(w http.ResponseWriter, g *gallery.Gallery, plugin, key string, values map[int64]item.DataValue) (written int, ok bool) {
	written, err := g.SetPluginData(plugin, key, values)
	if errors.Is(err, item.ErrTooManyDataKeys) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "too_many_keys", err.Error())
		return 0, false
	}
	return written, !api.ServerError(w, err)
}

func (h *Handler) putPluginData(w http.ResponseWriter, r *http.Request) {
	plugin, key, ok := dataKey(w, r)
	if !ok {
		return
	}
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	var body struct {
		Values map[string]item.DataValue `json:"values"`
	}
	if !httpx.DecodeJSON(w, r, &body, api.MaxJSONBody) {
		return
	}
	if len(body.Values) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "values is required")
		return
	}
	if len(body.Values) > maxDataValues {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "too_many_values", fmt.Sprintf("a call takes at most %d values", maxDataValues))
		return
	}
	values := make(map[int64]item.DataValue, len(body.Values))
	for name, v := range body.Values {
		id, err := strconv.ParseInt(name, 10, 64)
		if err != nil {
			err = errors.New("not an image id")
		} else {
			err = v.Check()
		}
		if err != nil {
			httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, fmt.Sprintf("values: %s: %v", name, err))
			return
		}
		values[id] = v
	}
	if n, ok := writePluginData(w, g, plugin, key, values); ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"written": n})
	}
}

func (h *Handler) putImageData(w http.ResponseWriter, r *http.Request) {
	plugin, key, ok := dataKey(w, r)
	if !ok {
		return
	}
	g, id, ok := h.galleryAndExistingID(w, r)
	if !ok {
		return
	}
	var body struct {
		Value item.DataValue `json:"value"`
	}
	if !httpx.DecodeJSON(w, r, &body, api.MaxJSONBody) {
		return
	}
	if err := body.Value.Check(); err != nil {
		httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, err.Error())
		return
	}
	if _, ok := writePluginData(w, g, plugin, key, map[int64]item.DataValue{id: body.Value}); ok {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) deleteImageData(w http.ResponseWriter, r *http.Request) {
	plugin, key, ok := dataKey(w, r)
	if !ok {
		return
	}
	g, id, ok := h.galleryAndExistingID(w, r)
	if !ok {
		return
	}
	if api.ServerError(w, g.Edit(func(d *db.DB) error { return item.DeletePluginData(d, plugin, key, id) })) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

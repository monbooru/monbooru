package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/plugins"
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
	if key = r.PathValue("key"); !models.ValidDataKey(key) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, "a key is a lower-case letter, then up to 31 of a-z, 0-9 and _")
		return "", "", false
	}
	return plugin, key, true
}

func writePluginData(w http.ResponseWriter, g *library.Gallery, plugin, key string, values map[int64]models.DataValue) (written int, ok bool) {
	written, err := g.SetPluginData(plugin, key, values)
	if errors.Is(err, gallery.ErrTooManyDataKeys) {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "too_many_keys", err.Error())
		return 0, false
	}
	return written, !serverError(w, err)
}

func (h *Handler) putPluginData(w http.ResponseWriter, r *http.Request) {
	plugin, key, ok := dataKey(w, r)
	if !ok {
		return
	}
	g, ok := h.resolveGallery(w, r)
	if !ok {
		return
	}
	var body struct {
		Values map[string]models.DataValue `json:"values"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxJSONBody) {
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
	values := make(map[int64]models.DataValue, len(body.Values))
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
		Value models.DataValue `json:"value"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxJSONBody) {
		return
	}
	if err := body.Value.Check(); err != nil {
		httpx.WriteError(w, http.StatusUnprocessableEntity, monwire.CodeInvalidRequest, err.Error())
		return
	}
	if _, ok := writePluginData(w, g, plugin, key, map[int64]models.DataValue{id: body.Value}); ok {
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
	if serverError(w, g.Edit(func(d *db.DB) error { return gallery.DeletePluginData(d, plugin, key, id) })) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

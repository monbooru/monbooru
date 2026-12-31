package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
)

const maxAutotagIDs = 5000

func (h *Handler) autotagImage(w http.ResponseWriter, r *http.Request) {
	g, id, ok := h.galleryAndExistingID(w, r)
	if !ok {
		return
	}
	var body struct {
		TaggerName string `json:"tagger_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.MaxJSONBody)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		httpx.RefuseJSONBody(w, err, api.MaxJSONBody)
		return
	}
	h.startAutotag(w, g, strings.TrimSpace(body.TaggerName), []int64{id})
}

func (h *Handler) autotagImages(w http.ResponseWriter, r *http.Request) {
	g, ok := h.ResolveGallery(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs        []int64 `json:"ids"`
		TaggerName string  `json:"tagger_name"`
	}
	if !httpx.DecodeJSON(w, r, &body, api.MaxJSONBody) {
		return
	}
	ids := slices.Compact(slices.Sorted(slices.Values(body.IDs)))
	if len(ids) == 0 || len(ids) > maxAutotagIDs {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, fmt.Sprintf("`ids` must name 1 to %d images", maxAutotagIDs))
		return
	}
	if !imagesExist(w, g, ids) {
		return
	}
	h.startAutotag(w, g, strings.TrimSpace(body.TaggerName), ids)
}

func canAutotag(cfg *config.Config, gallery, taggerName string) error {
	selected, err := tagger.SelectForGallery(cfg, gallery, taggerName)
	if err == nil {
		_, err = tagger.WithoutOnDemand(selected)
	}
	return err
}

func (h *Handler) startAutotag(w http.ResponseWriter, g *gallery.Gallery, taggerName string, ids []int64) {
	cfg := h.cfg()
	if !tagger.IsAvailable(cfg) {
		httpx.WriteError(w, http.StatusServiceUnavailable, "tagger_unavailable", "auto-tagging not available: "+tagger.UnavailableReason(cfg))
		return
	}
	if api.BadRequest(w, canAutotag(cfg, g.Name, taggerName)) {
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{
		"autotag": h.queueAutotag(g.Name, taggerName, ids...),
		"images":  len(ids),
	})
}

type queuedAutotag struct {
	gallery, tagger string
	id              int64
}

type queuedBatch struct {
	gallery, tagger string
	ids             []int64
}

func (h *Handler) queueAutotag(gallery, taggerName string, ids ...int64) string {
	h.autotagMu.Lock()
	defer h.autotagMu.Unlock()
	for _, id := range ids {
		h.autotagQueue = append(h.autotagQueue, queuedAutotag{gallery, taggerName, id})
	}
	if h.autotagDraining {
		return "autotag queued"
	}
	h.autotagDraining = true
	started := h.Jobs.Start(models.JobTypeAutotag) == nil
	go h.drainAutotag(started)
	if started {
		return "autotag job started"
	}
	return "autotag queued"
}

func (h *Handler) drainAutotag(started bool) {
	for {
		if !started && !h.awaitJobSlot() {
			h.dropAutotagQueue()
			return
		}
		started = false
		if h.runAutotagBatch(h.nextAutotagBatch()) {
			h.dropAutotagQueue()
			return
		}
		h.autotagMu.Lock()
		if len(h.autotagQueue) == 0 {
			h.autotagDraining = false
			h.autotagMu.Unlock()
			return
		}
		h.autotagMu.Unlock()
	}
}

func (h *Handler) awaitJobSlot() bool {
	for h.Jobs.Start(models.JobTypeAutotag) != nil {
		select {
		case <-h.done:
			return false
		case <-time.After(time.Second):
		}
	}
	select {
	case <-h.done:
		// The shutdown's cancel may have run before this Start took the slot.
		h.Jobs.Finish(nil, true, "auto-tagging cancelled", "")
		return false
	default:
		return true
	}
}

func (h *Handler) nextAutotagBatch() queuedBatch {
	h.autotagMu.Lock()
	defer h.autotagMu.Unlock()
	head := h.autotagQueue[0]
	b := queuedBatch{gallery: head.gallery, tagger: head.tagger}
	rest := h.autotagQueue[:0]
	for _, q := range h.autotagQueue {
		switch {
		case q.gallery != b.gallery || q.tagger != b.tagger:
			rest = append(rest, q)
		case !slices.Contains(b.ids, q.id):
			b.ids = append(b.ids, q.id)
		}
	}
	h.autotagQueue = rest
	return b
}

func (h *Handler) runAutotagBatch(b queuedBatch) (cancelled bool) {
	cfg := h.cfg()
	fail := func(reason string) {
		h.Jobs.Fail(fmt.Sprintf("auto-tagging %d queued %s: %s", len(b.ids), webui.Plural(len(b.ids), "image", "images"), reason))
	}
	g, ok := h.Resolver(b.gallery)
	if !ok {
		fail(fmt.Sprintf("gallery %q is gone", b.gallery))
		return false
	}
	if !tagger.IsAvailable(cfg) {
		fail(tagger.UnavailableReason(cfg))
		return false
	}
	selected, err := tagger.SelectForGallery(cfg, b.gallery, b.tagger)
	if err != nil {
		fail(err.Error())
		return false
	}
	h.Jobs.Update(0, len(b.ids), "loading models…")
	peak := func(string) {}
	if h.memoryMark != nil {
		peak = h.memoryMark()
	}
	ctx := h.Jobs.Context()
	res, err := tagger.RunOn(ctx, g.Handle, cfg, b.ids, selected, nil, h.Jobs)
	if len(b.ids) == 1 {
		if finished, _ := tagger.SettleImage(ctx, h.Jobs, b.ids[0], res, err); finished {
			peak(fmt.Sprintf("image #%d", b.ids[0]))
		}
	} else if finished, _ := tagger.Settle(ctx, h.Jobs, "", "", len(b.ids), res, err); finished {
		peak(fmt.Sprintf("batch %d %s", len(b.ids), webui.Plural(len(b.ids), "image", "images")))
	}
	return ctx.Err() != nil
}

func (h *Handler) dropAutotagQueue() {
	h.autotagMu.Lock()
	defer h.autotagMu.Unlock()
	if n := len(h.autotagQueue); n > 0 {
		logx.Infof("autotag: dropped %d queued %s", n, webui.Plural(n, "upload", "uploads"))
	}
	h.autotagQueue = nil
	h.autotagDraining = false
}

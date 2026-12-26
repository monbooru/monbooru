package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire/plugin"
)

const (
	maxEventWait   = 30
	minEventWaits  = 16
	maxEvents      = 1000
	eventLookEvery = time.Second
)

type eventJSON struct {
	Seq     int64  `json:"seq"`
	At      string `json:"at"`
	Type    string `json:"type"`
	ImageID *int64 `json:"image_id,omitempty"`
	Source  string `json:"source,omitempty"`
	Data    any    `json:"data"`
}

type eventsResponse struct {
	LogID  string      `json:"log_id"`
	Events []eventJSON `json:"events"`
	Next   int64       `json:"next"`
	Newest int64       `json:"newest"`
}

type eventsCall struct {
	gallery, logID string
	db.EventQuery
	wait time.Duration
}

func readEventsCall(r *http.Request) (eventsCall, error) {
	q := r.URL.Query()
	c := eventsCall{gallery: cmp.Or(strings.TrimSpace(q.Get("gallery")), strings.TrimSpace(r.Header.Get("X-Monbooru-Gallery"))), logID: q.Get("log_id")}
	if c.gallery == "" {
		return c, fmt.Errorf("gallery is required")
	}
	number := func(name string, fallback, low, high int64) (int64, error) {
		s := q.Get(name)
		if s == "" {
			return fallback, nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid %s", name)
		}
		return min(max(n, low), high), nil
	}
	after, err1 := number("after", 0, 0, 1<<62)
	wait, err2 := number("wait", 0, 0, maxEventWait)
	limit, err3 := number("limit", 500, 1, maxEvents)
	if err := cmp.Or(err1, err2, err3); err != nil {
		return c, err
	}
	for _, t := range strings.Split(q.Get("types"), ",") {
		if t = strings.TrimSpace(t); t == "" {
			continue
		}
		if !slices.Contains(plugin.Monbooru.Events, t) {
			return c, fmt.Errorf("unknown event type %q", t)
		}
		c.Types = append(c.Types, t)
	}
	if q.Get("self") != "1" {
		c.NotFrom = plugins.EventSource(apitoken.Of(r))
	}
	c.After, c.Limit, c.wait = after, int(limit), time.Duration(wait)*time.Second
	return c, nil
}

// eventWaitLimit is one wait a gallery and one more for a token that
// follows them all, 16 at least.
func (h *Handler) eventWaitLimit() int {
	return max(minEventWaits, len(h.cfg().Galleries)+1)
}

// holdEventWait counts the calls a token keeps waiting, up to limit; the
// release is nil for one too many.
func (h *Handler) holdEventWait(token string, limit int) (release func()) {
	h.eventWaitsMu.Lock()
	defer h.eventWaitsMu.Unlock()
	if h.eventWaits[token] >= limit {
		return nil
	}
	if h.eventWaits == nil {
		h.eventWaits = map[string]int{}
	}
	h.eventWaits[token]++
	return func() {
		h.eventWaitsMu.Lock()
		defer h.eventWaitsMu.Unlock()
		if h.eventWaits[token]--; h.eventWaits[token] == 0 {
			delete(h.eventWaits, token)
		}
	}
}

// lookAtEvents holds the gallery lock for one read. ok is false for a
// gallery that is not open.
func (h *Handler) lookAtEvents(r *http.Request, c eventsCall) (page db.EventPage, ok bool, err error) {
	if h.lock != nil {
		defer h.lock()()
	}
	g, ok := h.Resolver(c.gallery)
	if !ok {
		return page, false, nil
	}
	page, err = g.DB.ReadEvents(r.Context(), c.EventQuery)
	return page, true, err
}

func eventsGone(w http.ResponseWriter, page db.EventPage, msg string) {
	httpx.WriteJSON(w, http.StatusGone, map[string]any{"error": msg, "code": "gone", "oldest": page.Oldest, "log_id": page.LogID})
}

func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) {
	c, err := readEventsCall(r)
	if api.BadRequest(w, err) {
		return
	}
	if plugins.Contract2(apitoken.Of(r)) {
		heard := plugins.HeardBy(h.cfg(), plugins.Of(r))
		if i := slices.IndexFunc(c.Types, func(t string) bool { return !slices.Contains(heard, t) }); i >= 0 {
			httpx.WriteError(w, http.StatusForbidden, "event_not_approved", fmt.Sprintf("%s was not approved to hear %s", plugins.Of(r), c.Types[i]))
			return
		}
		if c.Types == nil {
			c.Types = heard
		}
	}
	if plugins.Of(r) == "" && h.clientReads != nil {
		h.clientReads()
	}
	if c.wait > 0 {
		limit := h.eventWaitLimit()
		release := h.holdEventWait(apitoken.Of(r).ID, limit)
		if release == nil {
			httpx.WriteError(w, http.StatusTooManyRequests, "too_many_waits", fmt.Sprintf("this token already has %d calls waiting", limit))
			return
		}
		defer release()
	}
	end := time.Now().Add(c.wait)
	look := time.NewTicker(eventLookEvery)
	defer look.Stop()
	var oldest int64
	for first := true; ; first = false {
		page, ok, err := h.lookAtEvents(r, c)
		switch {
		case r.Context().Err() != nil:
			return
		case !ok && first:
			httpx.WriteError(w, http.StatusBadRequest, "invalid_gallery", "unknown gallery: "+c.gallery)
			return
		case !ok:
			page.LogID, page.Oldest = c.logID, oldest
			eventsGone(w, page, "the gallery closed")
			return
		case err != nil:
			api.ServerError(w, err)
			return
		case c.logID != "" && c.logID != page.LogID:
			eventsGone(w, page, "this is another log; rescan, then read on from oldest")
			return
		case page.Gap:
			eventsGone(w, page, "events past this cursor are gone or were not logged; rescan, then read on from oldest")
			return
		}
		full := len(page.Events) == c.Limit
		events := mergeEvents(page.Events)
		if len(events) > 0 || !full && !time.Now().Before(end) {
			httpx.WriteJSON(w, http.StatusOK, eventsResponse{LogID: page.LogID, Events: events, Next: page.Next, Newest: page.Newest})
			if name := plugins.Of(r); name != "" && h.eventsRead != nil {
				h.eventsRead(name, c.gallery, page.Next)
			}
			return
		}
		c.logID, c.After, oldest = page.LogID, page.Next, page.Oldest
		if full {
			continue
		}
		select {
		case <-look.C:
		case <-r.Context().Done():
			return
		case <-h.done:
			end = time.Time{}
		}
	}
}

type eventTag struct {
	Tag      string `json:"tag"`
	Category string `json:"category"`
}

type tagChanges struct {
	Added   []eventTag `json:"added,omitempty"`
	Removed []eventTag `json:"removed,omitempty"`
}

type tagChange struct {
	eventTag
	Added bool `json:"added"`
}

// put keeps what the run comes to: a tag added then removed is no change.
func (t *tagChanges) put(c tagChange) {
	to, from := &t.Added, &t.Removed
	if !c.Added {
		to, from = from, to
	}
	if i := slices.Index(*from, c.eventTag); i >= 0 {
		*from = slices.Delete(*from, i, i+1)
		return
	}
	*to = append(*to, c.eventTag)
}

type memberChanges struct {
	ID      int64   `json:"id"`
	Name    string  `json:"name"`
	IDs     []int64 `json:"ids"`
	Removed bool    `json:"removed,omitempty"`
}

// mergeEvents folds a run of one image's tag rows from one source into one
// event, and a run of one collection's members, under the last one's seq.
func mergeEvents(rows []db.Event) []eventJSON {
	out := []eventJSON{}
	for i := 0; i < len(rows); {
		row := rows[i]
		e := eventJSON{Type: row.Type, ImageID: row.ImageID, Source: row.Source, Data: json.RawMessage(row.Data)}
		last := i
		switch row.Type {
		case plugin.EventImageTags:
			var all tagChanges
			for ; last < len(rows) && rows[last].Type == row.Type && rows[last].Source == row.Source && *rows[last].ImageID == *row.ImageID; last++ {
				var c tagChange
				if json.Unmarshal([]byte(rows[last].Data), &c) == nil {
					all.put(c)
				}
			}
			last--
			e.Data = all
			if len(all.Added)+len(all.Removed) == 0 {
				i = last + 1
				continue
			}
		case plugin.EventCollectionMembers:
			var all memberChanges
			_ = json.Unmarshal([]byte(row.Data), &all)
			for ; last+1 < len(rows) && rows[last+1].Type == row.Type && rows[last+1].Source == row.Source; last++ {
				var c memberChanges
				if json.Unmarshal([]byte(rows[last+1].Data), &c) != nil || c.ID != all.ID || c.Removed != all.Removed {
					break
				}
				all.IDs = append(all.IDs, c.IDs...)
			}
			e.Data = all
		}
		e.Seq, e.At = rows[last].Seq, time.Unix(rows[last].At, 0).UTC().Format(time.RFC3339)
		out = append(out, e)
		i = last + 1
	}
	return out
}

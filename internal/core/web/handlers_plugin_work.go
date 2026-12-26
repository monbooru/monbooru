package web

import (
	"context"
	"hash/fnv"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
)

func (s *Library[C]) PluginTaskAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label string `json:"label"`
		Total int    `json:"total"`
	}
	if !httpx.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	label, ok := pluginText(w, "label", body.Label, plugins.MaxTaskLabel)
	if !ok {
		return
	}
	if body.Total < 0 {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "total is 0 or more")
		return
	}
	t, err := s.Peers.AddTask(plugins.Of(r), label, body.Total)
	if err != nil {
		httpx.WriteError(w, http.StatusConflict, "too_many_tasks", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"id": t.ID})
}

func (s *Library[C]) PluginTaskEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.PathInt64(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Done    *int    `json:"done"`
		Message *string `json:"message"`
	}
	if !httpx.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	if body.Done != nil && *body.Done < 0 || body.Message != nil && utf8.RuneCountInString(*body.Message) > plugins.MaxTaskMessage {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "done is 0 or more, message is 120 characters at most")
		return
	}
	t, err := s.Peers.EditTask(plugins.Of(r), id, func(t *plugins.Task) {
		if body.Done != nil {
			t.Done = *body.Done
		}
		if body.Message != nil {
			t.Message = strings.TrimSpace(*body.Message)
		}
	})
	if err != nil {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cancel": t.Cancel})
}

func (s *Library[C]) PluginTaskEnd(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.PathInt64(w, r, "id")
	if !ok {
		return
	}
	if err := s.Peers.EndTask(plugins.Of(r), id); err != nil {
		httpx.WriteError(w, http.StatusNotFound, monwire.CodeNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) PluginTaskCancel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.Peers.CancelTask(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) PluginNoticeAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text  string `json:"text"`
		Level string `json:"level"`
	}
	if !httpx.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	text, ok := pluginText(w, "text", body.Text, plugins.MaxNotice)
	if !ok {
		return
	}
	if body.Level != "" && body.Level != "info" && body.Level != "warn" {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, "level is info or warn")
		return
	}
	if err := s.Peers.AddNotice(plugins.Of(r), text, body.Level == "warn"); err != nil {
		httpx.WriteError(w, http.StatusTooManyRequests, "too_many_notices", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pluginText(w http.ResponseWriter, key, text string, limit int) (string, bool) {
	text = strings.TrimSpace(text)
	if n := utf8.RuneCountInString(text); n == 0 || n > limit {
		httpx.WriteError(w, http.StatusBadRequest, monwire.CodeInvalidRequest, key+" must be 1-"+strconv.Itoa(limit)+" characters")
		return "", false
	}
	return text, true
}

const noticesKey = "notices"

// A browser without the cookie yet is spared the day's info notices.
func (s *Library[C]) newNotices(w http.ResponseWriter, r *http.Request) []plugins.Notice {
	seen, _ := strconv.ParseInt(session.FromCookie(r, s.cookie(noticesKey)), 10, 64)
	list := s.Peers.Notices(seen)
	last := seen
	if n := len(list); n > 0 {
		last = list[n-1].Seq
	}
	if seen == 0 {
		last = max(last, time.Now().UnixMicro())
		list = slices.DeleteFunc(list, func(n plugins.Notice) bool { return !n.Warn })
	}
	if last != seen {
		session.SetCookie(w, r, s.cookie(noticesKey), strconv.FormatInt(last, 10), 365*24*3600)
	}
	return list
}

// footerStates are the plugins' lines in the footer. Key changes with them, so
// that a poll sends them only when they moved.
type FooterStates struct {
	List []plugins.Status
	OOB  bool
}

func (f FooterStates) Key() string {
	h := fnv.New32a()
	for _, s := range f.List {
		_, _ = h.Write([]byte(s.Plugin + "\n" + s.Level + "\n" + s.Text + "\n"))
	}
	return strconv.FormatUint(uint64(h.Sum32()), 16)
}

func (s *Library[C]) footerStates() FooterStates {
	return FooterStates{List: s.Peers.Statuses(s.conf().Plugins)}
}

// pluginsReady are the plugins whose buttons work now.
func (s *Library[C]) pluginsReady() []string { return s.Peers.Ready(s.conf().Plugins) }

func (s *Library[C]) askStatuses(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), plugins.StatusInterval/2)
	defer cancel()
	s.Peers.AskStatuses(ctx, s.conf().Plugins, name)
}

// runPluginStatuses asks for every footer at once, whoever has a page open.
func (s *Library[C]) RunPluginStatuses() {
	ticker := time.NewTicker(plugins.StatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.askStatuses("")
		case <-s.Done():
			return
		}
	}
}

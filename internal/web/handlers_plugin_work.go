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

	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/session"
)

func (s *Server) pluginTaskAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label string `json:"label"`
		Total int    `json:"total"`
	}
	if !contract.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	label, ok := pluginText(w, "label", body.Label, plugins.MaxTaskLabel)
	if !ok {
		return
	}
	if body.Total < 0 {
		contract.WriteError(w, http.StatusBadRequest, contract.CodeInvalidRequest, "total is 0 or more")
		return
	}
	t, err := s.peers.AddTask(plugins.Of(r), label, body.Total)
	if err != nil {
		contract.WriteError(w, http.StatusConflict, "too_many_tasks", err.Error())
		return
	}
	contract.WriteJSON(w, http.StatusCreated, map[string]any{"id": t.ID})
}

func (s *Server) pluginTaskEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := contract.PathInt64(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Done    *int    `json:"done"`
		Message *string `json:"message"`
	}
	if !contract.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	if body.Done != nil && *body.Done < 0 || body.Message != nil && utf8.RuneCountInString(*body.Message) > plugins.MaxTaskMessage {
		contract.WriteError(w, http.StatusBadRequest, contract.CodeInvalidRequest, "done is 0 or more, message is 120 characters at most")
		return
	}
	t, err := s.peers.EditTask(plugins.Of(r), id, func(t *plugins.Task) {
		if body.Done != nil {
			t.Done = *body.Done
		}
		if body.Message != nil {
			t.Message = strings.TrimSpace(*body.Message)
		}
	})
	if err != nil {
		contract.WriteError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	contract.WriteJSON(w, http.StatusOK, map[string]any{"cancel": t.Cancel})
}

func (s *Server) pluginTaskEnd(w http.ResponseWriter, r *http.Request) {
	id, ok := contract.PathInt64(w, r, "id")
	if !ok {
		return
	}
	if err := s.peers.EndTask(plugins.Of(r), id); err != nil {
		contract.WriteError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pluginTaskCancel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.peers.CancelTask(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pluginNoticeAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text  string `json:"text"`
		Level string `json:"level"`
	}
	if !contract.DecodeJSON(w, r, &body, 1<<16) {
		return
	}
	text, ok := pluginText(w, "text", body.Text, plugins.MaxNotice)
	if !ok {
		return
	}
	if body.Level != "" && body.Level != "info" && body.Level != "warn" {
		contract.WriteError(w, http.StatusBadRequest, contract.CodeInvalidRequest, "level is info or warn")
		return
	}
	if err := s.peers.AddNotice(plugins.Of(r), text, body.Level == "warn"); err != nil {
		contract.WriteError(w, http.StatusTooManyRequests, "too_many_notices", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func pluginText(w http.ResponseWriter, key, text string, limit int) (string, bool) {
	text = strings.TrimSpace(text)
	if n := utf8.RuneCountInString(text); n == 0 || n > limit {
		contract.WriteError(w, http.StatusBadRequest, contract.CodeInvalidRequest, key+" must be 1-"+strconv.Itoa(limit)+" characters")
		return "", false
	}
	return text, true
}

const noticeCookieName = "monbooru_notices"

// newNotices are the notices this browser has not shown, which the cookie
// then remembers. A browser new to them is spared the day's info ones.
func (s *Server) newNotices(w http.ResponseWriter, r *http.Request) []plugins.Notice {
	seen, _ := strconv.ParseInt(session.FromCookie(r, noticeCookieName), 10, 64)
	list := s.peers.Notices(seen)
	last := seen
	if n := len(list); n > 0 {
		last = list[n-1].Seq
	}
	if seen == 0 {
		last = max(last, time.Now().UnixMicro())
		list = slices.DeleteFunc(list, func(n plugins.Notice) bool { return !n.Warn })
	}
	if last != seen {
		session.SetCookie(w, r, noticeCookieName, strconv.FormatInt(last, 10), 365*24*3600)
	}
	return list
}

// footerStates are the plugins' lines in the footer. Key changes with them, so
// that a poll sends them only when they moved.
type footerStates struct {
	List []plugins.Status
	OOB  bool
}

func (f footerStates) Key() string {
	h := fnv.New32a()
	for _, s := range f.List {
		_, _ = h.Write([]byte(s.Plugin + "\n" + s.Level + "\n" + s.Text + "\n"))
	}
	return strconv.FormatUint(uint64(h.Sum32()), 16)
}

func (s *Server) footerStates() footerStates {
	return footerStates{List: s.peers.Statuses(s.cfgSnapshot())}
}

func (s *Server) askStatuses(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), plugins.StatusInterval/2)
	defer cancel()
	s.peers.AskStatuses(ctx, s.cfgSnapshot(), name)
}

// runPluginStatuses asks for every footer at once, whoever has a page open.
func (s *Server) runPluginStatuses() {
	ticker := time.NewTicker(plugins.StatusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.askStatuses("")
		case <-s.done:
			return
		}
	}
}

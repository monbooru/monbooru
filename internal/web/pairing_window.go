package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire"
)

// companions are what the pairing window approves. A plugin is never
// approved without a click: its open pages run with the operator's session,
// and that consent stays a click.
var companions = []string{monloader.App, monwire.AppMonworker}

func companionApp(app string) bool { return slices.Contains(companions, app) }

// A new install is a database made at this start with nothing paired and
// no password: a config that arrives with one gets no window of its own.
func (s *Server) newInstall() bool {
	for _, cx := range s.Set.All() {
		if !cx.DB.Created {
			return false
		}
	}
	return s.PairedKey() == "" && strings.TrimSpace(s.PasswordHash()) == ""
}

func (s *Server) pairWindowPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	msg := s.Answer.Toggle(r.Context(), r.FormValue("open") == "1", session.ClientIP(r))
	s.RenderTemplate(w, "link/panel", s.PairViewData())
	shell.WriteActionFlash(w, "ok", msg)
}

// The first minutes of a new install, so the peers started beside it
// pair without a click.
func (s *Server) openWindowOnNewInstall() {
	if s.newInstall() {
		s.Answer.Window.Open(link.WindowLength)
		logx.Infof("pairing: new install, accepting monloader and workers for %s", link.WindowLength)
	}
}

func (s *Server) autoPairNotice() link.AutoNotice {
	return s.Answer.Window.AutoNotice("/settings#plugins", "/settings#workers")
}

package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/moncore/app/shell"
)

func (s *Server) jobDismissPost(w http.ResponseWriter, r *http.Request) {
	s.jobs.Dismiss()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) jobCancelPost(w http.ResponseWriter, r *http.Request) {
	s.jobs.Cancel()
	w.WriteHeader(http.StatusNoContent)
}

type jobStatusView struct {
	Job       *jobs.JobState
	Downloads []*activeDownload
	Mascot    string
	PairKey   string
	Tasks     []plugins.Task
	Footer    footerStates
	// Ready wakes the buttons a page drew while their plugin was starting.
	Ready string
}

func (s *Server) footerCountsHandler(w http.ResponseWriter, r *http.Request) {
	cx := s.active()
	if cx == nil {
		return
	}
	visible, _ := cx.VisibleCount()
	tagCount, _ := cx.TagCount()
	collections, _ := cx.CollectionsCount()
	s.RenderTemplate(w, "footer_counts", map[string]int{"VisibleCount": visible, "TagCount": tagCount, "CollectionsCount": collections})
}

func (s *Server) jobStatusHandler(w http.ResponseWriter, r *http.Request) {
	// MarkViewed first: a finished job's first render starts its dismiss timer.
	s.jobs.MarkViewed()
	n, auto := s.pairNotice(), s.autoPairNotice()
	key := n.Key() + auto.Key()
	footer, notices := s.footerStates(), s.newNotices(w, r)
	s.RenderTemplate(w, "partials/job_status.html", jobStatusView{Job: s.jobs.Get(), Downloads: s.downloads.snapshot(), Mascot: s.Themes.Mascots(s.Themes.Active())["sparkle-head"], PairKey: key,
		Tasks: slices.DeleteFunc(s.peers.Tasks(), func(t plugins.Task) bool { return t.Phase }), Footer: footer,
		Ready: strings.Join(s.peers.Ready(s.cfgSnapshot()), " ")})
	if len(notices) > 0 {
		s.RenderTemplate(w, "plugin_notices", notices)
	}
	if r.FormValue("states") != footer.Key() {
		footer.OOB = true
		s.RenderTemplate(w, "footer_plugins", footer)
	}
	// The poll sends the key it last rendered, so an unchanged notice is
	// not swapped under a pointer reading its title.
	if r.FormValue("pair") != key {
		n.OOB, auto.OOB = true, true
		s.RenderTemplate(w, "link/notice", n)
		s.RenderTemplate(w, "link/auto_notice", auto)
	}
}

func (s *Server) syncTrigger(w http.ResponseWriter, r *http.Request) {
	if cx := s.active(); cx == nil || cx.Degraded {
		shell.HXRefuse(w, r, http.StatusServiceUnavailable, "Sync unavailable: gallery path is unreadable.")
		return
	}
	if !s.startJob(w, jobs.JobTypeSync) {
		return
	}
	// Resolved under the request's RLock; the gallery mutations refuse
	// while a job runs, so cx stays open for the sync.
	s.goSync(s.active())

	redirectTo := shell.SameOriginReferer(r)
	if shell.IsHTMXRequest(r) {
		w.Header().Set("HX-Trigger", "syncStarted")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}

func (s *Server) goSync(cx *gallery.Gallery) {
	maxFileSizeMB := s.maxFileSizeMB()
	go func() {
		ctx := s.jobs.Context()
		result, err := cx.Sync(ctx, maxFileSizeMB, s.ingestNaming(cx.Name), s.jobs.Update, s.jobs.NoteChange)
		_ = s.jobs.Settle(ctx, err, "sync cancelled", result.Summary())
	}()
}

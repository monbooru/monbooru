package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/shell"
)

func (s *Library[C]) JobDismissPost(w http.ResponseWriter, r *http.Request) {
	s.Jobs.Dismiss()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) JobCancelPost(w http.ResponseWriter, r *http.Request) {
	s.Jobs.Cancel()
	w.WriteHeader(http.StatusNoContent)
}

type jobStatusView struct {
	Job       *jobs.JobState
	Downloads []*activeDownload
	Mascot    string
	PairKey   string
	Tasks     []plugins.Task
	Footer    FooterStates
	// Ready wakes the buttons a page drew while their plugin was starting.
	Ready string
}

func (s *Library[C]) FooterCountsHandler(w http.ResponseWriter, r *http.Request) {
	cx := s.Active()
	if cx == nil {
		return
	}
	visible, _ := cx.VisibleCount()
	tagCount, _ := cx.TagCount()
	collections, _ := cx.CollectionsCount()
	s.RenderTemplate(w, "footer_counts", map[string]int{"VisibleCount": visible, "TagCount": tagCount, "CollectionsCount": collections})
}

func (s *Library[C]) JobStatusHandler(w http.ResponseWriter, r *http.Request) {
	// MarkViewed first: a finished job's first render starts its dismiss timer.
	s.Jobs.MarkViewed()
	key, renderNotices := "", func(http.ResponseWriter) {}
	if s.O.Notices != nil {
		key, renderNotices = s.O.Notices()
	}
	footer, notices := s.footerStates(), s.newNotices(w, r)
	s.RenderTemplate(w, "partials/job_status.html", jobStatusView{Job: s.Jobs.Get(), Downloads: s.downloads.snapshot(), Mascot: s.Themes.Mascots(s.Themes.Active())["sparkle-head"], PairKey: key,
		Tasks: slices.DeleteFunc(s.Peers.Tasks(), func(t plugins.Task) bool { return t.Phase }), Footer: footer,
		Ready: strings.Join(s.pluginsReady(), " ")})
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
		renderNotices(w)
	}
}

func (s *Library[C]) SyncTrigger(w http.ResponseWriter, r *http.Request) {
	if cx := s.Active(); cx == nil || cx.Degraded {
		shell.HXRefuse(w, r, http.StatusServiceUnavailable, "Sync unavailable: gallery path is unreadable.")
		return
	}
	if !s.StartJob(w, jobs.JobTypeSync) {
		return
	}
	// Resolved under the request's RLock; the gallery mutations refuse
	// while a job runs, so cx stays open for the sync.
	s.GoSync(s.Active())

	redirectTo := shell.SameOriginReferer(r)
	if shell.IsHTMXRequest(r) {
		w.Header().Set("HX-Trigger", "syncStarted")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	http.Redirect(w, r, redirectTo, http.StatusSeeOther)
}

func (s *Library[C]) GoSync(cx *gallery.Gallery) {
	maxFileSizeMB := s.MaxFileSizeMB()
	go func() {
		ctx := s.Jobs.Context()
		result, err := cx.Sync(ctx, maxFileSizeMB, s.IngestNaming(cx.Name), s.Jobs.Update, s.Jobs.NoteChange)
		_ = s.Jobs.Settle(ctx, err, "sync cancelled", result.Summary())
	}()
}

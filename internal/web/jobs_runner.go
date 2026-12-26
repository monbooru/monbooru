package web

import (
	"context"
	"net/http"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
)

// others are galleries the job writes besides the active one.
func (s *Library[C]) startJob(w http.ResponseWriter, jobType string, others ...string) bool {
	if err := s.jobs.Start(jobType, append([]string{s.activeGallery()}, others...)...); err != nil {
		shell.FlashStatus(w, http.StatusConflict, "A job is already running.")
		return false
	}
	return true
}

// reserveJob holds the lane so writes can go first and the job start only
// once there is work for it; nil means the refusal is written. The caller
// defers the Release.
func (s *Library[C]) reserveJob(w http.ResponseWriter) *jobs.Reservation {
	res, err := s.jobs.Reserve()
	if err != nil {
		shell.FlashStatus(w, http.StatusConflict, "A job is already running.")
		return nil
	}
	return res
}

func (s *Library[C]) startReserved(res *jobs.Reservation, jobType string) bool {
	if err := res.Start(jobType, s.activeGallery()); err != nil {
		logx.Warnf("start %s job: %v", jobType, err)
		return false
	}
	return true
}

// goJobWork runs the started job's work once a watcher ingest already running
// in the active gallery has ended, when the job is one the watcher pauses for.
func (s *Library[C]) goJobWork(jobType string, work func(ctx context.Context)) {
	cx := s.active()
	go func(ctx context.Context) {
		if files.SuppressesIngest(jobType) {
			cx.WaitIngests(ctx)
		}
		work(ctx)
	}(s.jobs.Context())
}

// goJob answers with the started flash once work runs on the job context.
func (s *Library[C]) goJob(w http.ResponseWriter, jobType, started string, work func(ctx context.Context)) {
	if !s.startJob(w, jobType) {
		return
	}
	s.goJobWork(jobType, work)
	shell.WriteInlineFlash(w, "ok", started)
}

// No ids answers 202 with nothing started.
func (s *Library[C]) startIDsJob(w http.ResponseWriter, jobType string, ids []int64, run func([]int64), others ...string) {
	if len(ids) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !s.startJob(w, jobType, others...) {
		return
	}
	s.goJobWork(jobType, func(context.Context) { run(ids) })
	w.WriteHeader(http.StatusAccepted)
}

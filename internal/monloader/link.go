package monloader

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/send"
)

// LinkConfig is what the link reads of the live config, on every call.
type LinkConfig struct {
	APIURL  string
	Token   string
	PeerURL string
	Paused  bool
	Paired  bool
}

type Link struct {
	cfg     func() LinkConfig
	client  *Client
	jobs    *jobs.Manager
	Cache   StatusCache
	Fetches *FetchLog
}

func NewLink(cfg func() LinkConfig, jm *jobs.Manager) *Link {
	l := &Link{cfg: cfg, jobs: jm, Fetches: newFetchLog()}
	l.client = &Client{Base: l.Base, Token: func() string { return l.cfg().Token }}
	return l
}

// A paused link answers "", so every outbound call fails before any I/O.
func (l *Link) Base() string {
	if l.cfg().Paused {
		return ""
	}
	return l.addr()
}

func (l *Link) addr() string {
	c := l.cfg()
	if u := strings.TrimSpace(c.APIURL); u != "" {
		return u
	}
	if c.Paired {
		return c.PeerURL
	}
	return ""
}

func (l *Link) Paused() bool { return l.cfg().Paused }

func (l *Link) Status() Status { return l.Cache.Seed() }

// A cold cache ("") counts as up so a fresh boot does not blank the
// buttons before the first probe.
func (l *Link) Usable() bool {
	conn := l.Cache.Seed().Conn
	c := l.cfg()
	if c.Paused {
		return false
	}
	return c.Paired && conn != link.ConnDown && conn != link.ConnRejected && conn != link.ConnUnconfigured
}

func (l *Link) PTRReady() bool { return l.Cache.Seed().PTR }

func (l *Link) ContribOpen() bool {
	ml := l.Cache.Seed()
	return l.cfg().Paired && ml.PTR && ml.Contrib
}

// A syncing index still answers diffs, marked provisional.
func (l *Link) ContribReadOpen() bool {
	ml := l.Cache.Seed()
	return l.cfg().Paired && (ml.PTR || ml.PTRSyncing)
}

func (l *Link) ContribHint() (bool, string) {
	ml := l.Cache.Seed()
	switch {
	case ml.Contrib:
		return true, ""
	case ml.PTRSyncing:
		return false, contribRefusals[send.CodePTRSyncing]
	case ml.ContribBanned:
		return false, contribRefusals[send.CodePTRBanned]
	default:
		return false, contribRefusals[send.CodePTRAccountRequired]
	}
}

var contribRefusals = map[string]string{
	send.CodePTRSyncing:         "the Public Tag Repository is still syncing",
	send.CodePTRBanned:          "the contribution account is banned",
	send.CodePTRAccountRequired: "a contribution account in monloader is required to contribute",
}

// The authed queue read is there to surface a revoked token.
func (l *Link) Probe(ctx context.Context) Status {
	base := strings.TrimRight(l.Base(), "/")
	if base == "" {
		if l.Paused() {
			return Status{}
		}
		return Status{Conn: link.ConnUnconfigured}
	}
	h, up := link.Health(ctx, base)
	if !up {
		return Status{Conn: link.ConnDown}
	}
	st := Status{Conn: link.ConnOK, Version: h.Version, APIMismatch: h.APIMismatch(monwire.AppMonbooru, peer.APIVersion, peer.MinPeerAPI)}
	tok := l.cfg().Token
	if tok != "" {
		if qresp, qerr := l.client.Do(ctx, http.MethodGet, "/api/v1/queue?limit=1", nil); qerr == nil {
			defer func() { _ = qresp.Body.Close() }()
			if c := qresp.StatusCode; c == http.StatusUnauthorized || c == http.StatusForbidden || c == http.StatusServiceUnavailable || setupRequired(qresp) {
				st.Conn = link.ConnRejected
				return st
			}
		}
		if presp, perr := l.client.Do(ctx, http.MethodGet, "/api/v1/ptr/status", nil); perr == nil {
			var p loader.PTRStatus
			_ = json.NewDecoder(presp.Body).Decode(&p)
			_ = presp.Body.Close()
			on := presp.StatusCode == http.StatusOK && p.Enabled
			// The lookup:due filter reads the cursor to skip images whose
			// PTR miss the index has not moved past.
			if p.Progress.UpdateIndex > 0 {
				lookup.PTRCursor.Store(p.Progress.UpdateIndex)
			}
			// monloader refuses every PTR read until its index is caught up.
			// One that predates queryable answers only while ready.
			st.PTR = on && (p.Queryable || p.State == loader.PTRReady)
			st.PTRSyncing = on && !st.PTR
			// Gated on a synced index so nothing is contributed against a
			// stale copy.
			st.Contrib = st.PTR && p.Contrib != nil && p.Contrib.Account && !p.Contrib.Banned
			st.ContribBanned = on && p.Contrib != nil && p.Contrib.Banned
			if p.Contrib != nil {
				st.ContribFailed = p.Contrib.Failed
			}
		}
	}
	return st
}

// Under the light's 15s poll cadence, so a page left open still refreshes
// on schedule.
const statusTTL = 10 * time.Second

// The probe runs unlocked so a slow monloader never serializes page renders.
func (l *Link) Refresh(ctx context.Context) Status {
	if st, ok := l.Cache.Fresh(statusTTL); ok {
		return st
	}
	st := l.Probe(ctx)
	// A page left mid-probe says nothing about monloader; a timeout does.
	if ctx.Err() == context.Canceled {
		return l.Cache.Seed()
	}
	if st.APIMismatch != "" && st.APIMismatch != l.Cache.Seed().APIMismatch {
		logx.Warnf("monloader: %s", st.APIMismatch)
	}
	l.Cache.Store(st)
	return st
}

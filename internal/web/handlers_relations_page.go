package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
)

func (s *Server) findPairsDistance() int {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Relations.DefaultDistance
}

func (s *Server) tagPairsEnabled() bool {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Relations.TagPairs
}

// The on-ingest probe has no switch: a save always turns it on.
func (s *Server) settingsRelationsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	d, err := strconv.Atoi(r.FormValue("default_distance"))
	if err != nil || d < 0 || d > config.MaxPhashDistance {
		shell.WriteInlineFlash(w, "err", "Distance must be an integer 0..12.")
		return
	}
	order := r.FormValue("default_session_order")
	if !web.ValidOrderModes[order] {
		shell.WriteInlineFlash(w, "err", "Unknown session order.")
		return
	}
	threshold := config.DefaultTagPairThreshold
	if raw := r.FormValue("tag_pair_threshold"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) {
			shell.WriteInlineFlash(w, "err", "Match strength must be a number between 70 and 100.")
			return
		}
		threshold = config.ClampTagPairThreshold(v / 100)
	}
	tagPairs := r.FormValue("tag_pairs") == "on"
	var before, rc config.RelationsConfig
	if err := s.WithConfig(func(c *config.Config) error {
		before = c.Relations
		c.Relations.DefaultDistance = d
		c.Relations.DefaultSessionOrder = order
		c.Relations.IncrementalOnIngest = true
		c.Relations.TagPairs = tagPairs
		c.Relations.TagPairThreshold = threshold
		rc = c.Relations
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	applyRelationsConfig(rc)
	pruned := ""
	if before.DefaultDistance != d || before.TagPairs != tagPairs || before.TagPairThreshold != threshold {
		if n := s.pruneRelationQueues(r.Context(), rc); n > 0 {
			pruned = fmt.Sprintf(" %d stale pair%s dropped.", n, webui.Plural(n, "", "s"))
		}
	}
	logx.Infof("settings: relations { distance=%d order=%s tag_pairs=%v threshold=%.2f }", d, order, tagPairs, threshold)
	shell.WriteInlineFlash(w, "ok", "Saved."+pruned)
}

// Every gallery, not only the active one: the settings are app-wide but
// each gallery keeps its own queue.
func (s *Server) pruneRelationQueues(ctx context.Context, rc config.RelationsConfig) int {
	ctxs := s.AllContexts()
	opts := relations.FindPairsOptions{
		Distance:         rc.DefaultDistance,
		TagPairs:         rc.TagPairs,
		TagPairThreshold: config.ClampTagPairThreshold(rc.TagPairThreshold),
	}
	total := 0
	for _, cx := range ctxs {
		if cx.DB == nil {
			continue
		}
		n, err := relations.PruneQueue(ctx, cx.DB, opts)
		if err != nil {
			logx.Warnf("prune pair queue %q: %v", cx.Name, err)
			continue
		}
		total += n
	}
	return total
}

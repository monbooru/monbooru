package web

import (
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/searchkeys"
	"github.com/monbooru/moncore/logx"
)

// The ledger holds a handful of labels at any size; matching them here
// spares a per-keystroke scan of image_tag_sources.
func (s *Server) queryTaggerLabels(prefix string, limit int, auto bool) []string {
	svc := s.TagSvc()
	if svc == nil {
		return nil
	}
	labels, err := svc.UsedByLabels()
	if err != nil {
		logx.Warnf("tagger suggest: %v", err)
		return nil
	}
	if auto {
		autoSet, err := svc.AutoTaggerLabels(labels)
		if err != nil {
			logx.Warnf("tagger suggest: %v", err)
			return nil
		}
		labels = slices.DeleteFunc(labels, func(l string) bool {
			_, ok := autoSet[l]
			return !ok
		})
	}
	return web.MatchLabelPrefix(labels, prefix, limit)
}

// A bare value names a node class, so it seeks the node= slice. Two
// characters minimum: a DISTINCT over the whole node= half takes seconds.
func (s *Server) queryComfyTerms(prefix string, limit int) []string {
	d := s.Db()
	if d == nil || len(prefix) < 2 {
		return nil
	}
	bare := !strings.ContainsAny(prefix, "=<>")
	seek := prefix
	if bare {
		seek = "node=" + prefix
	}
	lo, hi := searchkeys.ComfyTermRange(seek)
	terms := s.SuggestLabels(d.Read, "comfyui",
		`SELECT DISTINCT term FROM comfyui_terms
		 WHERE term >= ? COLLATE NOCASE AND term < ? COLLATE NOCASE
		 ORDER BY term LIMIT ?`,
		lo, hi, limit)
	if bare {
		for i, t := range terms {
			terms[i] = strings.TrimPrefix(t, "node=")
		}
	}
	return terms
}

func (s *Server) querySDStringField(sdField, comfyField, prefix string, limit int, substring bool) []string {
	d := s.Db()
	if d == nil {
		return nil
	}
	type pair struct{ table, field string }
	tables := []pair{{"sd_metadata", sdField}, {"comfyui_metadata", comfyField}}
	seen := make(map[string]struct{}, limit*2)
	out := make([]string, 0, limit*2)
	for _, t := range tables {
		var values []string
		switch {
		case prefix == "":
			values = s.SuggestLabels(d.Read, t.field,
				`SELECT DISTINCT `+t.field+` FROM `+t.table+`
				 WHERE `+t.field+` IS NOT NULL AND `+t.field+` != ''
				 ORDER BY `+t.field+` LIMIT ?`,
				limit)
		case substring:
			values = s.SuggestLabels(d.Read, t.field,
				`SELECT DISTINCT `+t.field+` FROM `+t.table+`
				 WHERE `+t.field+` LIKE ? ESCAPE '\'
				 ORDER BY `+t.field+` LIMIT ?`,
				"%"+db.EscapeLike(prefix)+"%", limit)
		default:
			values = s.SuggestLabels(d.Read, t.field,
				`SELECT DISTINCT `+t.field+` FROM `+t.table+`
				 WHERE `+t.field+` >= ? AND `+t.field+` < ?
				 ORDER BY `+t.field+` LIMIT ?`,
				prefix, web.NextPrefix(prefix), limit)
		}
		for _, v := range values {
			if _, dup := seen[v]; dup {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
		if len(out) >= limit {
			out = out[:limit]
			break
		}
	}
	return out
}

func (s *Server) querySourceLabels(prefix string, limit int) []string {
	return s.DistinctLabels("image_sources", "site", prefix, limit, "source")
}

func (s *Server) sourceSuggest(w http.ResponseWriter, r *http.Request) {
	s.RenderLabelSuggest(w, r, s.querySourceLabels)
}

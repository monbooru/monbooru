package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/tagname"
)

func (s *Server) ptrLookupSearchPost(w http.ResponseWriter, r *http.Request) {
	s.StartTagScopeRun(w, r, func(ids []int64) { s.ml.PTRTagSweep(s.TagSvc(), ids, "", nil) })
}

func (s *Server) ptrLookupTagPost(w http.ResponseWriter, r *http.Request) {
	id, _, ok := s.ptrTagTarget(w, r, s.ml.PTRReady, "the Public Tag Repository is unavailable")
	if !ok || !shell.ParseFormOK(w, r) {
		return
	}
	as := strings.TrimSpace(r.FormValue("as"))
	if as != "" {
		form, ok := s.TagSvc().NormalizeForm(as)
		if !ok {
			http.Error(w, "not a tag name", http.StatusBadRequest)
			return
		}
		as = form
	}
	merge := r.FormValue("merge") != ""
	if merge && as == "" {
		http.Error(w, "not a tag name", http.StatusBadRequest)
		return
	}
	var picks *monloader.PTRPicks
	if r.FormValue("ticked") != "" {
		picks = &monloader.PTRPicks{Aliases: r.Form["alias"], Implies: r.Form["implies"], ImpliedBy: r.Form["implied_by"]}
	}
	if !s.StartJob(w, jobs.JobTypeTag) {
		return
	}
	svc := s.TagSvc()
	s.GoJobWork(jobs.JobTypeTag, func(context.Context) {
		if merge {
			s.ml.PTRMergeSweep(svc, id, as, picks)
		} else {
			s.ml.PTRTagSweep(svc, []int64{id}, as, picks)
		}
	})
	w.WriteHeader(http.StatusAccepted)
}

type ptrLookupRow struct {
	Name, Color string
	Class       string
	Note        string
}

type ptrLookupGroup struct {
	Title, Note string
	Field       string
	Rows        []ptrLookupRow
}

// Field names what a tick posts; Rest is what the pull adds nothing for.
type ptrPullView struct {
	Groups          []ptrLookupGroup
	Rest            []ptrLookupRow
	Adds            int
	Declared, Other int
}

func ptrPullViewOf(found []monloader.LookupGroup, tagForm string, color func(string) string) ptrPullView {
	var v ptrPullView
	for _, g := range found {
		group := ptrLookupGroup{}
		switch g.Kind {
		case monloader.LookupAliases:
			group.Title, group.Field, group.Note = "aliases", "alias", "would become aliases of "+tagForm
		case monloader.LookupImplies:
			group.Title, group.Field = "implies", "implies"
		case monloader.LookupImpliedBy:
			group.Title, group.Field, group.Note = "implied by", "implied_by", "direct children only, at most 200"
		}
		for _, r := range g.Rows {
			row := ptrLookupRow{Name: r.Name, Color: color(r.Name), Note: ptrLookupNote(g.Kind, r)}
			switch {
			case r.Adds:
				group.Rows = append(group.Rows, row)
				v.Adds++
				if g.Kind == monloader.LookupImplies && r.Standing == monloader.StandingFree {
					group.Note = "a new tag brings its own aliases and implications"
				}
				continue
			case r.Standing == monloader.StandingHeld:
				row.Class = "ptr-row-ctx"
				v.Declared++
			default:
				row.Class = "ptr-row-refused"
				v.Other++
			}
			v.Rest = append(v.Rest, row)
		}
		if len(group.Rows) > 0 {
			v.Groups = append(v.Groups, group)
		}
	}
	return v
}

func ptrLookupNote(kind monloader.LookupGroupKind, r monloader.LookupRow) string {
	alias := kind == monloader.LookupAliases
	switch r.Standing {
	case monloader.StandingInvalid:
		return "not representable"
	case monloader.StandingFree:
		if alias {
			return ""
		}
		return "new tag"
	case monloader.StandingHeld:
		switch kind {
		case monloader.LookupAliases:
			return "already an alias here"
		case monloader.LookupImplies:
			return "already implied"
		default:
			return "already implies this"
		}
	case monloader.StandingAliasElsewhere:
		return "an alias here of " + r.Canonical
	case monloader.StandingRejected:
		return "rejected here"
	case monloader.StandingLoops:
		return "implied the other way round here"
	}
	if r.Adds {
		return ""
	}
	return fmt.Sprintf("a tag here (usage %d)", r.Usage)
}

func ptrLookupStatusText(r monloader.LookupRow) string {
	switch r.Standing {
	case monloader.StandingSelf:
		return "this tag"
	case monloader.StandingFree:
		return "not in this catalog"
	case monloader.StandingHeld:
		return "alias of this tag"
	case monloader.StandingAliasElsewhere:
		return "alias of " + r.Canonical
	case monloader.StandingRejected:
		return "rejected"
	default:
		return fmt.Sprintf("a tag here (usage %d)", r.Usage)
	}
}

type ptrSearchRow struct {
	Spelling string
	Color    string
	Note     string
}

func (s *Server) ptrSearchRows(clusters []loader.PTRCluster) []ptrSearchRow {
	color := s.contribTagColor()
	rows := make([]ptrSearchRow, 0, len(clusters))
	for _, c := range clusters {
		var parts []string
		if len(c.Matched) > 0 && c.Matched[0] != c.Ideal {
			parts = append(parts, "via "+c.Matched[0])
		}
		if c.Aliases == 1 {
			parts = append(parts, "+1 alias")
		} else if c.Aliases > 1 {
			parts = append(parts, fmt.Sprintf("+%d aliases", c.Aliases))
		}
		if c.Implications > 0 {
			parts = append(parts, fmt.Sprintf("+%d implies", c.Implications))
		}
		if c.ImpliedBy > 0 {
			parts = append(parts, fmt.Sprintf("%d implied by", c.ImpliedBy))
		}
		if len(parts) == 0 {
			parts = append(parts, "no relations")
		}
		rows = append(rows, ptrSearchRow{Spelling: c.Ideal, Color: color(c.Ideal), Note: strings.Join(parts, " · ")})
	}
	return rows
}

// A request with no q at all is the seed the dialog opens on; an empty q
// is a typeahead.
func (s *Server) tagPtrLookupSearch(w http.ResponseWriter, r *http.Request) {
	id, tag, ok := s.ptrTagTarget(w, r, s.ml.PTRReady, "the Public Tag Repository is unavailable")
	if !ok {
		return
	}
	query := r.URL.Query()
	typed, isTypeahead := query["q"]
	data := map[string]any{"TagID": id, "Seed": !isTypeahead}
	render := func() { s.RenderTemplate(w, "partials/tag_ptr_lookup_search.html", data) }

	tagForm := tagname.Form(tag.CategoryName, tag.Name)
	q := strings.TrimSpace(strings.Join(typed, ""))
	if isTypeahead && q == "" {
		render()
		return
	}
	// Wider than a single graph call: the seed walks several stems and a
	// substring pass a whole namespace.
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	var clusters []loader.PTRCluster
	var truncated bool
	var err error
	var ownHeld bool
	stem := q
	if isTypeahead {
		mode := ""
		if query.Get("anywhere") != "" {
			mode = loader.SearchContains
		}
		clusters, truncated, err = s.ml.PTRSpellingSearch(ctx, q, mode, loader.PTRSearchLimit)
	} else {
		clusters, stem, truncated, ownHeld, err = s.ml.PTRSeedSearch(ctx, tagForm)
	}
	switch {
	case errors.Is(err, monloader.ErrNoSearch):
		render()
		return
	case errors.Is(err, monloader.ErrSearchUnbounded):
		data["Note"] = "matching anywhere in the name needs a category: prefix."
		render()
		return
	case err != nil:
		data["Note"] = "the Public Tag Repository is unavailable."
		render()
		return
	}

	data["Rows"] = s.ptrSearchRows(clusters)
	switch {
	case isTypeahead:
		if truncated {
			data["Note"] = fmt.Sprintf("showing the first %d.", len(clusters))
		}
	case len(clusters) == 0:
		data["Note"] = "the Public Tag Repository holds no spelling near " + tagForm + "."
	case stem != tagForm && ownHeld:
		data["Note"] = "the Public Tag Repository holds " + tagForm + " with no relations; showing " + stem + "."
	case stem != tagForm:
		data["Note"] = "no PTR spelling starts with " + tagForm + "; showing " + stem + "."
	}
	render()
}

func (s *Server) tagPtrLookupDialog(w http.ResponseWriter, r *http.Request) {
	id, tag, ok := s.ptrTagTarget(w, r, s.ml.PTRReady, "the Public Tag Repository is unavailable")
	if !ok {
		return
	}
	s.RenderTemplate(w, "partials/tag_ptr_lookup_dialog.html", map[string]any{
		"TagID":   id,
		"TagName": tag.Name,
	})
}

func (s *Server) tagPtrLookupPreview(w http.ResponseWriter, r *http.Request) {
	id, tag, ok := s.ptrTagTarget(w, r, s.ml.PTRReady, "the Public Tag Repository is unavailable")
	if !ok {
		return
	}
	data := map[string]any{"TagID": id, "TagName": tag.Name}
	spelling, ok := s.TagSvc().NormalizeForm(r.URL.Query().Get("as"))
	if !ok {
		data["Err"] = "not a tag name"
		s.RenderTemplate(w, "partials/tag_ptr_lookup_result.html", data)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	graph, err := s.ml.PTRTagLookup(ctx, []string{spelling})
	if err != nil {
		data["Err"] = "the Public Tag Repository is unavailable"
		s.RenderTemplate(w, "partials/tag_ptr_lookup_result.html", data)
		return
	}
	data["Spelling"] = spelling
	info := graph[spelling]
	if !info.Known {
		s.RenderTemplate(w, "partials/tag_ptr_lookup_result.html", data)
		return
	}
	tagForm := tagname.Form(tag.CategoryName, tag.Name)
	data["TagForm"] = tagForm
	found, err := monloader.LookupGroups(s.TagSvc, id, tagForm, spelling, info)
	if err != nil {
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	color := s.contribTagColor()
	data["Known"] = true
	data["Ideal"] = info.Ideal
	data["SpellingColor"] = color(spelling)
	data["IdealColor"] = color(info.Ideal)
	local := monloader.LookupLocalStatus(s.TagSvc, id, tagForm, spelling)
	data["LocalStatus"], data["CanAlias"] = ptrLookupStatusText(local), local.Adds
	data["Pull"] = ptrPullViewOf(found, tagForm, color)
	s.RenderTemplate(w, "partials/tag_ptr_lookup_result.html", data)
}

func (s *Server) tagPtrPullDialog(w http.ResponseWriter, r *http.Request) {
	const refusal = "the Public Tag Repository is unavailable"
	id, tag, ok := s.ptrTagTarget(w, r, s.ml.PTRReady, refusal)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	tagForm := tagname.Form(tag.CategoryName, tag.Name)
	known, groups, err := s.ml.TagPullPreview(ctx, s.TagSvc, id, tagForm)
	if err != nil {
		http.Error(w, refusal, http.StatusConflict)
		return
	}
	if known == tagForm {
		known = ""
	}
	s.RenderTemplate(w, "partials/tag_ptr_pull_dialog.html", map[string]any{
		"TagForm": tagForm, "KnownAs": known,
		"Pull": ptrPullViewOf(groups, tagForm, s.contribTagColor()),
	})
}

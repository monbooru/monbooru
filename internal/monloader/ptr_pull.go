package monloader

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/lookup"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/tagname"
)

var ErrNothingToPull = errors.New("the Public Tag Repository no longer holds the ticked tags for this file")

func pullForm(svc *tags.Service, name string) (form string, id int64, ok bool) {
	catID, bare, ok := svc.ParseForm(name)
	if !ok {
		return "", 0, false
	}
	if _, err := svc.ValidateTagIn(bare, catID); err != nil {
		return "", 0, false
	}
	found, err := svc.FindTag(bare, catID)
	if err != nil {
		form, ok = svc.NormalizeForm(name)
		return form, 0, ok
	}
	tag, err := svc.GetTag(found.ID)
	if err != nil || tag.Rejected {
		return "", 0, false
	}
	return tagname.Form(tag.CategoryName, tag.Name), tag.ID, true
}

func pullAdds(svc *tags.Service, imageTags []tags.ImageTag, names []string) []string {
	seen := map[string]bool{}
	rated := false
	for _, t := range imageTags {
		seen[tagname.Form(t.Category, t.TagName)] = true
		rated = rated || t.Category == "rating"
	}
	out, rating, best := []string{}, "", -1
	for _, name := range names {
		form, _, ok := pullForm(svc, name)
		if !ok || seen[form] {
			continue
		}
		seen[form] = true
		if catID, level, _ := svc.ParseForm(form); catID == svc.RatingCategoryID() {
			if rank := db.RatingRank(level); !rated && rank > best {
				rating, best = form, rank
			}
			continue
		}
		out = append(out, form)
	}
	if rating != "" {
		out = append(out, rating)
	}
	return out
}

func PullImpliers(svc *tags.Service, adds []string) (map[string]string, error) {
	names, ids := map[int64]string{}, []int64{}
	for _, name := range adds {
		if _, id, ok := pullForm(svc, name); ok && id != 0 {
			names[id] = name
			ids = append(ids, id)
		}
	}
	by := map[string]string{}
	for _, id := range ids {
		closure, err := svc.ImplicationClosure(id)
		if err != nil {
			return nil, err
		}
		for _, implied := range closure[1:] {
			if name := names[implied]; name != "" && by[name] == "" {
				by[name] = names[id]
			}
		}
	}
	return by, nil
}

func (l *Link) PullPTR(ctx context.Context, cx *gallery.Gallery, id int64, sha string, picked []string) (loader.MergeSummary, error) {
	ans, err := l.ptrBatchLookup(ctx, cx.Name, false, []loader.PTRLookupImage{{ImageID: id, SHA256: sha}})
	if err != nil {
		return loader.MergeSummary{}, err
	}
	_, imageTags, err := cx.TagSvc.GetImageTags(id)
	if err != nil {
		return loader.MergeSummary{}, err
	}
	names := slices.DeleteFunc(ans.Results[sha], func(name string) bool {
		form, tagID, ok := pullForm(cx.TagSvc, name)
		carried := slices.ContainsFunc(imageTags, func(t tags.ImageTag) bool { return t.TagID == tagID })
		return !ok || (!carried && !slices.Contains(picked, form))
	})
	if len(names) == 0 {
		return loader.MergeSummary{}, ErrNothingToPull
	}
	var sum loader.MergeSummary
	err = cx.Edit(func(d *db.DB) error {
		var err error
		if sum, _, err = picture.MergeSource(d, cx.TagSvc, id, loader.SourcePTR, "", "", "", "", picture.PostFile{}, names,
			picture.Withheld{Categories: ans.WithheldCategories, Tags: ans.WithheldTags[sha]}); err != nil {
			return err
		}
		return lookup.Record(d, id, loader.LookupPTR, lookup.ResultHit, ans.Index, time.Now())
	})
	return sum, err
}

// PTRPicks is what the operator left ticked of a tag's relations, by the
// names the answer gave them.
type PTRPicks struct{ Aliases, Implies, ImpliedBy []string }

// Only what the pull would add can be unticked: a relation declared here
// stays in the answer, which the staleness sync reads.
func (p *PTRPicks) keep(svc *tags.Service, tagID int64, info loader.PTRTagInfo) loader.PTRTagInfo {
	alias := func(name string) bool { return !svc.FormFree(name) || slices.Contains(p.Aliases, name) }
	edge := func(picked []string, implied bool) func(string) bool {
		return func(name string) bool {
			return !slices.Contains(picked, name) && svc.WouldAddImplication(tagID, name, implied)
		}
	}
	if !alias(info.Ideal) {
		info.Ideal = ""
	}
	info.Aliases = slices.DeleteFunc(slices.Clone(info.Aliases), func(name string) bool { return !alias(name) })
	info.Implications = slices.DeleteFunc(slices.Clone(info.Implications), edge(p.Implies, true))
	info.ImpliedBy = slices.DeleteFunc(slices.Clone(info.ImpliedBy), edge(p.ImpliedBy, false))
	return info
}

func (l *Link) TagPullPreview(ctx context.Context, tagSvc func() *tags.Service, id int64, tagForm string) (known string, groups []LookupGroup, err error) {
	forms, err := ptrAliasForms(tagSvc(), []int64{id})
	if err != nil {
		return "", nil, err
	}
	known, info, ok, err := l.resolveTag(ctx, tagForm, forms[id])
	if err != nil || !ok {
		return "", nil, err
	}
	groups, err = LookupGroups(tagSvc, id, tagForm, known, info)
	return known, groups, err
}

package globaltags

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/tags"
)

type gallery struct {
	Side
	t       *testing.T
	general int64
	images  int
}

func open(t *testing.T, name string) *gallery {
	t.Helper()
	database, err := db.Open(t.TempDir() + "/" + name + ".db")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Bootstrap(database); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	general, _, err := tags.CategoryIDByName(database, "general")
	if err != nil {
		t.Fatal(err)
	}
	return &gallery{Side: Side{Name: name, DB: database, Tags: tags.New(database, nil)}, t: t, general: general}
}

func (g *gallery) category(name string) int64 {
	g.t.Helper()
	id, ok, err := tags.CategoryIDByName(g.DB, name)
	if err != nil {
		g.t.Fatal(err)
	}
	if !ok {
		cat, err := g.Tags.CreateCategory(name, "#123456")
		if err != nil {
			g.t.Fatal(err)
		}
		id = cat.ID
	}
	return id
}

func split(spec string) (category, name string) {
	if c, n, ok := strings.Cut(spec, ":"); ok {
		return c, n
	}
	return "general", spec
}

func (g *gallery) tag(spec string) int64 {
	g.t.Helper()
	category, name := split(spec)
	tag, err := g.Tags.GetOrCreateTag(name, g.category(category))
	if err != nil {
		g.t.Fatal(err)
	}
	return tag.ID
}

func (g *gallery) alias(name, of string) {
	g.t.Helper()
	category, n := split(name)
	if _, err := g.Tags.CreateAlias(n, g.category(category), g.tag(of)); err != nil {
		g.t.Fatal(err)
	}
}

func (g *gallery) implies(parent, implied string) {
	g.t.Helper()
	if _, err := g.Tags.AddImplication(g.tag(parent), g.tag(implied)); err != nil {
		g.t.Fatal(err)
	}
}

func (g *gallery) image(tagged ...string) int64 {
	g.t.Helper()
	g.images++
	var id int64
	if err := g.DB.Write.QueryRow(
		`INSERT INTO images (sha256, canonical_path, file_type, file_size) VALUES (?, ?, 'txt', 100) RETURNING id`,
		fmt.Sprintf("%064d", g.images), fmt.Sprintf("/%s/%d.txt", g.Name, g.images),
	).Scan(&id); err != nil {
		g.t.Fatal(err)
	}
	for _, spec := range tagged {
		if err := g.Tags.AddTagToImage(id, g.tag(spec), false, nil); err != nil {
			g.t.Fatal(err)
		}
	}
	return id
}

func (g *gallery) strings(query string, args ...any) []string {
	g.t.Helper()
	rows, err := g.DB.Read.Query(query, args...)
	if err != nil {
		g.t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			g.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

const keyOf = `CASE c.name WHEN 'general' THEN t.name ELSE c.name || ':' || t.name END`

func (g *gallery) global() []string {
	return g.strings(`SELECT ` + keyOf + ` FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE t.is_global = 1 ORDER BY 1`)
}

func (g *gallery) aliases(of string) []string {
	return g.strings(`SELECT `+keyOf+` FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE t.canonical_tag_id = ? ORDER BY 1`, g.tag(of))
}

func (g *gallery) implied(by string) []string {
	return g.strings(`SELECT `+keyOf+` FROM tag_implications i JOIN tags t ON t.id = i.implied_tag_id JOIN tag_categories c ON c.id = t.category_id
		WHERE i.parent_tag_id = ? ORDER BY 1`, g.tag(by))
}

func (g *gallery) row(spec string) int64 {
	g.t.Helper()
	category, name := split(spec)
	var id int64
	if err := g.DB.Read.QueryRow(`SELECT t.id FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE c.name = ? AND t.name = ?`, category, name).Scan(&id); err != nil {
		g.t.Fatalf("%s: %v", spec, err)
	}
	return id
}

func (g *gallery) has(spec string) bool {
	category, name := split(spec)
	return len(g.strings(`SELECT t.name FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE c.name = ? AND t.name = ?`, category, name)) == 1
}

func (g *gallery) tagsOn(image int64) []string {
	return g.strings(`SELECT `+keyOf+` FROM image_tags it JOIN tags t ON t.id = it.tag_id JOIN tag_categories c ON c.id = t.category_id
		WHERE it.image_id = ? ORDER BY 1`, image)
}

func (g *gallery) pending() []string {
	return g.strings(`SELECT name FROM global_tag_changes ORDER BY 1`)
}

func want(t *testing.T, label string, got []string, wanted ...string) {
	t.Helper()
	if wanted == nil {
		wanted = []string{}
	}
	if !slices.Equal(got, wanted) {
		t.Errorf("%s = %v, want %v", label, got, wanted)
	}
}

func sides(gs ...*gallery) []Side {
	out := make([]Side, len(gs))
	for i, g := range gs {
		out[i] = g.Side
	}
	return out
}

func makeGlobal(t *testing.T, from *gallery, all []Side, merge bool, specs ...string) (*Report, []Skip) {
	t.Helper()
	ids := make([]int64, len(specs))
	for i, s := range specs {
		ids[i] = from.tag(s)
	}
	rep, skipped, err := MakeGlobal(context.Background(), all, from.Name, ids, merge)
	if err != nil {
		t.Fatal(err)
	}
	return rep, skipped
}

func push(t *testing.T, all []Side) []Skip {
	t.Helper()
	skipped, err := Push(context.Background(), all)
	if err != nil {
		t.Fatal(err)
	}
	return skipped
}

func TestMakeGlobalSharesATagItsAliasesAndWhatItImplies(t *testing.T) {
	drawn, movies := open(t, "drawn"), open(t, "movies")
	all := sides(drawn, movies)
	drawn.alias("anime", "medium:animation")
	drawn.implies("medium:animation", "medium:talkie")
	drawn.tag("medium:watercolor")
	movies.implies("medium:music_talkie", "medium:talkie")
	clip := movies.image("medium:animation")

	rep, skipped := makeGlobal(t, drawn, all, false, "medium:animation")
	if len(skipped) != 0 || len(rep.Local) != 0 {
		t.Fatalf("skipped %v, local %v", skipped, rep.Local)
	}
	want(t, "comes along", []string{rep.ComesAlong[0].String()}, "medium:talkie")
	for _, g := range []*gallery{drawn, movies} {
		want(t, g.Name+" global", g.global(), "medium:animation", "medium:talkie")
		want(t, g.Name+" aliases", g.aliases("medium:animation"), "anime")
		want(t, g.Name+" implied", g.implied("medium:animation"), "medium:talkie")
		want(t, g.Name+" pending", g.pending())
	}
	want(t, "movies image", movies.tagsOn(clip), "medium:animation", "medium:talkie")
	if movies.has("medium:watercolor") || drawn.has("medium:music_talkie") {
		t.Error("a local tag crossed galleries")
	}
	want(t, "movies keeps its own rule", movies.implied("medium:music_talkie"), "medium:talkie")
	want(t, "drawn did not take it", drawn.strings(`SELECT name FROM tags WHERE name = 'music_talkie'`))
}

func TestMakeGlobalTakesWhatTheOtherGalleryAlreadySaysOfTheTag(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	a.tag("cat")
	b.alias("kitty", "cat")
	b.implies("cat", "animal")

	makeGlobal(t, a, sides(a, b), false, "cat")
	want(t, "a aliases", a.aliases("cat"), "kitty")
	want(t, "a implied", a.implied("cat"), "animal")
	want(t, "a global", a.global(), "animal", "cat")
}

func TestAConflictingTagStaysLocalAndIsListed(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("tag_foo", "tag_bar")
	b.alias("tag_bar", "tag_foo")
	a.alias("anime", "animation")
	b.image("anime")
	a.implies("parent", "tag_bar")
	a.tag("fine")

	rep, _ := makeGlobal(t, a, all, false, "tag_bar", "animation", "parent", "fine")
	var local []string
	for _, c := range rep.Local {
		local = append(local, c.Tag.String()+" in "+c.Gallery+": "+c.Reason)
	}
	want(t, "local", local,
		"animation in b: its alias anime is a tag on 1 image in b",
		"parent in b: it implies tag_bar, an alias of tag_foo in b",
		"tag_bar in b: tag_bar is an alias of tag_foo in b",
	)
	want(t, "a global", a.global(), "fine")
	want(t, "b global", b.global(), "fine")
	if !rep.Local[0].Mergeable {
		t.Error("an alias that is a tag with images is not offered a merge")
	}

	makeGlobal(t, a, all, true, "animation")
	want(t, "b aliases after the merge", b.aliases("animation"), "anime")
	want(t, "b global after the merge", b.global(), "animation", "fine")
	want(t, "b image", b.tagsOn(1), "animation")
}

func TestAnEditToAGlobalTagReachesTheOtherGalleries(t *testing.T) {
	a, b, c := open(t, "a"), open(t, "b"), open(t, "c")
	all := sides(a, b, c)
	a.alias("anime", "animation")
	a.implies("animation", "talkie")
	makeGlobal(t, a, all, false, "animation")
	pic := c.image("animation")
	want(t, "c image", c.tagsOn(pic), "animation", "talkie")

	b.alias("animated", "animation")
	b.implies("animation", "moving")
	if err := b.Tags.SetTagNote(b.tag("animation"), "Moving frames.", []string{"https://example.org/a"}); err != nil {
		t.Fatal(err)
	}
	want(t, "b pending", b.pending(), "animation")
	if !Pending(all) {
		t.Error("Pending is false with a change recorded")
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Fatalf("skipped %v", skipped)
	}
	for _, g := range []*gallery{a, c} {
		want(t, g.Name+" aliases", g.aliases("animation"), "animated", "anime")
		want(t, g.Name+" implied", g.implied("animation"), "moving", "talkie")
		want(t, g.Name+" global", g.global(), "animation", "moving", "talkie")
		note, err := g.Tags.TagNote(g.tag("animation"))
		if err != nil || note.Body != "Moving frames." || !slices.Equal(note.Links, []string{"https://example.org/a"}) {
			t.Errorf("%s note = %+v, %v", g.Name, note, err)
		}
		want(t, g.Name+" pending", g.pending())
	}
	want(t, "b pending after the push", b.pending())
	want(t, "c image after the push", c.tagsOn(pic), "animation", "moving", "talkie")
	if Pending(all) {
		t.Error("Pending is true after the push")
	}

	if err := c.Tags.DeleteTag(c.row("anime")); err != nil {
		t.Fatal(err)
	}
	if err := c.Tags.RemoveImplication(c.tag("animation"), c.tag("moving")); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	for _, g := range []*gallery{a, b} {
		want(t, g.Name+" aliases after the removal", g.aliases("animation"), "animated")
		want(t, g.Name+" implied after the removal", g.implied("animation"), "talkie")
	}
	if a.has("anime") {
		t.Error("the removed alias is still a name in a")
	}
}

func TestARenameAndACategoryMoveFollow(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.implies("animation", "talkie")
	makeGlobal(t, a, all, false, "animation")
	pic := b.image("animation")

	if err := a.Tags.RenameTagKeepAlias(a.tag("talkie"), "moving_frames"); err != nil {
		t.Fatal(err)
	}
	if err := a.Tags.ChangeTagCategory(a.tag("animation"), a.category("medium")); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Fatalf("skipped %v", skipped)
	}
	want(t, "b global", b.global(), "medium:animation", "moving_frames")
	want(t, "b alias of the old name", b.aliases("moving_frames"), "talkie")
	want(t, "b implied", b.implied("medium:animation"), "moving_frames")
	want(t, "b image", b.tagsOn(pic), "medium:animation", "moving_frames")
	if b.has("animation") {
		t.Error("the old category still holds the tag in b")
	}
}

func TestACategoryRenameFollowsAsARename(t *testing.T) {
	main, second := open(t, "main"), open(t, "second")
	all := sides(main, second)
	second.alias("bodypart:tails", "bodypart:tail")
	second.tag("bodypart:wings")
	makeGlobal(t, second, all, false, "bodypart:tail", "bodypart:wings")
	pic := main.image("bodypart:tail")

	if err := second.Tags.RenameCategory(second.category("bodypart"), "bodyparts"); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Fatalf("skipped %v", skipped)
	}
	want(t, "main categories", main.strings(`SELECT name FROM tag_categories WHERE is_builtin = 0 ORDER BY 1`), "bodyparts")
	want(t, "main global", main.global(), "bodyparts:tail", "bodyparts:wings")
	want(t, "main aliases", main.aliases("bodyparts:tail"), "bodyparts:tails")
	want(t, "main image", main.tagsOn(pic), "bodyparts:tail")
}

func TestACategoryRenameHoldingOnlyAnAliasFollows(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("studio:anim", "animation")
	makeGlobal(t, a, all, false, "animation")

	if err := a.Tags.RenameCategory(a.category("studio"), "maker"); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Fatalf("skipped %v", skipped)
	}
	want(t, "b aliases", b.aliases("animation"), "maker:anim")
	want(t, "a pending", a.pending())
}

func TestACategoryMoveLeavesTheOldCategoryWhereItHoldsMore(t *testing.T) {
	for name, local := range map[string]bool{"a local tag beside": true, "a global tag left behind": false} {
		main, second := open(t, "main"), open(t, "second")
		all := sides(main, second)
		second.tag("bodypart:tail")
		second.tag("bodypart:wings")
		makeGlobal(t, second, all, false, "bodypart:tail", "bodypart:wings")
		if local {
			main.tag("bodypart:horns")
		}

		if err := second.Tags.ChangeTagCategory(second.tag("bodypart:tail"), second.category("bodyparts")); err != nil {
			t.Fatal(err)
		}
		if skipped := push(t, all); len(skipped) != 0 {
			t.Fatalf("%s: skipped %v", name, skipped)
		}
		want(t, name+": main global", main.global(), "bodypart:wings", "bodyparts:tail")
	}
}

func TestAMergeOfAGlobalTagIsMergedEverywhere(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.tag("kitty")
	a.tag("cat")
	makeGlobal(t, a, all, false, "kitty")
	pic := b.image("kitty")

	if err := a.Tags.MergeTags(a.tag("kitty"), a.tag("cat")); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Fatalf("skipped %v", skipped)
	}
	want(t, "b global", b.global(), "cat")
	want(t, "b aliases", b.aliases("cat"), "kitty")
	want(t, "b image", b.tagsOn(pic), "cat")
	want(t, "a global", a.global(), "cat")
}

func TestMakeLocalStopsTheSharingAndKeepsEveryGallery(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("anime", "animation")
	a.implies("animation", "talkie")
	makeGlobal(t, a, all, false, "animation")

	err := MakeLocal(b.Side, []int64{b.tag("talkie")})
	if _, ok := err.(*ErrImplied); !ok {
		t.Fatalf("making an implied tag local = %v, want ErrImplied", err)
	}
	if err := MakeLocal(b.Side, []int64{b.tag("animation")}); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	want(t, "a global", a.global(), "talkie")
	want(t, "a keeps the alias", a.aliases("animation"), "anime")
	want(t, "a keeps the rule", a.implied("animation"), "talkie")

	a.alias("animated", "animation")
	push(t, all)
	want(t, "b after a local edit in a", b.aliases("animation"), "anime")
}

func TestMakeLocalReachesAGalleryThatLeftAnAliasOutAfterARename(t *testing.T) {
	for _, edit := range []struct {
		name string
		do   func(a *gallery) error
	}{
		{"cartoon", func(a *gallery) error { return a.Tags.RenameTagKeepAlias(a.tag("animation"), "cartoon") }},
		{"medium:animation", func(a *gallery) error {
			return a.Tags.ChangeTagCategory(a.tag("animation"), a.category("medium"))
		}},
	} {
		a, b := open(t, "a"), open(t, "b")
		all := sides(a, b)
		makeGlobal(t, a, all, false, "animation")
		b.image("anime")
		a.alias("anime", "animation")
		if skipped := push(t, all); len(skipped) != 1 {
			t.Fatalf("skipped %v, want the alias left out in b", skipped)
		}
		if err := edit.do(a); err != nil {
			t.Fatal(err)
		}
		push(t, all)
		want(t, "b global after the edit", b.global(), edit.name)

		if err := MakeLocal(a.Side, []int64{a.tag(edit.name)}); err != nil {
			t.Fatal(err)
		}
		push(t, all)
		want(t, "b global after "+edit.name+" is made local", b.global())
	}
}

func TestASecondEditReachesAGalleryThatLeftAnAliasOut(t *testing.T) {
	rename := func(from, to string) func(a *gallery) error {
		return func(a *gallery) error { return a.Tags.RenameTag(a.row(from), to) }
	}
	move := func(from, category string) func(a *gallery) error {
		return func(a *gallery) error { return a.Tags.ChangeTagCategory(a.row(from), a.category(category)) }
	}
	for _, edit := range []struct {
		name        string
		first, then func(a *gallery) error
	}{
		{"toon", rename("animation", "cartoon"), rename("cartoon", "toon")},
		{"style:animation", move("animation", "medium"), move("medium:animation", "style")},
		{"medium:cartoon", move("animation", "medium"), rename("medium:animation", "cartoon")},
	} {
		a, b, c := open(t, "a"), open(t, "b"), open(t, "c")
		all := sides(a, b, c)
		makeGlobal(t, a, all, false, "animation")
		bpic, cpic := b.image("animation"), c.image("animation")
		b.image("anime")
		a.alias("anime", "animation")
		push(t, all)
		for _, do := range []func(a *gallery) error{edit.first, edit.then} {
			if err := do(a); err != nil {
				t.Fatal(err)
			}
			if skipped := push(t, all); len(skipped) != 1 {
				t.Errorf("%s: skipped %v, want only the alias left out in b", edit.name, skipped)
			}
		}
		for _, g := range []*gallery{b, c} {
			want(t, edit.name+": "+g.Name+" global", g.global(), edit.name)
		}
		want(t, edit.name+": b image", b.tagsOn(bpic), edit.name)
		want(t, edit.name+": c image", c.tagsOn(cpic), edit.name)
		want(t, edit.name+": c aliases", c.aliases(edit.name), "anime")

		if err := MakeLocal(a.Side, []int64{a.row(edit.name)}); err != nil {
			t.Fatal(err)
		}
		push(t, all)
		want(t, edit.name+": b global after it is made local", b.global())
		want(t, edit.name+": c global after it is made local", c.global())
	}
}

func TestAKeptRecordDoesNotTakeOffWhatAnotherGalleryAddsBack(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.implies("animation", "talkie")
	a.alias("x", "animation")
	makeGlobal(t, a, all, false, "animation")
	pic := b.image("animation")
	b.image("anime")
	a.alias("anime", "animation")
	push(t, all)
	if err := a.Tags.RemoveImplication(a.row("animation"), a.row("talkie")); err != nil {
		t.Fatal(err)
	}
	if err := a.Tags.DeleteTag(a.row("x")); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	want(t, "b implied after the removal", b.implied("animation"))
	want(t, "b aliases after the removal", b.aliases("animation"))

	b.implies("animation", "talkie")
	if _, err := b.Tags.PropagateImplication(context.Background(), b.row("animation"), nil); err != nil {
		t.Fatal(err)
	}
	b.alias("x", "animation")
	push(t, all)
	for _, g := range []*gallery{a, b} {
		want(t, g.Name+" implied", g.implied("animation"), "talkie")
	}
	want(t, "a aliases", a.aliases("animation"), "anime", "x")
	want(t, "b aliases", b.aliases("animation"), "x")
	want(t, "b image", b.tagsOn(pic), "animation", "talkie")
}

func TestADeletedGlobalTagGoesLocalElsewhere(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.implies("animation", "talkie")
	makeGlobal(t, a, all, false, "animation")
	pic := b.image("animation")

	if err := a.Tags.DeleteTag(a.tag("talkie")); err != tags.ErrTagGlobal {
		t.Fatalf("deleting a global tag = %v, want ErrTagGlobal", err)
	}
	if _, err := a.DB.Write.Exec(`DELETE FROM tags WHERE id = ?`, a.tag("talkie")); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	want(t, "b global", b.global(), "animation")
	want(t, "b implied", b.implied("animation"))
	if !b.has("talkie") {
		t.Error("b lost the tag a deleted")
	}
	want(t, "b image keeps what it had", b.tagsOn(pic), "animation")
}

func TestACancelledPushResumes(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "animation")
	a.alias("anime", "animation")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Push(ctx, all); err == nil {
		t.Fatal("a cancelled push reported no error")
	}
	want(t, "a pending after the cancel", a.pending(), "animation")
	want(t, "b left alone", b.aliases("animation"))
	want(t, "b not left applying", b.strings(`SELECT 'x' FROM global_tag_applying`))

	push(t, all)
	want(t, "b after the resume", b.aliases("animation"), "anime")
}

func TestPullBringsANewGalleryUpToDate(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	a.alias("anime", "medium:animation")
	a.implies("medium:animation", "talkie")
	makeGlobal(t, a, sides(a, b), false, "medium:animation")

	fresh := open(t, "c")
	fresh.tag("stale")
	if err := fresh.Tags.SetGlobal([]int64{fresh.tag("stale")}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := Pull(context.Background(), sides(a, b, fresh), "c"); err != nil {
		t.Fatal(err)
	}
	want(t, "c global", fresh.global(), "medium:animation", "stale", "talkie")
	want(t, "a takes what the gallery held", a.global(), "medium:animation", "stale", "talkie")
	want(t, "c aliases", fresh.aliases("medium:animation"), "anime")
	want(t, "c pending", fresh.pending())
	want(t, "a pending", a.pending())
}

func TestCheckWritesNothingAndCountsWhatEachGalleryGets(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	a.alias("anime", "animation")
	a.implies("animation", "talkie")
	b.tag("animation")

	rep, err := Check(sides(a, b), "a", []int64{a.tag("animation")}, false)
	if err != nil {
		t.Fatal(err)
	}
	want(t, "a global", a.global())
	want(t, "b aliases", b.aliases("animation"))
	if got := rep.Galleries[1]; got.Name != "b" || got.Tags != 1 || got.Aliases != 1 || got.Implications != 1 {
		t.Errorf("b gets %+v, want 1 tag, 1 alias, 1 implication", got)
	}
	if got := rep.Galleries[0]; got.Any() {
		t.Errorf("a gets %+v, want nothing", got)
	}
}

func TestAnImplicationThatWouldLoopIsRefused(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	a.implies("x", "y")
	b.implies("y", "x")
	rep, _ := makeGlobal(t, a, sides(a, b), false, "x")
	if len(rep.Global) != 0 || len(rep.Local) == 0 {
		t.Errorf("global %v, local %v; want both tags kept local", rep.Global, rep.Local)
	}
	want(t, "a global", a.global())
}

type hookCtx struct {
	context.Context
	calls  int
	cancel int
	hook   func(call int)
}

func (c *hookCtx) Err() error {
	c.calls++
	if c.hook != nil {
		c.hook(c.calls)
	}
	if c.cancel > 0 && c.calls >= c.cancel {
		return context.Canceled
	}
	return nil
}

func TestAnEditDuringAPushIsAppliedByTheNext(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "animation")
	pic := b.image("animation")
	id := a.tag("animation")
	if err := a.Tags.RenameTag(id, "anim1"); err != nil {
		t.Fatal(err)
	}
	a.alias("x1", "anim1")
	ctx := &hookCtx{Context: context.Background(), hook: func(call int) {
		if call == 1 {
			if err := a.Tags.RenameTag(id, "anim2"); err != nil {
				t.Error(err)
			}
		}
	}}
	if _, err := Push(ctx, all); err != nil {
		t.Fatal(err)
	}
	want(t, "b after the first push", b.global(), "anim1")
	if !Pending(all) {
		t.Fatal("the edit made during the push left nothing to apply")
	}
	push(t, all)
	want(t, "b global", b.global(), "anim2")
	want(t, "b image", b.tagsOn(pic), "anim2")
	want(t, "a pending", a.pending())
}

func TestAStoppedPushKeepsTheOlderName(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "animation")
	pic := b.image("animation")
	id := a.tag("animation")
	if err := a.Tags.RenameTag(id, "anim1"); err != nil {
		t.Fatal(err)
	}
	a.implies("anim1", "talkie")
	ctx := &hookCtx{Context: context.Background(), cancel: 1, hook: func(call int) {
		if call == 1 {
			if err := a.Tags.RenameTag(id, "anim2"); err != nil {
				t.Error(err)
			}
		}
	}}
	if _, err := Push(ctx, all); err == nil {
		t.Fatal("the stopped push reported no error")
	}
	push(t, all)
	want(t, "b global", b.global(), "anim2", "talkie")
	want(t, "b image", b.tagsOn(pic), "anim2", "talkie")
	want(t, "a pending", a.pending())
}

func TestAStoppedPushWaitsForTheNextChangeOrStart(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "animation")
	a.alias("anime", "animation")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Push(ctx, all); err == nil {
		t.Fatal("a cancelled push reported no error")
	}
	if Pending(all) {
		t.Error("a record the stopped push took starts a run by itself")
	}
	Reset(all)
	if !Pending(all) {
		t.Error("a start does not pick the taken record up")
	}
	push(t, all)
	want(t, "b aliases", b.aliases("animation"), "anime")
	want(t, "a pending", a.pending())
}

func TestARepointedAliasFollows(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("x", "t1")
	makeGlobal(t, a, all, false, "t1", "t2")
	if err := a.Tags.MergeTags(a.row("x"), a.tag("t2")); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	want(t, "b aliases of t1", b.aliases("t1"))
	want(t, "b aliases of t2", b.aliases("t2"), "x")
}

func TestARenameOntoAFreedNameFollows(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "old", "mid")
	pic := b.image("old")
	if err := a.Tags.RenameTag(a.row("mid"), "new"); err != nil {
		t.Fatal(err)
	}
	if err := a.Tags.RenameTag(a.row("old"), "mid"); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	want(t, "b global", b.global(), "mid", "new")
	want(t, "b image", b.tagsOn(pic), "mid")
}

func TestAMergeOfAGlobalTagWithAliasesLeavesNothingOut(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("x1", "t1")
	makeGlobal(t, a, all, false, "t1", "t2")
	pic := b.image("t1")
	if err := a.Tags.MergeTags(a.tag("t1"), a.tag("t2")); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	want(t, "b aliases", b.aliases("t2"), "t1", "x1")
	want(t, "b image", b.tagsOn(pic), "t2")
}

func TestARefusedRenameIsKeptUntilItIsSorted(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "kitty")
	pic := b.image("kitty")
	b.tag("cat")
	if err := a.Tags.RenameTag(a.row("kitty"), "cat"); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 1 {
		t.Fatalf("skipped %v, want the rename refused in b", skipped)
	}
	if Pending(all) {
		t.Error("a kept record starts a run by itself")
	}
	a.alias("neko", "cat")
	if skipped := push(t, all); len(skipped) != 1 {
		t.Errorf("the next run skipped %v, want the rename named again", skipped)
	}
	want(t, "b global while refused", b.global(), "kitty")

	if err := b.Tags.RenameTag(b.row("cat"), "cat_(b)"); err != nil {
		t.Fatal(err)
	}
	a.alias("kitten", "cat")
	if skipped := push(t, all); len(skipped) != 0 {
		t.Errorf("skipped %v once b's own tag moved", skipped)
	}
	want(t, "b global", b.global(), "cat")
	want(t, "b aliases", b.aliases("cat"), "kitten", "neko")
	want(t, "b image", b.tagsOn(pic), "cat")
	want(t, "a pending", a.pending())
}

func TestAnAliasARenameLeftDoesNotRefuseTheParent(t *testing.T) {
	a, b, c := open(t, "a"), open(t, "b"), open(t, "c")
	all := sides(a, b, c)
	a.implies("x", "v1")
	c.tag("v2")
	makeGlobal(t, a, all, false, "x")
	if err := a.Tags.RenameTagKeepAlias(a.row("v1"), "v2"); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	want(t, "b aliases", b.aliases("v2"), "v1")

	if err := a.Tags.SetTagNote(a.row("x"), "a note", nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range push(t, all) {
		if s.Gallery == "b" {
			t.Errorf("b left out %s: %s", s.Tag, s.Reason)
		}
	}
	want(t, "b note", b.strings(`SELECT body FROM tag_notes WHERE tag_id = ?`, b.row("x")), "a note")
	want(t, "b implied", b.implied("x"), "v2")
}

func TestANewEdgeOntoARenamedTagLandsWhereTheRenameLanded(t *testing.T) {
	a, b, c := open(t, "a"), open(t, "b"), open(t, "c")
	all := sides(a, b, c)
	a.tag("v1")
	a.tag("y")
	c.tag("v2")
	makeGlobal(t, a, all, false, "v1", "y")
	if err := a.Tags.RenameTagKeepAlias(a.row("v1"), "v2"); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	a.implies("y", "v2")
	skipped := push(t, all)
	want(t, "b implied", b.implied("y"), "v2")
	want(t, "c implied", c.implied("y"))
	if !slices.Contains(skipped, Skip{Gallery: "c", Tag: Key{"general", "y"}, Reason: "it implies v2, already a name in c"}) {
		t.Errorf("skipped %v, want the edge left out in c", skipped)
	}
	push(t, all)
	want(t, "b implied after another push", b.implied("y"), "v2")
}

func TestANewEdgeWaitsWhereTheRenameOfItsTagIsRefused(t *testing.T) {
	a, b, c := open(t, "a"), open(t, "b"), open(t, "c")
	all := sides(a, b, c)
	a.tag("v1")
	a.tag("y")
	c.tag("v2")
	makeGlobal(t, a, all, false, "v1", "y")
	pic := c.image("y")
	if err := a.Tags.RenameTag(a.row("v1"), "v2"); err != nil {
		t.Fatal(err)
	}
	push(t, all)
	a.implies("y", "v2")
	push(t, all)
	want(t, "b implied", b.implied("y"), "v2")
	want(t, "c global", c.global(), "v1", "y")
	want(t, "c implied", c.implied("y"))
	want(t, "c image", c.tagsOn(pic), "y")

	if err := c.Tags.RenameTag(c.row("v2"), "v2_(c)"); err != nil {
		t.Fatal(err)
	}
	a.alias("vv", "v2")
	if skipped := push(t, all); len(skipped) != 0 {
		t.Errorf("skipped %v once c's own tag moved", skipped)
	}
	want(t, "c global after", c.global(), "v2", "y")
	want(t, "c implied after", c.implied("y"), "v2")
	want(t, "c image after", c.tagsOn(pic), "v2", "y")
	want(t, "a pending", a.pending())
}

func TestAnOlderNameMatchesOnlyAGlobalTag(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	makeGlobal(t, a, sides(a, b), false, "cat")
	bpic := b.image("cat")
	if err := a.Tags.RenameTag(a.tag("cat"), "feline"); err != nil {
		t.Fatal(err)
	}

	c := open(t, "c")
	cpic := c.image("cat")
	if _, err := Pull(context.Background(), sides(a, c), "c"); err != nil {
		t.Fatal(err)
	}
	want(t, "c global", c.global(), "feline")
	want(t, "c keeps its own tag", c.tagsOn(cpic), "cat")

	if _, err := Pull(context.Background(), sides(a, b), "b"); err != nil {
		t.Fatal(err)
	}
	want(t, "b global", b.global(), "feline")
	want(t, "b image", b.tagsOn(bpic), "feline")
}

func TestAPushStoppedDuringTheFanOutIsFinishedByTheNext(t *testing.T) {
	for cancel := 1; cancel <= 6; cancel++ {
		a, b := open(t, "a"), open(t, "b")
		all := sides(a, b)
		makeGlobal(t, a, all, false, "p1", "p2")
		pic := b.image("p1", "p2")
		a.implies("p1", "c1")
		a.implies("p2", "c2")
		ctx := &hookCtx{Context: context.Background(), cancel: cancel}
		if _, err := Push(ctx, all); err == nil {
			t.Errorf("stopped at call %d: no error", cancel)
		}
		if err := a.Tags.SetTagNote(a.tag("p1"), "next change", nil); err != nil {
			t.Fatal(err)
		}
		push(t, all)
		want(t, fmt.Sprintf("stopped at call %d, then pushed: b image", cancel), b.tagsOn(pic), "c1", "c2", "p1", "p2")
	}
}

func TestMakeGlobalStoppedAnywhereIsFinishedByRunningItAgain(t *testing.T) {
	for cancel := 1; cancel <= 14; cancel++ {
		a, b := open(t, "a"), open(t, "b")
		all := sides(a, b)
		a.implies("p1", "c1")
		a.implies("p2", "c2")
		pic := b.image("p1")
		ids := []int64{a.tag("p1"), a.tag("p2")}
		_, _, _ = MakeGlobal(&hookCtx{Context: context.Background(), cancel: cancel}, all, "a", ids, false)
		if _, _, err := MakeGlobal(context.Background(), all, "a", ids, false); err != nil {
			t.Fatal(err)
		}
		want(t, fmt.Sprintf("stopped at call %d, then run again: b image", cancel), b.tagsOn(pic), "c1", "p1")
	}
}

func TestMakeGlobalStoppedAnywhereIsFinishedAtTheNextStart(t *testing.T) {
	for _, from := range []string{"a", "b"} {
		for _, merge := range []bool{false, true} {
			stops := 0
			for cancel := 1; cancel <= 200; cancel++ {
				a, b := open(t, "a"), open(t, "b")
				all := sides(a, b)
				src, other := a, b
				if from == "b" {
					src, other = b, a
				}
				src.implies("p1", "c1")
				src.alias("x1", "p1")
				src.implies("p2", "c2")
				src.alias("anime", "p2")
				src.tag("p3")
				other.alias("y3", "p3")
				other.implies("p3", "c3")
				pic := other.image("p1", "anime")
				ids := []int64{src.tag("p1"), src.tag("p2"), src.tag("p3")}
				if _, _, err := MakeGlobal(&hookCtx{Context: context.Background(), cancel: cancel}, all, from, ids, merge); err == nil {
					break
				}
				stops++
				label := fmt.Sprintf("from %s, merge %v, stopped at call %d", from, merge, cancel)
				if Pending(all) {
					t.Errorf("%s: pending before a start", label)
				}
				Reset(all)
				if !Pending(all) {
					t.Errorf("%s: nothing pending at the start", label)
				}
				if _, err := Resume(context.Background(), all); err != nil {
					t.Fatal(err)
				}
				push(t, all)
				if !slices.Contains(a.global(), "p1") {
					t.Errorf("%s: a global = %v, want p1 among them", label, a.global())
				}
				want(t, label+": b global", b.global(), a.global()...)
				for _, k := range a.global() {
					want(t, label+": b aliases of "+k, b.aliases(k), a.aliases(k)...)
					want(t, label+": b implied by "+k, b.implied(k), a.implied(k)...)
				}
				if !slices.Contains(other.tagsOn(pic), "c1") {
					t.Errorf("%s: image = %v, want c1 fanned out", label, other.tagsOn(pic))
				}
				if Pending(all) {
					t.Errorf("%s: still pending after the resume", label)
				}
				want(t, label+": left to make", append(a.strings(`SELECT tag_id FROM global_tag_making`), b.strings(`SELECT tag_id FROM global_tag_making`)...))
			}
			if stops == 0 {
				t.Errorf("from %s, merge %v: never stopped", from, merge)
			}
		}
	}
}

func TestAResumeMergesOnlyTheRunsThatAskedForIt(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("anime", "animation")
	b.image("anime")
	a.alias("kitty", "cat")
	b.image("kitty")
	stopped := &hookCtx{Context: context.Background(), cancel: 1}
	if _, _, err := MakeGlobal(stopped, all, "a", []int64{a.tag("animation")}, true); err == nil {
		t.Fatal("the stopped run reported no error")
	}
	if _, _, err := MakeGlobal(stopped, all, "a", []int64{a.tag("cat"), a.tag("dog")}, false); err == nil {
		t.Fatal("the stopped run reported no error")
	}
	Reset(all)
	if _, err := Resume(context.Background(), all); err != nil {
		t.Fatal(err)
	}
	want(t, "b aliases of animation", b.aliases("animation"), "anime")
	want(t, "b aliases of cat", b.aliases("cat"))
	want(t, "b global", b.global(), "animation", "dog")
}

func TestARemovalSweepsTheImagesOutsideTheGuard(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.implies("animation", "talkie")
	makeGlobal(t, a, all, false, "animation")
	pic := b.image("animation")
	if err := a.Tags.RemoveImplication(a.tag("animation"), a.tag("talkie")); err != nil {
		t.Fatal(err)
	}
	guarded := false
	ctx := &hookCtx{Context: context.Background(), hook: func(int) {
		if len(b.implied("animation")) == 0 && len(b.strings(`SELECT 'x' FROM global_tag_applying`)) > 0 {
			guarded = true
		}
	}}
	if _, err := Push(ctx, all); err != nil {
		t.Fatal(err)
	}
	if guarded {
		t.Error("the sweep ran while the gallery was guarded")
	}
	want(t, "b image", b.tagsOn(pic), "animation")
}

func TestAGlobalTagAliasedElsewhereLosesTheMark(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	makeGlobal(t, a, all, false, "kitty", "cat")
	if err := a.Tags.MergeTags(a.tag("kitty"), a.tag("cat")); err != nil {
		t.Fatal(err)
	}
	if skipped := push(t, all); len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	want(t, "b aliases", b.aliases("cat"), "kitty")
	want(t, "b marked aliases", b.strings(`SELECT name FROM tags WHERE is_alias = 1 AND is_global = 1`))
}

func TestAnAliasWithRulesOfItsOwnIsAMergeableConflict(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("anime", "animation")
	b.implies("anime", "japan")
	b.alias("animu", "anime")
	if err := b.Tags.SetTagNote(b.tag("anime"), "b's note", nil); err != nil {
		t.Fatal(err)
	}

	rep, _ := makeGlobal(t, a, all, false, "animation")
	if len(rep.Local) != 1 || !rep.Local[0].Mergeable ||
		rep.Local[0].Reason != "its alias anime is a tag with aliases, implications or a note of its own in b" {
		t.Fatalf("local = %+v, want the alias refused as a mergeable conflict", rep.Local)
	}
	want(t, "b global", b.global())
	want(t, "b keeps its tag", b.implied("anime"), "japan")

	makeGlobal(t, a, all, true, "animation")
	for _, g := range []*gallery{a, b} {
		want(t, g.Name+" aliases", g.aliases("animation"), "anime", "animu")
		want(t, g.Name+" implied", g.implied("animation"), "japan")
		want(t, g.Name+" global", g.global(), "animation", "japan")
	}
}

func TestAMergeBringsTheOtherSideBackToTheSource(t *testing.T) {
	a, b := open(t, "a"), open(t, "b")
	all := sides(a, b)
	a.alias("anime", "animation")
	b.image("anime")
	b.alias("animu", "anime")
	b.implies("anime", "japan")
	makeGlobal(t, a, all, true, "animation")
	for _, g := range []*gallery{a, b} {
		want(t, g.Name+" aliases", g.aliases("animation"), "anime", "animu")
		want(t, g.Name+" implied", g.implied("animation"), "japan")
		want(t, g.Name+" pending", g.pending())
	}
}

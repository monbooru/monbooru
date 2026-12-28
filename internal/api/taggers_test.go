package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/worker"
)

func TestListTaggers_AConfiguredTaggerWithNoModelDoesNotApply(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Paths.ModelPath = t.TempDir()
	env.cfg.Tagger.Taggers = []config.TaggerInstance{{Name: "gone", Enabled: true}}

	w := env.do("GET", "/api/v1/taggers")
	mustCode(t, w, http.StatusOK)
	var got []taggerResponse
	mustDecode(t, w, &got)
	if len(got) != 1 || got[0].Name != "gone" || !got[0].Enabled || got[0].Available || got[0].Applies || got[0].Reason == "" {
		t.Errorf("taggers = %+v, want one enabled, unavailable row with a reason", got)
	}
}

func TestListTaggers_KeepsTheOrderOfSettings(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Paths.ModelPath = t.TempDir()
	env.cfg.Tagger.Taggers = []config.TaggerInstance{{Name: "mine"}}
	w := taggertest.UsePool(t, map[string][]string{"animetimm-eva02": {"a"}, "pixai-v1": {"b"}, "wd-swinv2": {"c"}}, tagger.WorkerDef{Name: "NAS"})[0]
	f := w.Fake()
	f.Mu.Lock()
	for _, name := range []string{"wd-swinv2", "animetimm-eva02", "pixai-v1"} {
		f.Catalog = append(f.Catalog, worker.CatalogEntry{Name: name, Kind: worker.KindTagger})
	}
	f.Mu.Unlock()
	w.Refresh()

	rec := env.do("GET", "/api/v1/taggers")
	mustCode(t, rec, http.StatusOK)
	var got []taggerResponse
	mustDecode(t, rec, &got)
	var names []string
	for _, row := range got {
		names = append(names, row.Name)
	}
	if want := []string{"wd-swinv2", "animetimm-eva02", "pixai-v1", "mine"}; !slices.Equal(names, want) {
		t.Errorf("taggers = %v, want %v", names, want)
	}
}

func TestListTaggers_EmptyIsAnEmptyArray(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Paths.ModelPath = t.TempDir()

	w := env.do("GET", "/api/v1/taggers")
	mustCode(t, w, http.StatusOK)
	if body := w.Body.String(); body != "[]\n" && body != "[]" {
		t.Errorf("body = %q, want []", body)
	}
}

func TestListTaggers_UnknownGalleryIs400(t *testing.T) {
	wantCode(t, newTestEnv(t).do("GET", "/api/v1/taggers?gallery=nope"), http.StatusBadRequest)
}

func TestAutotagImage_NoTaggerIs503(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Paths.ModelPath = t.TempDir()
	id := env.createTestImage(t, "untaggable.png", 10, 10)

	for _, w := range []*httptest.ResponseRecorder{
		doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/autotag", id), nil),
		doJSON(env.mux, "POST", "/api/v1/images/autotag", fmt.Appendf(nil, `{"ids":[%d]}`, id)),
	} {
		mustCode(t, w, http.StatusServiceUnavailable)
		wantIn(t, w.Body.String(), `"code":"tagger_unavailable"`)
	}
	if env.handler.Jobs.Get() != nil {
		t.Error("a refused call started a job")
	}
}

func TestAutotagImages_RefusesBadIDsBeforeQueueing(t *testing.T) {
	env := newTestEnv(t)
	id := env.createTestImage(t, "real.png", 10, 10)

	for body, want := range map[string]int{
		`{"ids":[]}`: http.StatusBadRequest,
		`{"ids":[` + fmt.Sprint(id) + `,999999]}`: http.StatusNotFound,
		`not json`: http.StatusBadRequest,
	} {
		wantCode(t, doJSON(env.mux, "POST", "/api/v1/images/autotag", []byte(body)), want)
	}
	wantCode(t, doJSON(env.mux, "POST", "/api/v1/images/999999/autotag", nil), http.StatusNotFound)
	wantCode(t, doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/autotag", id), []byte(`{"tagger_name":`)), http.StatusBadRequest)
}

func TestTaggerRulesServeEveryMapping(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Paths.ModelPath = t.TempDir()
	env.cfg.Paths.DataPath = t.TempDir()
	env.cfg.Tagger.Taggers = []config.TaggerInstance{{Name: "wd-swinv2"}, {Name: "camie"}}
	if err := tagger.SaveDispatchOverlay(env.cfg.Paths.DataPath, "wd-swinv2", []worker.Mapping{
		{Source: "monochrome", Category: "meta"},
		{Source: "simple_background"},
		{Source: "jacket", Category: "general", Name: "jacket_set"},
		{Source: "explicit", Category: "general"},
		{Source: "nsfw", Category: "rating", Name: "explicit"},
		{Source: "cat_ears", Category: "kemono"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := tagger.SaveDispatchOverlay(env.cfg.Paths.DataPath, "camie", []worker.Mapping{{Source: "miku", Category: "character", Name: "hatsune_miku"}}); err != nil {
		t.Fatal(err)
	}

	w := env.do("GET", "/api/v1/tagger/rules")
	mustCode(t, w, http.StatusOK)
	var got loader.TaggerRules
	mustDecode(t, w, &got)
	want := []loader.TaggerRule{
		{Tagger: "wd-swinv2", Label: "cat_ears", Category: "kemono"},
		{Tagger: "wd-swinv2", Label: "explicit", Category: "general"},
		{Tagger: "wd-swinv2", Label: "jacket", Category: "general", Name: "jacket_set"},
		{Tagger: "wd-swinv2", Label: "monochrome", Category: "meta"},
		{Tagger: "wd-swinv2", Label: "nsfw", Category: "rating", Name: "explicit"},
		{Tagger: "wd-swinv2", Label: "simple_background"},
		{Tagger: "camie", Label: "miku", Category: "character", Name: "hatsune_miku"},
	}
	if !slices.Equal(got.Rules, want) {
		t.Errorf("rules = %+v\nwant %+v", got.Rules, want)
	}
}

func TestTaggerRulesAreAnEmptyListWithoutMappings(t *testing.T) {
	env := newTestEnv(t)
	env.cfg.Paths.ModelPath = t.TempDir()
	env.cfg.Paths.DataPath = t.TempDir()
	w := env.do("GET", "/api/v1/tagger/rules")
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), `"rules":[]`)
}

func TestTaggerRulesTakeAReadToken(t *testing.T) {
	wantCode(t, scopedRequest(t, []string{monwire.ScopeRead}, "GET", "/api/v1/tagger/rules", ""), http.StatusOK)
	w := scopedRequest(t, []string{monwire.ScopeWrite}, "GET", "/api/v1/tagger/rules", "")
	wantCode(t, w, http.StatusForbidden)
	wantIn(t, w.Body.String(), "insufficient_scope")
	req := httptest.NewRequest("GET", "/api/v1/tagger/rules", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	newTestEnv(t).mux.ServeHTTP(rec, req)
	wantCode(t, rec, http.StatusUnauthorized)
}

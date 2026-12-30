package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/worker"
)

func TestSettingsTaggerPost_SavesTheAcceptedFormAndRefusesABadProvider(t *testing.T) {
	srv := newTestServer(t)

	w := postForm(t, srv, "/settings/tagger", url.Values{
		"execution_provider":         {"cpu"},
		"parallel":                   {"3"},
		"idle_release_after_minutes": {"7"},
	})
	mustCode(t, w, http.StatusOK)
	cfg := srv.Conf.Current()
	if cfg.Tagger.ExecutionProvider != "cpu" {
		t.Errorf("execution_provider = %q, want cpu", cfg.Tagger.ExecutionProvider)
	}
	if cfg.Tagger.Parallel != 3 {
		t.Errorf("parallel = %d, want 3", cfg.Tagger.Parallel)
	}
	if cfg.Tagger.IdleReleaseAfterMinutes != 7 {
		t.Errorf("idle_release_after_minutes = %d, want 7", cfg.Tagger.IdleReleaseAfterMinutes)
	}
	toml, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, string(toml), "parallel = 3")

	w = postForm(t, srv, "/settings/tagger", url.Values{
		"execution_provider": {"quantum"},
		"parallel":           {"9"},
	})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "Invalid execution provider")
	if got := srv.Conf.Current().Tagger.Parallel; got != 3 {
		t.Errorf("parallel = %d, want the refused form to have changed nothing", got)
	}
}

func TestSettingsTaggerDeletePost_RemovesTheFolderAndTheEntry(t *testing.T) {
	srv, modelPath := newModelServer(t,
		config.TaggerInstance{Name: "wd-swinv2", Enabled: false},
		config.TaggerInstance{Name: "joytag", Enabled: false},
	)
	dir := filepath.Join(modelPath, "wd-swinv2")
	mustMkdirAll(t, filepath.Join(dir, "nested"), 0o755)
	mustWriteFile(t, filepath.Join(dir, "model.onnx"), []byte("weights"), 0o644)
	mustWriteFile(t, filepath.Join(dir, "nested", "tags.csv"), []byte("a,b"), 0o644)
	keep := filepath.Join(modelPath, "joytag")
	mustMkdirAll(t, keep, 0o755)

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "Tagger wd-swinv2 deleted from local.")
	wantIn(t, w.Header().Get("HX-Trigger"), `"settings-changed":{"blocks":["tagger","schedule-table","tagger-workers","plugin-rows"]}`)

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the model folder survived, stat err = %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("the delete took a neighbouring tagger's folder: %v", err)
	}
	names := taggerNames(srv)
	if len(names) != 1 || names[0] != "joytag" {
		t.Errorf("configured taggers = %v, want [joytag]", names)
	}
	toml, err := os.ReadFile(srv.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(toml), "wd-swinv2") {
		t.Error("the entry is still in the TOML")
	}
}

func TestSettingsTaggerMappingPost_RefusesANonLevelRatingTarget(t *testing.T) {
	srv, modelPath := newModelServer(t)
	mustMkdirAll(t, filepath.Join(modelPath, "camie"), 0o755)
	dispatch := tagger.OverlayPath(srv.dataPath(), "camie")
	rule := func(name string) *httptest.ResponseRecorder {
		return postForm(t, srv, "/settings/tagger/camie/mapping", url.Values{
			"rule_source": {"rating_safe"}, "rule_category": {"rating"}, "rule_name": {name},
		})
	}

	w := rule("safe")
	wantIn(t, w.Body.String(), "general, sensitive, questionable or explicit, not safe")
	if _, err := os.Stat(dispatch); !os.IsNotExist(err) {
		t.Errorf("the refused rule was saved: %v", err)
	}

	rule("general")
	saved, err := os.ReadFile(dispatch)
	if err != nil || !strings.Contains(string(saved), `"rating_safe"`) {
		t.Errorf("dispatch.json = %q (%v), want the level rule saved", saved, err)
	}
}

func TestSettingsTaggerMappingPost_RefusesOverABrokenDispatchFile(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"engrish"}})
	broken := `{"version":1,"rules":[{"source":"engrish","category":""},]}`
	dispatch := tagger.OverlayPath(srv.dataPath(), "wd-swinv2")
	mustWriteFile(t, dispatch, []byte(broken), 0o644)

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{
		"rule_source": {"monochrome"}, "rule_category": {"meta"},
	})
	wantIn(t, w.Body.String(), "Could not save dispatch.json:")
	if got, _ := os.ReadFile(dispatch); string(got) != broken {
		t.Errorf("dispatch.json = %q, want it untouched", got)
	}

	_, body := getBody(t, srv, "/settings/tagger/wd-swinv2/config")
	wantIn(t, body, "dispatch.json cannot be read")
}

func TestSettingsTaggerMappingPost_RefreshesTheExportAndTheRow(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"engrish", "monochrome"}})
	oob := func(body, id string) string {
		t.Helper()
		i := strings.Index(body, `id="`+id+`"`)
		if i < 0 {
			t.Fatalf("no %s in the reply:\n%s", id, body)
		}
		start := strings.LastIndex(body[:i], "<")
		tag := body[start : start+strings.Index(body[start:], ">")]
		wantIn(t, tag, `hx-swap-oob="true"`)
		return body[start:]
	}

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{
		"rule_source": {"monochrome"}, "rule_category": {"meta"},
	})
	body := w.Body.String()
	export := oob(body, "tc-export-wd-swinv2")
	wantIn(t, export, "dispatch.json - 1 rule, 1 change vs stock")
	wantNotIn(t, export, "Nothing to share yet")
	wantIn(t, export[strings.Index(export, `id="tc-export-json-wd-swinv2"`):], "monochrome")
	wantIn(t, oob(body, "tagger-config-summary-wd-swinv2"), ", 1 rule<")
	wantIn(t, oob(body, "tagger-reset-wd-swinv2"), ">Reset</button>")

	w = postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{
		"rule_source": {"monochrome"}, "rule_reset": {"1"},
	})
	body = w.Body.String()
	wantIn(t, oob(body, "tc-export-wd-swinv2"), "dispatch.json - 0 rules, 0 changes vs stock")
	wantIn(t, oob(body, "tc-export-wd-swinv2"), "Nothing to share yet.")
	wantNotIn(t, oob(body, "tagger-config-summary-wd-swinv2"), "rule")
	wantNotIn(t, oob(body, "tagger-reset-wd-swinv2"), "Reset")
}

func TestSettingsTaggerImportPost_AddsARuleSetToYours(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"engrish", "monochrome", "1girl"}})
	send := func(file string) string {
		return postForm(t, srv, "/settings/tagger/wd-swinv2/import", url.Values{"rule_set": {file}}).Body.String()
	}
	postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{"rule_source": {"monochrome"}, "rule_category": {"meta"}})

	body := send(`{"format": 1, "rules": [
		{"tagger": "wd-swinv2", "label": "engrish", "category": "general", "rename": "Engrish Text"},
		{"tagger": "wd-swinv2", "label": "1girl", "drop": true},
		{"tagger": "wd-swinv2", "label": "monochrome", "category": "medium"},
		{"tagger": "wd-swinv2", "label": "explicit", "category": "general"},
		{"tagger": "wd-swinv2", "label": "solo"},
		{"tagger": "wd-swinv2", "label": "bad", "category": "general", "rename": "a*b"},
		{"tagger": "camie-v2", "label": "solo", "drop": true},
		{"site": "danbooru", "tag": "solo", "drop": true}]}`)
	wantIn(t, body, "2 rules added. 1 skipped: you already have a rule for the label. 3 skipped: not a rule a set can hold.")
	want := []worker.Mapping{{Source: "1girl"}, {Source: "engrish", Category: "general", Name: "engrish_text"}, {Source: "monochrome", Category: "meta"}}
	if got := tagger.OverlayDispatchRules(srv.dataPath(), "wd-swinv2"); !slices.Equal(got, want) {
		t.Errorf("rules = %v, want %v", got, want)
	}

	for file, refusal := range map[string]string{
		"{":                         "Not a rule set&#39;s file: parse failed",
		`{"version": 1}`:            "Not a rule set&#39;s file: no rules in it.",
		`{"rules": [{"tag": "a"}]}`: "This set has no tagger rules.",
		`{"rules": [{"tagger": "joytag", "label": "a", "drop": true}]}`: "This set has no rules for wd-swinv2, only for joytag.",
	} {
		wantIn(t, send(file), refusal)
	}
	if got := tagger.OverlayDispatchRules(srv.dataPath(), "wd-swinv2"); !slices.Equal(got, want) {
		t.Errorf("rules after the refusals = %v, want %v", got, want)
	}
}

func TestTheConfigDialogOfAStockTaggerHasNothingToShare(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", ConfidenceThreshold: 0.35})
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"monochrome"}})
	_, body := getBody(t, srv, "/settings/tagger/wd-swinv2/config")
	wantIn(t, body, `<div class="dialog-panel tc-export" id="tc-export-wd-swinv2" hidden>`)
	wantIn(t, body, "Nothing to share yet.")
}

func TestTheConfigDialogCountsOneInTheSingular(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"monochrome"}})
	postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{"rule_source": {"monochrome"}, "rule_category": {"meta"}})
	_, body := getBody(t, srv, "/settings/tagger/wd-swinv2/config")
	wantIn(t, body, "1 label - ")
	wantIn(t, body, "dispatch.json - 1 rule, 1 change vs stock")
}

func TestSettingsShowsAMalformedTaggerFolderWithoutActions(t *testing.T) {
	srv, _ := newModelServer(t)
	w := taggertest.Use(t, map[string][]string{"wd-v1.4-moat": {"engrish"}})
	w.Fake().Mu.Lock()
	w.Fake().Models[0].Ready, w.Fake().Models[0].Reason = false, `model name "wd-v1.4-moat" must match [A-Za-z0-9_-]+`
	w.Fake().Mu.Unlock()
	w.Refresh()

	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, "folder name must match [A-Za-z0-9_-]&#43;; rename the folder")
	for _, action := range []string{"/settings/tagger/wd-v1.4-moat/", `id="tagger-config-wd-v1.4-moat"`} {
		wantNotIn(t, body, action)
	}
}

func taggerEnabled(srv *Server, name string) bool {
	for _, t := range srv.Conf.Current().Tagger.Taggers {
		if t.Name == name {
			return t.Enabled
		}
	}
	return false
}

func TestSettingsDisablesATaggerNoWorkerHolds(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true}, config.TaggerInstance{Name: "joytag", Enabled: true})
	taggertest.Use(t, map[string][]string{"joytag": {"solo"}})
	getBody(t, srv, "/settings")
	if taggerEnabled(srv, "wd-swinv2") || !taggerEnabled(srv, "joytag") {
		t.Error("want wd-swinv2, which no worker holds, disabled, and joytag kept")
	}
}

func TestSettingsListsAModelOfAnotherKindUnderItsWorkerAlone(t *testing.T) {
	srv, _ := newModelServer(t)
	w := taggertest.Use(t, map[string][]string{"joytag": {"solo"}})
	w.Fake().Mu.Lock()
	w.Fake().Models = append(w.Fake().Models,
		worker.Model{Name: "kindless", Digest: "d", Ready: true},
		worker.Model{Name: "realesrgan-x4", Kind: "upscaler", Digest: "d", Ready: true})
	w.Fake().Mu.Unlock()
	w.Refresh()
	_, body := getBody(t, srv, "/settings")
	if !taggerEnabled(srv, "joytag") || !taggerEnabled(srv, "kindless") {
		t.Errorf("taggers = %+v, want joytag and kindless enabled", srv.Conf.Current().Tagger.Taggers)
	}
	if slices.ContainsFunc(srv.Conf.Current().Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == "realesrgan-x4" }) {
		t.Error("the upscaler became a tagger")
	}
	wantIn(t, workerRowHTML(t, body, "fake"), "realesrgan-x4")
	wantNotIn(t, body, "/settings/tagger/realesrgan-x4/")
}

func TestSettingsDisablesNothingBeforeAWorkerHasAnswered(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	getBody(t, srv, "/settings")
	if !taggerEnabled(srv, "wd-swinv2") {
		t.Error("with no worker described yet the tagger was disabled")
	}
}

func TestSettingsEnablesWhatTheAskedWorkersHoldBeforeAPausedOneHasAnswered(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	taggertest.UsePool(t, map[string][]string{"fresh": {"red"}}, tagger.WorkerDef{Name: "nas"}, tagger.WorkerDef{Name: "laptop", Paused: true})
	getBody(t, srv, "/settings")
	if !taggerEnabled(srv, "fresh") || !taggerEnabled(srv, "wd-swinv2") {
		t.Errorf("taggers = %+v, want fresh enabled and wd-swinv2, which laptop may hold, kept", srv.Conf.Current().Tagger.Taggers)
	}
}

func TestSettingsAutoEnablesAndDisablesInOneVisit(t *testing.T) {
	srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	taggertest.Use(t, map[string][]string{"fresh": {"red"}})

	getBody(t, srv, "/settings")

	if taggerEnabled(srv, "wd-swinv2") || !taggerEnabled(srv, "fresh") {
		t.Errorf("taggers = %+v, want wd-swinv2 disabled and fresh enabled", srv.Conf.Current().Tagger.Taggers)
	}
	saved, err := config.File().Load(srv.ConfigPath, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk []string
	for _, ti := range saved.Tagger.Taggers {
		onDisk = append(onDisk, fmt.Sprintf("%s=%t", ti.Name, ti.Enabled))
	}
	if got := strings.Join(onDisk, " "); got != "wd-swinv2=false fresh=true" {
		t.Errorf("saved taggers = %q", got)
	}
}

func TestSettingsTaggerDeletePost_DeletesAnEnabledTaggersLastCopy(t *testing.T) {
	srv, modelPath := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
	dir := installTagger(t, modelPath, "wd-swinv2")
	if l := deleteLineOf(t, srv, "wd-swinv2", tagger.LocalWorker); l.Reason != "" || !l.Last {
		t.Fatalf("this machine's line reads %+v, want the last copy offered", l)
	}

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "Tagger wd-swinv2 deleted from local and turned off.")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder survived: %v", err)
	}
	if names := taggerNames(srv); len(names) != 0 {
		t.Errorf("configured taggers = %v, want the entry gone with the last copy", names)
	}
}

func TestSettingsTaggerDeletePost_WaitsForARunningJob(t *testing.T) {
	srv, modelPath := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2"})
	dir := installTagger(t, modelPath, "wd-swinv2")
	held, err := srv.Jobs.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	w := postForm(t, srv, "/settings/tagger/wd-swinv2/delete", url.Values{})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "A job is running")
	if _, err := os.Stat(filepath.Join(dir, "model.onnx")); err != nil {
		t.Errorf("the delete wiped the folder under a running job: %v", err)
	}
	if names := taggerNames(srv); len(names) != 1 {
		t.Errorf("configured taggers = %v, want the entry kept", names)
	}

	w = postForm(t, srv, "/settings/tagger", url.Values{"execution_provider": {"cuda"}})
	wantIn(t, w.Body.String(), "A job is running")
	if got := srv.executionProvider(); got != "cpu" {
		t.Errorf("provider = %q under a running job, want cpu kept", got)
	}
}

func TestSettingsTaggerPost_RestartsNoLocalWorkerUnderAJob(t *testing.T) {
	path, envFile := standIn(t)
	t.Setenv("PATH", filepath.Dir(path)+string(os.PathListSeparator)+os.Getenv("PATH"))
	srv := newTestServerWith(t, false, func(c *config.Config) { c.Tagger.LocalWorker = true })
	waitEnv(t, envFile, "MONWORKER_TOKEN=")
	before := srv.Peers.PID(localWorkerName)
	held, err := srv.Jobs.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	cfg := srv.Conf.Current()
	form := url.Values{
		"execution_provider":         {cfg.Tagger.ExecutionProvider},
		"parallel":                   {strconv.Itoa(cfg.Tagger.Parallel)},
		"cpu_threads":                {strconv.Itoa(cfg.Tagger.CPUThreads)},
		"idle_release_after_minutes": {strconv.Itoa(cfg.Tagger.IdleReleaseAfterMinutes + 1)},
	}
	w := postForm(t, srv, "/settings/tagger", form)
	wantIn(t, w.Body.String(), "A job is running")
	if got := srv.Conf.Current().Tagger.IdleReleaseAfterMinutes; got != cfg.Tagger.IdleReleaseAfterMinutes {
		t.Errorf("idle minutes = %d under a running job, want %d kept", got, cfg.Tagger.IdleReleaseAfterMinutes)
	}
	if after := srv.Peers.PID(localWorkerName); after != before {
		t.Errorf("the worker's pid is %d after, %d before: it restarted under a job", after, before)
	}

	form.Set("idle_release_after_minutes", strconv.Itoa(cfg.Tagger.IdleReleaseAfterMinutes))
	w = postForm(t, srv, "/settings/tagger", form)
	wantIn(t, w.Body.String(), "Saved.")
}

func taggerNames(srv *Server) []string {
	var out []string
	for _, t := range srv.Conf.Current().Tagger.Taggers {
		out = append(out, t.Name)
	}
	return out
}

func TestSettingsOffersWhatAWorkersCatalogLacks(t *testing.T) {
	srv, _ := newModelServer(t)
	w := taggertest.Use(t, nil)
	w.Fake().Mu.Lock()
	w.Fake().Catalog = []worker.CatalogEntry{{
		Name: "camie-v2", Description: "Anime tagger with artist/copyright recognition",
		Files:   []worker.CatalogFile{{URL: "https://example.invalid/camie-tagger-v2.onnx", Filename: "camie-tagger-v2.onnx"}},
		Command: "mkdir -p 'camie-v2' && \\\ncurl -L -o 'camie-v2/camie-tagger-v2.onnx' 'https://example.invalid/camie-tagger-v2.onnx'",
	}}
	w.Fake().Mu.Unlock()
	w.Refresh()

	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, `data-tagger-name="camie-v2"`)
	wantIn(t, body, "Anime tagger with artist/copyright recognition")
	wantIn(t, body, "camie-tagger-v2.onnx")

	w.Fake().Mu.Lock()
	w.Fake().Catalog[0].Command = ""
	w.Fake().Mu.Unlock()
	w.Refresh()
	_, body = getBody(t, srv, "/settings")
	wantNotIn(t, body, `data-tagger-name="camie-v2"`)
}

func TestATaggerRowSaysWhatItsFilesWeigh(t *testing.T) {
	srv, _ := newModelServer(t)
	w := taggertest.Use(t, nil)
	w.Fake().Mu.Lock()
	w.Fake().Catalog = []worker.CatalogEntry{{
		Name: "wd", Description: "Anime tagger",
		Files: []worker.CatalogFile{{URL: "https://example.invalid/m.onnx", Filename: "model.onnx", Size: 3 << 20}, {URL: "https://example.invalid/t.csv", Filename: "tags.csv", Size: 1 << 20}},
	}}
	w.Fake().Mu.Unlock()
	w.Refresh()
	_, body := getBody(t, srv, "/settings")
	wantIn(t, body, `Anime tagger · <span class="tagger-row-size">4.0 MiB</span>`)
}

func newModelServer(t *testing.T, taggers ...config.TaggerInstance) (*Server, string) {
	t.Helper()
	var modelPath string
	srv := newTestServerWith(t, false, func(c *config.Config) {
		modelPath = filepath.Join(t.TempDir(), "models")
		c.Paths.ModelPath = modelPath
		if len(taggers) > 0 {
			c.Tagger.Taggers = taggers
		}
	})
	return srv, modelPath
}

func installTagger(t *testing.T, modelPath, name string) string {
	t.Helper()
	dir := filepath.Join(modelPath, name)
	mustMkdirAll(t, dir, 0o755)
	mustWriteFile(t, filepath.Join(dir, "model.onnx"), []byte("weights"), 0o644)
	return dir
}

func TestSettingsTaggerJobsSavesThePreparationCount(t *testing.T) {
	srv := newTestServer(t)
	w := postForm(t, srv, "/settings/tagger/jobs", url.Values{"prepare_parallel": {"12"}})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Saved.") {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if got := srv.Conf.Current().Tagger.PrepareParallel; got != 12 {
		t.Errorf("prepare_parallel = %d, want 12", got)
	}
	w = postForm(t, srv, "/settings/tagger/jobs", url.Values{"prepare_parallel": {"-1"}})
	if !strings.Contains(w.Body.String(), "must be 0 or more") || srv.Conf.Current().Tagger.PrepareParallel != 12 {
		t.Errorf("a negative count was taken: %s, now %d", w.Body.String(), srv.Conf.Current().Tagger.PrepareParallel)
	}
}

func TestTheMappingsPanelNamesTheSetARuleComesFrom(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"engrish", "monochrome"}})
	tagger.SetRuleSource(func(name string) []tagger.SetMapping {
		return []tagger.SetMapping{{Set: "names", Mapping: worker.Mapping{Source: "monochrome", Category: "meta"}}}
	})
	t.Cleanup(func() { tagger.SetRuleSource(func(string) []tagger.SetMapping { return nil }) })
	_, body := getBody(t, srv, "/settings/tagger/wd-swinv2/labels?q=monochrome")
	wantIn(t, body, ">set names</span>")
	wantIn(t, body, "meta:monochrome")
	_, custom := getBody(t, srv, "/settings/tagger/wd-swinv2/labels?filter=customized")
	wantNotIn(t, custom, "monochrome")
	postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{"rule_source": {"monochrome"}, "rule_category": {"medium"}})
	_, body = getBody(t, srv, "/settings/tagger/wd-swinv2/labels?q=monochrome")
	wantIn(t, body, "status-custom")
	wantIn(t, body, "medium:monochrome")
}

func TestTheExportWritesYourMappingsAsARuleSetsLines(t *testing.T) {
	lines, text := taggerSetLines("wd-swinv2", []worker.Mapping{
		{Source: "monochrome", Category: "medium"},
		{Source: "safe", Category: "rating", Name: "general"},
		{Source: "sketch", Category: "meta", Name: "sketch_medium"},
		{Source: "watermark"},
	})
	want := `{"tagger": "wd-swinv2", "label": "monochrome", "category": "medium"},` + "\n" +
		`{"tagger": "wd-swinv2", "label": "sketch", "category": "meta", "rename": "sketch_medium"},` + "\n" +
		`{"tagger": "wd-swinv2", "label": "watermark", "drop": true}` + "\n"
	if text != want || len(lines) != 3 {
		t.Errorf("got %d lines:\n%s\nwant\n%s", len(lines), text, want)
	}
	var rules []loader.SetRule
	dec := json.NewDecoder(strings.NewReader("[" + text + "]"))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rules); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rules, []loader.SetRule{
		{Tagger: "wd-swinv2", Label: "monochrome", Category: "medium"},
		{Tagger: "wd-swinv2", Label: "sketch", Category: "meta", Rename: "sketch_medium"},
		{Tagger: "wd-swinv2", Label: "watermark", Drop: true},
	}) || slices.ContainsFunc(rules, func(r loader.SetRule) bool { return !r.TaggerShaped() }) {
		t.Errorf("read back as a rule set's rules: %+v", rules)
	}
	if lines, text := taggerSetLines("wd-swinv2", nil); lines != nil || text != "" {
		t.Error("no mapping still writes lines")
	}
}

func TestTheExportLeavesOutWhatASetMayNotHold(t *testing.T) {
	_, text := taggerSetLines("wd-swinv2", []worker.Mapping{
		{Source: "explicit"},
		{Source: "sketch", Category: "my_own_category"},
		{Source: "monochrome", Category: "medium"},
	})
	if text != `{"tagger": "wd-swinv2", "label": "monochrome", "category": "medium"}`+"\n" {
		t.Errorf("got\n%s", text)
	}
}

func TestTheMappingsPanelNamesTheSetWhoseRuleApplies(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"monochrome"}})
	tagger.SetRuleSource(func(string) []tagger.SetMapping {
		return []tagger.SetMapping{
			{Set: "first", Mapping: worker.Mapping{Source: "monochrome", Category: "not_in_this_gallery"}},
			{Set: "second", Mapping: worker.Mapping{Source: "monochrome", Category: "meta"}},
		}
	})
	t.Cleanup(func() { tagger.SetRuleSource(func(string) []tagger.SetMapping { return nil }) })
	_, body := getBody(t, srv, "/settings/tagger/wd-swinv2/labels?q=monochrome")
	wantIn(t, body, ">set second</span>")
	wantIn(t, body, "meta:monochrome")
}

func TestOnlyARemovedModelTurnsItsTaggerOff(t *testing.T) {
	for name, tc := range map[string]struct {
		local, folder, want bool
	}{
		"the local worker is off":                  {folder: true, want: true},
		"the local worker is off, the folder gone": {},
		"the local worker no longer lists it":      {local: true, folder: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, modelPath := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", Enabled: true})
			defs := []tagger.WorkerDef{{Name: "box"}}
			if tc.local {
				defs = append(defs, tagger.WorkerDef{Name: tagger.LocalWorker, Local: true})
			}
			taggertest.UsePool(t, map[string][]string{"joytag": {"1girl"}}, defs...)
			if tc.folder {
				installTagger(t, modelPath, "wd-swinv2")
			}
			mustGetBody(t, srv, "/settings")
			if got := taggerEnabled(srv, "wd-swinv2"); got != tc.want {
				t.Errorf("enabled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSettingsTaggerConfigPost_TakesTheMappingLeftOpen(t *testing.T) {
	for name, tc := range map[string]struct {
		rename, flash string
		rules         int
		threshold     float64
	}{
		"a rename":            {rename: "engrish_text", rules: 1, threshold: 0.6},
		"a rename it refuses": {rename: "bad*name", flash: "Invalid rename for label engrish", threshold: 0.35},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newModelServer(t, config.TaggerInstance{Name: "wd-swinv2", ConfidenceThreshold: 0.35})
			taggertest.Use(t, map[string][]string{"wd-swinv2": {"engrish"}})
			w := postForm(t, srv, "/settings/tagger/wd-swinv2/config", url.Values{
				"all": {"on"}, "global_threshold": {"0.6"},
				"rule_source": {"engrish"}, "rule_category": {"meta"}, "rule_name": {tc.rename},
			})
			wantIn(t, w.Body.String(), tc.flash)
			rules := tagger.OverlayDispatchRules(srv.dataPath(), "wd-swinv2")
			if len(rules) != tc.rules || tc.rules > 0 && rules[0] != (worker.Mapping{Source: "engrish", Category: "meta", Name: tc.rename}) {
				t.Errorf("rules = %+v", rules)
			}
			if got := srv.Conf.Current().Tagger.Taggers[0].ConfidenceThreshold; got != tc.threshold {
				t.Errorf("threshold = %v, want %v", got, tc.threshold)
			}
		})
	}
}

func TestThresholdsPutTheCategoriesTheTaggerNeverReachesLast(t *testing.T) {
	srv, _ := newModelServer(t)
	taggertest.Use(t, map[string][]string{"wd-swinv2": {"1girl"}})
	dialog := func() string { return mustGetBody(t, srv, "/settings/tagger/wd-swinv2/config") }
	used, unused, _ := strings.Cut(dialog(), "Not used by this tagger")
	for _, cat := range []string{"medium", "person", "species", "year"} {
		wantNotIn(t, used, `name="threshold_`+cat)
		wantIn(t, unused, `name="threshold_`+cat)
	}
	wantIn(t, used, `name="threshold_general"`)

	postForm(t, srv, "/settings/tagger/wd-swinv2/mapping", url.Values{"rule_source": {"1girl"}, "rule_category": {"person"}})
	used, _, _ = strings.Cut(dialog(), "Not used by this tagger")
	wantIn(t, used, `name="threshold_person"`)

	tagger.SetRuleSource(func(string) []tagger.SetMapping {
		return []tagger.SetMapping{{Set: "house", Mapping: worker.Mapping{Source: "1girl", Category: "species"}}}
	})
	t.Cleanup(func() { tagger.SetRuleSource(srv.taggerSetRules) })
	used, _, _ = strings.Cut(dialog(), "Not used by this tagger")
	wantIn(t, used, `name="threshold_species"`)

	w := taggertest.Use(t, map[string][]string{"wd-swinv2": {"1girl"}})
	w.Fake().Mu.Lock()
	l := w.Fake().Labels["wd-swinv2"]
	l.CategoryScheme, l.ETag = worker.SchemeSingleGeneral, `"other"`
	w.Fake().Labels["wd-swinv2"] = l
	w.Fake().Models[0].LabelsETag = l.ETag
	w.Fake().Mu.Unlock()
	w.Refresh()
	wantNotIn(t, dialog(), "Not used by this tagger")
}

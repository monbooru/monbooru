package web

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

func otherModelHTML(t *testing.T, srv *Server, model string) (row, dialog string) {
	t.Helper()
	_, page := getBody(t, srv, "/settings")
	_, table, ok := strings.Cut(page, `id="other-models"`)
	if !ok {
		t.Fatal("no Other models table")
	}
	_, row, _ = strings.Cut(table, "<strong>"+model+"</strong>")
	row, _, _ = strings.Cut(row, "</tr>")
	_, dialog, _ = strings.Cut(page, `id="model-delete-`+model+`"`)
	dialog, _, _ = strings.Cut(dialog, "</dialog>")
	return row, dialog
}

func TestAModelThatIsNoTaggerIsDeletedFromOneWorker(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	writable(t, ws...)
	_, page := getBody(t, srv, "/internal/workers")
	box := workerRowHTML(t, page, "box")
	wantIn(t, box, "wd, realesrgan-x4<")
	wantNotIn(t, box, "/models/")
	row, dialog := otherModelHTML(t, srv, x4)
	wantIn(t, row, ">installed<")
	wantIn(t, row, "box, attic")
	wantIn(t, row, `data-label="Used by">upscale<`)
	wantIn(t, dialog, `hx-post="/settings/workers/box/models/realesrgan-x4/remove"`)
	wantIn(t, dialog, `hx-confirm="Delete realesrgan-x4 from box?"`)
	wantIn(t, dialog, `data-confirm-danger="The upscale plugin uses it."`)

	w := postForm(t, srv, "/settings/workers/box/models/realesrgan-x4/remove", url.Values{})
	wantIn(t, w.Body.String(), "realesrgan-x4 deleted from box.")
	row, dialog = otherModelHTML(t, srv, x4)
	wantIn(t, row, `data-label="Workers">attic<`)
	wantNotIn(t, dialog, "/settings/workers/box/")
	if d := deleted(ws[0]); !slices.Equal(d, []string{x4}) || len(deleted(ws[1])) != 0 {
		t.Errorf("box removed %v, attic %v", d, deleted(ws[1]))
	}
}

func TestTheDeleteDialogSaysWhyAModelStays(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	remove := func(path string) string {
		t.Helper()
		return postForm(t, srv, "/settings/workers/"+path+"/remove", url.Values{}).Body.String()
	}
	_, dialog := otherModelHTML(t, srv, x4)
	wantIn(t, dialog, "read-only")
	wantNotIn(t, dialog, "/models/")

	writable(t, ws...)
	wantIn(t, remove("box/models/wd"), "box does not hold wd.")
	wantIn(t, remove("box/models/nope"), "box does not hold nope.")
	wantIn(t, remove("cellar/models/realesrgan-x4"), "No worker cellar.")
	up, err := tagger.CurrentPool().TakeUpscaler(x4, tagger.UpscaleAsk{})
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, remove(up.Worker+"/models/realesrgan-x4"), up.Worker+" runs realesrgan-x4 for a plugin now.")
	up.Release()
	for _, w := range ws {
		w.Fake().Mu.Lock()
		w.Fake().InUse = []string{x4}
		w.Fake().Mu.Unlock()
	}
	wantIn(t, remove("box/models/realesrgan-x4"), "Could not delete realesrgan-x4 from box: realesrgan-x4 is in use.")

	var defs []tagger.WorkerDef
	for _, v := range tagger.CurrentPool().Workers() {
		defs = append(defs, tagger.WorkerDef{Name: v.Name, URL: v.URL, Token: "tok", Paused: v.Name == "box", OnDemand: v.Name == "attic"})
	}
	tagger.CurrentPool().Set(defs)
	_, dialog = otherModelHTML(t, srv, x4)
	wantIn(t, dialog, `<span class="field-hint">paused</span>`)
	wantIn(t, dialog, `data-confirm-danger="attic starts first, which can take a few minutes. The upscale plugin uses it."`)
	wantIn(t, remove("box/models/realesrgan-x4"), "box is paused.")
	if d := append(deleted(ws[0]), deleted(ws[1])...); len(d) != 0 {
		t.Errorf("%v went", d)
	}
}

func TestAModelAPluginRunsShowsUntilAWorkerHoldsIt(t *testing.T) {
	stub := rulesStubAt(t, "v2.0.0", `{"category_kept":true,"sites":[]}`)
	srv, _ := selfManaged(t, "upscale", upscaleManifest)
	own := srv.Conf.Current().Auth.Tokens
	setTokens(srv, append(own, pairPeer(srv, "monloader")))
	editConfig(srv, func(c *config.Config) {
		c.Monloader.APIURL, c.Monloader.APIToken, c.Server.MonloaderURL = stub.URL, "tok", stub.URL
	})
	srv.ml.Refresh(t.Context())
	ws := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "box"}, tagger.WorkerDef{Name: "attic"})
	link := `href="` + stub.URL + `/registry?view=plugins"`

	row, dialog := otherModelHTML(t, srv, x4)
	wantIn(t, row, ">not installed<")
	wantIn(t, row, link)
	if strings.Contains(row, "Delete") || dialog != "" {
		t.Error("a model no worker holds can be deleted")
	}

	ws[0].AddUpscaler(x4, 4)
	writable(t, ws...)
	row, _ = otherModelHTML(t, srv, x4)
	wantIn(t, row, ">installed<")
	wantIn(t, row, link)
	ws[1].AddUpscaler(x4, 4)
	writable(t, ws...)
	row, _ = otherModelHTML(t, srv, x4)
	wantNotIn(t, row, link)

	if err := srv.WithConfig(func(c *config.Config) error { c.Plugins = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	row, _ = otherModelHTML(t, srv, x4)
	wantIn(t, row, `data-label="Used by"><span class="status-dim">-</span>`)
	taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "box"})
	wantNotIn(t, mustGetBody(t, srv, "/settings"), "other-models")
}

func TestTheModelsOfALocalWorkerTurnedOffReadSo(t *testing.T) {
	srv, _ := selfManaged(t, "upscale", upscaleManifest)
	editConfig(srv, func(c *config.Config) {
		c.Paths.ModelPath = t.TempDir()
		c.Tagger.Taggers = []config.TaggerInstance{{Name: "wd-swinv2", Enabled: true}}
	})
	taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "box"})
	installTagger(t, srv.Conf.Current().Paths.ModelPath, "wd-swinv2")
	installTagger(t, srv.Conf.Current().Paths.ModelPath, x4)
	const off = `title="the local worker is off">unavailable<`
	row, dialog := otherModelHTML(t, srv, x4)
	wantIn(t, row, off)
	wantIn(t, row, `data-label="Workers">local<`)
	wantIn(t, dialog, `<span class="field-hint">off</span>`)
	_, row, _ = strings.Cut(mustGetBody(t, srv, "/settings"), "<strong>wd-swinv2</strong>")
	row, _, _ = strings.Cut(row, "</tr>")
	wantIn(t, row, off)
}

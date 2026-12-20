package web

import (
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

func TestAWorkersRowRemovesAModelThatIsNoTagger(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	writable(t, ws...)
	_, page := getBody(t, srv, "/internal/workers")
	box := workerRowHTML(t, page, "box")
	wantIn(t, box, "other models: realesrgan-x4 (upscaler)")
	wantIn(t, box, `hx-post="/settings/workers/box/models/realesrgan-x4/remove"`)
	wantIn(t, box, `class="btn-sm btn-danger" hx-post="/settings/workers/box/models/realesrgan-x4/remove"`)
	wantIn(t, box, `hx-confirm="Delete realesrgan-x4 from box?" data-confirm-ok="Delete"`)
	wantIn(t, box, `data-confirm-danger="The upscale plugin uses it."`)

	w := postForm(t, srv, "/settings/workers/box/models/realesrgan-x4/remove", url.Values{})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "realesrgan-x4 removed from box.")
	wantNotIn(t, workerRowHTML(t, w.Body.String(), "box"), "realesrgan-x4")
	wantIn(t, workerRowHTML(t, w.Body.String(), "attic"), "realesrgan-x4")
	if d := deleted(ws[0]); !slices.Equal(d, []string{x4}) || len(deleted(ws[1])) != 0 {
		t.Errorf("box removed %v, attic %v", d, deleted(ws[1]))
	}
}

func TestAWorkersRowSaysWhyAModelStays(t *testing.T) {
	srv, ws := upscaleOff(t, "")
	remove := func(path string) string {
		t.Helper()
		return postForm(t, srv, "/settings/workers/"+path+"/remove", url.Values{}).Body.String()
	}
	_, page := getBody(t, srv, "/internal/workers")
	box := workerRowHTML(t, page, "box")
	wantIn(t, box, "read-only")
	wantNotIn(t, box, "/models/")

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
	wantIn(t, remove("box/models/realesrgan-x4"), "Could not remove realesrgan-x4 from box: realesrgan-x4 is in use.")

	var defs []tagger.WorkerDef
	for _, v := range tagger.CurrentPool().Workers() {
		defs = append(defs, tagger.WorkerDef{Name: v.Name, URL: v.URL, Token: "tok", Paused: v.Name == "box", OnDemand: v.Name == "attic"})
	}
	tagger.CurrentPool().Set(defs)
	_, page = getBody(t, srv, "/internal/workers")
	wantIn(t, workerRowHTML(t, page, "box"), "(upscaler), paused")
	wantIn(t, workerRowHTML(t, page, "attic"), `data-confirm-danger="attic starts first, which can take a few minutes. The upscale plugin uses it."`)
	wantIn(t, remove("box/models/realesrgan-x4"), "box is paused.")
	if d := append(deleted(ws[0]), deleted(ws[1])...); len(d) != 0 {
		t.Errorf("%v went", d)
	}
}

func TestAModelRemovedFromAWorkerRedrawsThePluginRows(t *testing.T) {
	srv, _ := selfManaged(t, "upscale", upscaleManifest)
	ws := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "box"})
	ws[0].AddUpscaler(x4, 4)
	writable(t, ws...)
	wantNotIn(t, mustGetBody(t, srv, "/settings"), "on no worker")
	body := postForm(t, srv, "/settings/workers/box/models/realesrgan-x4/remove", url.Values{}).Body.String()
	wantIn(t, body, `<div id="plugin-rows" hx-swap-oob="true">`)
	wantIn(t, body, "runs realesrgan-x4, on no worker")
}

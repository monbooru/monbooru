package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/plugins/plugintest"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/manifest"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
)

const x4 = "realesrgan-x4"

const upscaleManifest = `{"contract":2,"grants":["infer"],"models":["realesrgan-x4"]}`

func selfManaged(t *testing.T, name, approved string) (*Server, string) {
	t.Helper()
	tok, secret := apitoken.New(name, nil)
	tok.Paired, tok.Class = name, apitoken.ClassPluginPaired
	srv := newTestServerWith(t, false, func(c *config.Config) {
		c.Plugins = []config.PluginConfig{{Name: name, Contract: 2, Manifest: approved}}
		c.Auth.Tokens = apitoken.List{tok}
	})
	return srv, "Bearer " + secret
}

func inferServer(t *testing.T) (*Server, string, *taggertest.Worker) {
	t.Helper()
	srv, bearer := selfManaged(t, "upscale", upscaleManifest)
	w := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
	w.AddUpscaler(x4, 4)
	return srv, bearer, w
}

func imageOf(t *testing.T, srv *Server, name string, w, h int) int64 {
	t.Helper()
	cx := srv.active()
	path := filepath.Join(cx.GalleryPath, name)
	mustWriteFile(t, path, tinyPNG(t, w, h, color.RGBA{uint8(w), uint8(h), 9, 255}), 0o644)
	img, _ := mustIngest(t, cx.DB, cx.GalleryPath, cx.ThumbnailsPath, path, "")
	return img.ID
}

func askInfer(srv *Server, bearer, model string, id int64) *httptest.ResponseRecorder {
	return send(srv, "POST", "/api/v1/infer", bearer, fmt.Appendf(nil, `{"model":%q,"image_id":%d}`, model, id))
}

func sendInferFile(t *testing.T, srv *Server, bearer, model string, data io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", model)
	part, _ := mw.CreateFormFile("file", "a.png")
	if _, err := io.Copy(part, data); err != nil {
		t.Fatal(err)
	}
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/api/v1/infer", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", bearer)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	return w
}

func jobOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	mustCode(t, w, http.StatusAccepted)
	var ans struct{ Job string }
	if err := json.Unmarshal(w.Body.Bytes(), &ans); err != nil || ans.Job == "" {
		t.Fatalf("answer = %s", w.Body.String())
	}
	return "/api/v1/infer/" + ans.Job
}

func waitInfer(t *testing.T, srv *Server, bearer, job string) worker.UpscaleProgress {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		w := send(srv, "GET", job, bearer, nil)
		mustCode(t, w, http.StatusOK)
		var at worker.UpscaleProgress
		if err := json.Unmarshal(w.Body.Bytes(), &at); err != nil {
			t.Fatal(err)
		}
		if at.Error != "" || at.Done == at.Total {
			return at
		}
	}
	t.Fatal("the job never ended")
	return worker.UpscaleProgress{}
}

func TestAnInferAnswersTheUpscaledImage(t *testing.T) {
	srv, bearer, _ := inferServer(t)
	for name, job := range map[string]string{
		"an image of the gallery": jobOf(t, askInfer(srv, bearer, x4, imageOf(t, srv, "a.png", 12, 7))),
		"a file of the plugin's":  jobOf(t, sendInferFile(t, srv, bearer, x4, bytes.NewReader(tinyPNG(t, 12, 7, color.RGBA{1, 2, 3, 255})))),
	} {
		t.Run(name, func(t *testing.T) {
			if at := waitInfer(t, srv, bearer, job); at.Error != "" {
				t.Fatal(at.Error)
			}
			w := send(srv, "GET", job+"/result", bearer, nil)
			mustCode(t, w, http.StatusOK)
			if cfg, err := png.DecodeConfig(w.Body); err != nil || cfg.Width != 48 || cfg.Height != 28 || w.Header().Get("Content-Type") != "image/png" {
				t.Errorf("result %dx%d %v, %s", cfg.Width, cfg.Height, err, w.Header().Get("Content-Type"))
			}
			mustCode(t, send(srv, "DELETE", job, bearer, nil), http.StatusNoContent)
			refusedWith(t, send(srv, "GET", job, bearer, nil), http.StatusNotFound, "job_gone")
			refusedWith(t, send(srv, "GET", job+"/result", bearer, nil), http.StatusNotFound, "job_gone")
			refusedWith(t, send(srv, "DELETE", job, bearer, nil), http.StatusNotFound, "job_gone")
		})
	}
}

func TestAModelPutOnAWorkerSinceTheRefreshIsNotReadyRatherThanMissing(t *testing.T) {
	srv, bearer := selfManaged(t, "upscale", upscaleManifest)
	w := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
	f := w.Fake()
	f.Mu.Lock()
	f.Info.Tasks = []string{worker.TaskTag, worker.TaskUpscale}
	f.Mu.Unlock()
	w.Refresh()
	f.Mu.Lock()
	f.Models = append(f.Models, worker.Model{Name: x4, Kind: worker.KindUpscaler, Scale: 4, Reason: "reading the weights"})
	f.Mu.Unlock()
	refusedWith(t, askInfer(srv, bearer, x4, imageOf(t, srv, "a.png", 4, 4)), http.StatusConflict, "not_ready")
}

func TestLineArtOnNothingIsUpscaledOnWhite(t *testing.T) {
	srv, bearer, _ := inferServer(t)
	art := image.NewNRGBA(image.Rect(0, 0, 3, 1))
	art.SetNRGBA(1, 0, color.NRGBA{A: 255})
	var file bytes.Buffer
	if err := png.Encode(&file, art); err != nil {
		t.Fatal(err)
	}
	job := jobOf(t, sendInferFile(t, srv, bearer, x4, &file))
	if at := waitInfer(t, srv, bearer, job); at.Error != "" {
		t.Fatal(at.Error)
	}
	img, err := png.Decode(send(srv, "GET", job+"/result", bearer, nil).Body)
	if err != nil {
		t.Fatal(err)
	}
	for x, want := range []uint8{255, 0, 255} {
		if got := color.GrayModel.Convert(img.At(4*x, 0)).(color.Gray).Y; got != want {
			t.Errorf("at %d: %d, want %d", x, got, want)
		}
	}
}

func TestInferIsForTheApprovedModelsOfAPluginWithTheGrant(t *testing.T) {
	srv, bearer, _ := inferServer(t)
	id := imageOf(t, srv, "a.png", 4, 4)
	refusedWith(t, askInfer(srv, bearer, "other-x4", id), http.StatusForbidden, "model_not_approved")
	refusedWith(t, askInfer(srv, "Bearer no", x4, id), http.StatusUnauthorized, "unauthorized")
	_, hand := func() (apitoken.Token, string) {
		made, secret := apitoken.New("made", config.AllScopes)
		srv.cfgMu.Lock()
		srv.cfg.Auth.Tokens = append(srv.cfg.Auth.Tokens, made)
		srv.cfgMu.Unlock()
		return made, "Bearer " + secret
	}()
	refusedWith(t, askInfer(srv, hand, x4, id), http.StatusForbidden, "no_plugin")

	srv, bearer = selfManaged(t, "quality", `{"contract":2,"grants":["read","write","delete"]}`)
	refusedWith(t, askInfer(srv, bearer, x4, 1), http.StatusForbidden, "insufficient_scope")
	refusedWith(t, send(srv, "GET", "/api/v1/infer/x", bearer, nil), http.StatusForbidden, "insufficient_scope")
}

func TestAnInferThatCannotBeTakenSaysWhy(t *testing.T) {
	srv, bearer, w := inferServer(t)
	ok, wide := imageOf(t, srv, "a.png", 4, 4), imageOf(t, srv, "wide.png", 2049, 2)
	post := func(body string) *httptest.ResponseRecorder {
		return send(srv, "POST", "/api/v1/infer", bearer, []byte(body))
	}
	refusedWith(t, post(`{"model":"realesrgan-x4"}`), http.StatusBadRequest, "invalid_request")
	refusedWith(t, post(`{`), http.StatusBadRequest, "invalid_request")
	refusedWith(t, askInfer(srv, bearer, x4, 999), http.StatusNotFound, "not_found")
	refusedWith(t, send(srv, "POST", "/api/v1/infer?gallery=none", bearer, fmt.Appendf(nil, `{"model":%q,"image_id":%d}`, x4, ok)), http.StatusBadRequest, "invalid_gallery")
	large := askInfer(srv, bearer, x4, wide)
	refusedWith(t, large, http.StatusRequestEntityTooLarge, "too_large")
	wantIn(t, large.Body.String(), `"error":"the picture is 2049x2, and 4x takes 2048 px a side at most"`)
	refusedWith(t, sendInferFile(t, srv, bearer, x4, strings.NewReader("PK\x03\x04 a zip")), http.StatusUnsupportedMediaType, "unsupported_type")
	refusedWith(t, sendInferFile(t, srv, bearer, x4, strings.NewReader("text")), http.StatusUnsupportedMediaType, "unsupported_type")
	refusedWith(t, sendInferFile(t, srv, bearer, x4, strings.NewReader("\x89PNG\r\n\x1a\n cut")), http.StatusUnprocessableEntity, "unreadable_picture")
	if n := len(w.Upscales()); n != 0 {
		t.Errorf("the worker was called %d times", n)
	}
	f := w.Fake()
	f.Mu.Lock()
	f.Models, f.Info.Tasks = f.Models[:1], []string{"tag"}
	f.Mu.Unlock()
	w.Refresh()
	old := askInfer(srv, bearer, x4, ok)
	refusedWith(t, old, http.StatusConflict, "worker_too_old")
	wantIn(t, old.Body.String(), "NAS needs monworker v1.1.0")
}

func TestAFileOver64MiBIsRefused(t *testing.T) {
	srv, bearer, _ := inferServer(t)
	refusedWith(t, sendInferFile(t, srv, bearer, x4, io.LimitReader(zeros{}, maxInferFile+1)), http.StatusRequestEntityTooLarge, "file_too_large")
	refusedWith(t, sendInferFile(t, srv, bearer, x4, io.LimitReader(zeros{}, maxInferFile+2<<20)), http.StatusRequestEntityTooLarge, "file_too_large")
	refusedWith(t, sendInferFile(t, srv, bearer, x4, io.LimitReader(zeros{}, maxInferFile)), http.StatusUnsupportedMediaType, "unsupported_type")
}

func TestANinthInferWaitingIsRefused(t *testing.T) {
	srv, bearer, w := inferServer(t)
	w.Hold(true)
	id := imageOf(t, srv, "a.png", 4, 4)
	var jobs []string
	for range 9 {
		jobs = append(jobs, jobOf(t, askInfer(srv, bearer, x4, id)))
	}
	refusedWith(t, askInfer(srv, bearer, x4, id), http.StatusTooManyRequests, "too_many_jobs")
	refusedWith(t, send(srv, "GET", jobs[8]+"/result", bearer, nil), http.StatusConflict, "not_done")
	mustCode(t, send(srv, "DELETE", jobs[8], bearer, nil), http.StatusNoContent)
	jobOf(t, askInfer(srv, bearer, x4, id))
}

func TestTheFramesOfAKilledMonbooruGoAtTheNextStart(t *testing.T) {
	srv, bearer, w := inferServer(t)
	w.Hold(true)
	t.Setenv("TMPDIR", t.TempDir())
	jobOf(t, askInfer(srv, bearer, x4, imageOf(t, srv, "a.png", 4, 4)))
	frames := srv.inferDir()
	left, err := os.ReadDir(frames)
	if err != nil || len(left) != 1 || filepath.Dir(frames) != srv.dataPath() {
		t.Fatalf("%s holds %v, %v, want the frame waiting in a folder of the data path", frames, left, err)
	}
	if loose, _ := os.ReadDir(os.TempDir()); len(loose) != 0 {
		t.Errorf("in the temp folder: %v", loose)
	}
	newTestServerWith(t, false, func(c *config.Config) { c.Paths.DataPath = srv.dataPath() })
	if left, _ := os.ReadDir(frames); len(left) != 0 {
		t.Errorf("after a start: %v", left)
	}
}

func TestAnAsleepWorkerWakesForAPluginWhoseRowNamesIt(t *testing.T) {
	srv, bearer, _ := inferServer(t)
	id := imageOf(t, srv, "a.png", 4, 4)
	p := tagger.CurrentPool()
	p.Set([]tagger.WorkerDef{{Name: "NAS", URL: p.Workers()[0].URL, Token: "tok", OnDemand: true}})
	refusedWith(t, askInfer(srv, bearer, x4, id), http.StatusConflict, "worker_asleep")

	page := do(srv, "GET", "/settings").Body.String()
	wantIn(t, page, `Any worker <span class="field-hint">except on demand</span>`)
	wantIn(t, page, `value="NAS" disabled> <span class="pm-worker">NAS</span> <span class="field-hint">2 at once, on demand</span>`)
	mustCode(t, postForm(t, srv, "/settings/plugins/upscale/workers", url.Values{"mode": {"named"}, "worker": {"NAS", "gone"}}), http.StatusOK)
	if p, _ := srv.plugin("upscale"); !slices.Equal(p.Workers, []string{"NAS"}) {
		t.Errorf("workers = %v", p.Workers)
	}
	if at := waitInfer(t, srv, bearer, jobOf(t, askInfer(srv, bearer, x4, id))); at.Error != "" {
		t.Errorf("once named: %s", at.Error)
	}
	w := postForm(t, srv, "/settings/plugins/upscale/workers", url.Values{"mode": {"named"}})
	wantIn(t, w.Body.String(), "Tick a worker.")
	if p, _ := srv.plugin("upscale"); !slices.Equal(p.Workers, []string{"NAS"}) || w.Header().Get("HX-Reswap") != "none" {
		t.Errorf("none ticked: workers = %v, reswap %q", p.Workers, w.Header().Get("HX-Reswap"))
	}
	mustCode(t, postForm(t, srv, "/settings/plugins/upscale/workers", url.Values{"mode": {"any"}, "worker": {"NAS"}}), http.StatusOK)
	if p, _ := srv.plugin("upscale"); p.Workers != nil {
		t.Errorf("any worker = %v", p.Workers)
	}
	refusedWith(t, askInfer(srv, bearer, x4, id), http.StatusConflict, "worker_asleep")

	srv, _ = selfManaged(t, "quality", `{"contract":2,"grants":["read"]}`)
	wantNotIn(t, do(srv, "GET", "/settings").Body.String(), "These workers")
	postForm(t, srv, "/settings/plugins/quality/workers", url.Values{"mode": {"named"}, "worker": {"NAS"}})
	if p, _ := srv.plugin("quality"); p.Workers != nil {
		t.Error("named workers for a plugin without the grant")
	}
}

func TestWhatEndsAPluginEndsItsInfers(t *testing.T) {
	const toml = "contract = 2\ngrants = [\"read\", \"infer\"]\nmodels = [\"realesrgan-x4\"]\n"
	for name, end := range map[string]string{"Disable": "stop", "Restart": "restart"} {
		t.Run(name, func(t *testing.T) {
			srv := pluginServer(t)
			w := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
			w.AddUpscaler(x4, 4)
			w.Hold(true)
			folder := plugintest.Write(t, srv.pluginsDir(), "upscale", toml)
			mustCode(t, enable(t, srv, "upscale"), http.StatusOK)
			bearer := "Bearer " + plugintest.WaitRun(t, folder, 1).Env["MONBOORU_TOKEN"]
			id := imageOf(t, srv, "a.png", 4, 4)
			jobOf(t, askInfer(srv, bearer, x4, id))
			jobOf(t, askInfer(srv, bearer, x4, id))
			wait := func(n int) {
				t.Helper()
				for deadline := time.Now().Add(10 * time.Second); len(w.Upscales()) != n; time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%d upscales on the worker, want %d", len(w.Upscales()), n)
					}
				}
			}
			wait(1)
			mustCode(t, postForm(t, srv, "/settings/plugins/upscale/"+end, url.Values{}), http.StatusOK)
			wait(0)
			mustCode(t, askInfer(srv, bearer, x4, id), http.StatusUnauthorized)
		})
	}

	srv, bearer, w := inferServer(t)
	w.Hold(true)
	job := jobOf(t, askInfer(srv, bearer, x4, imageOf(t, srv, "a.png", 4, 4)))
	mustCode(t, sendForm(t, srv, "DELETE", "/settings/auth/tokens/"+srv.cfgSnapshot().Auth.Tokens[0].ID, url.Values{}), http.StatusOK)
	if _, err := srv.infers.Progress("any", strings.TrimPrefix(job, "/api/v1/infer/")); err == nil {
		t.Error("a revoked token's job stays")
	}
	for deadline := time.Now().Add(10 * time.Second); len(w.Upscales()) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a revoked token's job stays on the worker")
		}
	}
}

func TestAWithdrawnPluginRunsNoModel(t *testing.T) {
	srv, bearer, w := inferServer(t)
	_, priv := useTestKey(t, srv)
	id := imageOf(t, srv, "a.png", 4, 4)
	var b manifest.Bundle
	if err := json.Unmarshal(signedBundle(t, priv, signedAt, nil, manifest.Withdrawn{Kind: "plugins", Name: "other"}, manifest.Withdrawn{Kind: "taggers", Name: "upscale"}), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.signed.Accept(b); err != nil {
		t.Fatal(err)
	}
	w.Hold(true)
	mustCode(t, askInfer(srv, bearer, x4, id), http.StatusAccepted)
	for deadline := time.Now().Add(10 * time.Second); len(w.Upscales()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the withdrawal of another name stops it")
		}
	}
	if err := json.Unmarshal(signedBundle(t, priv, signedAt, nil, manifest.Withdrawn{Kind: "plugins", Name: "upscale"}), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.signed.Accept(b); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, askInfer(srv, bearer, x4, id), http.StatusConflict, "withdrawn")
	if len(w.Upscales()) != 1 {
		t.Error("the worker was called")
	}
	for _, m := range srv.installWorkers()[0].Models {
		if m.Reason != "" {
			t.Errorf("%s reason = %q", m.Name, m.Reason)
		}
	}
}

func TestAWorkerThatUpscalesSaysSo(t *testing.T) {
	srv, _, _ := inferServer(t)
	up, err := tagger.CurrentPool().TakeUpscaler(x4, tagger.UpscaleAsk{})
	if err != nil {
		t.Fatal(err)
	}
	defer up.Release()
	body := do(srv, "GET", "/internal/workers").Body.String()
	wantIn(t, body, ">upscaling</td>")
	wantIn(t, workerRowHTML(t, body, "NAS"), "realesrgan-x4")
}

func TestAPluginWhoseModelNoWorkerHoldsSaysSoOnItsRow(t *testing.T) {
	srv, _ := selfManaged(t, "upscale", upscaleManifest)
	w := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "NAS"})[0]
	const line = "runs realesrgan-x4, on no worker"
	if row := rowOf(t, srv, "upscale"); !slices.Equal(row.V2.Unheld, []unheldModel{{Name: x4}}) {
		t.Errorf("unheld = %v", row.V2.Unheld)
	}
	wantIn(t, mustGetBody(t, srv, "/settings"), line)
	w.AddUpscaler(x4, 4)
	if row := rowOf(t, srv, "upscale"); len(row.V2.Unheld) != 0 {
		t.Errorf("unheld once NAS holds it = %v", row.V2.Unheld)
	}
	wantNotIn(t, mustGetBody(t, srv, "/settings"), line)
}

func TestAPluginKeptToWorkersWithoutItsModelSaysSoOnItsRow(t *testing.T) {
	srv, _ := selfManaged(t, "upscale", upscaleManifest)
	ws := taggertest.UsePool(t, map[string][]string{"wd": {"smile"}}, tagger.WorkerDef{Name: "NAS"}, tagger.WorkerDef{Name: "GPU"})
	ws[0].AddUpscaler(x4, 4)
	if row := rowOf(t, srv, "upscale"); len(row.V2.Unheld) != 0 {
		t.Errorf("unheld on any worker = %v", row.V2.Unheld)
	}
	mustCode(t, postForm(t, srv, "/settings/plugins/upscale/workers", url.Values{"mode": {"named"}, "worker": {"GPU"}}), http.StatusOK)
	const line = "realesrgan-x4 is on NAS, which this plugin does not use: pick it under workers below"
	if row := rowOf(t, srv, "upscale"); !slices.Equal(row.V2.Unheld, []unheldModel{{Name: x4, Elsewhere: "NAS"}}) {
		t.Errorf("unheld on GPU = %v", row.V2.Unheld)
	}
	body := mustGetBody(t, srv, "/settings")
	wantIn(t, body, line)
	wantNotIn(t, body, "on no worker")
	wantNotIn(t, body, "install it from")
	ws[1].AddUpscaler(x4, 4)
	wantNotIn(t, mustGetBody(t, srv, "/settings"), line)
}

package tagger

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monwire/worker"
	"github.com/monbooru/monwire/worker/workertest"
)

const x4 = "realesrgan-x4"

func upscalerFake(t *testing.T) *workertest.Fake {
	f := newFake(t, wd())
	f.Info.Tasks = []string{worker.TaskTag, worker.TaskUpscale}
	f.Models = append(f.Models, worker.Model{Name: x4, Kind: worker.KindUpscaler, Scale: 4, Digest: "d", Input: worker.Input{Size: 576, Fill: white}, Ready: true})
	return f
}

func TestWhyNoWorkerRunsAnUpscaler(t *testing.T) {
	for _, tc := range []struct {
		name   string
		set    func(f *workertest.Fake, d *WorkerDef)
		then   func(p *Pool)
		code   string
		reason string
	}{
		{"none holds it", func(f *workertest.Fake, _ *WorkerDef) { f.Models = f.Models[:1] }, nil, CodeNoModel, "no worker holds realesrgan-x4: install it in monloader's Registry"},
		{"an older monworker", func(f *workertest.Fake, _ *WorkerDef) { f.Models, f.Info.Tasks = f.Models[:1], []string{"tag"} }, nil, CodeWorkerTooOld, "NAS needs monworker v1.1.0 to run realesrgan-x4"},
		{"a tagger of that name", func(f *workertest.Fake, _ *WorkerDef) { f.Models[1].Kind = worker.KindTagger }, nil, CodeNoModel, "no worker holds realesrgan-x4: install it in monloader's Registry"},
		{"paused", func(*workertest.Fake, *WorkerDef) {}, func(p *Pool) {
			d := p.workers[0].def
			d.Paused = true
			p.Set([]WorkerDef{d})
		}, CodeWorkerPaused, "NAS is paused"},
		{"on demand", func(*workertest.Fake, *WorkerDef) {}, func(p *Pool) {
			d := p.workers[0].def
			d.OnDemand = true
			p.Set([]WorkerDef{d})
		}, CodeWorkerAsleep, "NAS starts on demand, and the plugin's row does not name it"},
		{"down", func(*workertest.Fake, *WorkerDef) {}, func(p *Pool) { p.markDown(p.workers[0], errors.New("x")) }, CodeWorkerOffline, "NAS does not answer"},
		{"failing", func(*workertest.Fake, *WorkerDef) {}, func(p *Pool) { p.SetFailing("NAS", x4, "no memory") }, worker.CodeNotReady, "realesrgan-x4 failed its check on NAS: no memory"},
		{"not read yet", func(f *workertest.Fake, _ *WorkerDef) {
			f.Models[1].Ready, f.Models[1].Reason = false, "reading the weights"
		}, nil, worker.CodeNotReady, "realesrgan-x4 is not ready on NAS: reading the weights"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := upscalerFake(t)
			d := WorkerDef{Name: "NAS", Token: "tok"}
			tc.set(f, &d)
			d.URL = serve(t, f)
			p := usePool(t, "", d)
			if tc.then != nil {
				tc.then(p)
			}
			_, err := p.Upscaler(x4, nil)
			var u *Unavailable
			if !errors.As(err, &u) || u.Code != tc.code || u.Reason != tc.reason {
				t.Errorf("err = %#v, want %s %q", err, tc.code, tc.reason)
			}
		})
	}
	var u *Unavailable
	if _, err := NewPool("").Upscaler(x4, []string{"NAS"}); !errors.As(err, &u) || u.Reason != "there is no worker to run realesrgan-x4" {
		t.Errorf("no worker: %v", err)
	}
}

func TestAnUpscaleGoesToAStandingWorkerBeforeOneToWake(t *testing.T) {
	url := serve(t, upscalerFake(t))
	p := usePool(t, "", WorkerDef{Name: "cloud", URL: url, Token: "tok"}, WorkerDef{Name: "box", URL: url, Token: "tok"})
	p.Set([]WorkerDef{{Name: "cloud", URL: url, Token: "tok", OnDemand: true}, {Name: "box", URL: url, Token: "tok"}})
	p.Refresh(context.Background())
	both := UpscaleAsk{Workers: []string{"cloud", "box"}}
	up, err := p.TakeUpscaler(x4, both)
	if err != nil || up.Worker != "box" || up.OnDemand {
		t.Fatalf("took %+v, %v", up, err)
	}
	if !p.Upscales("box", x4) || p.Upscales("cloud", x4) {
		t.Error("the worker that upscales is not the one in use")
	}
	if v := p.Workers()[1]; !v.InUse || !v.Upscaling {
		t.Errorf("view = %+v", v)
	}
	up.Release()
	if p.Upscales("box", x4) || p.Workers()[1].InUse {
		t.Error("still in use once released")
	}
	p.markDown(p.workers[1], errors.New("x"))
	if up, err := p.TakeUpscaler(x4, both); err != nil || up.Worker != "cloud" || !up.OnDemand {
		t.Errorf("with the standing one down: %+v, %v", up, err)
	}
}

func TestAnyWorkerSkipsOneOnDemand(t *testing.T) {
	url := serve(t, upscalerFake(t))
	p := usePool(t, "", WorkerDef{Name: "cloud", URL: url, Token: "tok"}, WorkerDef{Name: "box", URL: url, Token: "tok"})
	p.Set([]WorkerDef{{Name: "cloud", URL: url, Token: "tok", OnDemand: true}, {Name: "box", URL: url, Token: "tok"}})
	p.Refresh(context.Background())
	if up, err := p.TakeUpscaler(x4, UpscaleAsk{}); err != nil || up.Worker != "box" {
		t.Fatalf("took %+v, %v", up, err)
	}
	p.markDown(p.workers[1], errors.New("x"))
	var u *Unavailable
	if up, err := p.TakeUpscaler(x4, UpscaleAsk{Interactive: true}); !errors.As(err, &u) || u.Code != CodeWorkerAsleep {
		t.Errorf("with the standing one down: %+v, %v", up, err)
	}
}

func TestAListedOnDemandWorkerIsTaken(t *testing.T) {
	url := serve(t, upscalerFake(t))
	p := usePool(t, "", WorkerDef{Name: "cloud", URL: url, Token: "tok"}, WorkerDef{Name: "box", URL: url, Token: "tok"})
	p.Set([]WorkerDef{{Name: "cloud", URL: url, Token: "tok", OnDemand: true}, {Name: "box", URL: url, Token: "tok"}})
	p.Refresh(context.Background())
	if up, err := p.TakeUpscaler(x4, UpscaleAsk{Workers: []string{"cloud"}}); err != nil || up.Worker != "cloud" || !up.OnDemand {
		t.Errorf("took %+v, %v", up, err)
	}
}

func TestARunKeptToItsWorkersGoesToNoOther(t *testing.T) {
	url := serve(t, upscalerFake(t))
	p := usePool(t, "", WorkerDef{Name: "NAS", URL: url, Token: "tok"}, WorkerDef{Name: "box", URL: url, Token: "tok"})
	ask := UpscaleAsk{Interactive: true, Workers: []string{"box"}}
	if up, err := p.TakeUpscaler(x4, ask); err != nil || up.Worker != "box" {
		t.Fatalf("took %+v, %v", up, err)
	}
	p.markDown(p.workers[1], errors.New("x"))
	var u *Unavailable
	if up, err := p.TakeUpscaler(x4, ask); !errors.As(err, &u) || u.Code != CodeWorkerOffline {
		t.Errorf("with box down: %+v, %v", up, err)
	}
	if _, err := p.Upscaler(x4, []string{"gone"}); !errors.As(err, &u) || u.Code != CodeNoModel || u.Reason != "none of the workers the plugin's row names holds realesrgan-x4" {
		t.Errorf("named none that holds it: %v", err)
	}
}

func TestTaggingHoldsBackAnUpscaleNobodyWaitsFor(t *testing.T) {
	old := MaxHeld
	t.Cleanup(func() { MaxHeld = old })
	p := usePool(t, "", WorkerDef{Name: "NAS", URL: serve(t, upscalerFake(t)), Token: "tok"})
	take := func(a UpscaleAsk) error {
		up, err := p.TakeUpscaler(x4, a)
		if err == nil {
			up.Release()
		}
		return err
	}
	if err := take(UpscaleAsk{}); err != nil {
		t.Fatalf("with no tagging: %v", err)
	}
	end := p.Running([][]string{{"wd"}}, nil)
	if err := take(UpscaleAsk{}); !errors.Is(err, ErrTagging) {
		t.Errorf("under a tag job: %v", err)
	}
	if err := take(UpscaleAsk{Interactive: true}); err != nil {
		t.Errorf("one waited for, under a tag job: %v", err)
	}
	held := time.Now().Add(-MaxHeld + time.Minute)
	if err := take(UpscaleAsk{Since: held}); !errors.Is(err, ErrTagging) {
		t.Errorf("held less than the limit: %v", err)
	}
	if err := take(UpscaleAsk{Since: held.Add(-2 * time.Minute)}); err != nil {
		t.Errorf("held past the limit: %v", err)
	}
	if err := take(UpscaleAsk{Since: held.Add(-2 * time.Minute)}); !errors.Is(err, ErrTagging) {
		t.Errorf("the next one, right behind: %v", err)
	}
	end()
	if err := take(UpscaleAsk{}); err != nil {
		t.Errorf("once the tag job ended: %v", err)
	}

	end = p.Running([][]string{{"other"}}, nil)
	defer end()
	if err := take(UpscaleAsk{}); err != nil {
		t.Errorf("a job elsewhere: %v", err)
	}
}

func TestOneUpscaleNobodyWaitsForRunsOnAWorker(t *testing.T) {
	p := usePool(t, "", WorkerDef{Name: "NAS", URL: serve(t, upscalerFake(t)), Token: "tok"})
	first, err := p.TakeUpscaler(x4, UpscaleAsk{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.TakeUpscaler(x4, UpscaleAsk{}); !errors.Is(err, ErrUpscaling) {
		t.Errorf("a second one: %v", err)
	}
	up, err := p.TakeUpscaler(x4, UpscaleAsk{Interactive: true})
	if err != nil {
		t.Fatalf("one waited for: %v", err)
	}
	up.Release()
	if !p.Upscales("NAS", x4) {
		t.Error("the first one is no longer counted")
	}
	first.Release()
	if up, err = p.TakeUpscaler(x4, UpscaleAsk{}); err != nil {
		t.Fatalf("once the first ended: %v", err)
	}
	up.Release()
}

func upscaleFrame(t *testing.T, path, fileType string, scale int) (image.Image, error) {
	t.Helper()
	var out bytes.Buffer
	if err := UpscaleFrame(&out, path, fileType, scale, white); err != nil {
		return nil, err
	}
	img, err := png.Decode(&out)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := worker.DecodeUpscale(encoded(t, img), scale); err != nil {
		t.Errorf("a worker does not take the frame: %v", err)
	}
	return img, nil
}

func encoded(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAFrameToUpscaleIsTurnedAtItsOwnSize(t *testing.T) {
	img, err := upscaleFrame(t, writeOrientation6JPEG(t, "turned.jpg"), "jpeg", 4)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != image.Pt(20, 40) {
		t.Fatalf("size = %v, want the 40x20 file turned", img.Bounds())
	}
	if r, _, b, _ := img.At(15, 5).RGBA(); r>>8 < 200 || b>>8 > 60 {
		t.Errorf("top right = %v, want red", img.At(15, 5))
	}
}

func TestAFrameToUpscaleHasItsTransparencyOnTheFill(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 1))
	src.SetNRGBA(0, 0, color.NRGBA{10, 20, 30, 255})
	src.SetNRGBA(1, 0, color.NRGBA{0, 0, 0, 128})
	path := filepath.Join(t.TempDir(), "a.png")
	mustWriteFile(t, path, encoded(t, src), 0o644)
	img, err := upscaleFrame(t, path, "png", 2)
	if err != nil {
		t.Fatal(err)
	}
	for x, want := range []color.RGBA{{10, 20, 30, 255}, {127, 127, 127, 255}, {255, 255, 255, 255}} {
		got := color.RGBAModel.Convert(img.At(x, 0)).(color.RGBA)
		if d := int(got.R) - int(want.R); got.A != 255 || d < -1 || d > 1 {
			t.Errorf("pixel %d = %v, want %v", x, got, want)
		}
	}
}

func TestAFrameToUpscaleIsAnAnimationsFirst(t *testing.T) {
	g := &gif.GIF{Delay: []int{1, 1}}
	for _, c := range []color.Color{color.White, color.Black} {
		m := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.White, color.Black})
		for i := range m.Pix {
			m.Pix[i] = uint8(m.Palette.Index(c))
		}
		g.Image = append(g.Image, m)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.gif")
	mustWriteFile(t, path, b.Bytes(), 0o644)
	img, err := upscaleFrame(t, path, "gif", 4)
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := img.At(1, 1).RGBA(); r>>8 != 255 {
		t.Errorf("pixel = %v, want the first frame's white", img.At(1, 1))
	}
}

func TestAFrameNoWorkerTakesIsRefusedWithTheReason(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, w, h int) string {
		path := filepath.Join(dir, name)
		mustWriteFile(t, path, encoded(t, image.NewGray(image.Rect(0, 0, w, h))), 0o644)
		return path
	}
	if _, err := upscaleFrame(t, write("fits.png", 2048, 3), "png", 4); err != nil {
		t.Errorf("2048 px at 4x: %v", err)
	}
	_, err := upscaleFrame(t, write("wide.png", 2049, 3), "png", 4)
	if !errors.Is(err, ErrFrameTooLarge) || !strings.Contains(err.Error(), "the picture is 2049x3, and 4x takes 2048 px a side at most") {
		t.Errorf("2049 px at 4x: %v", err)
	}
	if _, err := upscaleFrame(t, filepath.Join(dir, "wide.png"), "png", 2); err != nil {
		t.Errorf("2049 px at 2x: %v", err)
	}
	for _, kind := range []string{"mp4", "cbz"} {
		if _, err := upscaleFrame(t, filepath.Join(dir, "wide.png"), kind, 2); !errors.Is(err, ErrNoPicture) {
			t.Errorf("%s: %v", kind, err)
		}
	}
	bad := filepath.Join(dir, "bad.png")
	mustWriteFile(t, bad, []byte("no picture"), 0o644)
	if _, err := upscaleFrame(t, bad, "png", 2); err == nil {
		t.Error("a file that is no picture was taken")
	}
}

func TestTheCheckOfAnUpscalerRunsASmallPictureThroughIt(t *testing.T) {
	f := upscalerFake(t)
	p := usePool(t, "", WorkerDef{Name: "NAS", URL: serve(t, f), Token: "tok"})
	picture := image.NewRGBA(image.Rect(0, 0, 300, 200))
	check := func() error { return p.CheckModel(context.Background(), "NAS", x4, picture) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	f.Mu.Lock()
	if len(f.Upscales) != 0 || len(f.Calls) != 0 {
		t.Errorf("left %d upscales, made %d tag calls", len(f.Upscales), len(f.Calls))
	}
	f.HoldUpscales = true
	f.Mu.Unlock()
	old := checkUpscaleLimit
	checkUpscaleLimit = 300 * time.Millisecond
	t.Cleanup(func() { checkUpscaleLimit = old })
	if err := check(); err == nil || !strings.Contains(err.Error(), "took more than 300ms") {
		t.Errorf("past its limit: %v", err)
	}
	checkUpscaleLimit = old
	ended := make(chan error, 1)
	go func() { ended <- check() }()
	waitFor(t, func() bool { return p.Upscales("NAS", x4) })
	waitFor(t, func() bool {
		f.Mu.Lock()
		defer f.Mu.Unlock()
		if len(f.Upscales) == 0 {
			return false
		}
		f.Upscales[0].Progress.Error = "out of memory"
		return true
	})
	if err := <-ended; err == nil || err.Error() != "out of memory" {
		t.Errorf("a model that fails: %v", err)
	}
}

func TestAFrameToUpscaleOfAnAVIFOrAJPEGXLKeepsItsSize(t *testing.T) {
	requireFFmpeg(t)
	for fileType, codec := range map[string]string{"avif": "libaom-av1", "jxl": "libjxl"} {
		t.Run(fileType, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "p."+fileType)
			if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=1800x64", "-frames:v", "1", "-c:v", codec, "--", path).CombinedOutput(); err != nil {
				t.Skipf("ffmpeg cannot encode %s: %v %s", codec, err, out)
			}
			img, err := upscaleFrame(t, path, fileType, 4)
			if err != nil || img.Bounds().Size() != image.Pt(1800, 64) {
				t.Fatalf("frame = %v, %v", img, err)
			}
		})
	}
}

func TestHoldsUpscalerOnceTheWorkersSaid(t *testing.T) {
	if NewPool("").HoldsUpscaler(x4, nil) {
		t.Error("held with no worker")
	}
	f := upscalerFake(t)
	p := usePool(t, "", WorkerDef{Name: "NAS", Token: "tok", URL: serve(t, f)})
	if !p.HoldsUpscaler(x4, nil) {
		t.Error("NAS holds it")
	}
	if p.HoldsUpscaler("other", nil) {
		t.Error("nobody holds other")
	}
	if p.HoldsUpscaler(x4, []string{"GPU"}) {
		t.Error("GPU, which is not there, holds it")
	}
	if !p.HoldsUpscaler(x4, []string{"GPU", "NAS"}) {
		t.Error("NAS holds it among the workers named")
	}
	if got := p.UpscalerHolders(x4); !slices.Equal(got, []string{"NAS"}) {
		t.Errorf("holders = %v", got)
	}
	p.Set([]WorkerDef{p.workers[0].def, {Name: "asleep", Token: "tok", URL: "http://127.0.0.1:1", OnDemand: true}})
	if !p.HoldsUpscaler("other", nil) {
		t.Error("a worker never read may hold it")
	}
}

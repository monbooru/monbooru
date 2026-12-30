package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/tagger/taggertest"
	"github.com/monbooru/monwire/pair"
	"github.com/monbooru/monwire/worker"
)

func enableOnWorkers(t *testing.T, srv *Server, defs ...tagger.WorkerDef) []*taggertest.Worker {
	t.Helper()
	editConfig(srv, func(c *config.Config) {
		c.Tagger.Taggers = []config.TaggerInstance{{Name: "wd14", Enabled: true, ConfidenceThreshold: 0.1}}
	})
	return taggertest.UsePool(t, map[string][]string{"wd14": {"landscape"}}, defs...)
}

func workerBox(t *testing.T, body, name string) string {
	t.Helper()
	_, box, ok := strings.Cut(body, `name="workers" value="`+name+`"`)
	if !ok {
		t.Fatalf("no box for %s in the dialog", name)
	}
	box, _, _ = strings.Cut(box, ">")
	return box
}

func TestTheAutotagDialogOffersWorkersOnceThereAreTwo(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: tagger.LocalWorker, Local: true})
	_, body := getBody(t, srv, "/")
	wantNotIn(t, body, `id="batch-autotag-workers"`)

	enableOnWorkers(t, srv, tagger.WorkerDef{Name: tagger.LocalWorker, Local: true}, tagger.WorkerDef{Name: "gpu-box"})
	_, body = getBody(t, srv, "/")
	wantIn(t, body, `id="batch-autotag-workers"`)
	wantIn(t, body, `<span class="field-hint">2 at once, this machine</span>`)
	wantIn(t, body, "The ticked workers share the images.")
	wantIn(t, workerBox(t, body, tagger.LocalWorker), `data-holds="wd14" data-local`)
	wantNotIn(t, workerBox(t, body, "gpu-box"), "data-local")
}

func TestAJobOnTheTickedWorkersLeavesTheOthersAlone(t *testing.T) {
	srv := newTestServer(t)
	ws := enableOnWorkers(t, srv, tagger.WorkerDef{Name: tagger.LocalWorker, Local: true}, tagger.WorkerDef{Name: "gpu-box"}, tagger.WorkerDef{Name: "laptop"})
	var ids []string
	for i := range 4 {
		ids = append(ids, strconv.FormatInt(seedImage(t, srv, "img"+strconv.Itoa(i)+".png", 32+i, 32), 10))
	}
	w := postHTMXForm(t, srv, "/internal/autotag", url.Values{"scope": {"selection"}, "ids": ids, "workers": {tagger.LocalWorker, "laptop"}})
	mustCode(t, w, http.StatusAccepted)
	awaitJobsDrain(t, srv)

	if ws[1].Calls() != 0 {
		t.Errorf("gpu-box, not ticked, took %d calls", ws[1].Calls())
	}
	if got := ws[0].Calls() + ws[2].Calls(); got != 4 {
		t.Errorf("local and laptop took %d calls, want one per image", got)
	}
	tagged := map[string]int{}
	for name, w := range map[string]*taggertest.Worker{tagger.LocalWorker: ws[0], "laptop": ws[2]} {
		if n := w.Calls(); n > 0 {
			tagged[name] = n
		}
	}
	if st, want := srv.Jobs.Get(), "auto-tagged 4 images"+(tagger.Result{Tagged: tagged}).Shares(); st == nil || st.Summary != want {
		t.Errorf("job = %+v, want %q", st, want)
	}
}

func TestAJobItsTickedWorkersCannotRunIsRefused(t *testing.T) {
	srv := newTestServer(t)
	ws := enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"}, tagger.WorkerDef{Name: "laptop"})
	f := ws[1].Fake()
	f.Mu.Lock()
	f.Models = slices.DeleteFunc(f.Models, func(m worker.Model) bool { return m.Name == "wd14" })
	f.Mu.Unlock()
	ws[1].Refresh()
	id := strconv.FormatInt(seedImage(t, srv, "one.png", 32, 32), 10)

	for _, c := range []struct {
		workers []string
		want    string
	}{
		{[]string{"attic"}, "Worker attic cannot take a job now."},
		{[]string{"laptop"}, "No ticked worker holds wd14."},
	} {
		w := postHTMXForm(t, srv, "/internal/autotag", url.Values{"scope": {"selection"}, "ids": {id}, "workers": c.workers})
		mustCode(t, w, http.StatusBadRequest)
		wantIn(t, w.Body.String(), c.want)
	}
	if ws[0].Calls()+ws[1].Calls() != 0 {
		t.Error("a refused job made calls")
	}
}

func TestAddAWorkerByAddressOnceItAnswersWithItsToken(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"})
	addr := tagger.CurrentPool().Workers()[0].URL
	forbids := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	t.Cleanup(forbids.Close)
	add := func(name, url_, token string) string {
		t.Helper()
		w := postForm(t, srv, "/settings/workers/add", url.Values{"name": {name}, "url": {url_}, "token": {token}, "gateway_token": {""}})
		mustCode(t, w, http.StatusOK)
		if w.Header().Get("HX-Trigger") != "" {
			return ""
		}
		return w.Body.String()
	}
	for _, tc := range []struct{ name, url, token, want string }{
		{"two words", addr, "tok", "letters, digits"},
		{tagger.LocalWorker, addr, "tok", "local is the worker monbooru runs itself"},
		{"rented", "ftp://example.invalid", "tok", "must start with http:// or https://"},
		{"rented", addr, "", "A token is required"},
		{"rented", addr, "wrong", "refused the token"},
		{"rented", forbids.URL, "tok", "The worker at " + forbids.URL + " refused the token."},
		{"rented", "http://127.0.0.1:1", "tok", "No worker answered at http://127.0.0.1:1"},
	} {
		wantIn(t, add(tc.name, tc.url, tc.token), tc.want)
	}
	if len(srv.Conf.Current().Workers) != 0 {
		t.Fatalf("a refused form wrote %+v", srv.Conf.Current().Workers)
	}
	if body := add("rented", addr+"/", "tok"); body != "" {
		t.Fatalf("a worker that answers was refused: %s", body)
	}
	if got := srv.Conf.Current().Workers; len(got) != 1 || got[0].Name != "rented" || got[0].URL != addr || got[0].Token != "tok" || !got[0].Manual {
		t.Fatalf("workers = %+v", got)
	}
	var told bool
	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { told = true }))
	t.Cleanup(gone.Close)
	editConfig(srv, func(c *config.Config) { c.Workers[0].URL = gone.URL })
	wantIn(t, add("rented", addr, "tok"), "A worker named rented is already listed")
	mustCode(t, postForm(t, srv, "/settings/workers/rented/remove", url.Values{}), http.StatusOK)
	if told || len(srv.Conf.Current().Workers) != 0 {
		t.Errorf("removing a worker added by address: told %v, left %+v; it holds no pairing to end", told, srv.Conf.Current().Workers)
	}
}

func TestAddingAWorkerByAddressDropsTheOffersUnderItsName(t *testing.T) {
	p := healthPeer(t)
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"})
	addr := tagger.CurrentPool().Workers()[0].URL
	pending := workerOffer(t, srv, p, "rented")
	approved := workerOffer(t, srv, p, "rented-too")
	srv.Answer.Pairs.SetState(approved, pair.Approved)
	other := workerOffer(t, srv, p, "laptop")
	for _, name := range []string{"rented", "rented-too"} {
		w := postForm(t, srv, "/settings/workers/add", url.Values{"name": {name}, "url": {addr}, "token": {"tok"}})
		if !strings.Contains(w.Body.String(), name+" added.") {
			t.Fatalf("add %s: %s", name, w.Body.String())
		}
	}
	for _, id := range []string{pending, approved} {
		if _, ok := srv.Answer.Pairs.Get(id); ok {
			t.Errorf("request %s is still there", id)
		}
	}
	if _, ok := srv.Answer.Pairs.Get(other); !ok {
		t.Error("the offer under another name was dropped")
	}
}

func TestAnOnDemandWorkerShowsAsleepAndIsOfferedUnticked(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"}, tagger.WorkerDef{Name: "rented", OnDemand: true})
	_, body := getBody(t, srv, "/internal/workers")
	row := workerRowHTML(t, body, "rented")
	for _, want := range []string{"footer-dot-paused", `>on demand</span>`, ">asleep<"} {
		wantIn(t, row, want)
	}
	if err := tagger.CurrentPool().Wake(t.Context(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	_, body = getBody(t, srv, "/internal/workers")
	wantIn(t, workerRowHTML(t, body, "rented"), ">asleep, last seen ")

	_, body = getBody(t, srv, "/")
	box := workerBox(t, body, "rented")
	wantIn(t, box, `data-on-demand="1"`)
	wantIn(t, body, "2 at once, on demand</span>")
	wantNotIn(t, workerBox(t, body, "gpu-box"), "data-on-demand")

	id := strconv.FormatInt(seedImage(t, srv, "one.png", 32, 32), 10)
	w := postHTMXForm(t, srv, "/internal/autotag", url.Values{"scope": {"selection"}, "ids": {id}, "workers": {"rented"}})
	mustCode(t, w, http.StatusAccepted)
	awaitJobsDrain(t, srv)
	if msg := srv.Jobs.Get().Summary; !strings.Contains(msg, "(rented 1) in ") || !strings.HasSuffix(msg, " s") {
		t.Errorf("the job on a started worker ended on %q, want its time", msg)
	}
}

func TestTheAutotagDialogOffersALoneOnDemandWorker(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "rented", OnDemand: true})
	if err := tagger.CurrentPool().Wake(t.Context(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	_, body := getBody(t, srv, "/")
	wantIn(t, workerBox(t, body, "rented"), `data-holds="wd14" data-on-demand="1"`)
	wantNotIn(t, body, "The ticked workers share the images.")
}

func TestTheImagePageOffersWorkersOnceOneIsOnDemand(t *testing.T) {
	srv := newTestServer(t)
	page := "/images/" + strconv.FormatInt(seedImage(t, srv, "one.png", 32, 32), 10)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"}, tagger.WorkerDef{Name: "laptop"})
	_, body := getBody(t, srv, page)
	wantIn(t, body, `<form id="autotag-form"`)
	wantNotIn(t, body, `name="workers"`)

	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "rented", OnDemand: true})
	if err := tagger.CurrentPool().Wake(t.Context(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	_, body = getBody(t, srv, page)
	wantIn(t, workerBox(t, body, "rented"), `data-holds="wd14" data-on-demand="1"`)
	wantNotIn(t, body, "The ticked workers share the images.")

	w := postHTMXForm(t, srv, page+"/autotag", url.Values{"workers": {"attic"}})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "Worker attic cannot take a job now.")

	mustCode(t, postHTMXForm(t, srv, page+"/autotag", url.Values{"workers": {"rented"}}), http.StatusAccepted)
	awaitJobsDrain(t, srv)
	if msg := srv.Jobs.Get().Summary; !strings.HasPrefix(msg, "auto-tagged image #") || !strings.Contains(msg, " in ") {
		t.Errorf("the job on a started worker ended on %q, want its time", msg)
	}
}

func TestAnImageJobLeavesOutATaggerOnlyAnUntickedOnDemandWorkerHolds(t *testing.T) {
	srv := newTestServer(t)
	editConfig(srv, func(c *config.Config) {
		c.Tagger.Taggers = []config.TaggerInstance{{Name: "wd14", Enabled: true, ConfidenceThreshold: 0.1}, {Name: "px", Enabled: true, ConfidenceThreshold: 0.1}}
	})
	defs := []tagger.WorkerDef{{Name: "gpu-box"}, {Name: "rented", OnDemand: true}}
	taggertest.UsePool(t, map[string][]string{"wd14": {"landscape"}}, defs[:1]...)
	taggertest.UsePool(t, map[string][]string{"px": {"sky"}}, defs[1:]...)
	p := tagger.NewPool("")
	p.Set(defs)
	p.Refresh(t.Context())
	if err := p.Wake(t.Context(), []string{"rented"}, nil); err != nil {
		t.Fatal(err)
	}
	tagger.SetPool(p)
	post := "/images/" + strconv.FormatInt(seedImage(t, srv, "one.png", 32, 32), 10) + "/autotag"

	for _, c := range []struct {
		form url.Values
		read string
		code int
	}{
		{url.Values{"workers": {"gpu-box"}}, "wd14", http.StatusAccepted},
		{url.Values{"workers": {"gpu-box"}, "tagger_name": {"px"}}, "wd14", http.StatusOK},
		{url.Values{"workers": {"gpu-box", "rented"}}, "px,wd14", http.StatusAccepted},
	} {
		mustCode(t, postHTMXForm(t, srv, post, c.form), c.code)
		awaitJobsDrain(t, srv)
		var got string
		if err := srv.Active().DB.Read.QueryRow(`SELECT COALESCE(group_concat(tagger_name), '') FROM (SELECT tagger_name FROM image_tagger_runs ORDER BY 1)`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.read {
			t.Errorf("%v: read by %q, want %q", c.form, got, c.read)
		}
	}
}

func TestAnOnDemandWorkerAddedByAddressCanBeNamedAtOnce(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"})
	addr := tagger.CurrentPool().Workers()[0].URL
	editConfig(srv, func(c *config.Config) { c.Workers = []config.WorkerConfig{{Name: "gpu-box", URL: addr, Token: "tok"}} })
	srv.pool = tagger.CurrentPool()
	w := postForm(t, srv, "/settings/workers/add", url.Values{"name": {"rented"}, "url": {addr}, "token": {"tok"}, "on_demand": {"on"}})
	mustCode(t, w, http.StatusOK)
	wantIn(t, w.Body.String(), "rented added.")
	_, body := getBody(t, srv, "/")
	wantIn(t, workerBox(t, body, "rented"), `data-holds="wd14"`)
}

func TestAddNamesTheGatewayWhenATokenForItWasTyped(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"})
	addr := tagger.CurrentPool().Workers()[0].URL
	w := postForm(t, srv, "/settings/workers/add", url.Values{"name": {"rented"}, "url": {addr}, "token": {"wrong"}, "gateway_token": {"key"}})
	wantIn(t, w.Body.String(), "The worker at "+addr+" or its gateway refused the token.")
}

func TestTheAutotagDialogSaysWhichTaggersShareACall(t *testing.T) {
	srv := newTestServer(t)
	enableOnWorkers(t, srv, tagger.WorkerDef{Name: "gpu-box"}, tagger.WorkerDef{Name: "laptop"})
	_, body := getBody(t, srv, "/")
	_, radio, ok := strings.Cut(body, `name="tagger_name" value="wd14"`)
	if !ok {
		t.Fatal("no radio for wd14")
	}
	radio, _, _ = strings.Cut(radio, ">")
	if key := tagger.CallKey("wd14"); key == "" || !strings.Contains(radio, `data-call="`+key+`"`) {
		t.Errorf("radio carries %q, want the call key %q", radio, key)
	}
	wantIn(t, body, `id="batch-autotag-workers" onchange="if (event.target.hasAttribute('data-local')) hintAutotagWorkers(this.closest('form')); else updateAutotagWorkers(this.closest('form'))"`)
}

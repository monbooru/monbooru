package main

import (
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/jobs"
	internalweb "github.com/monbooru/monbooru/internal/web"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app"
)

func TestDrainAnswersWhoWaitsForEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "monbooru.toml")
	cfg, err := config.LoadWithDefaults(path, hostSeed(path))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Gallery.WatchEnabled = false
	cfg.API.EventsRead = time.Now().Format(time.DateOnly)
	token, secret := apitoken.New("client", []string{"read"})
	cfg.Auth.Tokens = apitoken.List{token}
	srv, err := internalweb.NewServer(cfg, path, jobs.NewManager(), internalweb.Desktop{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv.Handler()}
	go func() { _ = httpSrv.Serve(ln) }()

	req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/events?wait=30&gallery="+cfg.DefaultGallery, nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	select {
	case code := <-status:
		t.Fatalf("the call answered %d before the stop", code)
	case <-time.After(300 * time.Millisecond):
	}
	start := time.Now()
	_ = app.Drain(httpSrv, running(srv).Stopping, 10*time.Second)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the stop took %s", took)
	}
	if code := <-status; code != http.StatusOK {
		t.Errorf("the waiting call was answered %d", code)
	}
}

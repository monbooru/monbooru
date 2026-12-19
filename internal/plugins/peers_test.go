package plugins

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
)

func TestAProbeOfTheRunBeforeIsDropped(t *testing.T) {
	p := NewPeers(func() string { return "" }, nil)
	m := &managedPlugin{name: "quality", runs: 1}
	p.managed["quality"] = m
	restarts := true
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if restarts {
			m.mu.Lock()
			m.runs++
			m.mu.Unlock()
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer up.Close()
	pc := config.PluginConfig{Name: "quality", Contract: 2, APIURL: up.URL, PeerToken: "t"}

	p.Check(t.Context(), &config.Config{}, pc)
	if _, failed := p.Fault("quality"); failed || p.ProbeSeed("quality").Conn != "" {
		t.Errorf("probe = %+v", p.ProbeSeed("quality"))
	}
	restarts = false
	p.Check(t.Context(), &config.Config{}, pc)
	if f, _ := p.Fault("quality"); f.Text != "quality returned 500 Internal Server Error" || p.ProbeSeed("quality").Conn != "down" {
		t.Errorf("fault = %+v, probe = %+v", f, p.ProbeSeed("quality"))
	}
}

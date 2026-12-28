package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/worker"
)

// monbooruHost is monbooru's part of the plugin pages: monloader and the
// workers beside the plugins, the registry's list, the models a plugin runs.
func (s *Server) monbooruHost() *web.PluginHost[config.Config] {
	return &web.PluginHost[config.Config]{
		Kinds: []web.PeerKind[config.Config]{{
			Owns: func(paired string) bool { return paired == monloader.App },
			Row:  s.monloaderRow,
			Asks: "Can also install plugins, themes and models from the monbooru registry.",
			// The scheduled lookup phases gate on monloader's cached state and
			// run with no page open to poll the light, so without this a
			// monloader down once is skipped every night after.
			Probe: func(ctx context.Context) {
				if s.PairedWith(monloader.App) && !s.ml.Paused() {
					s.ml.Refresh(ctx)
				}
			},
			Pause:  func(c *config.Config, paused bool) { c.Monloader.Paused = paused },
			Unpair: peer.Revoke,
			Remove: func(r *http.Request, _ string) (error, error) { return s.teardownMonloaderPairing(r) },
		}, {
			Owns: func(paired string) bool {
				_, ok := peer.WorkerLabel(paired)
				return ok
			},
			Unpair: peer.Revoke,
			Remove: func(r *http.Request, paired string) (error, error) {
				name, _ := peer.WorkerLabel(paired)
				return s.teardownWorkerPairing(r, name)
			},
			Section: "/settings#workers",
			Decided: s.workerPairDecided,
			Revoke: func(a link.Auto) link.Revoke {
				return link.Revoke{URL: "/settings/workers/" + a.Label + "/remove", Target: "tagger-workers", Confirm: "Remove the worker " + a.Label + "?", OK: "Remove",
					Danger: a.Label + " must pair again before monbooru can tag with it."}
			},
		}},
		Withdrawn: func(name string) bool { return s.signed.Withdraws("plugins", name) },
		Infer:     s.inferWorkers,
		Models: func(e plugins.Effective) (string, string, func(context.Context, string) error) {
			models := s.modelsOf(e)
			return heldText(models), asleepText(models), func(ctx context.Context, plugin string) error {
				return s.removeModels(ctx, plugin, models)
			}
		},
		Redrawn:  s.renderScheduleOOB,
		CORS:     s.pairCORS,
		PairHint: "Approves monloader, which can then install from the registry, and workers automatically.",
		Version:  Version,
	}
}

func (s *Server) inferWorkers(e plugins.Effective, models []string, row *web.Contract2Row) {
	views := tagger.CurrentPool().Workers()
	row.AnyWorker, row.Workers = len(e.Workers) == 0, workerChoices(views, e.Workers)
	row.OnDemand = slices.ContainsFunc(views, func(w tagger.WorkerView) bool { return w.OnDemand })
	for _, model := range models {
		if !tagger.CurrentPool().HoldsUpscaler(model, e.Workers) {
			row.Unheld = append(row.Unheld, web.UnheldModel{Name: model, Elsewhere: strings.Join(tagger.CurrentPool().UpscalerHolders(model), ", ")})
		}
	}
	if len(row.Unheld) > 0 {
		row.Registry = s.monloaderRegistry()
	}
}

func (s *Server) monloaderRow() web.PluginRowView {
	ml := s.ml.Status()
	s.cfgMu.RLock()
	apiURL, webURL := s.cfg.Monloader.APIURL, s.cfg.Server.MonloaderURL
	apiPinned, webPinned := s.cfg.EnvPinned("monloader.api_url"), s.cfg.EnvPinned("server.monloader_url")
	paused, allow := s.cfg.Monloader.Paused, !s.cfg.Monloader.InstallsOff
	s.cfgMu.RUnlock()
	name, scopes := s.PairedTokenInfo(monloader.App)
	paired, offered := s.PairedWith(monloader.App), !allow || s.monloaderHasRegistry()
	summary := append([]string{"addresses"}, web.PeerSummary(scopes, 0)...)
	if paired && offered {
		installs := "installs off"
		if allow {
			installs = "installs on"
		}
		summary = append(summary, installs)
	}
	return web.PluginRowView{
		Name:           monloader.App,
		Version:        ml.Version,
		Address:        s.ml.Base(),
		Conn:           web.PeerConn(paused, ml.Conn),
		TokenName:      name,
		Scopes:         scopes,
		Paused:         paused,
		Paired:         paired,
		Companion:      true,
		APIURL:         apiURL,
		WebURL:         webURL,
		WebURLHint:     "http://localhost:" + monwire.PortMonloader,
		APIURLPinned:   apiPinned,
		WebURLPinned:   webPinned,
		AllowInstall:   allow,
		InstallOffered: offered,
		Description:    "Downloads from boorus and other sites, and finds tags for your images.",
		Summary:        summary,
	}
}

type heldModel struct {
	name   string
	worker string
	asleep bool
}

func pluginModels(e plugins.Effective) []string {
	approved, _ := e.Approved()
	return slices.Concat(approved.Models, e.Launch.Manifest.Models)
}

// modelsOf are the upscalers the plugin runs that a worker holds, but for
// those another plugin is approved to run or, installed, declares.
func (s *Server) modelsOf(e plugins.Effective) []heldModel {
	var names []string
	for _, name := range pluginModels(e) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, o := range s.EffectivePlugins() {
		if o.Name != e.Name {
			names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(pluginModels(o), name) })
		}
	}
	var out []heldModel
	for _, name := range names {
		for _, v := range tagger.CurrentPool().Workers() {
			if slices.ContainsFunc(v.Others, func(m worker.Model) bool { return m.Name == name && m.Kind == worker.KindUpscaler }) {
				out = append(out, heldModel{name, v.Name, installWorkerState(v) == install.WorkerAsleep})
			}
		}
	}
	return out
}

func heldText(models []heldModel) string {
	var out []string
	for i, m := range models {
		if i > 0 && models[i-1].name == m.name {
			out[len(out)-1] += ", " + m.worker
			continue
		}
		out = append(out, m.name+" on "+m.worker)
	}
	return strings.Join(out, "; ")
}

func asleepText(models []heldModel) string {
	var out []string
	for _, m := range models {
		if m.asleep && !slices.Contains(out, m.worker) {
			out = append(out, m.worker)
		}
	}
	return strings.Join(out, ", ")
}

// tileWait bounds the wait for a worker to leave the models of upscales the
// removal ended: it finishes the tile it runs, which a slow CPU takes a minute
// for.
var tileWait = time.Minute

func inUse(err error) bool {
	var se *worker.StatusError
	var ir *refusal
	return errors.As(err, &ir) && ir.code == worker.CodeInUse || errors.As(err, &se) && se.Code == worker.CodeInUse
}

func (s *Server) removeModels(ctx context.Context, plugin string, models []heldModel) error {
	var stay []string
	silent := map[string]error{}
	waited := time.Now().Add(tileWait)
	for _, m := range models {
		pool, wv, _, err := findTarget(m.worker, m.name, false)
		if err == nil {
			err = silent[m.worker]
		}
		if err == nil {
			err = readyTarget(ctx, pool, wv)
		}
		if err == nil {
			remove := func() error { return deleteModel(ctx, pool, m.worker, m.name) }
			for _, err = s.removeModel(ctx, pool, m.worker, m.name, remove); inUse(err) && time.Now().Before(waited); {
				time.Sleep(250 * time.Millisecond)
				_, err = s.removeModel(ctx, pool, m.worker, m.name, remove)
			}
		}
		var se *worker.StatusError
		var ir *refusal
		switch {
		case err == nil:
			logx.Infof("plugins: removed %s, which %s ran, from %s", m.name, plugin, m.worker)
			continue
		case errors.As(err, &se) && se.Msg != "":
			err = errors.New(se.Msg)
		case !errors.As(err, &ir):
			logx.Warnf("plugins: remove %s from %s: %v", m.name, m.worker, err)
			err = errors.New(m.worker + " stopped answering")
			silent[m.worker] = err
		}
		stay = append(stay, fmt.Sprintf("%s stays on %s (%v)", m.name, m.worker, err))
	}
	if len(stay) == 0 {
		return nil
	}
	return errors.New(strings.Join(stay, ", "))
}

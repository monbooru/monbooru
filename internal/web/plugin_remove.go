package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/jobs"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/session"
	"github.com/monbooru/monbooru/internal/shared/worker"
	"github.com/monbooru/monbooru/internal/tagger"
)

// removable is a contract 2 plugin, by its block or its folder, an older
// monbooru having dropped the block's contract. One that runs is stopped
// first.
func (s *Server) removable(e plugins.Effective) bool {
	return e.Contract >= 2 || e.Folder >= 2 && (e.Installed || e.FromRegistry())
}

func (s *Server) pluginRemoveDialog(w http.ResponseWriter, r *http.Request) {
	e, ok := s.effective(r.PathValue("name"))
	if !ok || !s.removable(e) {
		http.Error(w, "Nothing to remove.", http.StatusNotFound)
		return
	}
	data := map[string]any{"Name": e.Name, "Paired": s.pairedWith(e.Name), "Folder": e.Dir, "FromRegistry": e.FromRegistry()}
	if dir, err := s.pluginDataDir(e.Name); err == nil {
		if _, err := os.Stat(dir); err == nil {
			data["DataDir"] = dir
		}
	}
	models := s.modelsOf(e)
	data["Models"] = heldText(models)
	data["Asleep"] = asleepText(models)
	s.renderTemplate(w, "partials/plugin_remove_dialog.html", data)
}

func (s *Server) pluginRemovePost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	e, ok := s.effective(name)
	if !ok || !s.removable(e) {
		s.pluginSettled(w, r, name, "removed", "was not removed", errors.New("there is nothing left of it"))
		return
	}
	ticked := func(what string) bool { return r.FormValue(what) == "1" }
	written := pluginWrites{tags: ticked("tags"), data: ticked("data")}
	var lane *jobs.Reservation
	if written.any() {
		// Before the rest: refused for a running job, nothing is removed.
		var err error
		if lane, err = s.jobs.Reserve(); err != nil {
			s.pluginSettled(w, r, name, "removed", "was not removed", errors.New("a job is running, try again when it finishes"))
			return
		}
		defer lane.Release()
	}
	var models []heldModel
	if ticked("models") {
		models = s.modelsOf(e)
	}
	failed, err := "was not removed whole", s.removePlugin(e, ticked("folder"), ticked("settings"))
	if err == nil && lane != nil {
		err = s.startPluginWrites(lane, name, written)
	}
	if err == nil {
		logx.Infof("plugins: removed %s from %s", name, session.ClientIP(r))
		// The workers are asked one after the other: leaving the page stops none.
		if err = s.removeModels(context.WithoutCancel(r.Context()), name, models); err != nil {
			failed = "was removed, but not its models everywhere"
		}
	}
	setSettingsChanged(w, "", "tagger", "tagger-workers")
	s.pluginSettled(w, r, name, "removed", failed, err)
}

// heldModel is a model a plugin runs and a worker that holds it.
type heldModel struct {
	name   string
	worker string
	asleep bool
}

// pluginModels are the models a plugin was approved to run, then those its
// folder declares.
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
	for _, o := range s.effectivePlugins() {
		if o.Name != e.Name {
			names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(pluginModels(o), name) })
		}
	}
	var out []heldModel
	for _, name := range names {
		for _, v := range tagger.CurrentPool().Workers() {
			if slices.ContainsFunc(v.Others, func(m worker.Model) bool { return m.Name == name && m.Kind == worker.KindUpscaler }) {
				out = append(out, heldModel{name, v.Name, installWorkerState(v) == contract.WorkerAsleep})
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

// removeModels takes the models off the workers, all it can: its error says
// which stay and why.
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

// removePlugin takes the plugin away but for what it wrote in the galleries.
// A code folder put there by hand stays.
func (s *Server) removePlugin(e plugins.Effective, dataFolder, settings bool) error {
	name := e.Name
	if !e.Installed && s.pairedWith(name) {
		if saveErr, notifyErr := s.teardownPluginPairing(name); saveErr != nil {
			return saveErr
		} else if notifyErr != nil {
			logx.Infof("plugins: %s was not told: %v", name, notifyErr)
		}
	}
	defer s.peers.Hold(name)()
	s.stopPlugin(name)
	// The block last: its row is where a removal that failed is tried again.
	if dataFolder {
		dir, err := s.pluginDataDir(name)
		if err == nil {
			err = os.RemoveAll(dir)
		}
		if err != nil {
			return err
		}
	}
	if e.FromRegistry() {
		if err := os.RemoveAll(e.Dir); err != nil {
			return err
		}
	}
	if err := s.withConfig(func(c *config.Config) error {
		if settings {
			c.Plugins = slices.DeleteFunc(c.Plugins, func(p config.PluginConfig) bool { return p.Name == name })
			c.Schedule.KeepPluginActions(name, func(string) bool { return false })
			return nil
		}
		plugins.SetEnabled(c, name, false)
		return nil
	}); err != nil {
		return fmt.Errorf("could not save: %w", err)
	}
	s.pluginsChanged()
	s.pairs.DropPending(name)
	s.peers.ClearProbe(name)
	return nil
}

type pluginWrites struct{ tags, data bool }

func (p pluginWrites) any() bool { return p.tags || p.data }

func (s *Server) startPluginWrites(lane *jobs.Reservation, name string, what pluginWrites) error {
	var names []string
	for _, cx := range s.allContexts() {
		names = append(names, cx.Name)
	}
	if err := lane.Start(models.JobTypeTag, names...); err != nil {
		return err
	}
	go s.removePluginWrites(s.jobs.Context(), name, what)
	return nil
}

// removePluginWrites takes what the plugin wrote off every gallery.
func (s *Server) removePluginWrites(ctx context.Context, name string, what pluginWrites) {
	removed := 0
	var failed error
	for _, cx := range s.allContexts() {
		cx.WaitIngests(ctx)
		failed = errors.Join(failed, cx.Edit(func(d *db.DB) error {
			if what.tags {
				n, err := gallery.DropSource(ctx, cx.Handle, plugins.Source(name), func(p, total int, _ string) { s.jobs.Update(p, total, "Removing tags…") })
				removed += n
				if err != nil {
					return err
				}
			}
			if what.data {
				return dropPluginData(d, name)
			}
			return nil
		}))
	}
	_ = s.jobs.Settle(ctx, failed, "removal of "+name+" cancelled",
		fmt.Sprintf("Removed %s: %d tag%s taken off.", name, removed, plural(removed)))
}

func dropPluginData(d *db.DB, name string) error {
	_, err := d.Write.Exec(`DELETE FROM image_plugin_data WHERE plugin = ?`, name)
	return err
}

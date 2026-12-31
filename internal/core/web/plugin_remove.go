package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/webui"
)

// An older app drops the contract from the block, so the folder's counts
// too.
func (s *Library[C]) removable(e plugins.Effective) bool {
	return e.Contract >= 2 || e.Folder >= 2 && (e.Installed || e.FromRegistry())
}

func (s *Library[C]) PluginRemoveDialog(w http.ResponseWriter, r *http.Request) {
	e, ok := s.Effective(r.PathValue("name"))
	if !ok || !s.removable(e) {
		http.Error(w, "Nothing to remove.", http.StatusNotFound)
		return
	}
	data := map[string]any{"Name": e.Name, "Paired": s.PairedWith(e.Name), "Folder": e.Dir, "FromRegistry": e.FromRegistry()}
	if dir, err := s.PluginDataDir(e.Name); err == nil {
		if _, err := os.Stat(dir); err == nil {
			data["DataDir"] = dir
		}
	}
	data["Models"], data["Asleep"], _ = s.O.Plugins.Models(e)
	s.RenderTemplate(w, "partials/plugin_remove_dialog.html", data)
}

func (s *Library[C]) PluginRemovePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	e, ok := s.Effective(name)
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
		if lane, err = s.Jobs.Reserve(); err != nil {
			s.pluginSettled(w, r, name, "removed", "was not removed", errors.New("a job is running, try again when it finishes"))
			return
		}
		defer lane.Release()
	}
	unload := func(context.Context, string) error { return nil }
	if ticked("models") {
		_, _, unload = s.O.Plugins.Models(e)
	}
	failed, err := "was not removed whole", s.removePlugin(e, ticked("folder"), ticked("settings"))
	if err == nil && lane != nil {
		err = s.startPluginWrites(lane, name, written)
	}
	if err == nil {
		logx.Infof("plugins: removed %s from %s", name, session.ClientIP(r))
		// The workers are asked one after the other: leaving the page stops none.
		if err = unload(context.WithoutCancel(r.Context()), name); err != nil {
			failed = "was removed, but not its models everywhere"
		}
	}
	shell.SetSettingsChanged(w, "", "tagger", "tagger-workers")
	s.pluginSettled(w, r, name, "removed", failed, err)
}

// removePlugin takes the plugin away but for what it wrote in the galleries.
// A code folder put there by hand stays.
func (s *Library[C]) removePlugin(e plugins.Effective, dataFolder, settings bool) error {
	name := e.Name
	if !e.Installed && s.PairedWith(name) {
		if saveErr, notifyErr := s.TeardownPluginPairing(name); saveErr != nil {
			return saveErr
		} else if notifyErr != nil {
			logx.Infof("plugins: %s was not told: %v", name, notifyErr)
		}
	}
	defer s.Peers.Hold(name)()
	s.StopPlugin(name)
	// The block last: its row is where a removal that failed is tried again.
	if dataFolder {
		dir, err := s.PluginDataDir(name)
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
	if err := s.WithConfig(func(c *C) error {
		pc := s.pluginsOf(c)
		if settings {
			blocks := pc.PluginBlocks()
			*blocks = slices.DeleteFunc(*blocks, func(p plugins.PluginConfig) bool { return p.Name == name })
			pc.KeepPluginSteps(name, func(string) bool { return false })
			return nil
		}
		plugins.SetEnabled(pc, name, false)
		return nil
	}); err != nil {
		return fmt.Errorf("could not save: %w", err)
	}
	s.PluginsChanged()
	s.Answer.Pairs.DropPending(name)
	s.Peers.ClearProbe(name)
	return nil
}

type pluginWrites struct{ tags, data bool }

func (p pluginWrites) any() bool { return p.tags || p.data }

func (s *Library[C]) startPluginWrites(lane *jobs.Reservation, name string, what pluginWrites) error {
	var names []string
	for _, cx := range s.AllContexts() {
		names = append(names, cx.Name)
	}
	if err := lane.Start(jobs.JobTypeTag, names...); err != nil {
		return err
	}
	go s.removePluginWrites(s.Jobs.Context(), name, what)
	return nil
}

func (s *Library[C]) removePluginWrites(ctx context.Context, name string, what pluginWrites) {
	removed := 0
	var failed error
	for _, cx := range s.AllContexts() {
		cx.WaitIngests(ctx)
		failed = errors.Join(failed, cx.Edit(func(d *db.DB) error {
			if what.tags {
				n, err := files.DropSource(ctx, cx.Handle, plugins.Source(name), func(p, total int, _ string) { s.Jobs.Update(p, total, "Removing tags…") })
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
	_ = s.Jobs.Settle(ctx, failed, "removal of "+name+" cancelled",
		fmt.Sprintf("Removed %s: %d tag%s taken off.", name, removed, webui.Plural(removed, "", "s")))
}

func dropPluginData(d *db.DB, name string) error {
	_, err := d.Write.Exec(`DELETE FROM image_plugin_data WHERE plugin = ?`, name)
	return err
}

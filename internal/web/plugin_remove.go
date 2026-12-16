package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/jobs"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/session"
)

// removable is a contract 2 plugin that does not run and that Remove has
// something to take away for: its block, or a folder the registry filled.
func (s *Server) removable(e plugins.Effective) bool {
	return s.peers.State(e.Name) == "stopped" && (e.Contract >= 2 || e.Folder >= 2 && e.FromRegistry())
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
	s.renderTemplate(w, "partials/plugin_remove_dialog.html", data)
}

func (s *Server) pluginRemovePost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	e, ok := s.effective(name)
	if !ok || !s.removable(e) {
		s.pluginSettled(w, r, name, "was not removed", errors.New("it is running, or there is nothing left of it"))
		return
	}
	ticked := func(what string) bool { return r.FormValue(what) == "1" }
	written := pluginWrites{tags: ticked("tags"), data: ticked("data")}
	var lane *jobs.Reservation
	if written.any() {
		// Before the rest: refused for a running job, nothing is removed.
		var err error
		if lane, err = s.jobs.Reserve(); err != nil {
			s.pluginSettled(w, r, name, "was not removed", errors.New("a job is running, try again when it finishes"))
			return
		}
		defer lane.Release()
	}
	err := s.removePlugin(e, ticked("folder"), ticked("settings"))
	if err == nil && lane != nil {
		err = s.startPluginWrites(lane, name, written)
	}
	if err == nil {
		logx.Infof("plugins: removed %s from %s", name, session.ClientIP(r))
	}
	s.pluginSettled(w, r, name, "was not removed whole", err)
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
			return nil
		}
		plugins.SetEnabled(c, name, false)
		return nil
	}); err != nil {
		return fmt.Errorf("could not save: %w", err)
	}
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
		if what.tags {
			n, err := s.dropSourceTags(ctx, cx, tagSourceOf(name))
			removed, failed = removed+n, errors.Join(failed, err)
		}
		if what.data {
			failed = errors.Join(failed, dropPluginData(cx, name))
		}
		cx.InvalidateCaches()
	}
	_ = s.jobs.Settle(ctx, failed, "removal of "+name+" cancelled",
		fmt.Sprintf("Removed %s: %d tag%s taken off.", name, removed, plural(removed)))
}

func tagSourceOf(name string) string { return "plugin:" + name }

func (s *Server) dropSourceTags(ctx context.Context, cx *library.Gallery, source string) (int, error) {
	ids, err := db.QueryIDs(cx.DB.Read, `SELECT DISTINCT image_id FROM image_tag_sources WHERE source = ? ORDER BY image_id`, source)
	if err != nil {
		return 0, err
	}
	removed := 0
	_, _, err = gallery.BackfillWalk(ctx, ids, func(p, total int, _ string) { s.jobs.Update(p, total, "Removing tags…") },
		"removing "+source, "", func(id int64) error {
			_, n, err := cx.TagSvc.DropSourceFromImageTags(id, source, nil)
			removed += n
			return err
		})
	return removed, err
}

// dropPluginData waits for the table plugins write their data in.
func dropPluginData(*library.Gallery, string) error { return nil }

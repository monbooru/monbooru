package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/db"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/search"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/shared/session"
)

// pluginSettings answers a plugin's own settings, secrets included.
func (s *Server) pluginSettings(w http.ResponseWriter, r *http.Request) {
	p, _ := s.plugin(plugins.Of(r))
	m, _ := p.Approved()
	w.Header().Set("Cache-Control", "no-store")
	contract.WriteJSON(w, http.StatusOK, map[string]any{"values": plugins.Values(m, p.Settings)})
}

// sendSettings hands the plugin its settings as they are when its turn comes.
// What went wrong is on its row.
func (s *Server) sendSettings(name string) {
	defer s.peers.Sending(name)()
	p, ok := s.plugin(name)
	m, approved := p.Approved()
	base := s.pluginBase(p)
	if !ok || !approved || len(m.Settings) == 0 || base == "" || p.PeerToken == "" {
		return
	}
	err := plugins.CallSettings(context.Background(), name, base, p.PeerToken, plugins.Values(m, p.Settings))
	err = s.peers.MaskError(name, err)
	if s.pluginBase(p) != base {
		return
	}
	s.peers.Note(name, "settings", err)
	if err != nil {
		logx.Warnf("plugin %s: its settings were not taken: %v", name, err)
	}
}

// pluginSecrets are the words of a plugin's that no log line may carry.
func (s *Server) pluginSecrets(name string) []string {
	p, ok := s.plugin(name)
	if !ok {
		return nil
	}
	m, _ := p.Approved()
	values := plugins.Values(m, p.Settings)
	out := []string{p.PeerToken}
	for _, set := range m.Settings {
		if v, ok := values[set.Key].(string); ok && set.Type == plugin.TypeSecret {
			out = append(out, v)
		}
	}
	return out
}

type settingField struct {
	plugin.Setting
	ID, Value string
	On, Set   bool
	Options   []string
}

// Blank is a choice that can be left open, or whose value is gone: the
// browser would show the first option in its place.
func (f settingField) Blank() bool { return !f.Required || !slices.Contains(f.Options, f.Value) }

func (f settingField) Digits() int {
	if f.Max == nil {
		return 10
	}
	n := len(strconv.FormatInt(*f.Max, 10))
	if f.Min != nil {
		n = max(n, len(strconv.FormatInt(*f.Min, 10)))
	}
	return n
}

func (s *Server) settingFields(idPrefix string, m plugin.Manifest, saved map[string]any) []settingField {
	values := plugins.Values(m, saved)
	out := make([]settingField, 0, len(m.Settings))
	for _, set := range m.Settings {
		f := settingField{Setting: set, ID: idPrefix + set.Key, Options: set.Choices}
		switch v := values[set.Key].(type) {
		case bool:
			f.On = v
		case int64:
			f.Value = strconv.FormatInt(v, 10)
		case []string:
			f.Value = strings.Join(v, " ")
		case string:
			f.Value = v
		}
		switch set.Type {
		case plugin.TypeSecret:
			// Said to be set, never shown again.
			f.Set, f.Value = f.Value != "", ""
		case plugin.TypeGallery:
			for _, g := range s.galleries() {
				f.Options = append(f.Options, g.Name)
			}
		}
		out = append(out, f)
	}
	return out
}

func (s *Server) pluginSettingsDialog(w http.ResponseWriter, r *http.Request) {
	p, _ := s.plugin(r.PathValue("name"))
	m, ok := p.Approved()
	if !ok || len(m.Settings) == 0 {
		http.Error(w, "No settings.", http.StatusNotFound)
		return
	}
	s.renderTemplate(w, "partials/plugin_settings_dialog.html", map[string]any{"Name": p.Name, "Fields": s.settingFields("plugin-setting-", m, p.Settings)})
}

func (s *Server) pluginSettingsPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	p, _ := s.plugin(name)
	m, ok := p.Approved()
	if !ok {
		writeInlineFlash(w, "err", name+" has no settings.")
		return
	}
	values, err := s.readSettings(r, m, p.Settings)
	if err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
		cur := c.FindPlugin(name)
		if cur == nil || cur.Manifest != p.Manifest {
			return errors.New(name + " changed while you were editing, open its settings again")
		}
		cur.Settings = values
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("plugins: settings of %s saved from %s", name, session.ClientIP(r))
	go s.sendSettings(name)
	setDialogSavedTrigger(w, "token-saved", "plugin-dialog")
	writeFlashOOB(w, "flash-plugins", "ok", "Settings of "+name+" saved.")
}

// readSettings reads the form, or says which field it cannot take.
func (s *Server) readSettings(r *http.Request, m plugin.Manifest, saved map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, set := range m.Settings {
		refuse := func(err error) error { return fmt.Errorf("%s: %w", set.Label, err) }
		raw := strings.TrimSpace(r.FormValue("set_" + set.Key))
		var v any = raw
		switch set.Type {
		case plugin.TypeBool:
			v = raw == "1"
		case plugin.TypeTags:
			v = strings.Fields(raw)
		case plugin.TypeInt:
			if raw == "" {
				if set.Required {
					return nil, refuse(errNeeded)
				}
				continue
			}
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return nil, refuse(errors.New("it takes a whole number"))
			}
			v = n
		case plugin.TypeSecret:
			text := r.FormValue("set_" + set.Key)
			kept, held := saved[set.Key].(string)
			if r.FormValue("replace_"+set.Key) != "1" {
				text = kept
			}
			// Left out, its default stays in force: the form never shows it.
			byDefault, _ := set.Default.(string)
			if text == "" && (set.Required && byDefault != "" || !set.Required && !held) {
				continue
			}
			v = text
		}
		v, err := set.Value(v)
		if err != nil {
			return nil, refuse(err)
		}
		text, isText := v.(string)
		tags, isTags := v.([]string)
		if empty := isText && text == "" || isTags && len(tags) == 0; empty {
			if set.Required {
				return nil, refuse(errNeeded)
			}
		}
		out[set.Key] = v
	}
	// After the rest: a folder and a collection are looked up in the gallery
	// another setting names.
	for _, set := range m.Settings {
		if text, ok := out[set.Key].(string); ok && text != "" {
			if err := s.settingExists(set, text, settingsGallery(m, out)); err != nil {
				return nil, fmt.Errorf("%s: %w", set.Label, err)
			}
		}
	}
	return out, nil
}

var errNeeded = errors.New("it is needed")

// settingsGallery is the gallery a plugin's settings are about, "" when none
// of them names one.
func settingsGallery(m plugin.Manifest, values map[string]any) string {
	for _, set := range m.Settings {
		if name, _ := values[set.Key].(string); set.Type == plugin.TypeGallery && name != "" {
			return name
		}
	}
	return ""
}

func (s *Server) settingExists(set plugin.Setting, text, in string) error {
	switch set.Type {
	case plugin.TypeSearch:
		if bad := search.Unreadable(text); len(bad) > 0 {
			return errors.New("the search does not read: " + strings.Join(bad, ", "))
		}
	case plugin.TypeGallery:
		if s.get(text) == nil {
			return fmt.Errorf("there is no gallery %q", text)
		}
	case plugin.TypeFolder:
		return s.heldIn(in, "folder", text, func(cx *library.Gallery) bool {
			dir, err := cx.Boundary().ResolveSubdir(text)
			if err != nil {
				return false
			}
			fi, err := os.Stat(dir)
			return err == nil && fi.IsDir()
		})
	case plugin.TypeCollection:
		return s.heldIn(in, "collection", text, func(cx *library.Gallery) bool {
			ids, err := db.QueryIDs(cx.DB.Read, `SELECT image_id FROM image_collections WHERE name = ? LIMIT 1`, text)
			return err == nil && len(ids) > 0
		})
	}
	return nil
}

// heldIn looks in the named gallery, or in each when the plugin names none.
func (s *Server) heldIn(name, what, text string, held func(*library.Gallery) bool) error {
	if name == "" {
		if slices.ContainsFunc(s.allContexts(), held) {
			return nil
		}
		return fmt.Errorf("no gallery has a %s %q", what, text)
	}
	if cx := s.get(name); cx != nil && held(cx) {
		return nil
	}
	return fmt.Errorf("%s has no %s %q", name, what, text)
}

var contract2Classes = []string{apitoken.ClassPlugin, apitoken.ClassPluginPaired}

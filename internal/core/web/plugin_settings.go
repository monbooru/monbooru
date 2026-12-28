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

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/moncore/apitoken"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/monwire/plugin"
)

// pluginSettings answers a plugin's own settings, secrets included.
func (s *Library[C]) PluginSettings(w http.ResponseWriter, r *http.Request) {
	p, _ := s.Plugin(plugins.Of(r))
	m, _ := p.Approved()
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"values": plugins.Values(m, p.Settings)})
}

// sendSettings hands the plugin its settings as they are when its turn comes.
// What went wrong is on its row.
func (s *Library[C]) SendSettings(name string) {
	defer s.Peers.Sending(name)()
	p, ok := s.Plugin(name)
	m, approved := p.Approved()
	base := s.PluginBase(p)
	if !ok || !approved || len(m.Settings) == 0 || base == "" || p.PeerToken == "" {
		return
	}
	err := plugins.CallSettings(context.Background(), name, base, p.PeerToken, plugins.Values(m, p.Settings))
	err = s.Peers.MaskError(name, err)
	if s.PluginBase(p) != base {
		return
	}
	s.Peers.Note(name, "settings", err)
	if err != nil {
		logx.Warnf("plugin %s: its settings were not taken: %v", name, err)
	}
}

// resendPluginSettings gives each plugin its settings again, after a gallery
// rename.
func (s *Library[C]) resendPluginSettings() {
	for _, p := range s.Plugins() {
		if len(p.Settings) > 0 {
			go s.SendSettings(p.Name)
		}
	}
}

// pluginSecrets are the words of a plugin's that no log line may carry.
func (s *Library[C]) PluginSecrets(name string) []string {
	p, ok := s.Plugin(name)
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

type SettingField struct {
	plugin.Setting
	ID, Value string
	On, Set   bool
	Options   []string
}

// Blank is a choice that can be left open, or whose value is gone: the
// browser would show the first option in its place.
func (f SettingField) Blank() bool { return !f.Required || !slices.Contains(f.Options, f.Value) }

func (f SettingField) Digits() int {
	if f.Max == nil {
		return 10
	}
	n := len(strconv.FormatInt(*f.Max, 10))
	if f.Min != nil {
		n = max(n, len(strconv.FormatInt(*f.Min, 10)))
	}
	return n
}

func (s *Library[C]) settingFields(idPrefix string, m plugin.Manifest, saved map[string]any) []SettingField {
	values := plugins.Values(m, saved)
	out := make([]SettingField, 0, len(m.Settings))
	for _, set := range m.Settings {
		f := SettingField{Setting: set, ID: idPrefix + set.Key, Options: set.Choices}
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
			for _, g := range s.Galleries() {
				f.Options = append(f.Options, g.Name)
			}
		}
		out = append(out, f)
	}
	return out
}

func (s *Library[C]) PluginSettingsDialog(w http.ResponseWriter, r *http.Request) {
	p, _ := s.Plugin(r.PathValue("name"))
	m, ok := p.Approved()
	if !ok || len(m.Settings) == 0 {
		http.Error(w, "No settings.", http.StatusNotFound)
		return
	}
	s.RenderTemplate(w, "partials/plugin_settings_dialog.html", map[string]any{"Name": p.Name, "Fields": s.settingFields("plugin-setting-", m, p.Settings)})
}

func (s *Library[C]) PluginSettingsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	name := r.PathValue("name")
	p, _ := s.Plugin(name)
	m, ok := p.Approved()
	if !ok {
		shell.WriteInlineFlash(w, "err", name+" has no settings.")
		return
	}
	values, err := s.readSettings(r, m, p.Settings)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	if err := s.WithConfig(func(c *C) error {
		cur := plugins.Find(*s.pluginsOf(c).PluginBlocks(), name)
		if cur == nil || cur.Manifest != p.Manifest {
			return errors.New(name + " changed while you were editing, open its settings again")
		}
		cur.Settings = values
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("plugins: settings of %s saved from %s", name, session.ClientIP(r))
	go s.SendSettings(name)
	shell.SetDialogSavedTrigger(w, "token-saved", "plugin-dialog")
	shell.WriteActionFlash(w, "ok", "Settings of "+name+" saved.")
}

func (s *Library[C]) readSettings(r *http.Request, m plugin.Manifest, saved map[string]any) (map[string]any, error) {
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

func settingsGallery(m plugin.Manifest, values map[string]any) string {
	for _, set := range m.Settings {
		if name, _ := values[set.Key].(string); set.Type == plugin.TypeGallery && name != "" {
			return name
		}
	}
	return ""
}

func (s *Library[C]) settingExists(set plugin.Setting, text, in string) error {
	switch set.Type {
	case plugin.TypeSearch:
		if bad := search.Unreadable(text); len(bad) > 0 {
			return errors.New("the search does not read: " + strings.Join(bad, ", "))
		}
	case plugin.TypeGallery:
		if s.Get(text) == nil {
			return fmt.Errorf("there is no gallery %q", text)
		}
	case plugin.TypeFolder:
		return s.heldIn(in, "folder", text, func(cx *gallery.Gallery) bool {
			dir, err := cx.Boundary().ResolveSubdir(text)
			if err != nil {
				return false
			}
			fi, err := os.Stat(dir)
			return err == nil && fi.IsDir()
		})
	case plugin.TypeCollection:
		return s.heldIn(in, "collection", text, func(cx *gallery.Gallery) bool {
			ids, err := db.QueryIDs(cx.DB.Read, `SELECT image_id FROM image_collections WHERE name = ? LIMIT 1`, text)
			return err == nil && len(ids) > 0
		})
	}
	return nil
}

func (s *Library[C]) heldIn(name, what, text string, held func(*gallery.Gallery) bool) error {
	if name == "" {
		if slices.ContainsFunc(s.AllContexts(), held) {
			return nil
		}
		return fmt.Errorf("no gallery has a %s %q", what, text)
	}
	if cx := s.Get(name); cx != nil && held(cx) {
		return nil
	}
	return fmt.Errorf("%s has no %s %q", name, what, text)
}

var Contract2Classes = []string{apitoken.ClassPlugin, apitoken.ClassPluginPaired}

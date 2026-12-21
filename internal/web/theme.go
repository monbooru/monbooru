package web

import (
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/webui"
	webFS "github.com/monbooru/monbooru/web"
)

const builtinLightDir = "static/light"

// themeVars are the custom properties a theme sets: the stable surface
// the themes registry builds on, beside one --cat-<hex> per built-in
// category colour. Rules and every other variable may change in any
// release. The nav hues have no default in main.css.
var themeVars = append(slices.Clone(webui.ThemeVars),
	"--monloader", "--tagger", "--plugin", "--fav", "--remove", "--alternate", "--media-bg",
	"--nav-images", "--nav-inbox", "--nav-categories", "--nav-tags",
	"--nav-collections", "--nav-relations", "--nav-settings",
)

var builtinThemes = []webui.Theme{
	{Name: "dark", Builtin: true},
	{Name: "light", Builtin: true, Path: builtinLightDir + "/theme.css"},
}

var builtinArt = map[string]string{"dark": "/static/", "light": "/static/light/"}

var ownScheme = func() string {
	sheet, _ := fs.ReadFile(webFS.FS, "static/main.css")
	return webui.SheetScheme(sheet, "")
}()

var mascotFaces = []string{"hello", "lost", "sleep", "panic", "sparkle-head"}

func (s *Server) themesDir() string { return s.configSubdir("themes") }

// A deleted copy is not rebuilt.
func (s *Server) seedThemesDir() {
	logNotes(webui.SeedTheme(webFS.FS, builtinLightDir, []string{"theme.css"}, s.themesDir(), "light"))
}

func logNotes(notes []webui.Note) {
	for _, n := range notes {
		logNote(n)
	}
}

func logNote(n webui.Note) {
	if n.Warn {
		logx.Warnf("%s", n.Text)
	} else {
		logx.Infof("%s", n.Text)
	}
}

func (s *Server) newThemes() *webui.Themes {
	return &webui.Themes{
		Builtin: builtinThemes, Art: builtinArt, Faces: mascotFaces,
		FS: webFS.FS, Own: ownScheme, Version: assetVersion,
		Dir: s.themesDir, Name: s.themeName, Log: logNote,
		// An archive gives every theme it unpacks one mtime.
		Cache: func(w http.ResponseWriter, t webui.Theme, path, kind string) {
			api.SetGalleryScopedCache(w, "custom", kind+"-"+url.PathEscape(t.Name), path)
		},
	}
}

func (s *Server) themeName() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return strings.TrimSpace(s.cfg.Server.Theme)
}

// themeCSS is empty under the built-in look, whose rules are in the app's own
// sheets: a plugin's page links it whichever theme is on.
func (s *Server) themeCSS(w http.ResponseWriter, r *http.Request) {
	if s.themes.Active().Path == "" {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		return
	}
	s.themes.ServeCSS(w, r)
}

// themePreviewBase is where Settings shows each installed theme, as
// <name>/preview, with its <name>/theme.css and <name>/logo.png.
const themePreviewBase = "/settings/themes/"

func (s *Server) themePreview(w http.ResponseWriter, r *http.Request) {
	name, file := r.PathValue("name"), r.PathValue("file")
	if file != "preview" {
		s.themes.ServeNamed(w, r, name, file)
		return
	}
	t, found := webui.FindTheme(s.themes.List(), name)
	if !found {
		http.NotFound(w, r)
		return
	}
	s.renderTemplate(w, "theme_preview", map[string]any{"Name": t.Name, "Logo": s.themes.PreviewLogo(t, themePreviewBase)})
}

func (s *Server) settingsThemePost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("theme"))
	if name != "" && !slices.ContainsFunc(s.themes.List(), func(e webui.Theme) bool { return e.Name == name }) {
		themeRefused(w, "No theme named "+name+".")
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
		c.Server.Theme = name
		return nil
	}); err != nil {
		themeRefused(w, "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: theme set to %q", name)
	setFlashHeader(w, "Theme set to "+s.themes.Active().Name+".", "ok", nil)
	backToThemes(w)
	w.WriteHeader(http.StatusNoContent)
}

func backToThemes(w http.ResponseWriter) {
	w.Header().Set("HX-Redirect", "/settings#themes")
	w.Header().Set("HX-Refresh", "true")
}

func (s *Server) settingsThemeRemovePost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("theme"))
	if err := s.themes.Remove(name); err != nil {
		themeRefused(w, "Could not remove "+name+": "+err.Error()+".")
		return
	}
	logx.Infof("settings: theme %q removed", name)
	setFlashHeader(w, "Removed theme "+name+".", "ok", nil)
	backToThemes(w)
	w.WriteHeader(http.StatusNoContent)
}

// The cluster's buttons swap nothing.
func themeRefused(w http.ResponseWriter, msg string) {
	w.Header().Set("HX-Retarget", "#action-flash")
	w.Header().Set("HX-Reswap", "innerHTML")
	writeInlineFlash(w, "err", msg)
}

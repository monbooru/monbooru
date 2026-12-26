// Package pages serves the text app's library pages on the core's web
// layer alone: the grid, the tags, the collections and the settings.
package pages

import (
	"embed"
	"html/template"
	"io/fs"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/textapp"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/moncore/apitoken"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
)

// Settings is the text app's settings file.
type Settings struct {
	SetupDone      bool                   `toml:"setup_done"`
	Server         appconfig.Server       `toml:"server"`
	Auth           appconfig.Auth         `toml:"auth"`
	Log            appconfig.Log          `toml:"log"`
	Desktop        appconfig.Desktop      `toml:"desktop"`
	DefaultGallery string                 `toml:"default_gallery"`
	Galleries      []gallery.GalleryEntry `toml:"galleries"`
	Paths          gallery.PathsConfig    `toml:"paths"`
	Gallery        gallery.GalleryConfig  `toml:"gallery"`
	UI             gallery.UIConfig       `toml:"ui"`
	EventsRead     string                 `toml:"events_read"`
	Plugins        []plugins.PluginConfig `toml:"plugins"`

	loaded appconfig.Loaded
}

// PluginBlocks are the plugins' blocks of the settings.
func (c *Settings) PluginBlocks() *[]plugins.PluginConfig { return &c.Plugins }

// APITokens are the settings' tokens.
func (c *Settings) APITokens() apitoken.List { return c.Auth.Tokens }

// KeepPluginSteps keeps no step: the text app has no daily pass.
func (c *Settings) KeepPluginSteps(string, func(string) bool) {}

// EnvPinned names the variable that set key, "" for none.
func (c *Settings) EnvPinned(key string) string { return c.loaded.Pinned(key) }

// Entries are the galleries with their database and thumbnails under the
// data folder.
func (c *Settings) Entries() []gallery.GalleryEntry {
	out := slices.Clone(c.Galleries)
	for i := range out {
		dir := filepath.Join(c.Paths.DataPath, out[i].Name)
		out[i].DBPath, out[i].ThumbnailsPath = filepath.Join(dir, textapp.Name+".db"), filepath.Join(dir, "thumbnails")
	}
	return out
}

// Open reads the settings at path, made on first use with one gallery,
// texts, over textsDir and its data under dataDir.
func Open(dataDir, textsDir, path string) (*Settings, error) {
	return Loader.Load(path, "", func(c *Settings) {
		c.Paths.DataPath = dataDir
		c.Galleries = []gallery.GalleryEntry{{Name: c.DefaultGallery, GalleryPath: textsDir}}
	})
}

// Loader reads and writes the settings file.
var Loader = &appconfig.Loader[Settings]{
	App: textapp.Name,
	Defaults: func(bool) *Settings {
		return &Settings{
			SetupDone: true,
			Server:    appconfig.Server{BindAddress: "127.0.0.1:0"},
			Auth:      appconfig.DefaultAuth(), Log: appconfig.DefaultLog(), Desktop: appconfig.DefaultDesktop(),
			DefaultGallery: "texts",
			Gallery:        gallery.GalleryConfig{MaxFileSizeMB: 64, Ignore: slices.Clone(gallery.DefaultIgnore)},
			UI:             gallery.UIConfig{PageSize: 40, ThumbnailFit: "square"},
		}
	},
	Shared: func(c *Settings) appconfig.Shared {
		return appconfig.Shared{SetupDone: &c.SetupDone, Server: &c.Server, Auth: &c.Auth, Log: &c.Log, Desktop: &c.Desktop, Loaded: &c.loaded}
	},
}

//go:embed static templates
var own embed.FS

var static = func() fs.FS {
	sub, err := fs.Sub(own, "static")
	if err != nil {
		panic(err)
	}
	return sub
}()

// Server is the text app's web server.
type Server struct {
	*web.Library[Settings]
}

// New serves the settings conf holds, saved at configPath.
func New(conf *appconfig.Provider[Settings], configPath string, jm *jobs.Manager) (*Server, error) {
	textapp.Wire()
	staticFS := shell.Stack(web.Static, static, map[string]string{"main.css": "textapp.css"})
	assets := webui.AssetVersion(web.FS, own, webui.Static, shell.Static)
	funcs := web.TemplateFuncs()
	maps.Copy(funcs, webui.Funcs(assets))
	maps.Copy(funcs, link.Funcs)
	tmpl, err := shell.Parse(funcs, shell.Layer{FS: link.Templates, Patterns: []string{"*.html"}}, web.Pages, shell.Layer{FS: own, Patterns: []string{"templates/*.html"}})
	if err != nil {
		return nil, err
	}
	s := &Server{}
	s.Library = web.NewLibrary(nil, jm, web.LibraryOptions[Settings]{
		Sections: func(c *Settings) web.Sections {
			return web.Sections{DefaultGallery: &c.DefaultGallery, Galleries: c.Entries(), Paths: &c.Paths,
				Gallery: &c.Gallery, UI: &c.UI, EventsRead: &c.EventsRead, Plugins: c}
		},
		GalleryHeader: "X-Textapp-Gallery",
	})
	s.Server = shell.New(shell.Options[Settings]{
		App: textapp.Name, Name: "Texts", Title: "Texts",
		Settings: Loader, Conf: conf, ConfigPath: configPath,
		Frame:     shell.Frame{Version: "dev", Sidebar: true, NotFound: shell.NotFoundText{Back: "gallery", Chord: "g g"}},
		Templates: tmpl, Static: staticFS, Assets: assets,
		Themes: shell.Themes{
			Builtin: []theme.Theme{{Name: "dark", Builtin: true}},
			Art:     map[string]string{"dark": "/static/"},
			FS:      static,
			Route:   "/settings/theme",
		},
		Tokens: shell.Tokens[Settings]{
			Scopes: []string{monwire.ScopeRead, monwire.ScopeWrite, monwire.ScopeDelete},
			ScopeNotes: map[string]string{
				monwire.ScopeRead:   "read - all GET endpoints",
				monwire.ScopeWrite:  "write - create and modify",
				monwire.ScopeDelete: "delete - destructive actions",
			},
		},
		SetupRefusal: textapp.Name + " is not set up yet",
		ReadLock:     s.ReadLock,
		NotFound:     shell.NotFound{Data: func(r *http.Request) any { return s.Base(r, "", "Not found") }},
	})
	s.Peers = plugins.NewPeers(s.PluginCallbackURL, s.Done())
	cfg := conf.Current()
	if s.Set, err = gallery.OpenSet(setHost{s}, jm, cfg.Entries(), cfg.DefaultGallery); err != nil {
		return nil, err
	}
	s.SyncEventTypes()
	return s, nil
}

// Handler answers every route: the frame's and the library's.
func (s *Server) Handler() http.Handler {
	rt := s.NewRoutes()
	s.register(rt)
	return s.Wrap(rt)
}

func (s *Server) register(rt web.Table) {
	s.Register(rt)
	s.RegisterRoutes(rt)
	rt.Read("GET /settings", s.settings)
}

// Close ends the jobs and the waits, then closes the galleries.
func (s *Server) Close() {
	s.EndWaits()
	s.Jobs.Cancel()
	s.Jobs.WaitIdle(5 * time.Second)
	s.Peers.StopAll()
	s.Set.Close()
}

type settingsData struct {
	web.BaseData
	Settings     shell.Settings
	Galleries    []web.GalleryRow
	Config       *Settings
	UploadFolder webui.FolderPicker
	Flash        template.HTML
	DataFree     uint64
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	base := s.Base(r, "settings", "Settings - "+s.AppName())
	s.RenderTemplate(w, "shell/settings", settingsData{
		BaseData: base,
		Settings: s.SettingsPage(r,
			shell.Section{ID: "general", Title: "General", Template: "settings/general"},
			shell.Section{ID: "galleries", Title: "Galleries", Template: "settings/galleries"},
			shell.Section{ID: "auth", Title: "Authentication", Template: shell.AuthTemplate},
		),
		Galleries:    s.GalleryRowsWithSnapshot(s.ActiveGallery(), base.VisibleCount, base.TagCount),
		Config:       s.Conf.Current(),
		UploadFolder: s.FolderPicker("default-upload"),
		DataFree:     dataFree(s.Conf.Current().Paths.DataPath),
	})
}

func dataFree(path string) uint64 {
	_, free, err := desktop.DiskUsage(path)
	if err != nil {
		return 0
	}
	return free
}

type setHost struct{ s *Server }

func (h setHost) Layout() gallery.Layout {
	c := h.s.Conf.Current()
	return gallery.Layout{Galleries: c.Entries(), DataPath: c.Paths.DataPath, ThemesDir: h.s.ThemesDir(),
		PluginsDir: h.s.PluginsDir(), ImportDir: filepath.Join(c.Paths.DataPath, "import"), Ignore: slices.Clone(c.Gallery.Ignore)}
}

func (h setHost) Background(name string) gallery.Background { return h.s.Background(name) }

func (h setHost) DefaultGallery() string { return h.s.DefaultGallery() }

func (h setHost) Added(g gallery.GalleryEntry) error {
	return h.s.WithConfig(func(c *Settings) error {
		c.Galleries = append(c.Galleries, gallery.GalleryEntry{Name: g.Name, GalleryPath: g.GalleryPath})
		return nil
	})
}

func (h setHost) Removed(name string) error {
	return h.s.WithConfig(func(c *Settings) error {
		c.Galleries = slices.DeleteFunc(c.Galleries, func(g gallery.GalleryEntry) bool { return g.Name == name })
		return nil
	})
}

func (h setHost) Repointed(name, galleryPath string) error {
	return h.s.WithConfig(func(c *Settings) error {
		for i := range c.Galleries {
			if c.Galleries[i].Name == name {
				c.Galleries[i].GalleryPath = galleryPath
			}
		}
		return nil
	})
}

func (h setHost) Renamed(oldName, newName, _, _ string) error {
	return h.s.WithConfig(func(c *Settings) error {
		for i := range c.Galleries {
			if c.Galleries[i].Name == oldName {
				c.Galleries[i].Name = newName
			}
		}
		if c.DefaultGallery == oldName {
			c.DefaultGallery = newName
		}
		return nil
	})
}

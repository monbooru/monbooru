// Command monbooru serves the galleries, in the server, desktop or
// portable profile.
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
	_ "time/tzdata"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/jobs"
	internalweb "github.com/monbooru/monbooru/internal/web"
	"github.com/monbooru/monbooru/internal/wiring"
	"github.com/monbooru/moncore/app"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire"
)

func main() {
	wiring.Monbooru()
	app.Run(describe())
}

func describe() *app.App[config.Config] {
	return &app.App[config.Config]{
		Name:           appName,
		Build:          app.Build{Version: internalweb.Version, Package: internalweb.Package, Variant: internalweb.Variant},
		DefaultDesktop: defaultDesktop == "true",
		Port:           monwire.PortMonbooru,
		Commands: []app.Command{{
			Name:  "plugin",
			Usage: "plugin check <folder>",
			Help:  "say what this monbooru makes of a plugin's folder",
			Run:   func(args []string) int { return runPlugin(args, os.Stdout, os.Stderr) },
		}},
		Settings:    config.File(),
		DesktopSeed: desktopSeed,
		HostSeed:    hostSeed,
		Loaded:      loaded,
		Serve:       serve,
	}
}

func loaded(st *app.Start, cfg *config.Config) {
	if st.Layout.Portable {
		portableGallery(st.Layout, cfg)
	}
	logx.Infof("config: bind=%s galleries=%d default=%q models=%s log=%s",
		cfg.Server.BindAddress, len(cfg.Galleries), cfg.DefaultGallery, cfg.Paths.ModelPath, cfg.Log.Level)
}

func serve(st *app.Start, conf *appconfig.Provider[config.Config]) (*app.Running, error) {
	profile := shell.Desktop{Active: st.Desktop, LogDir: st.Layout.LogDir}
	srv, err := internalweb.NewServer(conf, st.ConfigPath, jobs.NewManager(), profile, st.Build.Label())
	if err != nil {
		if st.Fresh && st.Container {
			logx.Warnf("monbooru wrote %s with default settings meant for the docker image.", st.ConfigPath)
			logx.Warnf("edit gallery_path (your images), paths.data_path (db + thumbnails) and paths.model_path (optional auto-taggers), then run it again. docs: %s", internalweb.DocURL)
		}
		return nil, fmt.Errorf("creating web server: %v", err)
	}
	srv.StartWatchers()
	return running(srv), nil
}

func running(srv *internalweb.Server) *app.Running {
	return &app.Running{
		Server: srv,
		HTTP: func(h *http.Server) {
			// HTTP/2 without TLS too: a LAN address has none, and one booru
			// client app speaks only HTTP/2 to a Danbooru site on some
			// Android builds.
			var protocols http.Protocols
			protocols.SetHTTP1(true)
			protocols.SetUnencryptedHTTP2(true)
			h.Protocols = &protocols
			// Headers only: an upload or import body can take minutes on a
			// slow link.
			h.ReadHeaderTimeout = 30 * time.Second
			// No WriteTimeout: some responses run for minutes on a large
			// library.
			h.IdleTimeout = 120 * time.Second
		},
		Stopping: srv.EndWaits,
		Close:    srv.Close,
	}
}

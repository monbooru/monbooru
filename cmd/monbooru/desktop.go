package main

import (
	"cmp"
	"os"
	"path/filepath"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/moncore/desktop"
	"github.com/monbooru/moncore/logx"
)

const appName = "monbooru"

// Stamped "true" at link time (-X) by the desktop artifacts.
var defaultDesktop string

// A portable install keeps the config package's relative paths: OS-native
// ones would pin the folder to the machine it was first run on.
func desktopSeed(l desktop.Layout) func(*config.Config) {
	return func(cfg *config.Config) {
		if !l.Portable {
			cfg.Paths.DataPath = l.DataDir
			cfg.Paths.ModelPath = filepath.Join(l.DataDir, "models")
			cfg.Galleries[0].GalleryPath = seedGalleryDir(l)
		}
		cfg.Schedule.Mode = schedule.ScheduleAtTimeCatchup
		// A desktop bug report carries only the log, which warn leaves empty.
		cfg.Log.Level = "info"
	}
}

// Only the folder the archive promises: a gallery on a disk that is not
// mounted must stay degraded.
func portableGallery(l desktop.Layout, cfg *config.Config) {
	g := cfg.FindGallery(cfg.DefaultGallery)
	if g == nil {
		return
	}
	dir := filepath.Join(l.ConfigDir, "gallery")
	if g.GalleryPath != dir {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logx.Warnf("could not create a gallery folder at %s: %v", dir, err)
	}
}

// Created, not only named: a missing gallery folder boots into degraded mode.
func seedGalleryDir(l desktop.Layout) string {
	base := cmp.Or(desktop.UserDir("PICTURES"), l.DataDir)
	dir := filepath.Join(base, appName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		dir = filepath.Join(l.DataDir, "gallery")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logx.Warnf("could not create a gallery folder at %s: %v", dir, err)
		}
	}
	return dir
}

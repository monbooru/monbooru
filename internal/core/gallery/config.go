package gallery

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/moncore/logx"
)

type PathsConfig struct {
	DataPath  string `toml:"data_path"`
	ModelPath string `toml:"model_path"`
}

type GalleryEntry struct {
	Name           string `toml:"name"`
	GalleryPath    string `toml:"gallery_path"`
	DBPath         string `toml:"-"`
	ThumbnailsPath string `toml:"-"`
}

type GalleryConfig struct {
	WatchEnabled        bool   `toml:"watch_enabled"`
	MaxFileSizeMB       int    `toml:"max_file_size_mb"`
	DefaultUploadFolder string `toml:"default_upload_folder"`
	DefaultUploadName   string `toml:"default_upload_name"`
	RenameOnIngest      bool   `toml:"rename_on_ingest"`
	AutoMetaTags        bool   `toml:"auto_meta_tags"`
	// No omitempty: a saved `ignore = []` must not reload as the default list.
	Ignore []string `toml:"ignore"`
}

type UIConfig struct {
	PageSize             int    `toml:"page_size"`
	ThumbnailFit         string `toml:"thumbnail_fit"`
	HideAliasSuggestions bool   `toml:"hide_alias_suggestions"`

	SkipConfirmRemoveTags  bool `toml:"skip_confirm_remove_tags"`
	SkipConfirmDeleteImage bool `toml:"skip_confirm_delete_image"`
}

var DefaultIgnore = []string{
	"@eaDir", "#recycle", "#snapshot", "@Recycle", ".@__thumb", "$RECYCLE.BIN",
	".Trash-*", ".Trashes", ".zfs", ".snapshots", ".stversions", ".thumbnails", "._*",
}

// Relative on purpose: a moved folder or a new drive letter must not
// break them.
const (
	portableDataDir    = "data"
	PortableGalleryDir = "gallery"
)

func PortableDefaults(paths *PathsConfig, first *GalleryEntry) {
	paths.DataPath = portableDataDir
	paths.ModelPath = filepath.Join(portableDataDir, "models")
	first.GalleryPath = PortableGalleryDir
}

func EditLists(lists map[string][]string, edit func([]string) []string) map[string][]string {
	if lists == nil {
		return nil
	}
	out := make(map[string][]string, len(lists))
	for key, names := range lists {
		out[key] = edit(names)
	}
	return out
}

// RenameIn and DropFrom return a new list: a config snapshot may still be
// reading the old one.
func RenameIn(names []string, oldName, newName string) []string {
	if !slices.Contains(names, oldName) {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n == oldName {
			n = newName
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func DropFrom(names []string, name string) []string {
	if !slices.Contains(names, name) {
		return names
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == name })
}

func (p PathsConfig) DerivePaths(name string) (dbPath, thumbnailsPath string) {
	dir := filepath.Join(p.DataPath, name)
	return filepath.Join(dir, db.AppName()+".db"), filepath.Join(dir, "thumbnails")
}

var folderNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidateFolderName guards a name that becomes a folder a removal deletes.
func ValidateFolderName(kind, name string) error {
	if name == "" {
		return fmt.Errorf("%s name must not be empty", kind)
	}
	if !folderNameRe.MatchString(name) {
		return fmt.Errorf("%s name %q must match [A-Za-z0-9_-]+", kind, name)
	}
	return nil
}

func ValidateGalleryName(name string) error { return ValidateFolderName("gallery", name) }

// PluginDataDir is the folder of the data path where plugins keep their own.
const PluginDataDir = "plugin-data"

// ValidateNewGalleryName also refuses the name whose folder plugins keep
// their data in: removing that gallery would take theirs.
func ValidateNewGalleryName(name string) error {
	if strings.EqualFold(name, PluginDataDir) {
		return fmt.Errorf("gallery name %q is reserved", name)
	}
	return ValidateGalleryName(name)
}

func FillDerivedPaths(paths PathsConfig, g *GalleryEntry) {
	g.DBPath, g.ThumbnailsPath = paths.DerivePaths(g.Name)
}

// MaxPageSize stays well under SQLite's 32766-variable limit: a page binds
// one SQL variable per row.
const MaxPageSize = 1000

const (
	DefaultPageSize     = 40
	DefaultThumbnailFit = "natural"
)

func DropInvalidIgnorePatterns(g *GalleryConfig) {
	valid := make([]string, 0, len(g.Ignore))
	for _, p := range g.Ignore {
		if _, err := normalizeIgnorePattern(p); err != nil {
			logx.Warnf("config: dropping gallery.ignore entry: %v", err)
			continue
		}
		valid = append(valid, p)
	}
	g.Ignore, _ = NormalizeIgnore(valid)
}

func NormalizeIgnore(lines []string) ([]string, error) {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		p, err := normalizeIgnorePattern(l)
		if err != nil {
			return nil, err
		}
		if p != "" && !slices.ContainsFunc(out, func(k string) bool { return strings.EqualFold(k, p) }) {
			out = append(out, p)
		}
	}
	return out, nil
}

func normalizeIgnorePattern(p string) (string, error) {
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	if p == "" {
		return "", nil
	}
	if _, err := path.Match(p, ""); err != nil {
		return "", fmt.Errorf("%q is not a valid pattern", p)
	}
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if strings.Trim(seg, "*?") != "" {
			return p, nil
		}
	}
	return "", fmt.Errorf("%q would leave out every file", p)
}

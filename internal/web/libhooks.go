package web

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/galleryext"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/phash"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monbooru/internal/searchkeys"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/upgrade"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/plugin"
)

func (s *Server) libraryOptions() web.LibraryOptions[config.Config] {
	return web.LibraryOptions[config.Config]{
		Sections: func(c *config.Config) web.Sections {
			return web.Sections{DefaultGallery: &c.DefaultGallery, Galleries: c.Entries(), Paths: &c.Paths, Gallery: &c.Gallery, UI: &c.UI, EventsRead: &c.API.EventsRead, Plugins: c}
		},
		GalleryHeader:   api.GalleryHeader,
		Reclaim:         s.reclaimMonloader,
		Source:          s.searchSource,
		SourceLabels:    sourceLabels,
		TagPairs:        s.tagPairsEnabled,
		EditStatus:      editStatus,
		General:         generalOwn,
		RedrawThumbs:    redrawThumbs,
		GalleryRenaming: s.galleryRenaming,
		LinkedImages:    picture.ImageIDsBySourceURL,
		Base:            s.baseExtra,
		GridExtra:       s.gridExtra,
		Suggest:         s.suggestOwn,
		Upload:          "/upload",
		Notices:         s.pairNotices,
		Relations: web.RelationsView{
			Counts:      relationsExtra,
			QueueLabels: []web.QueueLabel{{Source: phash.SourcePhash, Label: "image similarity"}},
			OwnToCopy:   phash.GroupsWithSourcesToCopy,
		},
		Plugins: s.monbooruHost(),
	}
}

func (s *Server) reclaimMonloader() {
	s.ml.Fetches.Prune()
	s.ml.ReconcileAll(s.AllContexts())
}

type monbooruBase struct {
	MonloaderPaired     bool
	MonloaderUsable     bool
	MonloaderConn       string
	MonloaderLight      link.Light
	MonloaderPTR        bool
	MonloaderPTRSyncing bool
	// The render gate, where MonloaderPTR is the live one: a paused or
	// unreachable link reports no PTR, so it counts as present.
	MonloaderPTRPresent bool
	PairNotice          link.Notice
	AutoPairNotice      link.AutoNotice
}

func (s *Server) baseExtra(*http.Request) any {
	ml := s.ml.Status()
	if s.ml.Paused() {
		ml = monloader.Status{Conn: link.ConnPaused}
	}
	paired := s.PairedWith(monloader.App)
	monloaderUsable := s.ml.Usable()
	light := s.monloaderLight(ml.Conn, ml.Version, ml.APIMismatch, ml.Panels())
	light.CheckNow = paired
	return monbooruBase{
		MonloaderPaired:     paired,
		MonloaderUsable:     monloaderUsable,
		MonloaderConn:       ml.Conn,
		MonloaderLight:      light,
		MonloaderPTR:        ml.PTR,
		MonloaderPTRSyncing: ml.PTRSyncing,
		MonloaderPTRPresent: paired && (ml.PTR || ml.PTRSyncing || !monloaderUsable),
		PairNotice:          s.PairNotice(),
		AutoPairNotice:      s.autoPairNotice(),
	}
}

func sourceLabels(cx *gallery.Gallery, ceiling *web.Ceiling) any {
	if ceiling == nil {
		counts, _ := galleryext.SourceLabelCounts(cx)
		return counts
	}
	counts, _ := galleryext.SourceLabelCountsUnder(cx, ceiling)
	return counts
}

func (s *Server) searchSource(cx *gallery.Gallery) search.Source {
	s.cfgMu.RLock()
	backends := s.cfg.LookupBackends(cx.Name)
	s.cfgMu.RUnlock()
	return searchkeys.WithLookups(cx.Source(), backends)
}

type gridExtra struct {
	EnabledTaggers []tagger.TaggerStatus
	TaggersPresent bool
	TaggerReason   string
	AutotagWorkers []tagger.JobWorker
	ViewerPlugins  web.PluginSlotView
	ViewerVariants []viewerVariant
}

func (s *Server) gridExtra(r *http.Request) any {
	enabled, present, reason := tagger.GalleryTaggers(s.cfgSnapshot(), s.ActiveGallery())
	return gridExtra{
		EnabledTaggers: enabled, TaggersPresent: present, TaggerReason: reason, AutotagWorkers: batchAutotagWorkers(),
		ViewerPlugins:  s.PluginSlots(r, plugins.Place{}, plugin.SlotViewerActions),
		ViewerVariants: s.viewerVariants(),
	}
}

func (s *Server) pairNotices() (string, func(w http.ResponseWriter)) {
	n, auto := s.PairNotice(), s.autoPairNotice()
	return n.Key() + auto.Key(), func(w http.ResponseWriter) {
		n.OOB, auto.OOB = true, true
		s.RenderTemplate(w, "link/notice", n)
		s.RenderTemplate(w, "link/auto_notice", auto)
	}
}

func onDemandAmong(ws []tagger.JobWorker) bool {
	return slices.ContainsFunc(ws, func(w tagger.JobWorker) bool { return w.OnDemand })
}

func batchAutotagWorkers() []tagger.JobWorker {
	if ws := tagger.CurrentPool().JobWorkers(); len(ws) > 1 || onDemandAmong(ws) {
		return ws
	}
	return nil
}

func imageAutotagWorkers() []tagger.JobWorker {
	if ws := tagger.CurrentPool().JobWorkers(); onDemandAmong(ws) {
		return ws
	}
	return nil
}

func (s *Server) suggestOwn(key, valPrefix string) ([]webui.SuggestItem, bool) {
	switch key {
	// A label repeating an expansion (user) keeps only the expansion row.
	case "tagged", "autotagged":
		labels := s.queryTaggerLabels(valPrefix, 10, key == "autotagged")
		labels = slices.DeleteFunc(labels, func(l string) bool {
			return slices.Contains(keys.Expansions[key], strings.ToLower(l))
		})
		return append(web.ExpansionRows(key, valPrefix), web.QuotedLabelRows(key, labels)...), true
	case "source":
		return append(web.ExpansionRows(key, valPrefix), web.QuotedLabelRows("source", s.querySourceLabels(valPrefix, 10))...), true
	case "model":
		return web.QuotedLabelRows("model", s.querySDStringField("model", "model_checkpoint", valPrefix, 10, false)), true
	case "comfyui":
		return web.QuotedLabelRows("comfyui", s.queryComfyTerms(valPrefix, 10)), true
	case "sampler":
		return web.QuotedLabelRows("sampler", s.querySDStringField("sampler", "sampler", valPrefix, 10, false)), true
	// Empty prefix lists nothing: a DISTINCT over prompts scans every row.
	case "prompt":
		if valPrefix == "" {
			return nil, true
		}
		return web.QuotedLabelRows("prompt", s.querySDStringField("prompt", "prompt", valPrefix, 10, true)), true
	}
	return nil, false
}

func applyRelationsConfig(rc config.RelationsConfig) {
	phash.IncrementalProbeDistance.Store(int32(rc.DefaultDistance))
	phash.IncrementalProbeEnabled.Store(rc.IncrementalOnIngest)
}

func (s *Server) galleryRenaming(oldName, newName string) func(context.Context) string {
	g := s.cfgSnapshot().FindGallery(oldName)
	shared := g != nil && g.Booru
	return func(ctx context.Context) string {
		notes := ""
		if err := s.ml.GalleryRenamed(ctx, oldName, newName); err != nil {
			logx.Warnf("gallery: telling monloader about the rename of %q: %v", oldName, err)
			notes = fmt.Sprintf(" monloader could not be told, so its default gallery and site targets still name %s.", oldName)
		}
		if shared {
			notes += " Its Danbooru compatible address is off now: turn it on again in Authentication and give the apps the new one."
		}
		return notes
	}
}

func redrawThumbs(ctx context.Context, cx *gallery.Gallery, progress func(processed, total int)) (rebuilt, failed, total int, err error) {
	d, err := rebuildThumbs(ctx, cx, progress)
	return d.rebuilt, d.failed, d.total, err
}

func renameGalleryInConfig(cfg *config.Config, oldName, newName, newDB, newThumbs string) {
	if g := cfg.FindGallery(oldName); g != nil {
		g.Name, g.DBPath, g.ThumbnailsPath = newName, newDB, newThumbs
		// The Danbooru address is bound to the name: after two renames an
		// old one would open the gallery that took the name.
		g.Booru = false
	}
	if cfg.DefaultGallery == oldName {
		cfg.DefaultGallery = newName
	}
	cfg.RenameGalleryRefs(oldName, newName)
}

type setHost struct{ s *Server }

func (h setHost) Layout() gallery.Layout {
	s := h.s
	c := s.cfgSnapshot()
	return gallery.Layout{
		Galleries:   c.Entries(),
		DataPath:    c.Paths.DataPath,
		ModelPath:   c.Paths.ModelPath,
		ThemesDir:   s.ThemesDir(),
		PluginsDir:  s.PluginsDir(),
		ImportDir:   s.ImportDir(),
		Ignore:      slices.Clone(c.Gallery.Ignore),
		DerivePaths: c.Paths.DerivePaths,
	}
}

func (h setHost) Background(name string) gallery.Background { return h.s.Background(name) }

func (h setHost) DefaultGallery() string { return h.s.DefaultGallery() }

func (h setHost) Added(g gallery.GalleryEntry) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		cfg.Galleries = append(cfg.Galleries, config.Gallery{GalleryEntry: g})
		return nil
	})
}

func (h setHost) Removed(name string) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		cfg.Galleries = slices.DeleteFunc(cfg.Galleries, func(g config.Gallery) bool { return g.Name == name })
		cfg.DropGalleryRefs(name)
		return nil
	})
}

func (h setHost) Repointed(name, galleryPath string) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		if g := cfg.FindGallery(name); g != nil {
			g.GalleryPath = galleryPath
		}
		return nil
	})
}

func (h setHost) Renamed(oldName, newName, dbPath, thumbnailsPath string) error {
	return h.s.WithConfig(func(cfg *config.Config) error {
		renameGalleryInConfig(cfg, oldName, newName, dbPath, thumbnailsPath)
		return nil
	})
}

func generalOwn(c *config.Config, r *http.Request) func() {
	if c.EnvPinned("gallery.auto_meta_tags") == "" {
		c.Gallery.AutoMetaTags = r.FormValue("auto_meta_tags") == "on"
	}
	on := c.Gallery.AutoMetaTags
	return func() { picture.MetaTagsEnabled.Store(on) }
}

func editStatus(err error) int {
	switch {
	case errors.Is(err, picture.ErrSourceLabelRequired):
		return http.StatusBadRequest
	case errors.Is(err, picture.ErrSourceNotFound), errors.Is(err, picture.ErrAnnotationNotFound):
		return http.StatusNotFound
	}
	return 0
}

// appFuncs are the template functions of monbooru's own parts.
func appFuncs() template.FuncMap {
	return template.FuncMap{
		"isVideo": picture.IsVideoType,
		"phashHex": func(p *int64) string {
			if p == nil {
				return ""
			}
			return fmt.Sprintf("%016x", uint64(*p))
		},
		"upgradable":     upgrade.Eligible,
		"upgradeCompare": upgradeCompare,
		"isPTRSite": func(site string) bool {
			return strings.EqualFold(strings.TrimSpace(site), loader.SourcePTR)
		},
		"monloaderOffReason": monloaderOffReason,
		"addedViaLabel":      addedViaLabel,
		// Always quoted: a term may carry spaces the parser would split on.
		"comfySearch": func(term string) string {
			if term == "" {
				return ""
			}
			return `comfyui:"` + search.QuoteValue(term) + `"`
		},
		"comfyRefTarget": func(s string) string {
			return strings.TrimPrefix(s, "→ ")
		},
		"providerLabel": config.ExecutionProviderLabel,
		"taggerCall":    tagger.CallKey,
		"tokenHint":     func(token string) string { return tokenHints[token] },
	}
}

var tokenHints = map[string]string{
	"{name}":    "current file name, no extension",
	"{ext}":     "extension, e.g. png",
	"{id}":      "image ID, e.g. 1042",
	"{hash:8}":  "first 8 characters of the file hash, e.g. 3fa2c91b",
	"{md5}":     "MD5 of the file",
	"{date}":    "day the image was added, e.g. 2026-10-25",
	"{year}":    "year the image was added, e.g. 2026",
	"{month}":   "month the image was added, e.g. 10",
	"{gallery}": "gallery name, e.g. default",
	"{type}":    "detected type, e.g. png, gif, cbz",
	"{folder}":  "the image's current folder",
	"{n}":       "01, 02, ... in the order of the selection",
	"{source}":  "site the sender gave, e.g. danbooru",
	"{post_id}": "post number on that site, e.g. 4821337",
}

var addedViaLabels = map[string]string{
	item.OriginIngest:     "found on disk",
	models.OriginExtract:  "extracted from an archive",
	models.OriginGenerate: "built from a collection",
}

func addedViaLabel(origin string) string { return cmp.Or(addedViaLabels[origin], origin) }

type relationsOwnCounts struct{ PhashMissing int }

func relationsExtra(cx *gallery.Gallery, ceiling *web.Ceiling) any {
	n, _ := galleryext.PhashMissingUnder(cx, ceiling)
	return relationsOwnCounts{PhashMissing: n}
}

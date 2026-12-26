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

	"github.com/monbooru/monbooru/internal/config"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/plugins"
	coresearch "github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/library"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/relations"
	"github.com/monbooru/monbooru/internal/search"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/monbooru/internal/upgrade"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/plugin"
)

func (s *Server) libraryOptions() LibraryOptions[config.Config] {
	return LibraryOptions[config.Config]{
		Sections: func(c *config.Config) Sections {
			return Sections{DefaultGallery: &c.DefaultGallery, Galleries: c.Entries(), Paths: &c.Paths, Gallery: &c.Gallery, UI: &c.UI, EventsRead: &c.API.EventsRead, Plugins: c}
		},
		Reclaim:         s.reclaimMonloader,
		Source:          s.searchSource,
		SourceLabels:    sourceLabels,
		TagPairs:        s.tagPairsEnabled,
		EditStatus:      editStatus,
		General:         generalOwn,
		RedrawThumbs:    redrawThumbs,
		GalleryRenaming: s.galleryRenaming,
		LinkedImages:    gallery.ImageIDsBySourceURL,
		Base:            s.baseExtra,
		GridExtra:       s.gridExtra,
		Suggest:         s.suggestOwn,
		Notices:         s.pairNotices,
		Relations: RelationsView{
			Counts:      relationsExtra,
			QueueLabels: []QueueLabel{{Source: relations.SourcePhash, Label: "image similarity"}},
			OwnToCopy:   relations.GroupsWithSourcesToCopy,
		},
		Plugins: PluginView{
			Nav: s.pluginNav, States: s.footerStates, Sorts: s.pluginSorts, Slots: s.pluginSlots,
			Notices: s.newNotices,
			Ready:   func() []string { return s.peers.Ready(s.cfgSnapshot()) },
			Resend:  s.resendPluginSettings,
		},
	}
}

func (s *Server) reclaimMonloader() {
	s.ml.Fetches.Prune()
	s.ml.ReconcileAll(s.allContexts())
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
	paired := s.pairedWith(monloader.App)
	monloaderUsable := s.ml.Usable()
	return monbooruBase{
		MonloaderPaired:     paired,
		MonloaderUsable:     monloaderUsable,
		MonloaderConn:       ml.Conn,
		MonloaderLight:      s.monloaderLight(ml.Conn, ml.Version, ml.APIMismatch, ml.Panels()),
		MonloaderPTR:        ml.PTR,
		MonloaderPTRSyncing: ml.PTRSyncing,
		MonloaderPTRPresent: paired && (ml.PTR || ml.PTRSyncing || !monloaderUsable),
		PairNotice:          s.pairNotice(),
		AutoPairNotice:      s.autoPairNotice(),
	}
}

func sourceLabels(cx *coregallery.Gallery, ceiling *Ceiling) any {
	if ceiling == nil {
		counts, _ := library.SourceLabelCounts(cx)
		return counts
	}
	counts, _ := library.SourceLabelCountsUnder(cx, ceiling)
	return counts
}

func (s *Server) searchSource(cx *coregallery.Gallery) coresearch.Source {
	s.cfgMu.RLock()
	backends := s.cfg.LookupBackends(cx.Name)
	s.cfgMu.RUnlock()
	return search.WithLookups(cx.Source(), backends)
}

type gridExtra struct {
	EnabledTaggers []tagger.TaggerStatus
	TaggersPresent bool
	TaggerReason   string
	AutotagWorkers []tagger.JobWorker
	ViewerPlugins  pluginSlotView
	ViewerVariants []viewerVariant
}

func (s *Server) gridExtra(r *http.Request) any {
	enabled, present, reason := tagger.GalleryTaggers(s.cfgSnapshot(), s.activeGallery())
	return gridExtra{
		EnabledTaggers: enabled, TaggersPresent: present, TaggerReason: reason, AutotagWorkers: batchAutotagWorkers(),
		ViewerPlugins:  s.pluginSlots(r, plugins.Place{}, plugin.SlotViewerActions),
		ViewerVariants: s.viewerVariants(),
	}
}

func (s *Server) pairNotices() (string, func(w http.ResponseWriter)) {
	n, auto := s.pairNotice(), s.autoPairNotice()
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
		return append(expansionRows(key, valPrefix), quotedSDLabelRows(key, labels)...), true
	case "model":
		return quotedSDLabelRows("model", s.querySDStringField("model", "model_checkpoint", valPrefix, 10, false)), true
	case "comfyui":
		return quotedSDLabelRows("comfyui", s.queryComfyTerms(valPrefix, 10)), true
	case "sampler":
		return quotedSDLabelRows("sampler", s.querySDStringField("sampler", "sampler", valPrefix, 10, false)), true
	// Empty prefix lists nothing: a DISTINCT over prompts scans every row.
	case "prompt":
		if valPrefix == "" {
			return nil, true
		}
		return quotedSDLabelRows("prompt", s.querySDStringField("prompt", "prompt", valPrefix, 10, true)), true
	}
	return nil, false
}

func applyRelationsConfig(rc config.RelationsConfig) {
	relations.IncrementalProbeDistance.Store(int32(rc.DefaultDistance))
	relations.IncrementalProbeEnabled.Store(rc.IncrementalOnIngest)
}

func (s *Server) resendPluginSettings() {
	for _, p := range s.plugins() {
		if len(p.Settings) > 0 {
			go s.sendSettings(p.Name)
		}
	}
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

func redrawThumbs(ctx context.Context, cx *coregallery.Gallery, progress func(processed, total int)) (rebuilt, failed, total int, err error) {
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

func (h setHost) Layout() coregallery.Layout {
	s := h.s
	c := s.cfgSnapshot()
	return coregallery.Layout{
		Galleries:   c.Entries(),
		DataPath:    c.Paths.DataPath,
		ModelPath:   c.Paths.ModelPath,
		ThemesDir:   s.ThemesDir(),
		PluginsDir:  s.pluginsDir(),
		ImportDir:   s.importDir(),
		Ignore:      slices.Clone(c.Gallery.Ignore),
		DerivePaths: c.Paths.DerivePaths,
	}
}

func (h setHost) Background(name string) coregallery.Background { return h.s.background(name) }

func (h setHost) DefaultGallery() string { return h.s.defaultGallery() }

func (h setHost) Added(g coregallery.GalleryEntry) error {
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
	return func() { gallery.MetaTagsEnabled.Store(on) }
}

func editStatus(err error) int {
	switch {
	case errors.Is(err, gallery.ErrSourceLabelRequired):
		return http.StatusBadRequest
	case errors.Is(err, gallery.ErrSourceNotFound), errors.Is(err, gallery.ErrAnnotationNotFound):
		return http.StatusNotFound
	}
	return 0
}

// appFuncs are the template functions of monbooru's own parts.
func appFuncs() template.FuncMap {
	return template.FuncMap{
		"isVideo": gallery.IsVideoType,
		"phashHex": func(p *int64) string {
			if p == nil {
				return ""
			}
			return fmt.Sprintf("%016x", uint64(*p))
		},
		"upgradable":     upgrade.Eligible,
		"upgradeCompare": upgradeCompare,
		"isPTRSite": func(site string) bool {
			return strings.EqualFold(strings.TrimSpace(site), "ptr")
		},
		"monloaderOffReason": monloaderOffReason,
		"addedViaLabel":      addedViaLabel,
		// Always quoted: a term may carry spaces the parser would split on.
		"comfySearch": func(term string) string {
			if term == "" {
				return ""
			}
			return `comfyui:"` + coresearch.QuoteValue(term) + `"`
		},
		"comfyRefTarget": func(s string) string {
			return strings.TrimPrefix(s, "→ ")
		},
		"providerLabel": config.ExecutionProviderLabel,
		"taggerCall":    tagger.CallKey,
	}
}

var addedViaLabels = map[string]string{
	item.OriginIngest:     "found on disk",
	models.OriginExtract:  "extracted from an archive",
	models.OriginGenerate: "built from a collection",
}

func addedViaLabel(origin string) string { return cmp.Or(addedViaLabels[origin], origin) }

type relationsOwnCounts struct{ PhashMissing int }

func relationsExtra(cx *coregallery.Gallery, ceiling *Ceiling) any {
	n, _ := library.PhashMissingUnder(cx, ceiling)
	return relationsOwnCounts{PhashMissing: n}
}

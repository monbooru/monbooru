// Package web is the HTTP transport (routes, handlers, templates) and the
// process's composition root: NewServer opens the set and starts every loop.
package web

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/globaltags"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	coreschedule "github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/infer"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/registry"
	"github.com/monbooru/monbooru/internal/schedule"
	"github.com/monbooru/monbooru/internal/tagger"
	webFS "github.com/monbooru/monbooru/web"
	"github.com/monbooru/moncore/apitoken"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/booru"
	"github.com/monbooru/monwire/pair"
)

func groupOrdered[T, G any](items []T, skip func(T) bool, key func(T) string, newGroup func(T) *G, add func(*G, T)) []G {
	order := []string{}
	groups := map[string]*G{}
	for _, t := range items {
		if skip != nil && skip(t) {
			continue
		}
		k := key(t)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
			groups[k] = newGroup(t)
		}
		add(groups[k], t)
	}
	out := make([]G, 0, len(order))
	for _, k := range order {
		out = append(out, *groups[k])
	}
	return out
}

type tagGroup struct {
	Name  string
	Color string
	Tags  []tags.Tag
}

type Server struct {
	*shell.Server[config.Config]

	cfg      *config.Config
	cfgMu    sync.RWMutex // guards cfg, which a save swaps for the provider's new copy
	jobs     *jobs.Manager
	global   globalTagState
	answer   *link.Answer
	pool     *tagger.Pool
	local    *localWorker
	syncMu   sync.Mutex // held by syncWorkers, so the last config written is the last applied
	eventsMu sync.Mutex // held by syncEventTypes, likewise

	set *coregallery.Set

	sched      *coreschedule.Scheduler
	schedSteps *schedule.Steps

	ml    *monloader.Link
	tsets taggerSets

	// noDelete is, by worker name, the version that has no delete route.
	noDelete sync.Map

	// signed is the registry's manifest monloader passed last, and the
	// registry files with it.
	signed *registry.Signed
	// passed is, by worker name, when the registry signed the manifest the
	// worker was last given.
	passMu sync.Mutex
	passed map[string]time.Time

	peers *plugins.Peers

	downloads downloadList

	infers      *infer.Queue
	inferFrames sync.Mutex
}

// NewServer serves conf, saved at configPath; build labels the artifact.
func NewServer(conf *appconfig.Provider[config.Config], configPath string, jobManager *jobs.Manager, dk shell.Desktop, build string) (*Server, error) {
	cfg := conf.Current()
	if configPath != "" {
		metadata.SetNodeOverlay(filepath.Join(filepath.Dir(configPath), "comfyui_nodes.json"))
	}

	funcs := templateFuncs()
	maps.Copy(funcs, webui.Funcs(assetVersion))
	tmpl, err := shell.Parse(funcs, webFS.FS, "templates/*.html", "templates/partials/*.html")
	if err != nil {
		return nil, err
	}

	staticFS, err := fs.Sub(webFS.FS, "static")
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:  cfg,
		jobs: jobManager,
	}
	conf.OnSave(s.mirrorConfig)
	conf.AfterSave(s.afterSave)
	s.Server = shell.New(s.shellOptions(conf, configPath, dk, tmpl, staticFS, build))
	s.answer = s.newAnswer()
	s.peers = plugins.NewPeers(s.pluginCallbackURL, s.Done())
	s.peers.Secrets = s.pluginSecrets
	s.infers = infer.New()
	s.infers.Workers = s.pluginWorkers
	s.infers.Awaited = s.peers.Wanted
	s.ml = monloader.NewLink(s.monloaderLink, jobManager)
	jobManager.OnEnd(func() { s.applyGlobalChanges(true) })

	applyRelationsConfig(cfg.Relations)
	gallery.MetaTagsEnabled.Store(cfg.Gallery.AutoMetaTags)

	if s.set, err = coregallery.OpenSet(setHost{s}, jobManager, cfg.Entries(), cfg.DefaultGallery); err != nil {
		return nil, err
	}
	s.syncEventTypes()
	s.sched = coreschedule.New(s.set, jobManager, schedHost{s}, filepath.Join(filepath.Dir(configPath), "state.toml"), s.Done())
	s.schedSteps = schedule.AddSteps(s.sched, s.ml, s.cfgSnapshot)

	if cfg.Server.ThemeColor != "" && !tags.IsValidCategoryColor(cfg.Server.ThemeColor) {
		logx.Warnf("server.theme_color %q is not a #rgb / #rrggbb colour; the bundled palette is used", cfg.Server.ThemeColor)
		s.cfg.Server.ThemeColor = ""
	}

	go s.runMemoryReclaim()

	go s.runEventTrim()

	go s.sched.Run()

	go s.runPluginProbes()
	go s.runPluginStatuses()
	tagger.MoveDispatchOverlays(cfg.Paths.ModelPath, cfg.Paths.DataPath)
	s.pool = tagger.NewPool(filepath.Join(cfg.Paths.DataPath, "workers"))
	s.local = newLocalWorker()
	s.syncWorkers()
	tagger.SetPool(s.pool)
	tagger.SetRuleSource(s.taggerSetRules)
	poolCtx, stopPool := context.WithCancel(context.Background())
	go func() {
		<-s.Done()
		stopPool()
	}()
	go s.pool.Run(poolCtx, workerRefresh)
	s.signed = registry.OpenSigned(s.ConfigSubdir("registry.json"), registryKey())
	tagger.SetAnswered(s.passKept)
	plugins.EnsureDir(s.pluginsDir())
	s.ensureImportDir()
	s.turnOffWithdrawn()
	if err := os.RemoveAll(s.inferDir()); err != nil {
		logx.Warnf("infer: %v", err)
	}
	s.startPlugins()
	s.openWindowOnNewInstall()

	return s, nil
}

func health(h monwire.Health) any {
	h.API, h.MinPeerAPI = peer.APIVersion, peer.MinPeerAPI
	return struct {
		monwire.Health
		Plugins plugins.Offer `json:"plugins"`
	}{h, plugins.Offered()}
}

// mirrorConfig follows the provider: a save swaps in its new copy.
func (s *Server) mirrorConfig(_, next *config.Config) {
	s.cfgMu.Lock()
	s.cfg = next
	s.cfgMu.Unlock()
}

func (s *Server) shellOptions(conf *appconfig.Provider[config.Config], configPath string, dk shell.Desktop, tmpl *template.Template, staticFS fs.FS, build string) shell.Options[config.Config] {
	return shell.Options[config.Config]{
		App: "monbooru", Name: "Monbooru", Title: "Monbooru",
		Manifest: "/manifest.json",
		Frame: shell.Frame{
			Version: Version, RepoURL: RepoURL, DocURL: DocURL, Build: build,
			Sidebar:  true,
			NotFound: shell.NotFoundText{Hint: "It may have been deleted or moved to another gallery.", Back: "gallery", Chord: "g g"},
		},
		Settings: config.File(), Conf: conf, ConfigPath: configPath, Profile: dk,
		Templates: tmpl, Static: staticFS, Assets: assetVersion,
		Themes: shell.Themes{
			Faces: mascotFaces, FS: webFS.FS,
			// An archive gives every theme it unpacks one mtime.
			Cache: func(w http.ResponseWriter, t theme.Theme, path, kind string) {
				httpx.SetFileETag(w, "custom-"+kind+"-"+url.PathEscape(t.Name), path)
			},
			// A plugin's page links it whichever theme is on.
			EmptyCSS: true,
			Route:    "/settings/plugins/theme",
		},
		API:          api.Guard(conf.Current),
		Open:         appOpenPath,
		SetupRefusal: "monbooru has not been set up yet",
		CORS:         func(w http.ResponseWriter, r *http.Request) { api.SetCORS(w, r, s.cfgSnapshot()) },
		CSRFExempt:   isPluginMount,
		Noisy:        func(r *http.Request) bool { return isNoisyPath(r.URL.Path) },
		Redact:       api.RedactBooruPath,
		ReadLock:     s.readLock,
		NotFound:     shell.NotFound{Data: s.notFoundData, SlashRedirect: true},
		FirstRun:     s.firstRun(),
		Health:       health,
		Tokens: shell.Tokens[config.Config]{
			Scopes: config.AllScopes,
			ScopeNotes: map[string]string{
				monwire.ScopeRead:   "read - all GET endpoints",
				monwire.ScopeWrite:  "write - create and modify",
				monwire.ScopeDelete: "delete - destructive actions",
			},
			Created:     "shell/new_token",
			Shown:       shownTokens,
			RevokeNotes: tokenRevokeNotes(),
			Owned:       s.revokePeerToken,
			OnRevoke:    closeBooruEndpointIfGone,
			Revoked:     tokenRevoked,
			ManagedBy:   s.tokenManagedBy,
			Redraw:      s.renderBooruEndpointsOOB,
		},
		DesktopComment:    "Lightweight and fast private booru",
		DesktopCategories: "Graphics;2DGraphics;RasterGraphics;Viewer;",
		FolderKinds:       openFolderKinds,
		Folder:            s.desktopFolder,
		FolderSub:         modelFolder,
		StopWarning:       s.desktopJobWarning,
	}
}

const workerRefresh = 30 * time.Second

// Long enough that a paused browse skips the rebuild, short enough that a
// finished one frees the memory.
const idleIndexReleaseAfter = 30 * time.Minute

// The short tick hands a job's peak working set back when the job ends,
// not at the next interval.
const (
	reclaimTick     = 30 * time.Second
	reclaimInterval = 5 * time.Minute
)

func reclaimDue(jobEnded bool, since time.Duration) bool { return jobEnded || since >= reclaimInterval }

func (s *Server) runMemoryReclaim() {
	ticker := time.NewTicker(reclaimTick)
	defer ticker.Stop()
	last := time.Now()
	seen := s.jobs.Finished()
	for {
		select {
		case <-ticker.C:
			if s.jobs.IsRunning() {
				continue
			}
			ended := s.jobs.Finished()
			if !reclaimDue(ended != seen, time.Since(last)) {
				continue
			}
			seen, last = ended, time.Now()
			ctxs := s.allContexts()
			for _, cx := range ctxs {
				dropped, err := cx.ReleaseIdle(idleIndexReleaseAfter)
				if dropped {
					logx.Debugf("memory reclaim %q: dropped idle indexes", cx.Name)
				}
				switch {
				case errors.Is(err, db.ErrPoolBusy):
					logx.Debugf("memory reclaim %q: %v", cx.Name, err)
				case err != nil:
					logx.Warnf("memory reclaim %q: %v", cx.Name, err)
				}
			}
			s.ml.Fetches.Prune()
			s.ml.ReconcileAll(s.allContexts())
			debug.FreeOSMemory()
		case <-s.Done():
			return
		}
	}
}

func (s *Server) activeGallery() string { return s.set.ActiveName() }

func (s *Server) active() *coregallery.Gallery { return s.set.Active() }

// get answers a member an import or a refused rename closed and could not
// reopen as it does an unknown name.
func (s *Server) get(name string) *coregallery.Gallery {
	if cx := s.set.Get(name); cx != nil && !cx.Closed() {
		return cx
	}
	return nil
}

// readLock holds the set's read lock over a read route. A write route takes
// the write lock itself; a free one must not keep a gallery context across
// a window a mutation could close it in.
func (s *Server) readLock(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.set.RLock()
		defer s.set.RUnlock()
		if pageGalleryStale(w, r, s.activeGallery()) {
			return
		}
		h(w, r)
	}
}

func (s *Server) StartWatchers() {
	s.set.StartBackground()
	s.turnUpgradedThumbs()
	sides := s.globalSides()
	globaltags.Reset(sides)
	if globaltags.Any(sides) {
		for _, side := range sides {
			if !globaltags.Any([]globaltags.Side{side}) {
				s.queueGlobalPull(side.Name)
			}
		}
	}
	s.applyGlobalChanges(false)
}

func (s *Server) background(name string) coregallery.Background {
	watch, maxMB := s.watcherSettings()
	return coregallery.Background{Watch: watch, MaxFileSizeMB: maxMB, Naming: s.ingestNaming(name)}
}

func (s *Server) Handler() http.Handler {
	rt := s.NewRoutes()
	s.registerRoutes(rt)
	return s.Wrap(pluginMountOrigin(s.globalTagsMiddleware(rt)))
}

// routeTable is shell.Routes as registerRoutes uses it.
type routeTable interface {
	shell.Table
	Unguarded(pattern string, h http.HandlerFunc)
	Mount(pattern string, mode shell.Mode, sub *shell.Routes, wrap func(http.HandlerFunc) http.HandlerFunc)
}

func (s *Server) registerRoutes(rt routeTable) {
	s.Register(rt)
	rt.Free("GET /manifest.json", s.manifestHandler)
	// The thumbnail route needs no lock: it takes only the directory from
	// its context.
	rt.Free("GET /thumbnails/{gallery}/{file}", s.serveThumbnail)

	rt.Free("POST /upload", s.uploadPost)

	rt.Read("GET /{$}", s.galleryHandler)
	rt.Read("GET /", s.NotFoundHandler)

	// Switches the active gallery when the image lives in another one.
	rt.Write("GET /i/{sha}", s.imageByHashHandler)
	rt.Read("GET /images/{id}", s.detailHandler)
	rt.Read("GET /images/{id}/related", s.relatedImagesHandler)
	rt.Free("GET /images/{id}/file", s.serveImageFile)
	rt.Free("GET /images/{id}/view", s.serveImageView)
	rt.Free("GET /images/{id}/page/{n}", s.serveMangaPage)
	rt.Free("GET /images/{id}/page/{n}/thumb", s.serveMangaPageThumb)
	rt.Read("POST /images/{id}/page/{n}/extract", s.extractMangaPage)
	rt.Read("POST /images/{id}/generate-collection", s.generateMangaCollection)
	rt.Read("GET /images/{id}/read", s.readerHandler)
	rt.Read("GET /images/{id}/pages", s.pagesGridHandler)
	rt.Read("POST /images/{id}/tags", s.addTagToImage)
	rt.Read("DELETE /images/{id}/tags", s.removeAllTagsFromImageHandler)
	rt.Read("DELETE /images/{id}/user-tags", s.removeUserTagsFromImageHandler)
	rt.Read("DELETE /images/{id}/auto-tags", s.removeAutoTagsFromImageHandler)
	rt.Read("DELETE /images/{id}/source-tags", s.removeSourceTagsFromImageHandler)
	rt.Read("DELETE /images/{id}/stale-tags", s.removeStaleTagsFromImageHandler)
	rt.Read("DELETE /images/{id}/category-tags", s.removeCategoryTagsFromImageHandler)
	rt.Read("DELETE /images/{id}/source-contribution", s.dropSourceContributionHandler)
	rt.Read("DELETE /images/{id}/tags/{tagID}", s.removeTagFromImage)
	rt.Read("POST /images/{id}/favorite", s.toggleFavorite)
	rt.Read("POST /images/{id}/inbox", s.toggleInbox)
	rt.Read("DELETE /images/{id}", s.deleteImage)
	rt.Read("POST /images/{id}/canonical-path", s.promoteCanonical)
	rt.Read("POST /images/{id}/sources/set", s.setSource)
	rt.Read("POST /images/{id}/sources/remove", s.removeSource)
	rt.Read("POST /images/{id}/sources/primary", s.makeSourcePrimary)
	rt.Read("POST /images/{id}/sources/keep", s.keepLocalFile)
	rt.Read("POST /images/{id}/annotations/set", s.setAnnotation)
	rt.Read("POST /images/{id}/annotations/remove", s.removeAnnotation)
	rt.Read("POST /images/{id}/markup/preview", s.previewMarkup)
	rt.Free("POST /images/{id}/sources/fetch", s.fetchSource)
	rt.Free("POST /images/{id}/lookup", s.lookupImage)
	rt.Free("POST /images/{id}/replace", s.replaceImage)
	rt.Free("GET /images/{id}/ptr-contrib-panel", s.ptrContribPanel)
	rt.Free("GET /images/{id}/ptr-contrib-dialog", s.ptrContribDialog)
	rt.Free("POST /images/{id}/ptr-contrib", s.ptrContribSend)
	rt.Read("POST /images/{id}/note", s.setNote)
	rt.Read("POST /internal/batch-lookup/count", s.batchLookupCount)
	rt.Read("POST /images/{id}/scheduled-lookup", s.scheduledLookupPost)
	rt.Read("POST /images/{id}/scheduled-lookup/reset", s.scheduledLookupResetPost)
	rt.Read("POST /images/{id}/commentary/set", s.setSourceCommentary)
	rt.Read("POST /images/{id}/commentary/remove", s.removeSourceCommentary)
	rt.Read("POST /images/{id}/translation/set", s.setSourceTranslation)
	rt.Read("POST /images/{id}/translation/remove", s.removeSourceTranslation)
	rt.Read("POST /images/{id}/original/set", s.setSourceOriginal)
	rt.Read("POST /images/{id}/original/remove", s.removeSourceOriginal)
	rt.Read("POST /images/{id}/collections/set", s.setCollection)
	rt.Read("POST /images/{id}/collections/remove", s.removeCollection)
	rt.Read("POST /images/{id}/place", s.placeImage)
	rt.Read("POST /images/{id}/transfer", s.transferImage)
	rt.Read("DELETE /images/{id}/aliases/{pathID}", s.deleteAlias)

	rt.Read("GET /tags", s.tagsHandler)
	rt.Read("GET /tags/{id}", s.tagDetailHandler)
	rt.Read("GET /tags/{id}/usage", s.tagUsagePanelHandler)
	rt.Read("POST /tags/batch-category", s.batchTagCategoryPost)
	rt.Read("POST /tags/batch-alias", s.batchTagAliasPost)
	rt.Read("POST /tags/merge-folded", s.batchMergeFoldedPost)
	rt.Read("POST /tags/batch-imply", s.batchTagImplyPost)
	rt.Read("POST /tags/batch-clean", s.batchTagCleanPost)
	rt.Read("POST /tags/batch-distinct", s.batchTagDistinctPost)
	rt.Read("POST /tags/new", s.createTagPost)
	rt.Read("POST /tags/reject", s.rejectTagsPost)
	rt.Read("POST /tags/reject-search", s.rejectTagsSearchPost)
	rt.Read("POST /tags/aliases", s.createAliasPost)
	rt.Read("POST /tags/{id}/rename", s.renameTagPost)
	rt.Read("DELETE /tags/{id}", s.deleteTagHandler)
	rt.Read("POST /tags/{id}/reject", s.rejectTagPost)
	rt.Read("POST /tags/{id}/unreject", s.unrejectTagPost)
	rt.Read("POST /tags/global", s.makeTagsGlobalPost)
	rt.Read("POST /tags/global/check", s.makeTagsGlobalCheck)
	rt.Read("POST /tags/{id}/local", s.makeTagLocalPost)
	rt.Read("PATCH /tags/{id}/category", s.changeTagCategory)
	rt.Read("GET /tags/{id}/implications", s.implicationsDialogHandler)
	rt.Read("POST /tags/{id}/implications", s.addImplicationPost)
	rt.Read("POST /tags/{id}/implied-by", s.addImpliedByPost)
	rt.Read("POST /tags/{id}/aliases", s.addTagAliasPost)
	rt.Read("POST /tags/{id}/note", s.setTagNote)
	rt.Read("POST /tags/{id}/markup/preview", s.previewMarkup)
	// The /group suffix: a bare DELETE /tags/{id}/aliases would conflict
	// with DELETE /tags/categories/{id} in the mux.
	rt.Read("DELETE /tags/{id}/implications/group", s.removeImplicationsDelete)
	rt.Read("DELETE /tags/{id}/implied-by/group", s.removeImpliedByDelete)
	rt.Read("DELETE /tags/{id}/aliases/group", s.removeTagAliasesDelete)
	rt.Read("DELETE /tags/{id}/implications/{impliedID}", s.removeImplicationDelete)
	rt.Read("DELETE /tags/{id}/distinct/{otherID}", s.unmarkTagDistinctDelete)
	rt.Read("POST /tags/categories", s.createCategoryPost)
	rt.Read("POST /tags/categories/{id}/rename", s.renameCategoryPost)
	rt.Read("DELETE /tags/categories/{id}", s.deleteCategoryDelete)
	rt.Read("GET /tags/categories/{id}/count", s.categoryCountHandler)
	rt.Read("POST /tags/categories/{id}/remove-implications", s.removeCategoryImplicationsPost)
	rt.Read("POST /tags/categories/order", s.reorderCategoriesPost)

	rt.Read("GET /collections", s.collectionsHandler)
	rt.Read("POST /collections/rename", s.renameCollectionPost)
	rt.Read("POST /collections/dissolve", s.dissolveCollectionPost)
	rt.Read("POST /collections/find-relations", s.collectionFindRelationsPost)
	rt.Read("GET /collections/order", s.collectionOrderDialog)
	rt.Read("POST /collections/order", s.reorderCollectionPost)
	rt.Read("POST /collections/generate-cbz", s.generateCollectionCBZ)

	rt.Read("GET /categories", s.categoriesHandler)

	rt.Read("GET /p/{name}/{slot}/{$}", s.pluginPage)

	rt.Read("GET /settings", s.settingsHandler)
	rt.Read("POST /settings/general", s.settingsGeneralPost)
	rt.Read("POST /settings/general/ignore", s.settingsIgnorePost)
	rt.Free("POST /settings/monloader", s.settingsMonloaderPost)
	rt.Free("POST /settings/tagger", s.settingsTaggerPost)
	rt.Free("POST /settings/tagger/jobs", s.settingsTaggerJobsPost)
	rt.Free("POST /settings/auth/booru-endpoint", s.settingsBooruEndpointCreate)
	rt.Free("POST /settings/auth/booru-gallery", s.settingsBooruGalleryPost)
	rt.Read("PATCH /settings/categories/{id}", s.updateCategoryPatch)
	rt.Free("POST /settings/schedule", s.settingsSchedulePost)
	rt.Free("POST /settings/schedule/run", s.settingsScheduleRunPost)
	rt.Free("GET /internal/import-files", s.importFilesGet)
	rt.Read("POST /settings/maintenance/prune-missing", s.pruneMissingImagesPost)
	rt.Read("POST /settings/maintenance/prune-orphaned-thumbnails", s.pruneOrphanedThumbnailsPost)
	rt.Read("POST /settings/maintenance/empty-folders", s.emptyFoldersScanPost)
	rt.Read("POST /settings/maintenance/empty-folders/remove", s.emptyFoldersRemovePost)
	rt.Read("GET /settings/maintenance/apply-destination", s.applyDestinationGet)
	rt.Read("POST /settings/maintenance/apply-destination", s.applyDestinationPost)
	rt.Read("POST /settings/maintenance/recalc-tags", s.recalcTagsPost)
	rt.Read("GET /settings/maintenance/unused-tags", s.unusedTagsGet)
	rt.Read("POST /settings/maintenance/unused-tags", s.unusedTagsPost)
	rt.Read("GET /settings/maintenance/reset-tags", s.resetTagsGet)
	rt.Read("POST /settings/maintenance/reset-tags", s.resetTagsPost)
	rt.Read("POST /settings/maintenance/tag-conflicts", s.tagCategoryConflictsPost)
	rt.Read("POST /settings/maintenance/find-folded-duplicates", s.findFoldedDuplicatesPost)
	rt.Read("POST /settings/maintenance/lookup-due", s.lookupDuePost)
	rt.Read("POST /relations/file-duplicates/remove", s.removeDuplicatesPost)
	rt.Read("GET /relations/duplicates/sha256", s.sha256WalkerPage)
	rt.Read("POST /relations/duplicates/sha256/remove-one", s.sha256WalkerRemoveOnePost)
	rt.Read("GET /relations/duplicates/marked", s.markedWalkerPage)
	rt.Read("POST /relations/duplicates/marked/delete-one", s.markedWalkerDeleteOnePost)
	rt.Read("POST /relations/duplicates/marked/delete-all", s.markedWalkerDeleteAllPost)
	rt.Read("GET /relations", s.relationsPage)
	rt.Read("GET /relations/browse", s.browseRelationsPage)
	rt.Read("GET /relations/browse-groups", s.browseGroupsRedirect)
	rt.Read("GET /relations/session", s.sessionPage)
	rt.Read("POST /relations/session/decide", s.sessionDecidePost)
	rt.Read("POST /relations/dup-group/{id}/copy-tags", s.copyTagsToOriginalPost)
	rt.Read("GET /relations/dup-group/{id}/copy-tags/preview", s.copyTagsToOriginalPreview)
	rt.Read("POST /relations/dup-group/{id}/copy-sources", s.copySourcesToOriginalPost)
	rt.Read("GET /relations/dup-group/{id}/copy-sources/preview", s.copySourcesToOriginalPreview)
	rt.Read("POST /settings/relations", s.settingsRelationsPost)
	rt.Read("POST /settings/maintenance/re-extract-metadata", s.reExtractMetadataPost)
	rt.Read("POST /settings/maintenance/rebuild-thumbnails", s.rebuildThumbnailsPost)
	rt.Read("POST /settings/maintenance/compute-hashes", s.computeHashesPost)
	rt.Read("POST /settings/maintenance/meta-tags", s.generateMetaTagsPost)
	rt.Read("POST /settings/maintenance/index-workflows", s.indexWorkflowsPost)
	rt.Read("POST /settings/maintenance/meta-tags/remove", s.removeMetaTagsPost)
	rt.Read("POST /relations/find-pairs", s.findRelationPairsPost)
	rt.Read("POST /relations/reset-skipped", s.resetSkippedPost)
	rt.Read("POST /relations/phash/{id}/recompute", s.recomputePhashPost)
	rt.Read("POST /relations/add", s.addRelationPost)
	rt.Read("POST /relations/remove", s.removeRelationPost)
	rt.Read("POST /relations/reverse", s.reverseRelationPost)
	rt.Read("POST /relations/browse-groups/merge", s.mergeGroupsPost)
	rt.Read("POST /relations/browse-groups/dissolve", s.dissolveGroupsPost)
	rt.Read("GET /internal/images/{id}/md5", s.md5CellGet)
	rt.Read("GET /internal/images/{id}/related-entries", s.relatedEntriesGet)
	rt.Read("GET /internal/images/{id}/fetch-status", s.fetchStatusHandler)
	rt.Read("GET /images/{id}/relations", s.imageRelationsPage)
	rt.Read("POST /settings/maintenance/vacuum-db", s.vacuumDBPost)
	rt.Read("POST /settings/maintenance/free-memory", s.freeMemoryPost)
	rt.Free("POST /settings/workers/local/enable", s.taggerLocalWorkerPost(true))
	rt.Free("POST /settings/workers/local/disable", s.taggerLocalWorkerPost(false))
	rt.Free("POST /settings/workers/add", s.taggerWorkerAddPost)
	rt.Free("POST /settings/workers/{name}/pause", s.taggerWorkerPausePost(true))
	rt.Free("POST /settings/workers/{name}/resume", s.taggerWorkerPausePost(false))
	rt.Free("POST /settings/workers/{name}/remove", s.taggerWorkerRemovePost)
	rt.Free("POST /settings/workers/{name}/models/{model}/remove", s.workerModelRemovePost)
	rt.Free("GET /internal/workers", s.taggerWorkersGet)
	rt.Free("GET /internal/tagger-stats", s.taggerStatsGet)
	rt.Free("POST /settings/tagger/{name}/enable", s.settingsTaggerEnablePost)
	rt.Free("POST /settings/tagger/{name}/disable", s.settingsTaggerDisablePost)
	rt.Free("POST /settings/tagger/{name}/delete", s.settingsTaggerDeletePost)
	rt.Read("GET /settings/tagger/{name}/config", s.settingsTaggerConfigGet)
	rt.Free("POST /settings/tagger/{name}/config", s.settingsTaggerConfigPost)
	rt.Read("GET /settings/tagger/{name}/labels", s.settingsTaggerLabelsGet)
	rt.Read("POST /settings/tagger/{name}/mapping", s.settingsTaggerMappingPost)
	rt.Read("POST /settings/tagger/{name}/import", s.settingsTaggerImportPost)
	rt.Free("POST /settings/tagger/{name}/reset", s.settingsTaggerResetPost)

	rt.Read("POST /search/saved", s.createSavedSearch)
	rt.Read("DELETE /search/saved/{id}", s.deleteSavedSearch)

	rt.Read("GET /internal/job/status", s.jobStatusHandler)
	rt.Read("GET /internal/footer-counts", s.footerCountsHandler)
	rt.Free("GET /internal/monloader-status", s.monloaderStatusHandler)
	rt.Read("POST /internal/job/dismiss", s.jobDismissPost)
	rt.Read("POST /internal/job/cancel", s.jobCancelPost)
	rt.Read("POST /internal/sync", s.syncTrigger)
	rt.Read("POST /internal/autotag", s.autotagTrigger)
	rt.Read("POST /internal/batch-delete", s.batchDelete)
	rt.Read("POST /internal/batch-place", s.batchPlace)
	rt.Read("POST /internal/batch-transfer", s.batchTransfer)
	rt.Read("POST /internal/batch-tag", s.batchTag)
	rt.Read("POST /internal/batch-strip", s.batchStrip)
	rt.Read("POST /internal/batch-inbox", s.batchInbox)
	rt.Read("POST /internal/batch-favorite", s.batchFavorite)
	rt.Read("POST /internal/batch-collection", s.batchCollection)
	rt.Read("POST /internal/batch-source", s.batchSource)
	rt.Read("POST /internal/batch-lookup", s.batchLookup)
	rt.Free("POST /internal/batch-download", s.batchDownload)
	rt.Read("POST /internal/batch-download/count", s.batchDownloadCount)
	rt.Read("POST /internal/slideshow", s.slideshowItems)
	rt.Read("POST /internal/delete-search", s.deleteSearchPost)
	rt.Read("POST /tags/delete-search", s.deleteTagsSearchPost)
	rt.Read("POST /tags/ptr-lookup-search", s.ptrLookupSearchPost)
	rt.Free("GET /tags/{id}/ptr-contrib-panel", s.tagPtrContribPanel)
	rt.Free("GET /tags/{id}/rules", s.tagRulesPanel)
	rt.Free("GET /tags/{id}/ptr-contrib-dialog", s.tagPtrContribDialog)
	rt.Free("POST /tags/{id}/ptr-contrib", s.tagPtrContribSend)
	rt.Read("GET /tags/{id}/ptr-lookup-dialog", s.tagPtrLookupDialog)
	rt.Free("GET /tags/{id}/ptr-lookup-preview", s.tagPtrLookupPreview)
	rt.Free("GET /tags/{id}/ptr-lookup-search", s.tagPtrLookupSearch)
	rt.Read("POST /tags/{id}/ptr-lookup", s.ptrLookupTagPost)
	rt.Read("GET "+tagSuggestRoute, s.tagSuggest)
	rt.Read("GET /internal/search/suggest", s.searchSuggest)
	rt.Read("GET /internal/search/ids", s.searchIDs)
	rt.Read("POST /internal/search/ids", s.searchIDs)
	rt.Read("GET /internal/search/count", s.galleryCount)
	rt.Read("GET /internal/folders/children", s.folderChildren)
	rt.Read("GET "+folderPickerRoute+"/level", s.folderPickerLevel)
	rt.Read("GET "+folderPickerRoute+"/suggest", s.folderPickerSuggest)
	rt.Read("GET /internal/collection/suggest", s.collectionSuggest)
	rt.Read("GET /internal/source/suggest", s.sourceSuggest)
	rt.Read("GET /internal/name/preview", s.namePreview)
	rt.Read("GET /internal/sidebar", s.gallerySidebar)
	rt.Read("GET /internal/sidebar-browse", s.sidebarBrowse)
	rt.Read("POST /internal/rating-ceiling", s.ratingCeilingPost)
	rt.Read("POST /internal/view-prefs", s.viewPrefsPost)
	rt.Read("POST /images/{id}/autotag", s.autotagImage)
	rt.Read("GET /images/{id}/tags", s.getImageTagsHandler)

	rt.Write("POST /internal/gallery/switch", s.gallerySwitchHandler)
	rt.Write("POST /settings/galleries", s.settingsGalleriesPost)
	rt.Write("POST /settings/galleries/{name}/rename", s.settingsGalleryRenamePost)
	rt.Write("POST /settings/galleries/{name}/delete", s.settingsGalleryDeletePost)
	rt.Write("POST /settings/galleries/{name}/default", s.settingsGalleryDefaultPost)
	rt.Free("GET /settings/galleries/{name}/export", s.settingsGalleryExport)
	rt.Write("POST /settings/galleries/{name}/import", s.settingsGalleryImport)

	s.answer.Register(rt)
	rt.Unguarded("POST /api/v1/plugin/hello", s.pluginAuth(s.pluginHello, apitoken.ClassPlugin))
	rt.Unguarded("GET /api/v1/plugin/settings", s.pluginAuth(s.pluginSettings, contract2Classes...))
	rt.Unguarded("POST /api/v1/tasks", s.pluginAuth(s.pluginTaskAdd, contract2Classes...))
	rt.Unguarded("PATCH /api/v1/tasks/{id}", s.pluginAuth(s.pluginTaskEdit, contract2Classes...))
	rt.Unguarded("DELETE /api/v1/tasks/{id}", s.pluginAuth(s.pluginTaskEnd, contract2Classes...))
	rt.Unguarded("POST /api/v1/notices", s.pluginAuth(s.pluginNoticeAdd, contract2Classes...))
	rt.Free("POST /internal/plugin/task/{id}/cancel", s.pluginTaskCancel)
	rt.Unguarded("POST /api/v1/infer", s.pluginInfer(s.inferPost))
	rt.Unguarded("GET /api/v1/infer/{job}", s.pluginInfer(s.inferGet))
	rt.Unguarded("GET /api/v1/infer/{job}/result", s.pluginInfer(s.inferResult))
	rt.Unguarded("DELETE /api/v1/infer/{job}", s.pluginInfer(s.inferDelete))
	rt.Free("GET /internal/plugins/pairing", s.pluginPairingFragment)
	rt.Free("POST /settings/plugins/pair/{id}/approve", s.pluginPairApprove)
	rt.Free("POST /settings/plugins/pair/{id}/deny", s.pluginPairDeny)
	rt.Free("POST /settings/plugins/pair/window", s.pairWindowPost)
	rt.Free("POST /settings/plugins/{name}/remove", s.pluginPairRemove)
	rt.Free("POST /settings/plugins/{name}/pause", s.pluginPause)
	rt.Free("POST /settings/plugins/{name}/start", s.pluginStart)
	rt.Free("POST /settings/plugins/{name}/stop", s.pluginStop)
	rt.Free("POST /settings/plugins/{name}/restart", s.pluginRestart)
	rt.Free("POST /settings/plugins/{name}/workers", s.pluginWorkersPost)
	rt.Free("GET /settings/plugins/{name}/enable", s.pluginEnableDialog)
	rt.Read("GET /settings/plugins/{name}/settings", s.pluginSettingsDialog)
	rt.Read("POST /settings/plugins/{name}/settings", s.pluginSettingsPost)
	rt.Free("GET /settings/plugins/{name}/uninstall", s.pluginRemoveDialog)
	rt.Free("POST /settings/plugins/{name}/uninstall", s.pluginRemovePost)
	rt.Free("POST /internal/monloader/disconnect", s.monloaderLightDisconnect)
	rt.Free("POST /internal/monloader/reconnect", s.monloaderLightReconnect)
	rt.Free("POST /internal/plugin/relay", s.pluginRelay)
	rt.Free("GET /internal/plugins/{name}/panel", s.pluginPanel)
	rt.Free("GET /internal/plugins/{name}/variant", s.pluginVariant)
	rt.Free("DELETE /internal/plugins/{name}/variant", s.pluginVariantLeave)
	rt.Free("GET "+pluginMountPrefix+"{name}/", s.pluginMount)
	rt.Free("POST "+pluginMountPrefix+"{name}/", s.pluginMount)
	rt.Free("DELETE "+pluginMountPrefix+"{name}/", s.pluginMount)

	rt.Unguarded("GET /api/v1/install", s.answer.Note(s.installAuth(s.installGet, s.installGetOff)))
	rt.Unguarded("PUT /api/v1/install/manifest", s.answer.Note(s.installAuth(s.installManifestPut, s.installManifestPut)))
	rt.Unguarded("PUT /api/v1/install/themes/{name}", s.answer.Note(s.installAuth(s.installThemePut, nil)))
	rt.Unguarded("POST /api/v1/install/themes/{name}/remove", s.answer.Note(s.installAuth(s.installThemeRemove, nil)))
	rt.Unguarded("PUT /api/v1/install/plugins/{name}", s.answer.Note(s.installAuth(s.installPluginPut, nil)))
	rt.Unguarded("POST /api/v1/install/plugins/{name}/remove", s.answer.Note(s.installAuth(s.installPluginRemove, nil)))
	rt.Unguarded("POST /api/v1/install/plugins/{name}/stop", s.answer.Note(s.installAuth(s.installPluginStop, nil)))
	rt.Unguarded("PUT /api/v1/install/workers/{worker}/models/{model}/files/{file}", s.answer.Note(s.installAuth(s.installModelFile, nil)))
	rt.Unguarded("POST /api/v1/install/workers/{worker}/models/{model}/registry", s.answer.Note(s.installAuth(s.installModelRegistry, nil)))
	rt.Unguarded("POST /api/v1/install/workers/{worker}/models/{model}/check", s.answer.Note(s.installAuth(s.installModelCheck, nil)))
	rt.Unguarded("POST /api/v1/install/workers/{worker}/models/{model}/remove", s.answer.Note(s.installAuth(s.installModelRemove, nil)))

	// A table of its own so the API subtree takes the read mode. The
	// methods are spelled out: a bare "/api/v1/" conflicts with "GET /".
	apiRoutes := s.NewRoutes()
	api.New(s.cfgSnapshot, s.jobs, s.apiResolver, Version).WithGalleryLock(func() func() {
		s.set.RLock()
		return s.set.RUnlock
	}).WithFetchStatus(s.ml.Fetches.Record).WithMemoryMark(autotagMemoryMark).WithDone(s.Done()).WithEventsRead(s.peers.ReadEvents).WithClientReads(s.clientReadsEvents).WithFavicon(func() string {
		return s.Themes.FaviconURL(s.Themes.Active())
	}).Mount(apiRoutes)
	// The uploads take the gallery lock themselves, once their body is in.
	rt.Mount("POST /api/v1/images", shell.ModeFree, apiRoutes, s.answer.Note)
	rt.Mount("POST /api/v1/images/{id}/file", shell.ModeFree, apiRoutes, s.answer.Note)
	// It waits for an event up to half a minute, and takes the lock at each
	// look.
	rt.Mount("GET /api/v1/events", shell.ModeFree, apiRoutes, s.answer.Note)
	rt.Mount("DELETE /api/v1/sources/{source}", shell.ModeFree, apiRoutes, s.answer.Note)
	// The exact pairing routes above answer ahead of this subtree, so
	// they skip the answer's Note: none of them may move a peer.
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		rt.Mount(method+" /api/v1/", shell.ModeRead, apiRoutes, s.answer.Note)
	}
	// Read-only and keyed by its path, so no peer to note. Free: the layer
	// takes the gallery lock itself.
	rt.Free("GET "+api.BooruPrefix, apiRoutes.ServeHTTP)
}

func (s *Server) allContexts() []*coregallery.Gallery {
	return slices.DeleteFunc(s.set.All(), (*coregallery.Gallery).Closed)
}

func (s *Server) apiResolver(name string) (*coregallery.Gallery, bool) {
	if name == "" {
		cx := s.active()
		return cx, cx != nil
	}
	cx := s.get(name)
	return cx, cx != nil
}

func isNoisyPath(path string) bool {
	switch path {
	case "/internal/job/status", "/internal/monloader-status", monwire.PathHealth,
		"/internal/workers", "/internal/tagger-stats", pair.PathStatus:
		return true
	}
	return strings.HasPrefix(path, "/api/v1/infer/") || strings.HasPrefix(path, "/internal/plugins/") || strings.HasPrefix(path, "/static/") ||
		strings.HasPrefix(path, "/thumbnails/") || api.IsBooruFile(path)
}

// Version is set at build time via -ldflags.
var Version = "dev"

// RepoURL is set at build time via -ldflags.
var RepoURL = "https://github.com/monbooru/monbooru"

// DocURL is set at build time via -ldflags.
var DocURL = "https://monbooru.github.io/mondocs/index.html"

// Variant names the provider build, set via -ldflags; empty on the CPU build.
var Variant = ""

// Package names the artifact, set via -ldflags; "source" is a plain go build.
var Package = "source"

type ratingLevel struct {
	Value string
	Label string
}

var ratingFooterLevels = func() []ratingLevel {
	levels := make([]ratingLevel, len(booru.RatingLevels))
	for i, name := range booru.RatingLevels {
		levels[i] = ratingLevel{Value: name, Label: name}
	}
	levels[0].Label = "sfw"
	return levels
}()

type baseData struct {
	shell.Page
	Degraded            bool
	ActiveGallery       string
	Galleries           []coregallery.GalleryEntry
	VisibleCount        int
	InboxCount          int
	TagCount            int
	CollectionsCount    int
	InboxNavActive      bool
	HiddenByCeiling     int
	RatingLevels        []ratingLevel
	ActiveRating        string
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
	PluginNav           []pluginNavEntry
	FooterStates        footerStates
}

func sidebarCollapsed(r *http.Request) bool { return shell.SidebarCollapsed(r, monwire.AppMonbooru) }

// main.js writes it: each key encoded once and comma-joined behind a
// leading comma. A value with no comma of its own was encoded twice and
// reads once more.
const folderCookieName = "monbooru_folders"

func folderCookieKeys(r *http.Request) map[string]bool {
	raw := session.FromCookie(r, folderCookieName)
	if lower := strings.ToLower(raw); !strings.Contains(raw, ",") && (strings.Contains(lower, "%2c") || strings.Contains(lower, "%25")) {
		var err error
		if raw, err = url.PathUnescape(raw); err != nil {
			return nil
		}
	}
	keys := map[string]bool{}
	for _, k := range strings.Split(raw, ",") {
		key, err := url.PathUnescape(k)
		if err != nil {
			return nil
		}
		if key != "" {
			keys[key] = true
		}
	}
	return keys
}

func (s *Server) base(r *http.Request, nav, title string) baseData {
	cx := s.active()
	degraded := false
	visible, inbox, tagCount, collectionsCount := 0, 0, 0, 0
	if cx != nil {
		degraded = cx.Degraded
		visible, _ = cx.VisibleCount()
		// Ceiling-aware: every surface showing it promises the count a
		// click will match.
		inbox, _ = cx.InboxCountUnder(resolveCeiling(r, cx))
		tagCount, _ = cx.TagCount()
		collectionsCount, _ = cx.CollectionsCount()
	}
	inboxNavActive := inboxFilterActive(search.Parse(r.URL.Query().Get("q")))
	galleries := s.galleries()
	active := cmp.Or(readRatingCookie(r), "explicit")
	ml := s.ml.Status()
	if s.ml.Paused() {
		ml = monloader.Status{Conn: link.ConnPaused}
	}
	paired := s.pairedWith(monloader.App)
	monloaderUsable := s.ml.Usable()
	return baseData{
		Page:                s.Page(r, nav, title),
		Degraded:            degraded,
		MonloaderPaired:     paired,
		MonloaderUsable:     monloaderUsable,
		MonloaderConn:       ml.Conn,
		MonloaderLight:      s.monloaderLight(ml.Conn, ml.Version, ml.APIMismatch, ml.Panels()),
		MonloaderPTR:        ml.PTR,
		MonloaderPTRSyncing: ml.PTRSyncing,
		MonloaderPTRPresent: paired && (ml.PTR || ml.PTRSyncing || !monloaderUsable),
		ActiveGallery:       s.activeGallery(),
		Galleries:           galleries,
		VisibleCount:        visible,
		InboxCount:          inbox,
		TagCount:            tagCount,
		CollectionsCount:    collectionsCount,
		InboxNavActive:      inboxNavActive,
		RatingLevels:        ratingFooterLevels,
		ActiveRating:        active,
		PairNotice:          s.pairNotice(),
		AutoPairNotice:      s.autoPairNotice(),
		PluginNav:           s.pluginNav(),
		FooterStates:        s.footerStates(),
	}
}

var thumbnailNameRe = regexp.MustCompile(`^\d+(?:_hover\.webp|\.jpg)$`)

// The gallery is in the URL so a switch cannot show another gallery's
// cached preview.
func (s *Server) serveThumbnail(w http.ResponseWriter, r *http.Request) {
	file := filepath.Base(r.PathValue("file"))
	if !thumbnailNameRe.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	cx := s.get(r.PathValue("gallery"))
	if cx == nil {
		http.NotFound(w, r)
		return
	}
	fullPath := filepath.Join(cx.ThumbnailsPath, file)
	// 204, not 404: the img onerror still fires, and the console logs no
	// error per card.
	if _, err := os.Stat(fullPath); os.IsNotExist(err) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// SQLite reuses the highest id once its row is deleted, so a
	// thumbnail URL can come back with new bytes.
	httpx.SetFileETag(w, r.PathValue("gallery")+"-"+file, fullPath)
	http.ServeFile(w, r, fullPath)
}

func (s *Server) modelPath() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Paths.ModelPath
}

func (s *Server) dataPath() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Paths.DataPath
}

const thumbSizeCookieName = "monbooru_thumb_size"

func thumbSize(r *http.Request) string {
	switch v := session.FromCookie(r, thumbSizeCookieName); v {
	case "s", "l":
		return v
	}
	return "m"
}

const pageSizeCookieName = "monbooru_page_size"

var PageSizeOptions = []int{20, 40, 60, 100, 250, 500}

// The cookie is client-writable, and the query budgets cover only the
// offered sizes.
func pageSizeOverride(r *http.Request) int {
	n, err := strconv.Atoi(session.FromCookie(r, pageSizeCookieName))
	if err != nil || !slices.Contains(PageSizeOptions, n) {
		return 0
	}
	return n
}

func (s *Server) pageSize(r *http.Request) int {
	if n := pageSizeOverride(r); n > 0 {
		return n
	}
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.UI.PageSize
}

func (s *Server) thumbnailFit() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.UI.ThumbnailFit
}

func (s *Server) maxFileSizeMB() int {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Gallery.MaxFileSizeMB
}

// One read lock for both, so a save cannot land between them.
func (s *Server) watcherSettings() (bool, int) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Gallery.WatchEnabled, s.cfg.Gallery.MaxFileSizeMB
}

func (s *Server) themeColor() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Server.ThemeColor
}

func (s *Server) defaultGallery() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.DefaultGallery
}

func (s *Server) executionProvider() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Tagger.ExecutionProvider
}

func (s *Server) cfgSnapshot() *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Clone()
}

func (s *Server) galleries() []coregallery.GalleryEntry {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Entries()
}

var assetVersion = webui.AssetVersion(webFS.FS, webui.Static, shell.Static)

func (s *Server) monloaderLink() monloader.LinkConfig {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	c := monloader.LinkConfig{APIURL: s.cfg.Monloader.APIURL, Token: s.cfg.Monloader.APIToken, Paused: s.cfg.Monloader.Paused}
	if t := s.cfg.Auth.Tokens.Paired(monloader.App); t != nil {
		c.PeerURL, c.Paired = t.PeerURL, true
	}
	return c
}

func (s *Server) monloaderWebBase() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return strings.TrimRight(s.cfg.Server.MonloaderURL, "/")
}

func (s *Server) resolveMangaImage(idStr string) (string, bool) {
	cx := s.active()
	if cx == nil {
		return "", false
	}
	var canonPath, fileType string
	if err := cx.DB.Read.QueryRow(
		`SELECT canonical_path, file_type FROM images WHERE id = ?`, idStr,
	).Scan(&canonPath, &fileType); err != nil {
		return "", false
	}
	if fileType != "cbz" {
		return "", false
	}
	if !files.NamedInside(cx.GalleryPath, canonPath) {
		return "", false
	}
	return canonPath, true
}

func (s *Server) serveMangaPage(w http.ResponseWriter, r *http.Request) {
	s.serveAfterLockedStart(w, r, func() (string, bool) {
		return s.planMangaPage(w, r, gallery.EnsureMangaPage, "", true)
	})
}

func (s *Server) serveMangaPageThumb(w http.ResponseWriter, r *http.Request) {
	s.serveAfterLockedStart(w, r, func() (string, bool) {
		return s.planMangaPage(w, r, gallery.EnsureMangaPageThumb, "-thumb", false)
	})
}

// The set's read lock is released before the first byte: a switch queued
// behind a long stream would stall every request after it.
func (s *Server) serveAfterLockedStart(w http.ResponseWriter, r *http.Request, plan func() (string, bool)) {
	path, ok := func() (string, bool) {
		s.set.RLock()
		defer s.set.RUnlock()
		if pageGalleryStale(w, r, s.activeGallery()) {
			return "", false
		}
		return plan()
	}()
	if ok {
		http.ServeFile(w, r, path)
	}
}

func (s *Server) planMangaPage(
	w http.ResponseWriter, r *http.Request,
	ensure func(thumbnailsPath, canonPath string, imageID int64, n int) (string, error),
	cacheSuffix string, negotiate bool,
) (string, bool) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return "", false
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		http.NotFound(w, r)
		return "", false
	}
	canonPath, ok := s.resolveMangaImage(idStr)
	if !ok {
		http.NotFound(w, r)
		return "", false
	}
	page, err := ensure(s.thumbnailsPath(), canonPath, id, n)
	if err != nil {
		logx.Warnf("page %d of image %s: %v", n, idStr, err)
		http.NotFound(w, r)
		return "", false
	}
	if fileType := item.ExtFileType(page); negotiate && gallery.IsFFmpegStill(fileType) {
		w.Header().Add("Vary", "Accept")
		if !acceptsMediaType(r.Header.Get("Accept"), item.MIMEForFileType(fileType)) {
			if view, err := gallery.EnsureMangaPageView(s.thumbnailsPath(), canonPath, id, n); err != nil {
				logx.Warnf("view copy for page %d of image %s: %v", n, idStr, err)
			} else {
				page, cacheSuffix = view, "-view"
			}
		}
	}
	// The archive's mtime, not the page's: every hit touches the page to keep
	// it cached, which would make each ETag new.
	httpx.SetFileETag(w, s.activeGallery()+"-"+fmt.Sprintf("%s-%d%s", idStr, n, cacheSuffix), canonPath)
	return page, true
}

func (s *Server) serveImageFile(w http.ResponseWriter, r *http.Request) {
	s.serveAfterLockedStart(w, r, func() (string, bool) { return s.planImageBytes(w, r, false) })
}

// The viewers' URL; downloads and <video> stay on /file. A still past the
// display ceiling, or an AVIF or JPEG XL the browser does not accept, is
// served as a JPEG rendition.
func (s *Server) serveImageView(w http.ResponseWriter, r *http.Request) {
	s.serveAfterLockedStart(w, r, func() (string, bool) { return s.planImageBytes(w, r, true) })
}

func (s *Server) planImageBytes(w http.ResponseWriter, r *http.Request, scaled bool) (string, bool) {
	idStr := r.PathValue("id")
	cx := s.active()
	if cx == nil {
		http.NotFound(w, r)
		return "", false
	}
	var id int64
	var canonPath, fileType string
	var width, height sql.NullInt64
	if err := cx.DB.Read.QueryRow(
		`SELECT id, canonical_path, file_type, width, height FROM images WHERE id = ?`, idStr,
	).Scan(&id, &canonPath, &fileType, &width, &height); err != nil {
		http.NotFound(w, r)
		return "", false
	}
	if !files.NamedInside(cx.GalleryPath, canonPath) {
		http.NotFound(w, r)
		return "", false
	}
	if scaled && !gallery.IsVideoType(fileType) && fileType != "cbz" {
		past := gallery.NeedsViewRendition(int(width.Int64), int(height.Int64))
		// Not every browser decodes AVIF or JPEG XL: one that does names
		// the type in Accept, and any other gets a full-size JPEG.
		negotiated := gallery.IsFFmpegStill(fileType)
		if negotiated {
			w.Header().Add("Vary", "Accept")
		}
		if past || (negotiated && !acceptsMediaType(r.Header.Get("Accept"), item.MIMEForFileType(fileType))) {
			rendition, err := gallery.ViewRenditionFor(r.Context(), canonPath, cx.ThumbnailsPath, id, fileType, int(width.Int64), int(height.Int64))
			switch {
			case r.Context().Err() != nil:
				return "", false
			case err != nil:
				logx.Warnf("view rendition for image %s: %v", idStr, err)
			default:
				httpx.SetFileETag(w, s.activeGallery()+"-"+idStr+"-view", rendition)
				w.Header().Set("Content-Type", "image/jpeg")
				return rendition, true
			}
		}
	}
	httpx.SetFileETag(w, s.activeGallery()+"-"+idStr, canonPath)
	if ct := item.MIMEForFileType(fileType); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Disposition", files.ContentDispositionFor(canonPath))
	return canonPath, true
}

// A wildcard does not count: every browser sends image/*, whether or not
// it decodes JPEG XL.
func acceptsMediaType(accept, mediaType string) bool {
	for _, part := range strings.Split(accept, ",") {
		t, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil || t != mediaType {
			continue
		}
		q, err := strconv.ParseFloat(cmp.Or(params["q"], "1"), 64)
		return err == nil && q > 0
	}
	return false
}

func (s *Server) Close() {
	s.EndWaits()
	s.jobs.Cancel()
	const jobWait = 5 * time.Second
	if !s.jobs.WaitIdle(jobWait) {
		logx.Warnf("shutdown: a job was still running %s after its cancel", jobWait)
	}
	s.infers.Close()
	s.peers.StopAll()
	s.revokePlugins(func(string) bool { return true })
	s.set.Close()
}

// afterSave runs outside the lock: stopping the local worker waits for it
// to exit.
func (s *Server) afterSave(err error) {
	s.endInfers()
	if err == nil {
		s.syncWorkers()
	}
}

func (s *Server) syncWorkers() {
	if s.pool == nil {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	cfg := s.cfgSnapshot()
	defs := make([]tagger.WorkerDef, 0, len(cfg.Workers)+1)
	if s.local != nil && s.local.apply(s.peers.Supervisor, cfg) {
		defs = append(defs, s.local.def())
	}
	for _, w := range cfg.Workers {
		defs = append(defs, tagger.WorkerDef{Name: w.Name, URL: w.URL, Token: w.Token, Gateway: w.GatewayToken, Paused: w.Paused, OnDemand: w.OnDemand})
	}
	s.pool.Set(defs)
}

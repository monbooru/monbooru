// Package web is the HTTP transport (routes, handlers, templates) and the
// process's composition root: NewServer opens the set and starts every loop.
package web

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"html/template"
	"io/fs"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/globaltags"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/core/web"
	"github.com/monbooru/monbooru/internal/daily"
	"github.com/monbooru/monbooru/internal/infer"
	"github.com/monbooru/monbooru/internal/metadata"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/monbooru/internal/registry"
	"github.com/monbooru/monbooru/internal/tagger"
	webFS "github.com/monbooru/monbooru/web"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/theme"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/pair"
)

type Server struct {
	*web.Library[config.Config]

	cfg    *config.Config
	cfgMu  sync.RWMutex // guards cfg, which a save swaps for the provider's new copy
	pool   *tagger.Pool
	local  *localWorker
	syncMu sync.Mutex // held by syncWorkers, so the last config written is the last applied

	schedSteps *daily.Steps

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

	infers      *infer.Queue
	inferFrames sync.Mutex
}

// parseTemplates parses the link's templates, then the library's pages,
// then monbooru's pages and its parts of their slots, each over the
// frame's.
func parseTemplates(funcs template.FuncMap) (*template.Template, error) {
	return shell.Parse(funcs, shell.Layer{FS: link.Templates, Patterns: []string{"*.html"}}, web.Pages, webFS.Pages, webFS.Slots)
}

// NewServer serves conf, saved at configPath; build labels the artifact.
func NewServer(conf *appconfig.Provider[config.Config], configPath string, jobManager *jobs.Manager, dk shell.Desktop, build string) (*Server, error) {
	cfg := conf.Current()
	if configPath != "" {
		metadata.SetNodeOverlay(filepath.Join(filepath.Dir(configPath), "comfyui_nodes.json"))
	}

	funcs := web.TemplateFuncs()
	maps.Copy(funcs, appFuncs())
	maps.Copy(funcs, webui.Funcs(assetVersion))
	maps.Copy(funcs, link.Funcs)
	tmpl, err := parseTemplates(funcs)
	if err != nil {
		return nil, err
	}

	staticFS := webFS.Static

	s := &Server{cfg: cfg}
	s.Library = web.NewLibrary(nil, jobManager, s.libraryOptions())
	conf.OnSave(s.mirrorConfig)
	conf.AfterSave(s.afterSave)
	s.Server = shell.New(s.shellOptions(conf, configPath, dk, tmpl, staticFS, build))
	s.Answer = s.newAnswer()
	s.Peers = plugins.NewPeers(s.PluginCallbackURL, s.Done())
	s.Peers.Secrets = s.PluginSecrets
	s.infers = infer.New()
	s.infers.Workers = s.pluginWorkers
	s.infers.Awaited = s.Peers.Wanted
	s.ml = monloader.NewLink(s.monloaderLink, jobManager)
	jobManager.OnEnd(func() { s.ApplyGlobalChanges(true) })

	applyRelationsConfig(cfg.Relations)
	picture.MetaTagsEnabled.Store(cfg.Gallery.AutoMetaTags)

	if s.Set, err = gallery.OpenSet(setHost{s}, jobManager, cfg.Entries(), cfg.DefaultGallery); err != nil {
		return nil, err
	}
	s.SyncEventTypes()
	s.Sched = schedule.New(s.Set, jobManager, schedHost{s}, filepath.Join(filepath.Dir(configPath), "state.toml"), s.Done())
	s.schedSteps = daily.AddSteps(s.Sched, s.ml, s.cfgSnapshot)

	if cfg.Server.ThemeColor != "" && !tags.IsValidCategoryColor(cfg.Server.ThemeColor) {
		logx.Warnf("server.theme_color %q is not a #rgb / #rrggbb colour; the bundled palette is used", cfg.Server.ThemeColor)
		s.cfg.Server.ThemeColor = ""
	}

	go s.RunMemoryReclaim()

	go s.RunEventTrim()

	go s.Sched.Run()

	go s.RunPluginProbes()
	go s.RunPluginStatuses()
	tagger.MoveDispatchOverlays(cfg.Paths.ModelPath, cfg.Paths.DataPath)
	s.pool = tagger.NewPool(filepath.Join(cfg.Paths.DataPath, "workers"))
	s.local = newLocalWorker()
	s.syncWorkers()
	tagger.SetPool(s.pool)
	tagger.SetRuleSource(s.taggerSetRules)
	tagger.SetOffSource(s.taggerRulesOff)
	poolCtx, stopPool := context.WithCancel(context.Background())
	go func() {
		<-s.Done()
		stopPool()
	}()
	go s.pool.Run(poolCtx, workerRefresh)
	s.signed = registry.OpenSigned(s.ConfigSubdir("registry.json"), signingKey())
	tagger.SetAnswered(s.passKept)
	plugins.EnsureDir(s.PluginsDir())
	s.EnsureImportDir()
	s.turnOffWithdrawn()
	if err := os.RemoveAll(s.inferDir()); err != nil {
		logx.Warnf("infer: %v", err)
	}
	s.StartPlugins()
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
			Version: Version, RepoURL: RepoURL, DocURL: DocURL, APIDocs: "/api/v1/docs", Build: build,
			Sidebar:  true,
			NotFound: shell.NotFoundText{Hint: "It may have been deleted or moved to another gallery.", Back: "gallery", Chord: "g g"},
		},
		Settings: config.File(), Conf: conf, ConfigPath: configPath, Profile: dk,
		Templates: tmpl, Static: staticFS, Assets: assetVersion,
		Themes: shell.Themes{
			Faces: mascotFaces, FS: webFS.FS, Own: ownScheme,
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
		CSRFExempt:   web.IsPluginMount,
		Noisy:        func(r *http.Request) bool { return isNoisyPath(r.URL.Path) },
		Redact:       api.RedactBooruPath,
		ReadLock:     s.ReadLock,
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

func (s *Server) StartWatchers() {
	s.Set.StartBackground()
	s.turnUpgradedThumbs()
	sides := s.GlobalSides()
	globaltags.Reset(sides)
	if globaltags.Any(sides) {
		for _, side := range sides {
			if !globaltags.Any([]globaltags.Side{side}) {
				s.QueueGlobalPull(side.Name)
			}
		}
	}
	s.ApplyGlobalChanges(false)
}

func (s *Server) Handler() http.Handler {
	rt := s.NewRoutes()
	s.registerRoutes(rt)
	return s.Wrap(web.PluginMountOrigin(s.GlobalTagsMiddleware(rt)))
}

// routeTable is shell.Routes as registerRoutes uses it.
type routeTable interface {
	shell.Table
	Unguarded(pattern string, h http.HandlerFunc)
	Mount(pattern string, mode shell.Mode, sub *shell.Routes, wrap func(http.HandlerFunc) http.HandlerFunc)
}

func (s *Server) registerRoutes(rt routeTable) {
	s.Register(rt)
	s.RegisterRoutes(rt)
	rt.Free("GET /manifest.json", s.manifestHandler)

	rt.Free("POST /upload", s.uploadPost)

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
	rt.Read("POST /images/{id}/sources/set", s.setSource)
	rt.Read("POST /images/{id}/sources/remove", s.removeSource)
	rt.Read("POST /images/{id}/sources/primary", s.makeSourcePrimary)
	rt.Read("POST /images/{id}/sources/keep", s.keepLocalFile)
	rt.Read("POST /images/{id}/annotations/set", s.setAnnotation)
	rt.Read("POST /images/{id}/annotations/remove", s.removeAnnotation)
	rt.Free("POST /images/{id}/sources/fetch", s.fetchSource)
	rt.Free("POST /images/{id}/lookup", s.lookupImage)
	rt.Free("POST /images/{id}/replace", s.replaceImage)
	rt.Free("GET /images/{id}/ptr-contrib-panel", s.ptrContribPanel)
	rt.Free("GET /images/{id}/ptr-contrib-dialog", s.ptrContribDialog)
	rt.Free("POST /images/{id}/ptr-contrib", s.ptrContribSend)
	rt.Free("GET /images/{id}/ptr-pull-dialog", s.ptrPullDialog)
	rt.Free("POST /images/{id}/ptr-pull", s.ptrPullPost)
	rt.Read("POST /internal/batch-lookup/count", s.batchLookupCount)
	rt.Read("POST /images/{id}/scheduled-lookup", s.scheduledLookupPost)
	rt.Read("POST /images/{id}/scheduled-lookup/reset", s.scheduledLookupResetPost)
	rt.Read("POST /images/{id}/commentary/set", s.setSourceCommentary)
	rt.Read("POST /images/{id}/commentary/remove", s.removeSourceCommentary)
	rt.Read("POST /images/{id}/translation/set", s.setSourceTranslation)
	rt.Read("POST /images/{id}/translation/remove", s.removeSourceTranslation)
	rt.Read("POST /images/{id}/original/set", s.setSourceOriginal)
	rt.Read("POST /images/{id}/original/remove", s.removeSourceOriginal)

	rt.Read("POST /collections/generate-cbz", s.generateCollectionCBZ)

	rt.Read("GET /settings", s.settingsHandler)
	rt.Free("POST /settings/monloader", s.settingsMonloaderPost)
	rt.Free("POST /settings/tagger", s.settingsTaggerPost)
	rt.Free("POST /settings/tagger/jobs", s.settingsTaggerJobsPost)
	rt.Free("POST /settings/auth/booru-endpoint", s.settingsBooruEndpointCreate)
	rt.Free("POST /settings/auth/booru-gallery", s.settingsBooruGalleryPost)
	rt.Free("POST /settings/schedule", s.settingsSchedulePost)
	rt.Free("POST /settings/schedule/run", s.settingsScheduleRunPost)
	rt.Read("POST /settings/maintenance/lookup-due", s.lookupDuePost)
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
	rt.Read("POST /relations/phash/{id}/recompute", s.recomputePhashPost)
	rt.Read("GET /internal/source/suggest", s.sourceSuggest)
	rt.Read("GET /internal/images/{id}/md5", s.md5CellGet)
	rt.Read("GET /internal/images/{id}/fetch-status", s.fetchStatusHandler)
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

	rt.Free("GET /internal/monloader-status", s.monloaderStatusHandler)
	rt.Read("POST /internal/autotag", s.autotagTrigger)
	rt.Read("POST /internal/batch-source", s.batchSource)
	rt.Read("POST /internal/batch-lookup", s.batchLookup)
	rt.Read("POST /internal/slideshow", s.slideshowItems)
	rt.Read("POST /tags/ptr-lookup-search", s.ptrLookupSearchPost)
	rt.Free("GET /tags/{id}/ptr-contrib-panel", s.tagPtrContribPanel)
	rt.Free("GET /tags/{id}/rules", s.tagRulesPanel)
	rt.Free("GET /tags/{id}/ptr-contrib-dialog", s.tagPtrContribDialog)
	rt.Free("POST /tags/{id}/ptr-contrib", s.tagPtrContribSend)
	rt.Read("GET /tags/{id}/ptr-lookup-dialog", s.tagPtrLookupDialog)
	rt.Free("GET /tags/{id}/ptr-lookup-preview", s.tagPtrLookupPreview)
	rt.Free("GET /tags/{id}/ptr-lookup-search", s.tagPtrLookupSearch)
	rt.Free("GET /tags/{id}/ptr-pull-dialog", s.tagPtrPullDialog)
	rt.Read("POST /tags/{id}/ptr-lookup", s.ptrLookupTagPost)
	rt.Read("POST /images/{id}/autotag", s.autotagImage)

	s.Answer.Register(rt)
	rt.Unguarded("POST /api/v1/infer", s.pluginInfer(s.inferPost))
	rt.Unguarded("GET /api/v1/infer/{job}", s.pluginInfer(s.inferGet))
	rt.Unguarded("GET /api/v1/infer/{job}/result", s.pluginInfer(s.inferResult))
	rt.Unguarded("DELETE /api/v1/infer/{job}", s.pluginInfer(s.inferDelete))
	rt.Free("POST /settings/plugins/pair/{id}/approve", s.pluginPairApprove)
	rt.Free("POST /settings/plugins/pair/window", s.pairWindowPost)
	rt.Free("POST /settings/plugins/{name}/workers", s.pluginWorkersPost)
	rt.Free("POST /internal/monloader/disconnect", s.monloaderLightDisconnect)
	rt.Free("POST /internal/monloader/reconnect", s.monloaderLightReconnect)
	rt.Free("GET /internal/plugins/{name}/variant", s.pluginVariant)
	rt.Free("DELETE /internal/plugins/{name}/variant", s.pluginVariantLeave)
	rt.Read("POST /relations/session/rollback", s.SessionRollbackPost)

	rt.Unguarded("GET /api/v1/install", s.Answer.Note(s.installAuth(s.installGet, s.installGetOff)))
	rt.Unguarded("PUT /api/v1/install/manifest", s.Answer.Note(s.installAuth(s.installManifestPut, s.installManifestPut)))
	rt.Unguarded("PUT /api/v1/install/themes/{name}", s.Answer.Note(s.installAuth(s.installThemePut, nil)))
	rt.Unguarded("POST /api/v1/install/themes/{name}/remove", s.Answer.Note(s.installAuth(s.installThemeRemove, nil)))
	rt.Unguarded("PUT /api/v1/install/plugins/{name}", s.Answer.Note(s.installAuth(s.installPluginPut, nil)))
	rt.Unguarded("POST /api/v1/install/plugins/{name}/remove", s.Answer.Note(s.installAuth(s.installPluginRemove, nil)))
	rt.Unguarded("POST /api/v1/install/plugins/{name}/stop", s.Answer.Note(s.installAuth(s.installPluginStop, nil)))
	rt.Unguarded("PUT /api/v1/install/workers/{worker}/models/{model}/files/{file}", s.Answer.Note(s.installAuth(s.installModelFile, nil)))
	rt.Unguarded("POST /api/v1/install/workers/{worker}/models/{model}/registry", s.Answer.Note(s.installAuth(s.installModelRegistry, nil)))
	rt.Unguarded("POST /api/v1/install/workers/{worker}/models/{model}/check", s.Answer.Note(s.installAuth(s.installModelCheck, nil)))
	rt.Unguarded("POST /api/v1/install/workers/{worker}/models/{model}/remove", s.Answer.Note(s.installAuth(s.installModelRemove, nil)))

	// A table of its own so the API subtree takes the read mode. The
	// methods are spelled out: a bare "/api/v1/" conflicts with "GET /".
	apiRoutes := s.NewRoutes()
	api.New(s.cfgSnapshot, s.Jobs, s.ApiResolver, Version).WithGalleryLock(func() func() {
		s.Set.RLock()
		return s.Set.RUnlock
	}).WithFetchStatus(s.ml.Fetches.Record).WithMemoryMark(autotagMemoryMark).WithDone(s.Done()).WithEventsRead(s.Peers.ReadEvents).WithClientReads(s.ClientReadsEvents).WithFavicon(func() string {
		return s.Themes.FaviconURL(s.Themes.Active())
	}).Mount(apiRoutes)
	// The uploads take the gallery lock themselves, once their body is in.
	rt.Mount("POST /api/v1/images", shell.ModeFree, apiRoutes, s.Answer.Note)
	rt.Mount("POST /api/v1/images/{id}/file", shell.ModeFree, apiRoutes, s.Answer.Note)
	// It waits for an event up to half a minute, and takes the lock at each
	// look.
	rt.Mount("GET /api/v1/events", shell.ModeFree, apiRoutes, s.Answer.Note)
	rt.Mount("DELETE /api/v1/sources/{source}", shell.ModeFree, apiRoutes, s.Answer.Note)
	// The exact pairing routes above answer ahead of this subtree, so
	// they skip the answer's Note: none of them may move a peer.
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		rt.Mount(method+" /api/v1/", shell.ModeRead, apiRoutes, s.Answer.Note)
	}
	// Read-only and keyed by its path, so no peer to note. Free: the layer
	// takes the gallery lock itself.
	rt.Free("GET "+api.BooruPrefix, apiRoutes.ServeHTTP)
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
var DocURL = "https://docs.monbooru.com/index.html"

// Variant names the provider build, set via -ldflags; empty on the CPU build.
var Variant = ""

// Package names the artifact, set via -ldflags; "source" is a plain go build.
var Package = "source"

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

func (s *Server) themeColor() string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg.Server.ThemeColor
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

var assetVersion = webui.AssetVersion(web.FS, webFS.FS, webui.Static, shell.Static)

// ownScheme is the color-scheme of the sheet served as main.css.
var ownScheme = func() string {
	sheet, _ := fs.ReadFile(webFS.Static, "main.css")
	return theme.SheetScheme(sheet, "")
}()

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
	cx := s.Active()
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
	s.ServeAfterLockedStart(w, r, func() (string, bool) {
		return s.planMangaPage(w, r, picture.EnsureMangaPage, "", true)
	})
}

func (s *Server) serveMangaPageThumb(w http.ResponseWriter, r *http.Request) {
	s.ServeAfterLockedStart(w, r, func() (string, bool) {
		return s.planMangaPage(w, r, picture.EnsureMangaPageThumb, "-thumb", false)
	})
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
	page, err := ensure(s.ThumbnailsPath(), canonPath, id, n)
	if err != nil {
		logx.Warnf("page %d of image %s: %v", n, idStr, err)
		http.NotFound(w, r)
		return "", false
	}
	if fileType := item.ExtFileType(page); negotiate && picture.IsFFmpegStill(fileType) {
		w.Header().Add("Vary", "Accept")
		if !acceptsMediaType(r.Header.Get("Accept"), item.MIMEForFileType(fileType)) {
			if view, err := picture.EnsureMangaPageView(s.ThumbnailsPath(), canonPath, id, n); err != nil {
				logx.Warnf("view copy for page %d of image %s: %v", n, idStr, err)
			} else {
				page, cacheSuffix = view, "-view"
			}
		}
	}
	// The archive's mtime, not the page's: every hit touches the page to keep
	// it cached, which would make each ETag new.
	httpx.SetFileETag(w, s.ActiveGallery()+"-"+fmt.Sprintf("%s-%d%s", idStr, n, cacheSuffix), canonPath)
	return page, true
}

func (s *Server) serveImageFile(w http.ResponseWriter, r *http.Request) {
	s.ServeAfterLockedStart(w, r, func() (string, bool) { return s.planImageBytes(w, r, false) })
}

// The viewers' URL; downloads and <video> stay on /file. A still past the
// display ceiling, or an AVIF or JPEG XL the browser does not accept, is
// served as a JPEG rendition.
func (s *Server) serveImageView(w http.ResponseWriter, r *http.Request) {
	s.ServeAfterLockedStart(w, r, func() (string, bool) { return s.planImageBytes(w, r, true) })
}

func (s *Server) planImageBytes(w http.ResponseWriter, r *http.Request, scaled bool) (string, bool) {
	idStr := r.PathValue("id")
	cx := s.Active()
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
	if scaled && !picture.IsVideoType(fileType) && fileType != "cbz" {
		past := picture.NeedsViewRendition(int(width.Int64), int(height.Int64))
		// Not every browser decodes AVIF or JPEG XL: one that does names
		// the type in Accept, and any other gets a full-size JPEG.
		negotiated := picture.IsFFmpegStill(fileType)
		if negotiated {
			w.Header().Add("Vary", "Accept")
		}
		if past || (negotiated && !acceptsMediaType(r.Header.Get("Accept"), item.MIMEForFileType(fileType))) {
			rendition, err := picture.ViewRenditionFor(r.Context(), canonPath, cx.ThumbnailsPath, id, fileType, int(width.Int64), int(height.Int64))
			switch {
			case r.Context().Err() != nil:
				return "", false
			case err != nil:
				logx.Warnf("view rendition for image %s: %v", idStr, err)
			default:
				httpx.SetFileETag(w, s.ActiveGallery()+"-"+idStr+"-view", rendition)
				w.Header().Set("Content-Type", "image/jpeg")
				return rendition, true
			}
		}
	}
	httpx.SetFileETag(w, s.ActiveGallery()+"-"+idStr, canonPath)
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
	s.Jobs.Cancel()
	const jobWait = 5 * time.Second
	if !s.Jobs.WaitIdle(jobWait) {
		logx.Warnf("shutdown: a job was still running %s after its cancel", jobWait)
	}
	s.infers.Close()
	s.Peers.StopAll()
	s.RevokePlugins(func(string) bool { return true })
	s.Set.Close()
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
	if s.local != nil && s.local.apply(s.Peers.Supervisor, cfg) {
		defs = append(defs, s.local.def())
	}
	for _, w := range cfg.Workers {
		defs = append(defs, tagger.WorkerDef{Name: w.Name, URL: w.URL, Token: w.Token, Gateway: w.GatewayToken, Paused: w.Paused, OnDemand: w.OnDemand})
	}
	s.pool.Set(defs)
}

// Package config loads, validates and atomically saves monbooru.toml. It
// takes no lock: callers guard a shared Config themselves.
package config

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/schedule"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/plugin"
)

type Config struct {
	DefaultGallery string `toml:"default_gallery"`
	// SetupDone gates the desktop first-run wizard; a file without the
	// key loads as true, so an upgrade skips it.
	SetupDone bool                  `toml:"setup_done"`
	Galleries []Gallery             `toml:"galleries,omitempty"`
	Server    ServerConfig          `toml:"server"`
	Monloader MonloaderConfig       `toml:"monloader"`
	Paths     gallery.PathsConfig   `toml:"paths"`
	Gallery   gallery.GalleryConfig `toml:"gallery"`
	Tagger    TaggerConfig          `toml:"tagger"`
	Auth      appconfig.Auth        `toml:"auth"`
	UI        gallery.UIConfig      `toml:"ui"`
	Log       appconfig.Log         `toml:"log"`
	Schedule  ScheduleConfig        `toml:"schedule"`
	Relations RelationsConfig       `toml:"relations"`
	Desktop   appconfig.Desktop     `toml:"desktop"`
	API       APIConfig             `toml:"api"`
	// Omitted when empty: TOML refuses a hand-added [[plugin]] block once
	// `plugin = []` is written.
	Plugins []PluginConfig `toml:"plugin,omitempty"`
	Workers []WorkerConfig `toml:"worker,omitempty"`

	loaded appconfig.Loaded
}

// EnvPinned names the environment variable that overrode key (a dotted TOML
// key) at load, or "" when the file's value stands.
func (cfg *Config) EnvPinned(key string) string { return cfg.loaded.Pinned(key) }

func (cfg *Config) shared() appconfig.Shared {
	return appconfig.Shared{
		SetupDone: &cfg.SetupDone,
		Server:    &cfg.Server.Server,
		Auth:      &cfg.Auth,
		Log:       &cfg.Log,
		Desktop:   &cfg.Desktop,
		Loaded:    &cfg.loaded,
	}
}

// 0.85 keeps the tag-pair queue proportional to the library; below 0.7 it
// offers more pairs than anyone can decide.
const (
	DefaultTagPairThreshold = 0.85
	MinTagPairThreshold     = 0.7
)

const (
	MaxPhashDistance           = 12
	DefaultConfidenceThreshold = 0.4
)

func ClampTagPairThreshold(v float64) float64 {
	switch {
	case v < MinTagPairThreshold:
		return MinTagPairThreshold
	case v > 1:
		return 1
	}
	return v
}

type RelationsConfig struct {
	DefaultDistance     int     `toml:"default_distance"`
	DefaultSessionOrder string  `toml:"default_session_order"`
	IncrementalOnIngest bool    `toml:"incremental_on_ingest"`
	TagPairs            bool    `toml:"tag_pairs"`
	TagPairThreshold    float64 `toml:"tag_pair_threshold"`
}

type ServerConfig struct {
	appconfig.Server
	ThemeColor string `toml:"theme_color"`
	// The browser-facing address; blank renders no link, since
	// [monloader].api_url may be one a browser cannot resolve.
	MonloaderURL string `toml:"monloader_url"`
}

type MonloaderConfig struct {
	APIURL   string `toml:"api_url"`
	APIToken string `toml:"api_token,omitempty"`
	Paused   bool   `toml:"paused,omitempty"`
	// AllowInstall lets the paired monloader install themes, taggers and
	// plugins from its Registry.
	AllowInstall bool `toml:"allow_install,omitempty"`
}

// PluginConfig never names a program: a plugin monbooru launches is a
// folder under <configdir>/plugins/ carrying its own manifest.
type PluginConfig struct {
	Name      string `toml:"name"`
	Version   string `toml:"version,omitempty"`
	APIURL    string `toml:"api_url,omitempty"`
	PeerToken string `toml:"peer_token,omitempty"`
	Paused    bool   `toml:"paused,omitempty"`
	// Boot-start switch for a plugin found under the plugins folder.
	Enabled bool `toml:"enabled,omitempty"`
	// Contract and Manifest are what was approved for a contract 2 plugin,
	// the manifest as its JSON; a contract 1 block holds neither.
	Contract int             `toml:"contract,omitzero"`
	Manifest string          `toml:"manifest,omitempty"`
	Buttons  []plugin.Button `toml:"button,omitempty"`
	// Settings is replaced whole, never written into: snapshots share it.
	Settings map[string]any `toml:"settings,omitempty"`
	// Workers keeps its infer calls to these workers, which may then be
	// started on demand; none is any worker but one on demand.
	Workers []string `toml:"workers,omitempty"`
}

// Approved is the approved copy of the manifest. Load drops one that no
// longer reads, so false is a plugin nobody approved yet.
func (p PluginConfig) Approved() (plugin.Manifest, bool) {
	if p.Contract < 2 || p.Manifest == "" {
		return plugin.Manifest{}, false
	}
	m, r := plugin.ParseJSON([]byte(p.Manifest))
	return m, r.Err() == nil
}

var reservedPluginNames = []string{"monbooru", "api", "default"}

func ValidatePluginName(name string) error {
	if !pairing.ValidApp(name) {
		return fmt.Errorf("plugin name %q must match [A-Za-z0-9_-]{1,32}", name)
	}
	if slices.Contains(reservedPluginNames, strings.ToLower(name)) {
		return fmt.Errorf("plugin name %q is reserved", name)
	}
	return nil
}

func (cfg *Config) FindPlugin(name string) *PluginConfig {
	i := slices.IndexFunc(cfg.Plugins, func(p PluginConfig) bool { return p.Name == name })
	if i < 0 {
		return nil
	}
	return &cfg.Plugins[i]
}

type TaggerConfig struct {
	// Read only to migrate old configs, and never written back.
	UseCUDA           bool   `toml:"use_cuda,omitempty"`
	ExecutionProvider string `toml:"execution_provider"`
	// LocalWorker runs the monworker found beside monbooru or on PATH.
	LocalWorker bool `toml:"local_worker"`
	Parallel    int  `toml:"parallel"`
	// CPUThreads bounds the threads the local worker's models use, and
	// the frames monbooru prepares at once; 0 is every core.
	CPUThreads int `toml:"cpu_threads"`
	// PrepareParallel is how many images a job prepares at once; 0 leaves
	// it to the slots of the workers that take the job.
	PrepareParallel int `toml:"prepare_parallel"`
	// 0 disables the cache: each run loads the model fresh.
	IdleReleaseAfterMinutes int                  `toml:"idle_release_after_minutes"`
	Aggregation             TaggerAggregationCfg `toml:"aggregation"`
	Taggers                 []TaggerInstance     `toml:"taggers"`
}

// ExecutionProviders is every tagger.execution_provider value, in the
// order Settings lists them, with the label it shows.
var ExecutionProviders = []struct{ Name, Label string }{
	{"cpu", "CPU"},
	{"webgpu", "WebGPU"},
	{"cuda", "CUDA"},
	{"tensorrt", "TensorRT"},
	{"coreml", "CoreML"},
	{"coremlv2", "CoreML V2"},
}

var replacedProviders = map[string]struct{ By, Label string }{
	"directml": {"webgpu", "DirectML"},
	"openvino": {"webgpu", "OpenVINO"},
}

var ValidExecutionProviders = func() []string {
	names := make([]string, len(ExecutionProviders))
	for i, p := range ExecutionProviders {
		names[i] = p.Name
	}
	return names
}()

func IsValidExecutionProvider(v string) bool { return slices.Contains(ValidExecutionProviders, v) }

func ExecutionProviderLabel(name string) string {
	for _, p := range ExecutionProviders {
		if p.Name == name {
			return p.Label
		}
	}
	return cmp.Or(replacedProviders[name].Label, name)
}

type WorkerConfig struct {
	Name   string `toml:"name"`
	URL    string `toml:"url"`
	Token  string `toml:"token"`
	Paused bool   `toml:"paused,omitempty"`
	// GatewayToken is the key of a gateway in front of the worker, which
	// takes the bearer; the worker's token then goes in its own header.
	GatewayToken string `toml:"gateway_token,omitempty"`
	// Manual is a worker added by address and token: no pairing brought
	// it, so none is ended when it is removed.
	Manual bool `toml:"manual,omitempty"`
	// OnDemand is a worker billed while it runs: never polled, and called
	// only by a job that names it.
	OnDemand bool `toml:"on_demand,omitempty"`
}

type TaggerAggregationCfg struct {
	MinHitFraction float64 `toml:"min_hit_fraction"`
}

type TaggerInstance struct {
	Name                string             `toml:"name"`
	Enabled             bool               `toml:"enabled"`
	ConfidenceThreshold float64            `toml:"confidence_threshold"`
	ModelFile           string             `toml:"model_file,omitempty"`
	TagsFile            string             `toml:"tags_file,omitempty"`
	CategoryThresholds  map[string]float64 `toml:"category_thresholds,omitempty"`
	PerCategoryTopK     map[string]int     `toml:"per_category_top_k,omitempty"`
	DisabledCategories  []string           `toml:"disabled_categories,omitempty"`
	// Nil means every gallery and an empty list none; omitempty would
	// write neither, and both would reload as nil.
	Galleries []string `toml:"galleries"`
}

func (t TaggerInstance) AppliesToGallery(name string) bool {
	if t.Galleries == nil {
		return true
	}
	return slices.Contains(t.Galleries, name)
}

var AllScopes = []string{monwire.ScopeRead, monwire.ScopeWrite, monwire.ScopeDelete}

type APIConfig struct {
	// EventsRead is the day a client that is no plugin last read the event
	// log, 2006-01-02: every type is logged until a week after.
	EventsRead string `toml:"events_read,omitempty"`
}

// Spelled as their [schedule] keys, which also key [schedule.galleries].
const (
	ActionRunAutoTaggers = "run_auto_taggers"
	ActionLookupPTR      = "lookup_ptr"
	ActionLookupBooru    = "lookup_booru"
)

var ScheduleActions = []string{
	schedule.ActionSyncGallery, schedule.ActionRemoveOrphans, ActionRunAutoTaggers,
	schedule.ActionFindRelationPairs, ActionLookupPTR, ActionLookupBooru,
}

type ScheduleConfig struct {
	Time              string `toml:"time"`
	Mode              string `toml:"mode"`
	SyncGallery       bool   `toml:"sync_gallery"`
	RemoveOrphans     bool   `toml:"remove_orphans"`
	RunAutoTaggers    bool   `toml:"run_auto_taggers"`
	FindRelationPairs bool   `toml:"find_relation_pairs"`
	LookupPTR         bool   `toml:"lookup_ptr"`
	LookupBooru       bool   `toml:"lookup_booru"`
	// Plugins are the plugins' steps that are ticked, by PluginAction.
	// Replaced, never written through, as Galleries is.
	Plugins []string `toml:"plugins,omitempty"`
	// Writers replace the map and its lists rather than write through
	// them: a config copy shares them.
	Galleries map[string][]string `toml:"galleries,omitempty"`
	// Replaced, never written through, for the same reason.
	Autotag *ScheduleAutotag `toml:"autotag,omitempty"`
}

// ScheduleAutotag narrows the scheduled auto-tag phase. An empty list
// leaves that choice open: the pool picks the workers, every enabled
// tagger of the gallery runs.
type ScheduleAutotag struct {
	Workers   []string `toml:"workers,omitempty"`
	Taggers   []string `toml:"taggers,omitempty"`
	MaxImages int      `toml:"max_images,omitempty"`
}

func (sc ScheduleConfig) AutotagOptions() ScheduleAutotag {
	if sc.Autotag == nil {
		return ScheduleAutotag{}
	}
	return *sc.Autotag
}

// SetAutotagOptions keeps no table for options that narrow nothing.
func (sc *ScheduleConfig) SetAutotagOptions(o ScheduleAutotag) {
	if len(o.Workers) == 0 && len(o.Taggers) == 0 && o.MaxImages <= 0 {
		sc.Autotag = nil
		return
	}
	o.MaxImages = max(o.MaxImages, 0)
	sc.Autotag = &o
}

// LocalWorkerName is the pairing label of the worker monbooru runs itself.
const LocalWorkerName = "local"

// DropWorkerRefs takes a removed worker out of the schedule's list and the
// plugins'.
func (cfg *Config) DropWorkerRefs(name string) {
	for i := range cfg.Plugins {
		cfg.Plugins[i].Workers = gallery.DropFrom(cfg.Plugins[i].Workers, name)
	}
	o := cfg.Schedule.AutotagOptions()
	if !slices.Contains(o.Workers, name) {
		return
	}
	o.Workers = gallery.DropFrom(o.Workers, name)
	cfg.Schedule.SetAutotagOptions(o)
}

// Plan is what the daily pass reads of sc.
func (sc ScheduleConfig) Plan() schedule.SchedulePlan {
	actions := sc.Actions()
	return schedule.SchedulePlan{
		Time:      sc.Time,
		Mode:      sc.Mode,
		Actions:   actions,
		On:        slices.DeleteFunc(slices.Clone(actions), func(a string) bool { return !sc.Enabled(a) }),
		Plugins:   sc.Plugins,
		Galleries: sc.Galleries,
	}
}

func (sc ScheduleConfig) EffectiveMode() string {
	return schedule.SchedulePlan{Mode: sc.Mode}.EffectiveMode()
}

func (sc ScheduleConfig) Enabled(action string) bool {
	switch action {
	case schedule.ActionSyncGallery:
		return sc.SyncGallery
	case schedule.ActionRemoveOrphans:
		return sc.RemoveOrphans
	case ActionRunAutoTaggers:
		return sc.RunAutoTaggers
	case schedule.ActionFindRelationPairs:
		return sc.FindRelationPairs
	case ActionLookupPTR:
		return sc.LookupPTR
	case ActionLookupBooru:
		return sc.LookupBooru
	}
	return slices.Contains(sc.Plugins, action)
}

// Actions are the built-in ones, then the plugins' that are ticked.
func (sc ScheduleConfig) Actions() []string { return slices.Concat(ScheduleActions, sc.Plugins) }

// KeepPluginActions drops a plugin's steps the keep func refuses, with their
// gallery lists.
func (sc *ScheduleConfig) KeepPluginActions(name string, keep func(slotID string) bool) {
	gone := func(action string) bool {
		id, own := strings.CutPrefix(action, name+"/")
		return own && !keep(id)
	}
	sc.Plugins = slices.DeleteFunc(slices.Clone(sc.Plugins), gone)
	sc.Galleries = maps.Clone(sc.Galleries)
	maps.DeleteFunc(sc.Galleries, func(action string, _ []string) bool { return gone(action) })
}

func (sc ScheduleConfig) RunsOn(action, gallery string) bool {
	return sc.Plan().RunsOn(action, gallery)
}

func (cfg *Config) MonloaderPaired() bool {
	return cfg.Auth.Tokens.Paired(monwire.AppMonloader) != nil
}

func (cfg *Config) LookupBackends(gallery string) []string {
	if !cfg.MonloaderPaired() {
		return nil
	}
	var out []string
	if cfg.Schedule.RunsOn(ActionLookupPTR, gallery) {
		out = append(out, loader.LookupPTR)
	}
	if cfg.Schedule.RunsOn(ActionLookupBooru, gallery) {
		out = append(out, loader.LookupBooru)
	}
	return out
}

func Default() *Config {
	return &Config{
		DefaultGallery: "default",
		Galleries: []Gallery{{GalleryEntry: gallery.GalleryEntry{
			Name:        "default",
			GalleryPath: "/gallery",
		}}},
		Server: ServerConfig{Server: appconfig.Server{
			BindAddress: "127.0.0.1:" + monwire.PortMonbooru,
			BaseURL:     "http://localhost:" + monwire.PortMonbooru,
		}},
		Paths: gallery.PathsConfig{
			DataPath:  "/data",
			ModelPath: "/models",
		},
		Gallery: gallery.GalleryConfig{
			WatchEnabled:  true,
			MaxFileSizeMB: 2048,
			AutoMetaTags:  true,
			Ignore:        slices.Clone(gallery.DefaultIgnore),
		},
		Tagger: TaggerConfig{
			ExecutionProvider:       defaultExecutionProvider,
			Parallel:                defaultTaggerParallel,
			IdleReleaseAfterMinutes: defaultIdleReleaseMinutes,
			Aggregation:             TaggerAggregationCfg{MinHitFraction: defaultMinHitFraction},
		},
		Auth: appconfig.DefaultAuth(),
		UI: gallery.UIConfig{
			PageSize:     gallery.DefaultPageSize,
			ThumbnailFit: gallery.DefaultThumbnailFit,
		},
		Log: appconfig.DefaultLog(),
		Schedule: ScheduleConfig{
			Time:              schedule.DefaultScheduleTime,
			Mode:              schedule.ScheduleAtTime,
			SyncGallery:       true,
			RemoveOrphans:     true,
			RunAutoTaggers:    false,
			FindRelationPairs: false,
		},
		Desktop: appconfig.DefaultDesktop(),
		Relations: RelationsConfig{
			DefaultDistance:     defaultRelationsDistance,
			DefaultSessionOrder: "smallest_distance_first",
			IncrementalOnIngest: true,
			TagPairs:            true,
			TagPairThreshold:    DefaultTagPairThreshold,
		},
	}
}

var file appconfig.Loader[Config]

// Set in init: Upgrade saves through it.
func init() {
	file = appconfig.Loader[Config]{
		App: "monbooru",
		Defaults: func(portable bool) *Config {
			cfg := Default()
			if portable {
				gallery.PortableDefaults(&cfg.Paths, &cfg.Galleries[0].GalleryEntry)
			}
			return cfg
		},
		Shared: (*Config).shared,
		Clone:  (*Config).Clone,
		Prepare: func(cfg *Config) {
			cfg.Galleries = nil
			cfg.DefaultGallery = ""
			// Cleared so the use_cuda migration tells an omitted key from "cpu".
			cfg.Tagger.ExecutionProvider = ""
		},
		Decoded: func(cfg *Config, _ toml.MetaData) {
			if cfg.loaded.Base() != "" && len(cfg.Galleries) == 0 {
				cfg.Galleries = Default().Galleries
				cfg.Galleries[0].GalleryPath = gallery.PortableGalleryDir
			}
			migrateTaggerProvider(cfg)
		},
		Upgrade:  upgrade,
		Sections: []appconfig.Section[Config]{{Env: applyEnvOverrides, Check: validate, Paths: mapPaths}},
	}
}

func upgrade(cfg *Config, path string) {
	if !migrateLocalWorker(cfg, path) {
		return
	}
	if err := file.Save(cfg, path); err != nil {
		logx.Warnf("config: local_worker = true not written, kept for this run: %v", err)
	} else {
		logx.Infof("config: local_worker = true written: the taggers now run on the local worker")
	}
}

func mapPaths(cfg *Config, f func(string) string) {
	cfg.Paths.DataPath = f(cfg.Paths.DataPath)
	cfg.Paths.ModelPath = f(cfg.Paths.ModelPath)
	for i := range cfg.Galleries {
		cfg.Galleries[i].GalleryPath = f(cfg.Galleries[i].GalleryPath)
	}
}

// A config from before the worker with no local_worker key and an enabled
// tagger or a model in the models folder, which ran with no entry, gets
// local_worker = true; one without stays off like a new install.
func migrateLocalWorker(cfg *Config, path string) bool {
	if cfg.Tagger.LocalWorker || !slices.ContainsFunc(cfg.Tagger.Taggers, func(t TaggerInstance) bool { return t.Enabled }) && !holdsModel(cfg) {
		return false
	}
	var keys struct {
		Tagger map[string]any `toml:"tagger"`
	}
	if _, err := toml.DecodeFile(path, &keys); err != nil {
		return false
	}
	if _, set := keys.Tagger["local_worker"]; set {
		return false
	}
	cfg.Tagger.LocalWorker = true
	return true
}

// Read before the environment is applied, so it takes the variable itself.
func holdsModel(cfg *Config) bool {
	dir := cfg.Paths.ModelPath
	if v := os.Getenv("MONBOORU_PATHS_MODEL_PATH"); v != "" {
		dir = v
	}
	if dir == "" {
		return false
	}
	found, _ := filepath.Glob(filepath.Join(dir, "*", "*.onnx"))
	return len(found) > 0
}

// A use_cuda = true config with no execution_provider migrates to "cuda".
func migrateTaggerProvider(cfg *Config) {
	if cfg.Tagger.ExecutionProvider == "" {
		if cfg.Tagger.UseCUDA {
			cfg.Tagger.ExecutionProvider = "cuda"
		} else {
			cfg.Tagger.ExecutionProvider = "cpu"
		}
	}
	cfg.Tagger.ExecutionProvider = replaceProvider(cfg.Tagger.ExecutionProvider)
	cfg.Tagger.UseCUDA = false
}

func replaceProvider(name string) string {
	r, ok := replacedProviders[name]
	if !ok {
		return name
	}
	logx.Warnf("config: execution provider %s is read as %s, which replaced it; %s needs ONNX Runtime's WebGPU plugin beside monworker, onnxruntime_providers_webgpu.dll and dxcompiler.dll on Windows", name, r.By, r.By)
	return r.By
}

// The slices settings writers edit in place are cloned; what their elements
// hold is replaced wholesale, never written through, so one level is enough.
func (cfg *Config) Clone() *Config {
	c := *cfg
	c.Galleries = slices.Clone(c.Galleries)
	c.Plugins = slices.Clone(c.Plugins)
	c.Auth.Tokens = slices.Clone(c.Auth.Tokens)
	c.Tagger.Taggers = slices.Clone(c.Tagger.Taggers)
	c.Workers = slices.Clone(c.Workers)
	return &c
}

// File reads and writes monbooru.toml.
func File() *appconfig.Loader[Config] { return &file }

// Gallery is a [[galleries]] entry: the library's part, and monbooru's.
type Gallery struct {
	gallery.GalleryEntry
	// Answers at its Danbooru compatible address; off until Settings turns
	// it on.
	Booru bool `toml:"booru,omitempty"`
}

// Entries are the library's part of each gallery.
func (cfg *Config) Entries() []gallery.GalleryEntry {
	out := make([]gallery.GalleryEntry, len(cfg.Galleries))
	for i, g := range cfg.Galleries {
		out[i] = g.GalleryEntry
	}
	return out
}

func (cfg *Config) FindGallery(name string) *Gallery {
	i := slices.IndexFunc(cfg.Galleries, func(g Gallery) bool { return g.Name == name })
	if i < 0 {
		return nil
	}
	return &cfg.Galleries[i]
}

func (cfg *Config) RenameGalleryRefs(oldName, newName string) {
	rename := func(names []string) []string { return gallery.RenameIn(names, oldName, newName) }
	for i := range cfg.Tagger.Taggers {
		cfg.Tagger.Taggers[i].Galleries = rename(cfg.Tagger.Taggers[i].Galleries)
	}
	cfg.Schedule.Galleries = gallery.EditLists(cfg.Schedule.Galleries, rename)
	for i := range cfg.Plugins {
		p := &cfg.Plugins[i]
		m, _ := p.Approved()
		for _, s := range m.Settings {
			if s.Type == plugin.TypeGallery && p.Settings[s.Key] == oldName {
				p.Settings = maps.Clone(p.Settings)
				p.Settings[s.Key] = newName
			}
		}
	}
}

// DropGalleryRefs leaves an emptied list empty, not nil, which would mean
// every gallery.
func (cfg *Config) DropGalleryRefs(name string) {
	drop := func(names []string) []string { return gallery.DropFrom(names, name) }
	for i := range cfg.Tagger.Taggers {
		cfg.Tagger.Taggers[i].Galleries = drop(cfg.Tagger.Taggers[i].Galleries)
	}
	cfg.Schedule.Galleries = gallery.EditLists(cfg.Schedule.Galleries, drop)
}

func parseProvider(v string) (string, error) {
	v = replaceProvider(v)
	if !IsValidExecutionProvider(v) {
		return "", fmt.Errorf("must be one of %v", ValidExecutionProviders)
	}
	return v, nil
}

func applyEnvOverrides(e *appconfig.Env[Config]) {
	appconfig.Var(e, "server.cors_origins", func(c *Config) *[]string { return &c.Server.CORSOrigins }, appconfig.List)
	appconfig.Var(e, "server.monloader_url", func(c *Config) *string { return &c.Server.MonloaderURL }, appconfig.String)
	appconfig.Var(e, "paths.data_path", func(c *Config) *string { return &c.Paths.DataPath }, appconfig.String)
	appconfig.Var(e, "paths.model_path", func(c *Config) *string { return &c.Paths.ModelPath }, appconfig.String)
	appconfig.Var(e, "gallery.watch_enabled", func(c *Config) *bool { return &c.Gallery.WatchEnabled }, strconv.ParseBool)
	appconfig.Var(e, "gallery.max_file_size_mb", func(c *Config) *int { return &c.Gallery.MaxFileSizeMB }, strconv.Atoi)
	appconfig.Var(e, "gallery.auto_meta_tags", func(c *Config) *bool { return &c.Gallery.AutoMetaTags }, strconv.ParseBool)
	provider := func(c *Config) *string { return &c.Tagger.ExecutionProvider }
	appconfig.Var(e, "tagger.execution_provider", provider, parseProvider)
	// Deployments that still export the old MONBOORU_TAGGER_USE_CUDA keep
	// the GPU.
	useCUDA := e.Variable("tagger.use_cuda")
	if raw := os.Getenv(useCUDA); raw != "" && os.Getenv(e.Variable("tagger.execution_provider")) == "" {
		if on, err := strconv.ParseBool(raw); err != nil {
			logx.Warnf("config: ignoring %s=%q: %v", useCUDA, raw, err)
		} else if on {
			appconfig.Pin(e, "tagger.execution_provider", useCUDA, provider, "cuda")
		}
	}
	appconfig.Var(e, "tagger.local_worker", func(c *Config) *bool { return &c.Tagger.LocalWorker }, strconv.ParseBool)
	appconfig.Var(e, "monloader.api_url", func(c *Config) *string { return &c.Monloader.APIURL }, appconfig.String)
	appconfig.Var(e, "monloader.api_token", func(c *Config) *string { return &c.Monloader.APIToken }, appconfig.String)
}

const (
	defaultExecutionProvider  = "cpu"
	defaultTaggerParallel     = 4
	defaultIdleReleaseMinutes = 15
	defaultMinHitFraction     = 0.05
	defaultRelationsDistance  = 4
)

func validate(cfg *Config) error {
	if len(cfg.Galleries) == 0 {
		return fmt.Errorf("at least one gallery must be configured")
	}
	if cfg.Paths.DataPath == "" {
		return fmt.Errorf("paths.data_path must not be empty")
	}
	// Absolute from load on, as the next save writes them: a later start
	// from another folder opens the same paths.
	var err error
	if cfg.Paths.DataPath, err = filepath.Abs(cfg.Paths.DataPath); err != nil {
		return fmt.Errorf("paths.data_path: %w", err)
	}
	if cfg.Paths.ModelPath != "" {
		if cfg.Paths.ModelPath, err = filepath.Abs(cfg.Paths.ModelPath); err != nil {
			return fmt.Errorf("paths.model_path: %w", err)
		}
	}
	seen := map[string]bool{}
	for i := range cfg.Galleries {
		g := &cfg.Galleries[i]
		if err := gallery.ValidateGalleryName(g.Name); err != nil {
			return fmt.Errorf("invalid gallery: %w", err)
		}
		if seen[g.Name] {
			return fmt.Errorf("duplicate gallery name %q", g.Name)
		}
		seen[g.Name] = true
		if g.GalleryPath == "" {
			return fmt.Errorf("gallery %q has an empty gallery_path", g.Name)
		}
		// Downstream compares against paths the filesystem returns,
		// absolute, cleaned and native; "C:/pics" would never match on
		// Windows.
		if g.GalleryPath, err = filepath.Abs(g.GalleryPath); err != nil {
			return fmt.Errorf("gallery %q: %w", g.Name, err)
		}
	}
	if cfg.FindGallery(cfg.DefaultGallery) == nil {
		cfg.DefaultGallery = cfg.Galleries[0].Name
	}
	if cfg.Schedule.Time == "" {
		cfg.Schedule.Time = schedule.DefaultScheduleTime
	} else if err := schedule.ValidateScheduleTime(cfg.Schedule.Time); err != nil {
		logx.Warnf("config: %v; using %s", err, schedule.DefaultScheduleTime)
		cfg.Schedule.Time = schedule.DefaultScheduleTime
	}
	cfg.Schedule.Mode = cfg.Schedule.EffectiveMode()
	if cfg.Tagger.ExecutionProvider == "" {
		cfg.Tagger.ExecutionProvider = defaultExecutionProvider
	} else if !IsValidExecutionProvider(cfg.Tagger.ExecutionProvider) {
		logx.Warnf("config: tagger.execution_provider %q must be one of %v; using %s", cfg.Tagger.ExecutionProvider, ValidExecutionProviders, defaultExecutionProvider)
		cfg.Tagger.ExecutionProvider = defaultExecutionProvider
	}
	// The API divides by it, so zero would panic.
	if cfg.UI.PageSize <= 0 {
		cfg.UI.PageSize = gallery.DefaultPageSize
	} else if cfg.UI.PageSize > gallery.MaxPageSize {
		cfg.UI.PageSize = gallery.MaxPageSize
	}
	if cfg.UI.ThumbnailFit != "square" {
		cfg.UI.ThumbnailFit = gallery.DefaultThumbnailFit
	}
	if cfg.Relations.DefaultDistance < 0 || cfg.Relations.DefaultDistance > MaxPhashDistance {
		cfg.Relations.DefaultDistance = defaultRelationsDistance
	}
	if cfg.Tagger.PrepareParallel < 0 {
		logx.Warnf("config: tagger.prepare_parallel %d is negative; using 0", cfg.Tagger.PrepareParallel)
		cfg.Tagger.PrepareParallel = 0
	}
	if cfg.Tagger.Parallel < 1 {
		cfg.Tagger.Parallel = defaultTaggerParallel
	}
	if cfg.Tagger.IdleReleaseAfterMinutes < 0 {
		cfg.Tagger.IdleReleaseAfterMinutes = defaultIdleReleaseMinutes
	}
	if !isFraction(cfg.Tagger.Aggregation.MinHitFraction) {
		cfg.Tagger.Aggregation.MinHitFraction = defaultMinHitFraction
	}
	normalizeTaggerThresholds(cfg)
	dropInvalidPlugins(cfg)
	dropInvalidCORSOrigins(cfg)
	gallery.DropInvalidIgnorePatterns(&cfg.Gallery)
	dropInvalidScheduleGalleries(cfg)
	dropInvalidScheduleWorkers(cfg)
	dropInvalidPluginWorkers(cfg)
	for i := range cfg.Galleries {
		gallery.FillDerivedPaths(cfg.Paths, &cfg.Galleries[i].GalleryEntry)
	}
	return nil
}

// Written as a range test so NaN fails it too.
func isFraction(v float64) bool { return v >= 0 && v <= 1 }

func normalizeTaggerThresholds(cfg *Config) {
	for i := range cfg.Tagger.Taggers {
		t := &cfg.Tagger.Taggers[i]
		if !isFraction(t.ConfidenceThreshold) {
			logx.Warnf("config: tagger %q confidence_threshold %v is not between 0 and 1, using %v", t.Name, t.ConfidenceThreshold, DefaultConfidenceThreshold)
			t.ConfidenceThreshold = DefaultConfidenceThreshold
		}
		for cat, v := range t.CategoryThresholds {
			if !isFraction(v) {
				logx.Warnf("config: dropping tagger %q category_thresholds entry %q: %v is not between 0 and 1", t.Name, cat, v)
				delete(t.CategoryThresholds, cat)
			}
		}
	}
}

func dropInvalidScheduleGalleries(cfg *Config) {
	cfg.Schedule.Plugins = slices.DeleteFunc(cfg.Schedule.Plugins, func(action string) bool {
		bad := !schedule.PluginActionRe.MatchString(action)
		if bad {
			logx.Warnf("config: dropping schedule.plugins entry %q: not PLUGIN/SLOT", action)
		}
		return bad
	})
	for action := range cfg.Schedule.Galleries {
		if !slices.Contains(ScheduleActions, action) && !schedule.PluginActionRe.MatchString(action) {
			logx.Warnf("config: dropping schedule.galleries entry %q: not a schedule action", action)
			delete(cfg.Schedule.Galleries, action)
		}
	}
}

func knownWorker(cfg *Config, name string) bool {
	return name == LocalWorkerName || slices.ContainsFunc(cfg.Workers, func(w WorkerConfig) bool { return w.Name == name })
}

func dropInvalidPluginWorkers(cfg *Config) {
	for i := range cfg.Plugins {
		p := &cfg.Plugins[i]
		p.Workers = slices.DeleteFunc(p.Workers, func(name string) bool {
			known := knownWorker(cfg, name)
			if !known {
				logx.Warnf("config: dropping worker %q of plugin %q: no such worker", name, p.Name)
			}
			return !known
		})
	}
}

func dropInvalidScheduleWorkers(cfg *Config) {
	o := cfg.Schedule.AutotagOptions()
	kept := slices.DeleteFunc(slices.Clone(o.Workers), func(name string) bool {
		known := knownWorker(cfg, name)
		if !known {
			logx.Warnf("config: dropping schedule.autotag worker %q: no such worker", name)
		}
		return !known
	})
	if o.MaxImages < 0 {
		logx.Warnf("config: schedule.autotag max_images %d is negative; no limit", o.MaxImages)
	}
	o.Workers = kept
	cfg.Schedule.SetAutotagOptions(o)
}

// Browsers send an origin with no path and no trailing slash, so anything
// else could never match.
func dropInvalidCORSOrigins(cfg *Config) {
	for i, o := range cfg.Server.CORSOrigins {
		cfg.Server.CORSOrigins[i] = strings.TrimRight(strings.TrimSpace(o), "/")
	}
	cfg.Server.CORSOrigins = slices.DeleteFunc(cfg.Server.CORSOrigins, func(o string) bool {
		if o == "*" || isOrigin(o) {
			return false
		}
		logx.Warnf("config: dropping server.cors_origins entry %q - want a bare scheme://host[:port]", o)
		return true
	})
}

// Any scheme, so a browser extension's own origin qualifies.
func isOrigin(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme != "" && u.Host != "" &&
		u.Path == "" && u.RawQuery == "" && u.Fragment == "" && u.User == nil
}

func dropInvalidPlugins(cfg *Config) {
	cfg.Plugins = slices.DeleteFunc(cfg.Plugins, func(p PluginConfig) bool {
		if err := ValidatePluginName(p.Name); err != nil {
			logx.Warnf("config: dropping a [[plugin]] block: %v", err)
			return true
		}
		return false
	})
	for i := range cfg.Plugins {
		p := &cfg.Plugins[i]
		if p.Contract >= 2 {
			p.Buttons = nil
			if _, ok := p.Approved(); !ok {
				if p.Manifest != "" {
					logx.Warnf("config: the approval of plugin %q cannot be read: it has to be approved again", p.Name)
				}
				p.Manifest = ""
			}
			continue
		}
		p.Buttons = slices.DeleteFunc(p.Buttons, func(b plugin.Button) bool {
			if err := plugin.ValidateButton(b); err != nil {
				logx.Warnf("config: dropping a button on plugin %q: %v", p.Name, err)
				return true
			}
			return false
		})
	}
}

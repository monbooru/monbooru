package web

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/api"
	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/files"
	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	coreschedule "github.com/monbooru/monbooru/internal/core/schedule"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/schedule"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/session"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/plugin"
)

// Galleries shadows the layout's list with this page's rows. ProvidersOff is
// what the local worker last said cannot load there: the parent must not load
// ONNX Runtime on a page render, and a bad pick is refused at save time.
type settingsData struct {
	baseData
	Settings           shell.Settings
	Galleries          []galleryRow
	Config             *config.Config
	Taggers            []tagger.TaggerStatus
	TaggerRows         []taggerRow
	OtherModels        []otherModelRow
	ScheduleStatus     schedule.Status
	Schedule           scheduleTable
	Stats              statsData
	ExecutionProviders []struct{ Name, Label string }
	ProvidersOff       map[string]string
	Workers            workersData
	LocalRunning       bool
	InstallTargets     []installTarget
	CPUCount           int
	ScheduleModes      []scheduleModeRow
	PluginPairing      link.Panel
	PluginRows         []pluginRowView
	MLRegistry         string
	Flash              template.HTML
	BooruEndpoints     booruEndpointsView
	UploadFolder       webui.FolderPicker
	DataFree           int64
}

func (s *Server) settingsHandler(w http.ResponseWriter, r *http.Request) {
	// The page carries the Plugins section, whose table lists what the
	// notice announces.
	s.answer.Window.MarkSeen()
	base := s.base(r, "settings", "Settings - "+s.AppName())
	panel := s.pairViewData()
	panel.Notice = nil
	// The install dialog says to reload this page once the files are in.
	glance, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	tagger.CurrentPool().Glance(glance)
	cancel()
	catalog := tagger.LoadCatalog()
	s.reconcileTaggers()
	cfg := s.cfgSnapshot()
	taggers := tagger.DiscoverTaggers(cfg)
	taggerByName := map[string]tagger.TaggerStatus{}
	for _, t := range taggers {
		taggerByName[t.Name] = t
	}
	var supportedRows, unsupportedRows []taggerRow
	totalGalleries := len(s.galleries())
	workers := s.workersView()
	targets := s.installTargets(cfg, workers)
	lacks, commands := lackingTargets(targets)
	catalogNames := map[string]bool{}
	for _, e := range catalog {
		catalogNames[e.Name] = true
		row := taggerRow{}
		if t, installed := taggerByName[e.Name]; installed {
			row = s.installedTaggerRow(t, totalGalleries, &e)
		}
		row.Name = e.Name
		row.Supported = true
		row.Description = e.Description
		for _, f := range e.Files {
			row.Size += f.Size
		}
		row.Gated = e.Gated
		row.HostCommand = cmp.Or(commands[e.Name], e.Command)
		row.Lacking = strings.Join(lacks[e.Name], " ")
		row.AddTo = slices.ContainsFunc(row.DeleteLines, func(l deleteLine) bool { return !slices.Contains(lacks[e.Name], l.Worker) })
		if e.Command != "" {
			row.Files, row.TargetDir = e.Files, filepath.Join(s.modelPath(), e.Name)
		}
		supportedRows = append(supportedRows, row)
	}
	for _, t := range taggers {
		if catalogNames[t.Name] {
			continue
		}
		unsupportedRows = append(unsupportedRows, s.installedTaggerRow(t, totalGalleries, nil))
	}
	mlRegistry := s.monloaderRegistry()
	taggerRows := shownTaggers(append(supportedRows, unsupportedRows...), mlRegistry != "")
	unknown := r.URL.Query().Get("tagger")
	if slices.ContainsFunc(taggerRows, func(row taggerRow) bool { return row.Installed && row.Name == unknown }) {
		unknown = ""
	}
	var flash template.HTML
	if unknown != "" {
		flash = s.RenderHTML("tagger_unknown_flash", map[string]string{"Name": unknown, "Registry": mlRegistry})
	}
	s.RenderTemplate(w, "shell/settings", settingsData{
		baseData: base,
		Settings: s.SettingsPage(r,
			shell.Section{ID: "general", Title: "General", Template: "settings/general"},
			shell.Section{ID: "galleries", Title: "Galleries", Template: "settings/galleries"},
			shell.Section{ID: "plugins", Title: "Plugins", CountID: "settings-pair-count", Count: len(panel.Requests.Rows), Template: "settings/plugins"},
			shell.Section{ID: "workers", Title: "Workers", CountID: "settings-worker-count", Count: len(workers.Pending), Template: "settings/workers"},
			shell.Section{ID: "tagger", Title: "Models", Template: "settings/tagger"},
			shell.Section{ID: "relations", Title: "Relations", Template: "settings/relations"},
			shell.Section{ID: "auth", Title: "Authentication", Template: shell.AuthTemplate},
			shell.Section{ID: "maintenance", Title: "Maintenance", Template: "settings/maintenance"},
			shell.Section{ID: "schedule", Title: "Schedule", Template: "settings/schedule"},
			shell.Section{ID: "stats", Title: "Stats", Template: "settings/stats"},
		),
		Galleries:          s.galleryRowsWithSnapshot(s.activeGallery(), base.VisibleCount, base.TagCount),
		Config:             cfg,
		Taggers:            taggers,
		TaggerRows:         taggerRows,
		OtherModels:        s.otherModelRows(),
		ScheduleStatus:     s.schedSteps.Status(),
		Schedule:           s.scheduleTable(cfg, taggers),
		Stats:              s.gatherStats(),
		DataFree:           dataFree(cfg.Paths.DataPath),
		ExecutionProviders: config.ExecutionProviders,
		ProvidersOff:       localProvidersOff(),
		Workers:            workers,
		LocalRunning:       s.local.running(),
		InstallTargets:     targets,
		CPUCount:           runtime.NumCPU(),
		ScheduleModes:      scheduleModeRows(),
		PluginPairing:      panel,
		PluginRows:         s.pluginRows(),
		MLRegistry:         mlRegistry,
		Flash:              flash,
		BooruEndpoints:     s.booruEndpoints(r),
		UploadFolder:       s.folderPicker("default-upload").WithValue(cfg.Gallery.DefaultUploadFolder),
	})
}

// localProvidersOff is nil until the local worker answers, and from a
// worker too old to say.
func localProvidersOff() map[string]string {
	for _, v := range tagger.CurrentPool().Workers() {
		if v.Local {
			return v.Info.ProvidersOff
		}
	}
	return nil
}

func shownTaggers(rows []taggerRow, fromRegistry bool) []taggerRow {
	if !fromRegistry {
		return rows
	}
	return slices.DeleteFunc(rows, func(r taggerRow) bool { return !r.Installed })
}

func (s *Server) settingsSchedulePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	timeVal := cmp.Or(strings.TrimSpace(r.FormValue("time")), "01:00")
	if err := coreschedule.ValidateScheduleTime(timeVal); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	if !coreschedule.IsValidScheduleMode(mode) {
		mode = coreschedule.ScheduleAtTime
	}
	autotag, refusal := scheduleAutotagForm(r)
	if refusal != "" {
		shell.WriteInlineFlash(w, "err", refusal)
		return
	}
	if err := s.WithConfig(func(c *config.Config) error {
		c.Schedule.Time = timeVal
		c.Schedule.Mode = mode
		c.Schedule.SyncGallery = r.FormValue("sync_gallery") == "on"
		c.Schedule.RemoveOrphans = r.FormValue("remove_orphans") == "on"
		c.Schedule.RunAutoTaggers = r.FormValue("run_auto_taggers") == "on"
		c.Schedule.FindRelationPairs = r.FormValue("find_relation_pairs") == "on"
		// Drawn only while monloader is paired; a box never on the page was
		// not unticked.
		if r.FormValue("lookup_switches") != "" {
			c.Schedule.LookupPTR = r.FormValue("lookup_ptr") == "on"
			c.Schedule.LookupBooru = r.FormValue("lookup_booru") == "on"
		}
		c.Schedule.Plugins = schedulePluginsForm(r, c.Schedule.Plugins, s.peers.Declared(c, plugin.SlotSchedule))
		c.Schedule.Galleries = scheduleGalleriesForm(r, c.Schedule.Galleries, c.Entries(), s.peers.Declared(c, plugin.SlotSchedule))
		autotag(c)
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	s.sched.RequestReload()
	logx.Infof("settings: schedule updated (time=%s mode=%s)", timeVal, mode)
	shell.WriteInlineFlash(w, "ok", "Saved.")
	s.RenderTemplate(w, "partials/schedule_status.html", map[string]any{
		"Status": s.schedSteps.Status(),
		"OOB":    true,
	})
}

// Only the columns the table drew are read: a box never on the page was
// not unticked.
func scheduleGalleriesForm(r *http.Request, lists map[string][]string, galleries []coregallery.GalleryEntry, steps []plugins.Declared) map[string][]string {
	out := maps.Clone(lists)
	names := galleryNames(galleries)
	for _, action := range r.Form["scope_action"] {
		step := slices.ContainsFunc(steps, func(d plugins.Declared) bool { return d.Action() == action })
		if !step && !slices.Contains(config.ScheduleActions, action) {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		if r.FormValue("every_"+action) == "on" {
			delete(out, action)
			continue
		}
		picked := []string{}
		for _, name := range names {
			if slices.Contains(r.Form["on_"+action], name) {
				picked = append(picked, name)
			}
		}
		out[action] = picked
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// schedulePluginsForm keeps the ticks of the steps the page did not draw.
func schedulePluginsForm(r *http.Request, ticked []string, steps []plugins.Declared) []string {
	out := slices.Clone(ticked)
	for _, d := range steps {
		action := d.Action()
		if !slices.Contains(r.Form["plugin_step"], action) {
			continue
		}
		out = slices.DeleteFunc(out, func(a string) bool { return a == action })
		if r.FormValue(action) == "on" {
			out = append(out, action)
		}
	}
	slices.Sort(out)
	return out
}

func scheduleSteps(steps []plugins.Declared) []plugins.Declared {
	out := slices.Clone(steps)
	slices.SortFunc(out, func(a, b plugins.Declared) int { return strings.Compare(a.Action(), b.Action()) })
	return out
}

type scheduleAutotag struct {
	Show        bool
	ShowTaggers bool
	EveryTagger bool
	Taggers     []scheduleChoice
	ShowWorkers bool
	AnyWorker   bool
	OnDemand    bool
	Workers     []scheduleChoice
	MaxImages   int
}

type scheduleChoice struct {
	Name string
	Hint string
	On   bool
}

// Each group shows once there are two to choose from or a worker is on
// demand, or while a list is set, which would otherwise narrow the run unseen.
func scheduleAutotagView(cfg *config.Config, taggers []tagger.TaggerStatus, workers []tagger.WorkerView) scheduleAutotag {
	o := cfg.Schedule.AutotagOptions()
	v := scheduleAutotag{EveryTagger: len(o.Taggers) == 0, AnyWorker: len(o.Workers) == 0, MaxImages: o.MaxImages}
	for _, t := range taggers {
		if t.Enabled {
			v.Taggers = append(v.Taggers, scheduleChoice{Name: t.Name, On: slices.Contains(o.Taggers, t.Name)})
		}
	}
	v.Workers = workerChoices(workers, o.Workers)
	v.ShowTaggers = len(v.Taggers) > 1 || !v.EveryTagger
	v.OnDemand = slices.ContainsFunc(workers, func(w tagger.WorkerView) bool { return w.OnDemand })
	v.ShowWorkers = len(v.Workers) > 1 || !v.AnyWorker || v.OnDemand
	v.Show = len(v.Taggers) > 0
	return v
}

func workerChoices(workers []tagger.WorkerView, on []string) []scheduleChoice {
	var out []scheduleChoice
	for _, w := range workers {
		hint := fmt.Sprintf("%d at once", max(1, w.Info.Slots))
		if w.Info.Provider != "" {
			hint = config.ExecutionProviderLabel(w.Info.Provider) + ", " + hint
		}
		switch {
		case w.Local:
			hint += ", this machine"
		case w.OnDemand:
			hint += ", on demand"
		case w.Paused:
			hint += ", paused"
		case !w.Up:
			hint += ", offline"
		}
		out = append(out, scheduleChoice{Name: w.Name, Hint: hint, On: slices.Contains(on, w.Name)})
	}
	return out
}

// scheduleAutotagForm reads the auto-tag block and returns the write to
// apply, or why the form is refused; a group the page did not draw keeps
// its list.
func scheduleAutotagForm(r *http.Request) (func(*config.Config), string) {
	if r.FormValue("autotag_opts") == "" {
		return func(*config.Config) {}, ""
	}
	on := r.FormValue("run_auto_taggers") == "on"
	taggersDrawn, workersDrawn := r.FormValue("autotag_taggers_drawn") != "", r.FormValue("autotag_workers_drawn") != ""
	everyTagger := r.FormValue("every_autotag_taggers") == "on"
	anyWorker := r.FormValue("autotag_worker_mode") != "named"
	pickedTaggers, pickedWorkers := r.Form["on_autotag_taggers"], r.Form["autotag_worker"]
	if on && taggersDrawn && !everyTagger && len(pickedTaggers) == 0 {
		return nil, "Tick a tagger."
	}
	if on && workersDrawn && !anyWorker && len(pickedWorkers) == 0 {
		return nil, "Tick a worker."
	}
	maxImages := 0
	if v := strings.TrimSpace(r.FormValue("autotag_max_images")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return nil, "The image limit must be a number above 0, or empty."
		}
		maxImages = n
	}
	return func(c *config.Config) {
		o := c.Schedule.AutotagOptions()
		o.MaxImages = maxImages
		switch {
		case !taggersDrawn:
		case everyTagger:
			o.Taggers = nil
		case len(pickedTaggers) > 0:
			o.Taggers = slices.Clone(pickedTaggers)
		}
		switch {
		case !workersDrawn:
		case anyWorker:
			o.Workers = nil
		case len(pickedWorkers) > 0:
			o.Workers = slices.DeleteFunc(slices.Clone(pickedWorkers), func(name string) bool {
				return name != config.LocalWorkerName && peer.FindWorker(c, name) == nil
			})
		}
		c.Schedule.SetAutotagOptions(o)
	}, ""
}

type scheduleTable struct {
	Galleries []string
	Rows      []scheduleRow
	Autotag   scheduleAutotag
	Lookups   bool
	OOB       bool
}

func (v scheduleTable) Span() int {
	if len(v.Galleries) == 0 {
		return 1
	}
	return len(v.Galleries) + 2
}

type scheduleRow struct {
	Action     string
	Label      string
	Accent     string
	Plugin     string
	Hint       string
	Why        string
	On         bool
	Every      bool // no list: every gallery, including ones added later
	Picked     map[string]bool
	Idle       map[string]bool
	PluginStep bool
	Options    bool
}

func (s *Server) renderScheduleOOB(w http.ResponseWriter) {
	cfg := s.cfgSnapshot()
	v := s.scheduleTable(cfg, tagger.DiscoverTaggers(cfg))
	v.OOB = true
	s.RenderTemplate(w, "schedule_table", v)
	s.RenderTemplate(w, "partials/schedule_status.html", map[string]any{"Status": s.schedSteps.Status(), "OOB": true})
}

const unsourcedOnly = "unsourced images only"

func (s *Server) scheduleTable(cfg *config.Config, taggers []tagger.TaggerStatus) scheduleTable {
	sched := cfg.Schedule
	v := scheduleTable{
		Autotag: scheduleAutotagView(cfg, taggers, tagger.CurrentPool().Workers()),
		Lookups: s.pairedWith(monloader.App),
	}
	rows := []scheduleRow{
		{Action: coreschedule.ActionSyncGallery, Label: "Sync gallery"},
		{Action: coreschedule.ActionRemoveOrphans, Label: "Remove orphaned thumbnails"},
		{Action: config.ActionRunAutoTaggers, Label: "Run enabled taggers", Accent: "tagger-accent", Options: v.Autotag.Show},
		{Action: coreschedule.ActionFindRelationPairs, Label: "Find relation pairs"},
	}
	if v.Lookups {
		ptr, booru := scheduleRow{Action: config.ActionLookupPTR, Label: "Look up in the Public Tag Repository", Accent: "peer-accent", Hint: unsourcedOnly},
			scheduleRow{Action: config.ActionLookupBooru, Label: "Look up on online boorus", Accent: "peer-accent", Hint: unsourcedOnly}
		ml := s.ml.Status()
		switch {
		case s.ml.Paused() || !s.ml.Usable():
			conn := ml.Conn
			if s.ml.Paused() {
				conn = link.ConnPaused
			}
			ptr.Why = monloaderOffReason(conn)
			booru.Why = ptr.Why
		case ml.PTRSyncing:
			ptr.Hint += "; monloader's PTR index is still syncing"
		case !ml.PTR:
			ptr.Hint += "; the PTR index is off on monloader"
		}
		rows = append(rows, ptr, booru)
	}
	for _, d := range scheduleSteps(s.peers.Declared(cfg, plugin.SlotSchedule)) {
		row := scheduleRow{Action: d.Action(), Label: d.Slot.Label, Accent: "plugin-accent", Plugin: d.Plugin.Name, PluginStep: true}
		if d.Why != "" {
			row.Why = d.Plugin.Name + " is " + d.Why
		}
		rows = append(rows, row)
	}
	names := galleryNames(cfg.Entries())
	// Shown with one gallery too while a list is set, or that list would
	// restrict it unseen.
	if len(names) > 1 || len(sched.Galleries) > 0 {
		v.Galleries = names
	}
	for _, row := range rows {
		list, listed := sched.Galleries[row.Action]
		row.On, row.Every = sched.Enabled(row.Action), !listed
		row.Picked, row.Idle = map[string]bool{}, map[string]bool{}
		for _, name := range v.Galleries {
			row.Picked[name] = slices.Contains(list, name)
			if row.Action == config.ActionRunAutoTaggers {
				row.Idle[name] = !slices.ContainsFunc(taggers, func(t tagger.TaggerStatus) bool {
					return t.Enabled && t.Available && t.AppliesToGallery(name)
				})
			}
		}
		v.Rows = append(v.Rows, row)
	}
	return v
}

func galleryNames(galleries []coregallery.GalleryEntry) []string {
	names := make([]string, len(galleries))
	for i, g := range galleries {
		names[i] = g.Name
	}
	slices.Sort(names)
	return names
}

// Not gated on the desktop profile: a container operator wants to test
// the schedule too.
func (s *Server) settingsScheduleRunPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	if s.jobs.IsRunning() {
		shell.WriteInlineFlash(w, "err", "A job is already running.")
		return
	}
	go s.sched.RunNow()
	shell.WriteInlineFlash(w, "ok", "Started.")
}

type scheduleModeRow struct {
	Name  string
	Label string
}

func scheduleModeRows() []scheduleModeRow {
	return []scheduleModeRow{
		{coreschedule.ScheduleAtTime, "Every day at this time"},
		{coreschedule.ScheduleAtTimeCatchup, "Every day at this time, and later if that run was missed"},
		{coreschedule.ScheduleOnStart, "At startup only, at most once a day"},
		{coreschedule.ScheduleOff, "Never"},
	}
}

func (s *Server) settingsGeneralPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	uploadFolder := strings.TrimSpace(r.FormValue("default_upload_folder"))
	folderTmpl, err := files.ParseNameTemplate(uploadFolder, files.ScopeUploadFolder)
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	// A tokened folder resolves per image, so only a literal one can be
	// checked here.
	if !folderTmpl.HasTokens() {
		if _, err := s.boundary().ResolveSubdir(uploadFolder); err != nil {
			shell.WriteInlineFlash(w, "err", err.Error())
			return
		}
	}
	uploadName := strings.TrimSpace(r.FormValue("default_upload_name"))
	if _, err := files.ParseNameTemplate(uploadName, files.ScopeUploadName); err != nil {
		shell.WriteInlineFlash(w, "err", err.Error())
		return
	}
	var autoMeta bool
	if err := s.WithConfig(func(c *config.Config) error {
		if c.EnvPinned("gallery.watch_enabled") == "" {
			c.Gallery.WatchEnabled = r.FormValue("watch_enabled") == "on"
		}
		if n, err := strconv.Atoi(r.FormValue("max_file_size_mb")); err == nil && n >= 0 && c.EnvPinned("gallery.max_file_size_mb") == "" {
			c.Gallery.MaxFileSizeMB = n
		}
		c.Gallery.DefaultUploadFolder = uploadFolder
		c.Gallery.DefaultUploadName = uploadName
		c.Gallery.RenameOnIngest = r.FormValue("rename_on_ingest") == "on"
		if c.EnvPinned("gallery.auto_meta_tags") == "" {
			c.Gallery.AutoMetaTags = r.FormValue("auto_meta_tags") == "on"
		}
		if n, err := strconv.Atoi(r.FormValue("page_size")); err == nil && n > 0 {
			c.UI.PageSize = min(n, coregallery.MaxPageSize)
		}
		if fit := r.FormValue("thumbnail_fit"); fit == "square" || fit == "natural" {
			c.UI.ThumbnailFit = fit
		}
		autoMeta = c.Gallery.AutoMetaTags
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	gallery.MetaTagsEnabled.Store(autoMeta)
	logx.Infof("settings: general updated")
	shell.WriteInlineFlash(w, "ok", "Saved.")
}

func (s *Server) settingsIgnorePost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	ignore, err := coregallery.NormalizeIgnore(strings.Split(r.FormValue("ignore"), "\n"))
	if err != nil {
		shell.WriteInlineFlash(w, "err", err.Error()+".")
		return
	}
	uploadFolder := s.cfgSnapshot().Gallery.DefaultUploadFolder
	if tmpl, err := files.ParseNameTemplate(uploadFolder, files.ScopeUploadFolder); err == nil && !tmpl.HasTokens() {
		if _, err := s.set.Draw(ignore)[s.activeGallery()].ResolveSubdir(uploadFolder); err != nil {
			shell.WriteInlineFlash(w, "err", "Received files go to a folder this list leaves out: "+err.Error()+".")
			return
		}
	}
	var changed bool
	if err := s.WithConfig(func(c *config.Config) error {
		changed = !slices.Equal(c.Gallery.Ignore, ignore)
		c.Gallery.Ignore = ignore
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	msg := "Saved."
	if changed {
		s.set.Redraw()
		if n := s.set.LeftOutBy(ignore); n > 0 {
			msg = fmt.Sprintf("Saved. The next sync leaves out %d indexed %s. Their tags are kept.",
				n, webui.Plural(n, "image", "images"))
		}
	}
	logx.Infof("settings: ignore list updated")
	shell.WriteInlineFlash(w, "ok", msg)
	s.RenderTemplate(w, "partials/ignore_list.html", map[string]any{"Ignore": ignore, "OOB": true})
}

func (s *Server) settingsMonloaderPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	webURL := strings.TrimSpace(r.FormValue("monloader_url"))
	apiURL := strings.TrimSpace(r.FormValue("api_url"))
	if !httpURLOrBlank(webURL) || !httpURLOrBlank(apiURL) {
		shell.WriteInlineFlash(w, "err", "The monloader addresses must be http(s) URLs. Nothing was saved.")
		return
	}
	drawn, allow := r.FormValue("install_drawn") != "", r.FormValue("allow_install") == "on"
	if drawn && allow && !s.pairedWith(monloader.App) {
		shell.WriteInlineFlash(w, "err", "monloader is not paired.")
		return
	}
	if err := s.WithConfig(func(c *config.Config) error {
		if c.EnvPinned("server.monloader_url") == "" {
			c.Server.MonloaderURL = webURL
		}
		if c.EnvPinned("monloader.api_url") == "" {
			c.Monloader.APIURL = apiURL
		}
		if drawn {
			c.Monloader.AllowInstall = allow
		}
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: monloader link updated")
	if drawn {
		logx.Infof("plugins: monloader installs %s from %s", map[bool]string{true: "allowed", false: "refused"}[allow], session.ClientIP(r))
	}
	shell.WriteInlineFlash(w, "ok", "Saved.")
	s.renderPluginRows(w, r, true)
}

func httpURLOrBlank(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

var tokenRevoked = map[string]string{api.BooruClass: "Danbooru compatible endpoint removed."}

// revokePeerToken answers the revoke of a token a pairing holds.
func (s *Server) revokePeerToken(w http.ResponseWriter, r *http.Request, id string) bool {
	if app := s.TokenPeer(id); app != "" {
		own := s.ownsToken(app)
		saveErr, notifyErr := s.removePeerPairing(r, app)
		if saveErr != nil {
			shell.WriteInlineFlash(w, "err", "Could not save: "+saveErr.Error())
			return true
		}
		logx.Infof("settings: API token %s revoked from %s", id, session.ClientIP(r))
		name, worker := peer.WorkerLabel(app)
		if !worker {
			name = app
		} else {
			shell.SetSettingsChanged(w, "", "tagger", "schedule-table", "tagger-workers")
		}
		switch {
		case own:
			shell.WriteInlineFlash(w, "ok", "Token revoked, "+name+" is off.")
		case notifyErr == nil:
			shell.WriteInlineFlash(w, "ok", "Token revoked, "+name+" pairing removed.")
		case worker:
			shell.WriteInlineFlash(w, "warn", "Revoked here, but could not reach "+name+": it offers itself again at its next start.")
		default:
			shell.WriteInlineFlash(w, "warn", "Revoked here, but could not reach "+name+" - remove the pairing there too.")
		}
		s.RenderAuthTokensOOB(w, r)
		s.renderPluginRows(w, r, true)
		return true
	}
	return false
}

// A dev build reports the last release's version, so one that serves its sets'
// tagger rules counts too.
func (s *Server) monloaderHasRegistry() bool {
	if !s.pairedWith(monloader.App) {
		return false
	}
	return versionAtLeast(s.ml.Status().Version, 2, 0) || s.taggerSetsAnswered()
}

func (s *Server) monloaderPages() string {
	if !s.ml.Usable() {
		return ""
	}
	web := s.monloaderWebBase()
	if web == "" {
		s.cfgMu.RLock()
		if t := s.cfg.Auth.Tokens.Paired(monloader.App); t != nil {
			web = strings.TrimRight(t.PeerURL, "/")
		}
		s.cfgMu.RUnlock()
	}
	if web == "" || !s.monloaderHasRegistry() {
		return ""
	}
	return web
}

func (s *Server) monloaderShare() string {
	if web := s.monloaderPages(); web != "" {
		return web + "/rules/share?from=monbooru"
	}
	return ""
}

func (s *Server) monloaderRegistry() string {
	if web := s.monloaderPages(); web != "" {
		return web + "/registry"
	}
	return ""
}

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
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/monloader"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/registry"
	"github.com/monbooru/monbooru/internal/schedule"
	"github.com/monbooru/monbooru/internal/shared/apitoken"
	"github.com/monbooru/monbooru/internal/shared/desktop"
	"github.com/monbooru/monbooru/internal/shared/logx"
	"github.com/monbooru/monbooru/internal/shared/plugin"
	"github.com/monbooru/monbooru/internal/shared/session"
	"github.com/monbooru/monbooru/internal/shared/webui"
	"github.com/monbooru/monbooru/internal/tagger"
	"golang.org/x/crypto/bcrypt"
)

// Galleries shadows the layout's list with the rows this page's table renders.
// ExecutionProviders is not probed: the parent must not load ONNX Runtime on
// a page render, so ProvidersOff is what the local worker last said cannot
// load there, and a bad pick is refused at save time.
type settingsData struct {
	baseData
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
	TaggerProvider     string
	InstallTargets     []installTarget
	CPUCount           int
	ScheduleModes      []scheduleModeRow
	PluginPairing      map[string]any
	PluginRows         []pluginRowView
	Themes             webui.ThemeCluster
	DesktopProfile     bool
	DesktopFolders     []string
	Desktop            desktop.Integration
	DesktopPower       webui.DesktopPower
	// MLRegistry is monloader's Registry tab, when monloaderPages allows it.
	MLRegistry       string
	Flash            template.HTML
	BooruEndpoints   booruEndpointsView
	Tokens           apitoken.List
	TokenRevokeNotes map[string]string
	UploadFolder     webui.FolderPicker
	DataFree         int64
}

func (s *Server) settingsHandler(w http.ResponseWriter, r *http.Request) {
	// The page carries the Plugins section, whose table lists what the
	// notice announces.
	s.win.markSeen()
	base := s.base(r, "settings", "Settings - "+s.booruName())
	panel := s.pairViewData()
	delete(panel, "Notice")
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
	taggerRows := pickedTaggers(append(supportedRows, unsupportedRows...), registry.Picks(registry.FS, "taggers"), mlRegistry != "")
	unknown := r.URL.Query().Get("tagger")
	if slices.ContainsFunc(taggerRows, func(row taggerRow) bool { return row.Installed && row.Name == unknown }) {
		unknown = ""
	}
	var flash template.HTML
	if unknown != "" {
		flash = s.renderHTML("tagger_unknown_flash", map[string]string{"Name": unknown, "Registry": mlRegistry})
	}
	s.renderTemplate(w, "settings.html", settingsData{
		baseData:           base,
		Galleries:          s.galleryRowsWithSnapshot(s.activeGallery(), base.VisibleCount, base.TagCount),
		Config:             cfg,
		Taggers:            taggers,
		TaggerRows:         taggerRows,
		OtherModels:        s.otherModelRows(),
		ScheduleStatus:     s.sched.Status(),
		Schedule:           s.scheduleTable(cfg, taggers),
		Stats:              s.gatherStats(),
		DataFree:           dataFree(cfg.Paths.DataPath),
		ExecutionProviders: config.ExecutionProviders,
		ProvidersOff:       localProvidersOff(),
		Workers:            workers,
		LocalRunning:       s.local.running(),
		TaggerProvider:     s.taggerProvider(cfg),
		InstallTargets:     targets,
		CPUCount:           runtime.NumCPU(),
		ScheduleModes:      scheduleModeRows(),
		PluginPairing:      panel,
		PluginRows:         s.pluginRows(),
		Themes:             s.themes.Cluster(),
		DesktopProfile:     s.desktopLocal(r),
		DesktopFolders:     s.availableFolders(),
		Desktop:            s.desktopIntegration(),
		DesktopPower:       s.desktopPower(r),
		MLRegistry:         mlRegistry,
		Flash:              flash,
		BooruEndpoints:     s.booruEndpoints(r),
		Tokens:             shownTokens(cfg.Auth.Tokens),
		TokenRevokeNotes:   tokenRevokeNotes(),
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

// pickedTaggers marks the taggers the registry recommends. With monloader's
// Registry to add one from, the rows are the installed taggers, then the
// recommended ones not installed; without it every row stays, the
// recommended first.
func pickedTaggers(rows []taggerRow, picks []string, fromRegistry bool) []taggerRow {
	var first, rest []taggerRow
	for _, r := range rows {
		r.Recommended = slices.Contains(picks, r.Name)
		switch {
		case fromRegistry && r.Installed:
			first = append(first, r)
		case fromRegistry && r.Recommended:
			rest = append(rest, r)
		case fromRegistry:
		case r.Recommended:
			first = append(first, r)
		default:
			rest = append(rest, r)
		}
	}
	return append(first, rest...)
}

func (s *Server) settingsSchedulePost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	timeVal := cmp.Or(strings.TrimSpace(r.FormValue("time")), "01:00")
	if err := config.ValidateScheduleTime(timeVal); err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	if !config.IsValidScheduleMode(mode) {
		mode = config.ScheduleAtTime
	}
	autotag, refusal := scheduleAutotagForm(r)
	if refusal != "" {
		writeInlineFlash(w, "err", refusal)
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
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
		c.Schedule.Galleries = scheduleGalleriesForm(r, c.Schedule.Galleries, c.Galleries, s.peers.Declared(c, plugin.SlotSchedule))
		autotag(c)
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	s.sched.RequestReload()
	logx.Infof("settings: schedule updated (time=%s mode=%s)", timeVal, mode)
	writeInlineFlash(w, "ok", "Saved.")
	s.renderTemplate(w, "partials/schedule_status.html", map[string]any{
		"Status": s.sched.Status(),
		"OOB":    true,
	})
}

// Only the columns the table drew are read: a box never on the page was
// not unticked.
func scheduleGalleriesForm(r *http.Request, lists map[string][]string, galleries []config.Gallery, steps []plugins.Declared) map[string][]string {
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

type scheduleStep struct {
	plugins.Declared
	On bool
}

func scheduleSteps(sched config.ScheduleConfig, steps []plugins.Declared) []scheduleStep {
	out := make([]scheduleStep, len(steps))
	for i, d := range steps {
		out[i] = scheduleStep{Declared: d, On: sched.Enabled(d.Action())}
	}
	slices.SortFunc(out, func(a, b scheduleStep) int { return strings.Compare(a.Action(), b.Action()) })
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

// scheduleTable is the Schedule's steps in run order, a row each, with a
// column per gallery while there is more than one or a list is set.
type scheduleTable struct {
	Galleries []string
	Rows      []scheduleRow
	Autotag   scheduleAutotag
	// Lookups is monloader paired: its two steps are drawn.
	Lookups bool
	// Steps are the plugins', which come and go with them while the page is
	// open.
	Steps []scheduleStep
	OOB   bool
}

func (v scheduleTable) Span() int {
	if len(v.Galleries) == 0 {
		return 1
	}
	return len(v.Galleries) + 2
}

type scheduleRow struct {
	Action string
	Label  string
	Accent string
	Plugin string
	Hint   string
	// Why is what keeps the step from running now, on its label.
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
	s.renderTemplate(w, "schedule_table", v)
	s.renderTemplate(w, "partials/schedule_status.html", map[string]any{"Status": s.sched.Status(), "OOB": true})
}

const unsourcedOnly = "unsourced images only"

func (s *Server) scheduleTable(cfg *config.Config, taggers []tagger.TaggerStatus) scheduleTable {
	sched := cfg.Schedule
	v := scheduleTable{
		Autotag: scheduleAutotagView(cfg, taggers, tagger.CurrentPool().Workers()),
		Lookups: s.pairedWith(monloader.App),
		Steps:   scheduleSteps(sched, s.peers.Declared(cfg, plugin.SlotSchedule)),
	}
	rows := []scheduleRow{
		{Action: config.ActionSyncGallery, Label: "Sync gallery"},
		{Action: config.ActionRemoveOrphans, Label: "Remove orphaned thumbnails"},
		{Action: config.ActionRunAutoTaggers, Label: "Run enabled auto-taggers", Accent: "tagger-accent", Options: v.Autotag.Show},
		{Action: config.ActionFindRelationPairs, Label: "Find relation pairs"},
	}
	if v.Lookups {
		ptr, booru := scheduleRow{Action: config.ActionLookupPTR, Label: "Look up in the Public Tag Repository", Accent: "peer-accent", Hint: unsourcedOnly},
			scheduleRow{Action: config.ActionLookupBooru, Label: "Look up on online boorus", Accent: "peer-accent", Hint: unsourcedOnly}
		ml := s.ml.Status()
		switch {
		case s.ml.Paused() || !s.ml.Usable():
			conn := ml.Conn
			if s.ml.Paused() {
				conn = peer.ConnPaused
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
	for _, d := range v.Steps {
		row := scheduleRow{Action: d.Action(), Label: d.Slot.Label, Accent: "plugin-accent", Plugin: d.Plugin.Name, PluginStep: true}
		if d.Why != "" {
			row.Why = d.Plugin.Name + " is " + d.Why
		}
		rows = append(rows, row)
	}
	names := galleryNames(cfg.Galleries)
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

func galleryNames(galleries []config.Gallery) []string {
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
	if !parseFormOK(w, r) {
		return
	}
	if s.jobs.IsRunning() {
		writeInlineFlash(w, "err", "A job is already running.")
		return
	}
	go s.sched.RunNow()
	writeInlineFlash(w, "ok", "Started.")
}

type scheduleModeRow struct {
	Name  string
	Label string
}

func scheduleModeRows() []scheduleModeRow {
	return []scheduleModeRow{
		{config.ScheduleAtTime, "Every day at this time"},
		{config.ScheduleAtTimeCatchup, "Every day at this time, and later if that run was missed"},
		{config.ScheduleOnStart, "At startup only, at most once a day"},
		{config.ScheduleOff, "Never"},
	}
}

func (s *Server) settingsGeneralPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	uploadFolder := strings.TrimSpace(r.FormValue("default_upload_folder"))
	folderTmpl, err := gallery.ParseNameTemplate(uploadFolder, gallery.ScopeUploadFolder)
	if err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	// A tokened folder resolves per image, so only a literal one can be
	// checked here.
	if !folderTmpl.HasTokens() {
		if _, err := s.boundary().ResolveSubdir(uploadFolder); err != nil {
			writeInlineFlash(w, "err", err.Error())
			return
		}
	}
	uploadName := strings.TrimSpace(r.FormValue("default_upload_name"))
	if _, err := gallery.ParseNameTemplate(uploadName, gallery.ScopeUploadName); err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	var autoMeta bool
	if err := s.withConfig(func(c *config.Config) error {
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
			c.UI.PageSize = min(n, config.MaxPageSize)
		}
		if fit := r.FormValue("thumbnail_fit"); fit == "square" || fit == "natural" {
			c.UI.ThumbnailFit = fit
		}
		autoMeta = c.Gallery.AutoMetaTags
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	gallery.MetaTagsEnabled.Store(autoMeta)
	logx.Infof("settings: general updated")
	writeInlineFlash(w, "ok", "Saved.")
}

func (s *Server) settingsIgnorePost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	ignore, err := config.NormalizeIgnore(strings.Split(r.FormValue("ignore"), "\n"))
	if err != nil {
		writeInlineFlash(w, "err", err.Error()+".")
		return
	}
	uploadFolder := s.cfgSnapshot().Gallery.DefaultUploadFolder
	if tmpl, err := gallery.ParseNameTemplate(uploadFolder, gallery.ScopeUploadFolder); err == nil && !tmpl.HasTokens() {
		if _, err := s.set.Draw(ignore)[s.activeGallery()].ResolveSubdir(uploadFolder); err != nil {
			writeInlineFlash(w, "err", "Received files go to a folder this list leaves out: "+err.Error()+".")
			return
		}
	}
	var changed bool
	if err := s.withConfig(func(c *config.Config) error {
		changed = !slices.Equal(c.Gallery.Ignore, ignore)
		c.Gallery.Ignore = ignore
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	msg := "Saved."
	if changed {
		s.set.Redraw()
		if n := s.set.LeftOutBy(ignore); n > 0 {
			msg = fmt.Sprintf("Saved. The next sync leaves out %d indexed %s. Their tags are kept.",
				n, models.Plural(n, "image", "images"))
		}
	}
	logx.Infof("settings: ignore list updated")
	writeInlineFlash(w, "ok", msg)
	s.renderTemplate(w, "partials/ignore_list.html", map[string]any{"Ignore": ignore, "OOB": true})
}

func (s *Server) settingsMonloaderPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	webURL := strings.TrimSpace(r.FormValue("monloader_url"))
	apiURL := strings.TrimSpace(r.FormValue("api_url"))
	if !httpURLOrBlank(webURL) || !httpURLOrBlank(apiURL) {
		writeInlineFlash(w, "err", "The monloader addresses must be http(s) URLs. Nothing was saved.")
		return
	}
	drawn, allow := r.FormValue("install_drawn") != "", r.FormValue("allow_install") == "on"
	if drawn && allow && !s.pairedWith(monloader.App) {
		writeInlineFlash(w, "err", "monloader is not paired.")
		return
	}
	if err := s.withConfig(func(c *config.Config) error {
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
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: monloader link updated")
	if drawn {
		logx.Infof("plugins: monloader installs %s from %s", map[bool]string{true: "allowed", false: "refused"}[allow], session.ClientIP(r))
	}
	writeInlineFlash(w, "ok", "Saved.")
	s.renderPluginRows(w, r, true)
}

func httpURLOrBlank(s string) bool {
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (s *Server) settingsPasswordPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	if v := s.passwordPinned(); v != "" {
		writeInlineFlash(w, "err", "The password is set by "+v+" in the environment.")
		return
	}
	currentPass := r.FormValue("current_password")
	newPass := r.FormValue("new_password")
	if newPass == "" {
		writeInlineFlash(w, "err", "New password required.")
		return
	}
	if current := s.passwordHash(); current != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(current), []byte(currentPass)); err != nil {
			writeInlineFlash(w, "err", "Current password is incorrect.")
			return
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPass), bcrypt.DefaultCost)
	if err != nil {
		writeInlineFlash(w, "err", "Error hashing password.")
		return
	}
	wasOn := s.authEnabled()
	if err := s.withConfig(func(c *config.Config) error {
		c.Auth.PasswordHash = string(hash)
		c.Auth.EnablePassword = true
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: password updated from %s", session.ClientIP(r))
	if !wasOn {
		// The page's CSRF token is the anon one, so it reloads onto the new session.
		sessID := s.sessions.Create(s.sessionLifetimeDays())
		s.sessions.ClearExcept(sessID)
		s.setSessionCookie(w, r, sessID)
		setFlashHeader(w, "Password updated.", "ok", nil)
		w.Header().Set("HX-Refresh", "true")
		return
	}
	s.sessions.ClearExcept(session.FromContext(r.Context()))
	writeInlineFlash(w, "ok", "Password updated.")
	s.renderAuthPasswordOOB(w, r)
}

func (s *Server) settingsTokenCreate(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if err := apitoken.ValidateName(name); err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	tok, secret := apitoken.New(name, config.AllScopes)
	if err := s.withConfig(func(c *config.Config) error {
		return c.Auth.Tokens.Add(tok)
	}); err != nil {
		writeInlineFlash(w, "err", err.Error())
		return
	}
	logx.Infof("settings: API token %q created from %s", name, session.ClientIP(r))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("HX-Trigger", "token-created")
	writeInlineFlash(w, "ok", "Token "+name+" created.")
	s.renderTemplate(w, "new_token", map[string]any{"Name": name, "Token": secret})
	s.renderAuthTokensOOB(w, r)
}

func (s *Server) tokenPeer(id string) string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if i := slices.IndexFunc(s.cfg.Auth.Tokens, func(t apitoken.Token) bool { return t.ID == id }); i >= 0 {
		return s.cfg.Auth.Tokens[i].Paired
	}
	return ""
}

func (s *Server) settingsTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if app := s.tokenPeer(id); app != "" {
		own := s.ownsToken(app)
		saveErr, notifyErr := s.removePeerPairing(r, app)
		if saveErr != nil {
			writeInlineFlash(w, "err", "Could not save: "+saveErr.Error())
			return
		}
		logx.Infof("settings: API token %s revoked from %s", id, session.ClientIP(r))
		name, worker := peer.WorkerLabel(app)
		if !worker {
			name = app
		} else {
			setSettingsChanged(w, "", "tagger", "schedule-table", "tagger-workers")
		}
		switch {
		case own:
			writeInlineFlash(w, "ok", "Token revoked, "+name+" is off.")
		case notifyErr == nil:
			writeInlineFlash(w, "ok", "Token revoked, "+name+" pairing removed.")
		case worker:
			writeInlineFlash(w, "warn", "Revoked here, but could not reach "+name+": it offers itself again at its next start.")
		default:
			writeInlineFlash(w, "warn", "Revoked here, but could not reach "+name+" - remove the pairing there too.")
		}
		s.renderAuthTokensOOB(w, r)
		s.renderPluginRows(w, r, true)
		return
	}
	var removed, booru bool
	if err := s.withConfig(func(c *config.Config) error {
		if t := c.Auth.Tokens.ByID(id); t != nil {
			booru = t.Class == api.BooruClass
		}
		removed = c.Auth.Tokens.Remove(id)
		closeBooruEndpointIfGone(c)
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	if !removed {
		writeInlineFlash(w, "err", "Token not found.")
		return
	}
	logx.Infof("settings: API token %s revoked from %s", id, session.ClientIP(r))
	if booru {
		writeInlineFlash(w, "ok", "Danbooru compatible endpoint removed.")
	} else {
		writeInlineFlash(w, "ok", "Token revoked.")
	}
	s.renderAuthTokensOOB(w, r)
}

func (s *Server) renderAuthTokensOOB(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	tokens := shownTokens(s.cfg.Auth.Tokens)
	s.cfgMu.RUnlock()
	s.renderTemplate(w, "webui/auth_tokens", map[string]any{
		"Tokens":      tokens,
		"RevokeNotes": tokenRevokeNotes(),
		"OOB":         true,
	})
	s.renderBooruEndpointsOOB(w, r)
}

func (s *Server) settingsTokenPrivilegesGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.cfgMu.RLock()
	var scopes []string
	var paired bool
	i := slices.IndexFunc(s.cfg.Auth.Tokens, func(t apitoken.Token) bool { return t.ID == id })
	if i >= 0 {
		scopes = slices.Clone(s.cfg.Auth.Tokens[i].Scopes)
		paired = s.cfg.Auth.Tokens[i].Paired != "" && s.cfg.Auth.Tokens[i].Class != apitoken.ClassPlugin
	}
	s.cfgMu.RUnlock()
	if i < 0 {
		http.Error(w, "Token not found.", http.StatusNotFound)
		return
	}
	descs := map[string]string{
		config.ScopeRead:   "read - all GET endpoints",
		config.ScopeWrite:  "write - create and modify",
		config.ScopeDelete: "delete - destructive actions",
	}
	s.renderTemplate(w, "webui/token_privileges_dialog", map[string]any{
		"ID":        id,
		"Scopes":    webui.ScopeRows(config.AllScopes, scopes, descs),
		"Paired":    paired,
		"ManagedBy": s.tokenManagedBy(id),
	})
}

func (s *Server) settingsTokenPrivilegesPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	id := r.PathValue("id")
	if by := s.tokenManagedBy(id); by != "" {
		writeInlineFlash(w, "err", "This token is managed by "+by+"; its privileges can't be changed.")
		return
	}
	if s.tokenPeer(id) != "" {
		writeInlineFlash(w, "err", "This token is managed by a pairing; its privileges can't be changed.")
		return
	}
	scopes := apitoken.Filter(r.Form["scope"], config.AllScopes)
	var found bool
	if err := s.withConfig(func(c *config.Config) error {
		found = c.Auth.Tokens.SetScopes(id, scopes)
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	if !found {
		writeInlineFlash(w, "err", "Token not found.")
		return
	}
	logx.Infof("settings: API token %s privileges updated from %s", id, session.ClientIP(r))
	setDialogSavedTrigger(w, "token-saved", "token-cfg-"+id)
	s.renderTemplate(w, "webui/token_scopes_saved", map[string]string{"ID": id, "Scopes": strings.Join(scopes, " ")})
	writeActionFlash(w, "ok", "Token privileges saved.")
}

func (s *Server) settingsRemovePasswordPost(w http.ResponseWriter, r *http.Request) {
	if !parseFormOK(w, r) {
		return
	}
	if v := s.passwordPinned(); v != "" {
		writeInlineFlash(w, "err", "The password is set by "+v+" in the environment.")
		return
	}
	// Whenever a hash is set, even with the password turned off in the
	// TOML, so a file edit cannot open the remove path.
	currentPass := r.FormValue("current_password")
	if current := s.passwordHash(); current != "" {
		if err := bcrypt.CompareHashAndPassword([]byte(current), []byte(currentPass)); err != nil {
			writeInlineFlash(w, "err", "Current password is incorrect.")
			return
		}
	}
	if err := s.withConfig(func(c *config.Config) error {
		c.Auth.EnablePassword = false
		c.Auth.PasswordHash = ""
		return nil
	}); err != nil {
		writeInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: password removed from %s", session.ClientIP(r))
	// Old sessions would otherwise stay valid when a password is set again.
	s.sessions.Clear()
	writeInlineFlash(w, "ok", "Password removed. Authentication is now disabled.")
	s.renderAuthPasswordOOB(w, r)
}

// monloaderHasRegistry is a paired monloader with its Registry and Share
// pages: v1.16.0 or later, or one that serves its sets' tagger rules, as a
// dev build reports the last release's version.
func (s *Server) monloaderHasRegistry() bool {
	if !s.pairedWith(monloader.App) {
		return false
	}
	return versionAtLeast(s.ml.Status().Version, 1, 16) || s.taggerSetsAnswered()
}

// monloaderPages is monloader's web address while it has its Registry and
// Share pages; without a web URL, the address it paired from.
func (s *Server) monloaderPages() string {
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

// monloaderShare is monloader's Share page, where your mappings go out as a
// rule set.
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

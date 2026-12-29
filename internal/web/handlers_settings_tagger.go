package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/monbooru/internal/tagger"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire/booru"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/worker"
)

// Install snippets are built in Go so the template never does shell quoting.
type taggerRow struct {
	Name                string
	Description         string
	Size                int64
	Available           bool
	Reason              string
	Malformed           bool
	Enabled             bool
	Withdrawn           bool
	ConfidenceThreshold float64
	ConfigSummary       string
	Differs             bool
	LegacyOn            []string
	Installed           bool
	Supported           bool
	Gated               bool
	HostCommand         string
	// Lacking names the workers to install on that miss the model's files;
	// AddTo is a model another worker holds whole.
	Lacking string
	AddTo   bool
	// The browser fetches these itself, which keeps the server's
	// no-outbound-request promise.
	Files       []worker.CatalogFile
	TargetDir   string
	DeleteLines []deleteLine
}

func (r taggerRow) WorkerLines() [][]deleteLine { return workerLines(r.DeleteLines) }

func (r taggerRow) LegacyMark() string {
	if len(r.DeleteLines) < 2 {
		return "legacy"
	}
	return "legacy on " + strings.Join(r.LegacyOn, ", ")
}

func workerLines(held []deleteLine) [][]deleteLine { return slices.Collect(slices.Chunk(held, 2)) }

// Reason is why the worker cannot delete it, Off why its copy cannot run.
// Deleting the Last working copy turns the tagger off; deleting the Sole copy
// drops its entry.
type deleteLine struct {
	Worker, URL, Dot, Reason, Off, Dir  string
	Local, OnDemand, Asleep, Last, Sole bool
}

const localOffReason = "the local worker is off"

func (s *Server) installedTaggerRow(t tagger.TaggerStatus, totalGalleries int, entry *worker.CatalogEntry) taggerRow {
	ruleCount := len(tagger.OverlayDispatchRules(s.dataPath(), t.Name))
	lines := s.deleteLines(t.Name, t.Enabled)
	if t.Missing && len(lines) > 0 {
		t.Reason = localOffReason
	}
	return taggerRow{
		Name:                t.Name,
		Available:           t.Available,
		Reason:              t.Reason,
		Malformed:           t.Malformed,
		Enabled:             t.Enabled,
		Withdrawn:           s.signed.Withdraws("taggers", t.Name),
		ConfidenceThreshold: t.ConfidenceThreshold,
		ConfigSummary:       taggerConfigSummary(t.TaggerInstance, totalGalleries, ruleCount),
		Differs:             taggerDiffersFromStock(t.TaggerInstance, s.dataPath(), entry),
		LegacyOn:            legacyOn(t.Name, lines),
		Installed:           true,
		DeleteLines:         lines,
	}
}

func legacyOn(name string, lines []deleteLine) []string {
	var out []string
	for _, l := range lines {
		if e := catalogEntry(tagger.CurrentPool().WorkerCatalog(l.Worker), name); e != nil && e.Legacy {
			out = append(out, l.Worker)
		}
	}
	return out
}

// deleteLines are the workers that hold name, with a line for this
// machine's folder under model_path while no running local worker lists
// it, as that folder is removed with the worker off.
func (s *Server) deleteLines(name string, enabled bool) []deleteLine {
	pool := tagger.CurrentPool()
	views := pool.Workers()
	works := func(v tagger.WorkerView) bool {
		return slices.ContainsFunc(v.Models, func(m worker.Model) bool { return m.Name == name && m.Ready }) && pool.Failing(v.Name, name) == ""
	}
	working := 0
	for _, v := range views {
		working += btoi(works(v))
	}
	dir := filepath.Join(s.modelPath(), name)
	var out []deleteLine
	local := false
	for _, v := range views {
		i := slices.IndexFunc(v.Models, func(m worker.Model) bool { return m.Name == name })
		holds := i >= 0
		if v.Local && isDir(dir) {
			holds, local = true, true
		}
		if !holds {
			continue
		}
		dot, _ := workerState(v)
		l := deleteLine{Worker: v.Name, URL: v.URL, Dot: dot, Local: v.Local, OnDemand: v.OnDemand, Dir: dir, Off: pool.Failing(v.Name, name)}
		if i >= 0 && !v.Models[i].Ready && !tagger.ReadingWeights(v.Models[i]) {
			l.Off = cmp.Or(v.Models[i].Reason, "not ready")
		}
		if !v.Local {
			l.Reason = s.keepsModels(v)
			l.Asleep = l.Reason == "" && installWorkerState(v) == install.WorkerAsleep
		}
		l.Last = l.Reason == "" && enabled && working-btoi(works(v)) == 0
		out = append(out, l)
	}
	if !local && isDir(dir) {
		l := deleteLine{Worker: tagger.LocalWorker, Dot: "paused", Local: true, Dir: dir, Last: enabled && working == 0}
		out = append([]deleteLine{l}, out...)
	}
	if len(out) == 1 {
		out[0].Sole = true
	}
	return out
}

func (s *Server) keepsModels(v tagger.WorkerView) string {
	switch state := installWorkerState(v); {
	case state == install.WorkerPaused || state == install.WorkerOffline:
		return string(state)
	case s.oldWorker(v, tagger.CurrentPool().WorkerCatalog(v.Name)):
		return "needs monworker v1.1.0"
	case !v.Info.ModelsWritable:
		return "read-only"
	}
	return ""
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A monworker without the delete route answered one with 404 or 405 at this
// version, or gives no catalog file a sha256. An asleep worker's catalog is the
// one from when it was last up, so the delete wakes it and finds out.
func (s *Server) oldWorker(v tagger.WorkerView, catalog []worker.CatalogEntry) bool {
	if at, ok := s.noDelete.Load(v.Name); ok && at == v.Info.Version {
		return true
	}
	return installWorkerState(v) != install.WorkerAsleep && len(catalog) > 0 && !slices.ContainsFunc(catalog, func(e worker.CatalogEntry) bool {
		return slices.ContainsFunc(e.Files, func(f worker.CatalogFile) bool { return f.SHA256 != "" })
	})
}

func taggerConfigSummary(inst config.TaggerInstance, totalGalleries, ruleCount int) string {
	out := taggerThresholdSummary(inst.ConfidenceThreshold, inst.CategoryThresholds, inst.DisabledCategories)
	if inst.Galleries != nil && len(inst.Galleries) != totalGalleries {
		if len(inst.Galleries) == 0 {
			out += ", no galleries"
		} else {
			out += ", galleries: " + strings.Join(inst.Galleries, ", ")
		}
	}
	switch {
	case ruleCount == 1:
		out += ", 1 rule"
	case ruleCount > 1:
		out += fmt.Sprintf(", %d rules", ruleCount)
	}
	return out
}

func taggerDiffersFromStock(inst config.TaggerInstance, dataPath string, entry *worker.CatalogEntry) bool {
	if thresholdsDiffer(inst, entry) || inst.Galleries != nil {
		return true
	}
	// An overlay that cannot be read differs too: Reset is how it goes.
	_, err := os.Stat(tagger.OverlayPath(dataPath, inst.Name))
	return !errors.Is(err, fs.ErrNotExist)
}

func thresholdsDiffer(inst config.TaggerInstance, entry *worker.CatalogEntry) bool {
	seed := tagger.SeedTaggerInstance(inst.Name, inst.Enabled, entry)
	return inst.ConfidenceThreshold != seed.ConfidenceThreshold ||
		!maps.Equal(inst.CategoryThresholds, seed.CategoryThresholds) ||
		!maps.Equal(inst.PerCategoryTopK, seed.PerCategoryTopK) ||
		!slices.Equal(slices.Sorted(slices.Values(inst.DisabledCategories)), slices.Sorted(slices.Values(seed.DisabledCategories)))
}

type thresholdRow struct {
	Category         string
	Override         string
	MaxTags          string
	MaxDefault       int
	Color            string
	Disabled         bool
	Unused           bool
	DefaultThreshold string
	DefaultMaxTags   string
}

type taggerGalleryRow struct {
	Name    string
	Checked bool
}

func (s *Server) settingsTaggerPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}

	newProvider := cmp.Or(strings.ToLower(strings.TrimSpace(r.FormValue("execution_provider"))), "cpu")
	if s.EnvPinned("tagger.execution_provider") != "" {
		newProvider = s.executionProvider()
	}
	if !config.IsValidExecutionProvider(newProvider) {
		shell.WriteInlineFlash(w, "err", "Invalid execution provider: "+newProvider)
		return
	}
	set := func(c *config.Config) error {
		c.Tagger.ExecutionProvider = newProvider
		if n, err := strconv.Atoi(r.FormValue("parallel")); err == nil && n >= 1 {
			c.Tagger.Parallel = n
		}
		if n, err := strconv.Atoi(r.FormValue("idle_release_after_minutes")); err == nil && n >= 0 {
			c.Tagger.IdleReleaseAfterMinutes = n
		}
		if n, err := strconv.Atoi(r.FormValue("cpu_threads")); err == nil && n >= 0 {
			c.Tagger.CPUThreads = n
		}
		return nil
	}
	// The worker restarts on another provider or environment, which would
	// fail a job's calls in flight; the lane stays held until it is back.
	next := s.cfgSnapshot()
	_ = set(next)
	if newProvider != s.executionProvider() || s.local.restartsOn(next) {
		res, err := s.Jobs.Reserve()
		if err != nil {
			shell.WriteInlineFlash(w, "err", "A job is running; try again when it finishes.")
			return
		}
		defer res.Release()
	}

	if err := s.WithConfig(set); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: tagger updated (execution_provider=%s)", newProvider)
	shell.WriteInlineFlash(w, "ok", "Saved.")
}

func (s *Server) settingsTaggerJobsPost(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	n, err := strconv.Atoi(r.FormValue("prepare_parallel"))
	if err != nil || n < 0 {
		shell.WriteInlineFlash(w, "err", "Images prepared at once must be 0 or more.")
		return
	}
	if err := s.WithConfig(func(c *config.Config) error {
		c.Tagger.PrepareParallel = n
		return nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: tagger jobs updated (prepare_parallel=%d)", n)
	shell.WriteInlineFlash(w, "ok", "Saved.")
}

var (
	taggerBlocks = []string{"tagger", "schedule-table"}
	modelBlocks  = []string{"tagger", "schedule-table", "tagger-workers", "plugin-rows"}
	workerBlocks = []string{"tagger", "schedule-table", "workers", "plugin-rows"}
)

func (s *Server) settingsTaggerEnablePost(w http.ResponseWriter, r *http.Request) {
	s.applyTaggerEnabled(w, strings.TrimSpace(r.PathValue("name")), true)
}

func (s *Server) settingsTaggerDisablePost(w http.ResponseWriter, r *http.Request) {
	s.applyTaggerEnabled(w, strings.TrimSpace(r.PathValue("name")), false)
}

func (s *Server) updateTagger(name string, mutate func(*config.TaggerInstance)) error {
	return s.WithConfig(func(c *config.Config) error {
		if i := slices.IndexFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == name }); i >= 0 {
			mutate(&c.Tagger.Taggers[i])
		} else {
			catalog := catalogEntryByName(name)
			seeded := tagger.SeedTaggerInstance(name, false, catalog)
			mutate(&seeded)
			c.Tagger.Taggers = append(c.Tagger.Taggers, seeded)
		}
		return nil
	})
}

func (s *Server) applyTaggerEnabled(w http.ResponseWriter, name string, enabled bool) {
	if err := tagger.ValidateTaggerName(name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if enabled && s.signed.Withdraws("taggers", name) {
		shell.WriteInlineFlash(w, "err", name+" is "+install.ReasonWithdrawn+".")
		return
	}
	if err := s.updateTagger(name, func(t *config.TaggerInstance) {
		t.Enabled = enabled
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	verb := "enabled"
	if !enabled {
		verb = "disabled"
	}
	logx.Infof("settings: tagger %q %s", name, verb)
	shell.SetSettingsChanged(w, "", taggerBlocks...)
	shell.WriteInlineFlash(w, "ok", "Tagger "+name+" "+verb+".")
}

func (s *Server) settingsTaggerConfigGet(w http.ResponseWriter, r *http.Request) {
	name, ok := pathTaggerName(w, r)
	if !ok {
		return
	}
	inst, ok := s.resolveTaggerInstance(name)
	if !ok {
		http.Error(w, "tagger not found", http.StatusNotFound)
		return
	}
	rows, global := s.thresholdDialogData(inst)
	galRows, allChecked := s.galleryDialogData(inst)
	catIDs, catList := s.categoryChoices()
	labelCount := 0
	if views, err := tagger.BrowseLabels(s.dataPath(), name, catIDs); err == nil {
		labelCount = len(views)
	}

	export, overlayErr := taggerExport(s.dataPath(), inst)
	export["MLShare"] = s.monloaderShare()
	data := map[string]any{
		"Name":       name,
		"Global":     global,
		"Rows":       rows,
		"GalRows":    galRows,
		"AllChecked": allChecked,
		"Categories": catList,
		"LabelCount": labelCount,
		"OverlayErr": overlayErr,
	}
	maps.Copy(data, export)
	s.RenderTemplate(w, "partials/tagger_config_dialog.html", data)
}

// One rule per line, as a rule set's file writes them.
func taggerSetLines(name string, overlay []worker.Mapping) ([]exportLine, string) {
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var lines []exportLine
	var texts []string
	for _, r := range tagger.ShareableRules(name, overlay) {
		text := `{"tagger": ` + quote(name) + `, "label": ` + quote(r.Label)
		switch {
		case r.Category == "":
			text += `, "drop": true}`
		case r.Name != "":
			text += `, "category": ` + quote(r.Category) + `, "rename": ` + quote(r.Name) + `}`
		default:
			text += `, "category": ` + quote(r.Category) + `}`
		}
		texts = append(texts, text)
	}
	for i, text := range texts {
		if i < len(texts)-1 {
			text += ","
		}
		lines = append(lines, exportLine{Text: text, Mark: "add"})
	}
	if len(texts) == 0 {
		return nil, ""
	}
	return lines, strings.Join(texts, ",\n") + "\n"
}

func taggerExport(dataPath string, inst config.TaggerInstance) (map[string]any, error) {
	name := inst.Name
	embedded := tagger.DefaultDispatchRules(name)
	overlay, overlayErr := tagger.ReadDispatchOverlay(dataPath, name)
	merged := tagger.MergedDispatchRules(dataPath, name)
	exportJSON := ""
	if b, err := tagger.MarshalDispatchDoc(merged); err == nil {
		exportJSON = string(b) + "\n"
	}
	profileJSON, profileLines := "", []exportLine(nil)
	b, sidecarFields, ok := tagger.ProfileExport(name)
	if ok {
		profileJSON = string(b) + "\n"
		for _, line := range strings.Split(string(b), "\n") {
			mark := ""
			trimmed := strings.TrimSpace(line)
			if i := strings.Index(trimmed, `":`); strings.HasPrefix(trimmed, `"`) && i > 0 && slices.Contains(sidecarFields, trimmed[1:i]) {
				mark = "add"
			}
			profileLines = append(profileLines, exportLine{Text: line, Mark: mark})
		}
	}
	setLines, setJSON := taggerSetLines(name, overlay)
	return map[string]any{
		"Stock":        overlayErr == nil && len(overlay) == 0 && len(sidecarFields) == 0,
		"Name":         name,
		"SetLines":     setLines,
		"SetJSON":      setJSON,
		"CustomRules":  len(overlay),
		"ExportRules":  exportRuleLines(embedded, overlay),
		"ExportJSON":   exportJSON,
		"RuleCount":    len(merged),
		"ProfileLines": profileLines,
		"ProfileJSON":  profileJSON,
		"ProfileStock": len(sidecarFields) == 0,
	}, overlayErr
}

type exportLine struct {
	Text string
	Mark string
}

func exportRuleLines(embedded, overlay []worker.Mapping) []exportLine {
	embByte := map[string]worker.Mapping{}
	for _, e := range embedded {
		embByte[e.Source] = e
	}
	ovr := map[string]worker.Mapping{}
	for _, e := range overlay {
		ovr[e.Source] = e
	}
	union := maps.Clone(embByte)
	maps.Copy(union, ovr)
	sources := slices.Sorted(maps.Keys(union))

	ruleText := func(e worker.Mapping) string {
		b, _ := json.Marshal(e)
		return "    " + string(b) + ","
	}
	lines := []exportLine{{Text: "{"}, {Text: fmt.Sprintf(`  "version": %d,`, worker.DispatchVersion)}, {Text: `  "rules": [`}}
	var run []worker.Mapping
	flushRun := func() {
		if len(run) <= 5 {
			for _, e := range run {
				lines = append(lines, exportLine{Text: ruleText(e)})
			}
		} else {
			lines = append(lines, exportLine{Text: fmt.Sprintf("    ... %d default rules ...", len(run)), Mark: "gap"})
		}
		run = nil
	}
	for _, src := range sources {
		o, hasOverlay := ovr[src]
		e, hasEmbedded := embByte[src]
		if !hasOverlay {
			run = append(run, e)
			continue
		}
		flushRun()
		if hasEmbedded {
			lines = append(lines, exportLine{Text: ruleText(e), Mark: "del"})
		}
		lines = append(lines, exportLine{Text: ruleText(o), Mark: "add"})
	}
	flushRun()
	lines = append(lines, exportLine{Text: "  ]"}, exportLine{Text: "}"})
	return lines
}

type taggerLabelRow struct {
	Source      string
	CatName     string
	TagName     string
	Color       string
	Muted       bool
	CategoryOff bool
	Rule        string
	Set         string
	OffGroup    string
}

// Growing stops at taggerLabelMaxRows: past it the table costs more to
// render than a search costs to type.
const (
	taggerLabelPageSize = 50
	taggerLabelMaxRows  = 500
)

func (s *Server) settingsTaggerLabelsGet(w http.ResponseWriter, r *http.Request) {
	name, ok := pathTaggerName(w, r)
	if !ok {
		return
	}
	inst, ok := s.resolveTaggerInstance(name)
	if !ok {
		http.Error(w, "tagger not found", http.StatusNotFound)
		return
	}
	s.taggerSets(true)
	s.ReadLock(func(w http.ResponseWriter, r *http.Request) { s.renderTaggerLabels(w, r, inst) })(w, r)
}

func (s *Server) renderTaggerLabels(w http.ResponseWriter, r *http.Request, inst config.TaggerInstance) {
	name := inst.Name
	catIDs, _ := s.categoryChoices()
	colors := s.CategoryColors()
	views, err := tagger.BrowseLabels(s.dataPath(), name, catIDs)
	custom := len(tagger.OverlayDispatchRules(s.dataPath(), name))
	if err != nil {
		s.RenderTemplate(w, "partials/tagger_labels_rows.html", map[string]any{
			"Name":        name,
			"CustomRules": custom,
			"Err":         "Cannot read the labels: " + err.Error(),
		})
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.FormValue("q")))
	filter := r.FormValue("filter")
	limit := taggerLabelPageSize
	if n, err := strconv.Atoi(r.FormValue("limit")); err == nil && n > limit {
		limit = min(n, taggerLabelMaxRows)
	}
	disabled := map[string]bool{}
	for _, cat := range inst.DisabledCategories {
		disabled[cat] = true
	}
	var rows []taggerLabelRow
	more := 0
	for _, v := range views {
		if q != "" && !strings.Contains(strings.ToLower(v.Source), q) && !strings.Contains(strings.ToLower(v.TagName), q) {
			continue
		}
		catOff := !v.Muted && disabled[v.CatName]
		switch filter {
		case "customized":
			if v.Rule != "custom" && v.OffGroup == "" {
				continue
			}
		case "muted":
			if !v.Muted && !catOff {
				continue
			}
		}
		if len(rows) >= limit {
			more++
			continue
		}
		rows = append(rows, taggerLabelRow{
			Source:      v.Source,
			CatName:     v.CatName,
			TagName:     v.TagName,
			Color:       colors[v.CatName],
			Muted:       v.Muted,
			CategoryOff: catOff,
			Rule:        v.Rule,
			Set:         v.Set,
			OffGroup:    v.OffGroup,
		})
	}
	s.RenderTemplate(w, "partials/tagger_labels_rows.html", map[string]any{
		"Name":        name,
		"Rows":        rows,
		"More":        more,
		"NextLimit":   limit + taggerLabelPageSize,
		"CanGrow":     limit < taggerLabelMaxRows,
		"CustomRules": custom,
	})
}

func (s *Server) categoryChoices() (map[string]int64, []string) {
	ids := map[string]int64{}
	var names []string
	cats, err := s.TagSvc().ListCategories()
	if err != nil {
		return ids, names
	}
	for _, c := range cats {
		ids[c.Name] = c.ID
		names = append(names, c.Name)
	}
	return ids, names
}

// Every row posts its category, so an absent Enable box means muted.
func parseThresholdForm(r *http.Request) (global float64, overrides map[string]float64, topK map[string]int, disabled []string, errMsg string) {
	globalRaw := strings.TrimSpace(r.FormValue("global_threshold"))
	global, err := strconv.ParseFloat(globalRaw, 64)
	if err != nil || math.IsNaN(global) || global < 0 || global > 1 {
		return 0, nil, nil, nil, "Global threshold must be between 0 and 1."
	}
	overrides = map[string]float64{}
	topK = map[string]int{}
	for _, cat := range r.Form["category"] {
		cat = strings.TrimSpace(cat)
		if cat == "" {
			continue
		}
		raw := strings.TrimSpace(r.FormValue("threshold_" + cat))
		if raw != "" {
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(v) || v < 0 || v > 1 {
				return 0, nil, nil, nil, "Threshold for " + cat + " must be between 0 and 1."
			}
			overrides[cat] = v
		}
		rawK := strings.TrimSpace(r.FormValue("maxtags_" + cat))
		if rawK != "" {
			n, err := strconv.Atoi(rawK)
			if err != nil || n < 0 {
				return 0, nil, nil, nil, "Max tags for " + cat + " must be 0 or higher."
			}
			topK[cat] = n
		}
		if r.FormValue("enable_"+cat) == "" {
			disabled = append(disabled, cat)
		}
	}
	return global, overrides, topK, disabled, ""
}

// nil means every gallery; a non-nil empty slice means none and must stay
// non-nil so the TOML keeps galleries = [].
func (s *Server) parseGalleriesForm(r *http.Request) []string {
	if r.FormValue("all") == "on" {
		return nil
	}
	galleries := []string{}
	known := s.Galleries()
	for _, n := range r.Form["gallery_names"] {
		n = strings.TrimSpace(n)
		if n == "" || !slices.ContainsFunc(known, func(g gallery.GalleryEntry) bool { return g.Name == n }) {
			continue
		}
		galleries = append(galleries, n)
	}
	return galleries
}

func (s *Server) settingsTaggerMappingPost(w http.ResponseWriter, r *http.Request) {
	name, ok := taggerNameAndForm(w, r)
	if !ok {
		return
	}
	if errMsg := s.applyMappingRule(name, r); errMsg != "" {
		w.Header().Set("HX-Retarget", "#flash-tagger-config-"+name)
		shell.WriteInlineFlash(w, "err", errMsg)
		return
	}
	s.writeMappingsChanged(w, r, name, "")
}

func (s *Server) writeMappingsChanged(w http.ResponseWriter, r *http.Request, name, msg string) {
	inst, ok := s.resolveTaggerInstance(name)
	if !ok {
		w.Header().Set("HX-Retarget", "#flash-tagger-config-"+name)
		shell.WriteInlineFlash(w, "err", "Tagger "+name+" is not installed any more.")
		return
	}
	shell.WriteFlashOOB(w, "flash-tagger-config-"+name, "", "")
	shell.WriteFlashOOB(w, "flash-tagger-import-"+name, "", msg)
	s.renderTaggerLabels(w, r, inst)
	export, _ := taggerExport(s.dataPath(), inst)
	export["OOB"], export["MLShare"] = true, s.monloaderShare()
	s.RenderTemplate(w, "tagger_export_panel", export)
	summary := taggerConfigSummary(inst, len(s.Galleries()), len(tagger.OverlayDispatchRules(s.dataPath(), name)))
	_, _ = fmt.Fprintf(w, `<span id="tagger-config-summary-%s" class="field-hint" hx-swap-oob="true">%s</span>`, name, html.EscapeString(summary))
	s.RenderTemplate(w, "tagger_reset_button", map[string]any{"Name": name, "Differs": taggerDiffersFromStock(inst, s.dataPath(), catalogEntryByName(inst.Name)), "OOB": true})
}

func (s *Server) settingsTaggerImportPost(w http.ResponseWriter, r *http.Request) {
	name, ok := taggerNameAndForm(w, r)
	if !ok {
		return
	}
	msg, errMsg := s.importRuleSet(name, r.FormValue("rule_set"))
	if errMsg != "" {
		w.Header().Set("HX-Retarget", "#flash-tagger-import-"+name)
		shell.WriteInlineFlash(w, "err", errMsg)
		return
	}
	w.Header().Set("HX-Trigger-After-Swap", "tagger-rules-imported")
	s.writeMappingsChanged(w, r, name, msg)
}

func (s *Server) importRuleSet(name, file string) (msg, errMsg string) {
	rules, others, invalid, err := tagger.RuleSetFile([]byte(file), name)
	if err != nil {
		return "", "Not a rule set's file: " + err.Error() + "."
	}
	if len(rules)+invalid == 0 {
		if len(others) == 0 {
			return "", "This set has no tagger rules."
		}
		return "", "This set has no rules for " + name + ", only for " + strings.Join(others, ", ") + "."
	}
	catIDs, _ := s.categoryChoices()
	added, yours, same := 0, 0, 0
	stock := tagger.DefaultDispatchRules(name)
	if err := tagger.UpdateDispatchOverlay(s.dataPath(), name, func(overlay map[string]worker.Mapping) error {
		for _, m := range rules {
			if _, ok := catIDs[m.Category]; m.Category != "" && !ok {
				invalid++
				continue
			}
			if m.Name != "" {
				valid, err := tags.ValidateTagName(m.Name)
				if err != nil {
					invalid++
					continue
				}
				m.Name = valid
			}
			if _, ok := overlay[m.Source]; ok {
				yours++
				continue
			}
			if slices.Contains(stock, m) {
				same++
				continue
			}
			overlay[m.Source] = m
			added++
		}
		return nil
	}); err != nil {
		return "", "Could not save dispatch.json: " + err.Error()
	}
	logx.Infof("settings: tagger %q: %d rules imported", name, added)
	msg = fmt.Sprintf("%d rule%s added.", added, webui.Plural(added, "", "s"))
	for _, skip := range []struct {
		n   int
		why string
	}{
		{yours, "you already have a rule for the label"},
		{same, "same as the default"},
		{invalid, "not a rule a set can hold"},
	} {
		if skip.n > 0 {
			msg += fmt.Sprintf(" %d skipped: %s.", skip.n, skip.why)
		}
	}
	return msg, ""
}

func (s *Server) applyMappingRule(name string, r *http.Request) (errMsg string) {
	source := strings.TrimSpace(r.FormValue("rule_source"))
	if source == "" {
		return "Malformed rule."
	}
	// Validated before the overlay lock, so the locked section is only
	// read, swap, write.
	reset := r.FormValue("rule_reset") != ""
	entry := worker.Mapping{Source: source}
	if !reset && r.FormValue("rule_mute") == "" {
		category := r.FormValue("rule_category")
		catIDs, _ := s.categoryChoices()
		if _, ok := catIDs[category]; !ok {
			return "Unknown category " + category + " for label " + source + "."
		}
		rename := ""
		if n := strings.TrimSpace(r.FormValue("rule_name")); n != "" && n != source {
			valid, err := tags.ValidateTagName(n)
			if err != nil {
				return "Invalid rename for label " + source + ": " + err.Error()
			}
			rename = valid
		}
		if target := cmp.Or(rename, source); category == "rating" && !tags.IsCanonicalRating(target) {
			last := len(booru.RatingLevels) - 1
			return "A rating label must become " + strings.Join(booru.RatingLevels[:last], ", ") + " or " + booru.RatingLevels[last] + ", not " + target + "."
		}
		entry = worker.Mapping{Source: source, Category: category, Name: rename}
	}
	if err := tagger.UpdateDispatchOverlay(s.dataPath(), name, func(overlay map[string]worker.Mapping) error {
		if reset {
			delete(overlay, source)
		} else {
			overlay[source] = entry
		}
		return nil
	}); err != nil {
		return "Could not save dispatch.json: " + err.Error()
	}
	logx.Infof("settings: tagger %q rule for %q updated", name, source)
	return ""
}

func (s *Server) settingsTaggerConfigPost(w http.ResponseWriter, r *http.Request) {
	name, ok := taggerNameAndForm(w, r)
	if !ok {
		return
	}
	global, overrides, topK, disabled, errMsg := parseThresholdForm(r)
	if errMsg != "" {
		shell.WriteInlineFlash(w, "err", errMsg)
		return
	}
	if r.FormValue("rule_source") != "" {
		if errMsg := s.applyMappingRule(name, r); errMsg != "" {
			shell.WriteInlineFlash(w, "err", errMsg)
			return
		}
	}
	galleries := s.parseGalleriesForm(r)
	if err := s.updateTagger(name, func(t *config.TaggerInstance) {
		t.ConfidenceThreshold = global
		if len(overrides) > 0 {
			t.CategoryThresholds = overrides
		} else {
			t.CategoryThresholds = nil
		}
		if len(topK) > 0 {
			t.PerCategoryTopK = topK
		} else {
			t.PerCategoryTopK = nil
		}
		t.DisabledCategories = disabled
		t.Galleries = galleries
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	logx.Infof("settings: tagger %q config updated (global=%.2f, %d threshold overrides, %d top-K overrides, %d disabled, all_galleries=%t)",
		name, global, len(overrides), len(topK), len(disabled), galleries == nil)
	shell.SetSettingsChanged(w, "tagger-config-"+name, taggerBlocks...)
	shell.WriteActionFlash(w, "ok", "Tagger "+name+" configuration saved.")
}

func (s *Server) settingsTaggerResetPost(w http.ResponseWriter, r *http.Request) {
	name, ok := taggerNameAndForm(w, r)
	if !ok {
		return
	}
	defaults := tagger.SeedTaggerInstance(name, false, catalogEntryByName(name))
	if err := s.updateTagger(name, func(t *config.TaggerInstance) {
		t.ConfidenceThreshold = defaults.ConfidenceThreshold
		t.CategoryThresholds = defaults.CategoryThresholds
		t.PerCategoryTopK = defaults.PerCategoryTopK
		t.DisabledCategories = defaults.DisabledCategories
		t.Galleries = nil
	}); err != nil {
		shell.WriteInlineFlash(w, "err", "Could not save: "+err.Error())
		return
	}
	overlay := tagger.OverlayPath(s.dataPath(), name)
	if err := os.Remove(overlay); err != nil && !os.IsNotExist(err) {
		logx.Warnf("reset tagger %q: remove %q: %v", name, overlay, err)
		shell.WriteInlineFlash(w, "err", "Reset saved but could not delete dispatch.json: "+err.Error())
		return
	}
	logx.Infof("settings: tagger %q reset to stock", name)
	shell.SetSettingsChanged(w, "", taggerBlocks...)
	shell.WriteInlineFlash(w, "ok", "Tagger "+name+" reset to stock.")
}

// Through discovery: a tagger a worker holds may have no entry yet, and
// reads its catalog defaults.
func (s *Server) resolveTaggerInstance(name string) (config.TaggerInstance, bool) {
	for _, t := range tagger.DiscoverTaggers(s.cfgSnapshot()) {
		if t.Name == name {
			return t.TaggerInstance, true
		}
	}
	return config.TaggerInstance{}, false
}

// Every gallery category is listed, so one no tagger reaches yet can be
// tuned before a rule routes into it.
func (s *Server) thresholdDialogData(inst config.TaggerInstance) (rows []thresholdRow, global float64) {
	name := inst.Name
	global = inst.ConfidenceThreshold

	emit, reachesAny := tagger.EmittedCategories(name)

	colors := s.CategoryColors()

	// Seeded as the tagger Reset seeds, so a category's Reset lands on
	// the same values.
	defaults := tagger.SeedTaggerInstance(name, false, catalogEntryByName(name))

	seen := map[string]bool{}
	appendRow := func(cat string, unused bool) {
		if seen[cat] {
			return
		}
		seen[cat] = true
		rows = append(rows, thresholdRow{
			Category:         cat,
			Override:         formatOverride(inst.CategoryThresholds, cat),
			MaxTags:          formatTopKOverride(inst.PerCategoryTopK, cat),
			MaxDefault:       tagger.ResolveTopK(nil, cat),
			Color:            colors[cat],
			Disabled:         slices.Contains(inst.DisabledCategories, cat),
			Unused:           unused,
			DefaultThreshold: formatOverride(defaults.CategoryThresholds, cat),
			DefaultMaxTags:   formatTopKOverride(defaults.PerCategoryTopK, cat),
		})
	}
	appendSorted := func(cats []string, unused bool) {
		for _, cat := range slices.Sorted(slices.Values(cats)) {
			appendRow(cat, unused)
		}
	}
	appendSorted(emit, false)
	var dispatchTargets []string
	for _, cat := range tagger.DispatchTargetCategories(s.dataPath(), name) {
		if _, ok := colors[cat]; ok {
			dispatchTargets = append(dispatchTargets, cat)
		}
	}
	appendSorted(dispatchTargets, false)
	appendSorted(slices.Collect(maps.Keys(colors)), !reachesAny)
	// Overrides for categories the gallery no longer has still render, so
	// they can be cleared.
	appendSorted(slices.Concat(
		slices.Collect(maps.Keys(inst.CategoryThresholds)),
		slices.Collect(maps.Keys(inst.PerCategoryTopK)),
		inst.DisabledCategories,
	), !reachesAny)
	return rows, global
}

func formatOverride(m map[string]float64, key string) string {
	if v, ok := m[key]; ok {
		return strconv.FormatFloat(v, 'f', 2, 64)
	}
	return ""
}

// An explicit zero stays "0": it is the operator's opt-out of the cap.
func formatTopKOverride(m map[string]int, key string) string {
	if v, ok := m[key]; ok {
		return strconv.Itoa(v)
	}
	return ""
}

func taggerThresholdSummary(global float64, overrides map[string]float64, disabled []string) string {
	out := fmt.Sprintf("global %.2f", global)
	for _, k := range slices.Sorted(maps.Keys(overrides)) {
		out += fmt.Sprintf(", %s %.2f", k, overrides[k])
	}
	if len(disabled) > 0 {
		out += " (disabled: " + strings.Join(slices.Sorted(slices.Values(disabled)), ", ") + ")"
	}
	return out
}

func (s *Server) galleryDialogData(inst config.TaggerInstance) (rows []taggerGalleryRow, allChecked bool) {
	galleries := s.Galleries()
	allChecked = inst.Galleries == nil
	for _, g := range galleries {
		rows = append(rows, taggerGalleryRow{
			Name:    g.Name,
			Checked: allChecked || slices.Contains(inst.Galleries, g.Name),
		})
	}
	return rows, allChecked
}

func catalogEntryByName(name string) *worker.CatalogEntry {
	return catalogEntry(tagger.LoadCatalog(), name)
}

func catalogEntry(catalog []worker.CatalogEntry, name string) *worker.CatalogEntry {
	for _, e := range catalog {
		if e.Name == name {
			return &e
		}
	}
	return nil
}

// Persisted, so a model added to a worker again has to be re-enabled
// deliberately. Until every worker has described what it holds, nothing
// reads as missing, so nothing is disabled.
func (s *Server) reconcileTaggers() {
	cfg := s.cfgSnapshot()
	asked, all := tagger.WorkersDescribed()
	if !asked {
		return
	}
	catalog := tagger.LoadCatalog()
	known := func(c *config.Config, name string) bool {
		return slices.ContainsFunc(c.Tagger.Taggers, func(t config.TaggerInstance) bool { return t.Name == name })
	}
	missing := map[string]bool{}
	var fresh []tagger.TaggerStatus
	for _, d := range tagger.DiscoverTaggers(cfg) {
		missing[d.Name] = d.Missing
		if d.Available && !known(cfg, d.Name) {
			fresh = append(fresh, d)
		}
	}
	localOff := !slices.ContainsFunc(tagger.CurrentPool().Workers(), func(v tagger.WorkerView) bool { return v.Local })
	gone := func(t config.TaggerInstance) bool {
		return all && t.Enabled && missing[t.Name] && (!localOff || !isDir(filepath.Join(cfg.Paths.ModelPath, t.Name)))
	}
	if len(fresh) == 0 && !slices.ContainsFunc(cfg.Tagger.Taggers, gone) {
		return
	}
	var said []string
	if err := s.WithConfig(func(c *config.Config) error {
		said = nil
		for i, t := range c.Tagger.Taggers {
			if gone(t) {
				c.Tagger.Taggers[i].Enabled = false
				said = append(said, fmt.Sprintf("settings: auto-disabled tagger %q (no worker holds it)", t.Name))
			}
		}
		for _, d := range fresh {
			if known(c, d.Name) {
				continue
			}
			c.Tagger.Taggers = append(c.Tagger.Taggers, tagger.SeedTaggerInstance(d.Name, !s.signed.Withdraws("taggers", d.Name), catalogEntry(catalog, d.Name)))
			said = append(said, fmt.Sprintf("settings: auto-enabled discovered tagger %q", d.Name))
		}
		return nil
	}); err != nil {
		logx.Warnf("reconcile taggers: save config: %v", err)
		return
	}
	for _, line := range said {
		logx.Infof("%s", line)
	}
}

// The local folder is removed here, so a delete works with the local worker off.
func (s *Server) settingsTaggerDeletePost(w http.ResponseWriter, r *http.Request) {
	name, ok := taggerNameAndForm(w, r)
	if !ok {
		return
	}
	on := cmp.Or(r.FormValue("worker"), tagger.LocalWorker)
	pool := tagger.CurrentPool()
	var remove func() error
	if on == tagger.LocalWorker {
		dir := filepath.Join(s.modelPath(), name)
		remove = func() error { return os.RemoveAll(dir) }
	} else {
		p, wv, _, err := findTarget(on, name, false)
		if err == nil {
			err = readyTarget(r.Context(), p, wv)
		}
		if err != nil {
			s.deleteRefused(w, name, on, wv.Info.Version, err)
			return
		}
		remove = func() error { return deleteModel(r.Context(), p, on, name) }
	}
	off, err := s.removeModel(r.Context(), pool, on, name, remove)
	if err != nil {
		version := ""
		if i := slices.IndexFunc(pool.Workers(), func(v tagger.WorkerView) bool { return v.Name == on }); i >= 0 {
			version = pool.Workers()[i].Info.Version
		}
		s.deleteRefused(w, name, on, version, err)
		return
	}
	msg := "Tagger " + name + " deleted from " + on + "."
	if off {
		logx.Infof("settings: turned off tagger %q, its last working copy deleted from %s", name, on)
		msg = "Tagger " + name + " deleted from " + on + " and turned off."
	} else {
		logx.Infof("settings: tagger %q deleted from %s", name, on)
	}
	shell.SetSettingsChanged(w, "model-delete-"+name, modelBlocks...)
	shell.WriteActionFlash(w, "ok", msg)
}

func (s *Server) deleteRefused(w http.ResponseWriter, name, on, version string, err error) {
	var ir *refusal
	var se *worker.StatusError
	msg := "Could not delete " + name + " from " + on + ": " + workerError(on, err) + "."
	switch {
	case errors.As(err, &ir) && ir.code == "unknown_worker":
		msg = "No worker " + on + "."
	case errors.As(err, &ir) && ir.code == worker.CodeUnknownModel:
		msg = on + " does not hold " + name + "."
	case errors.As(err, &ir) && ir.code == "job_running":
		msg = "A job is running; try again when it finishes."
	case errors.As(err, &ir):
		msg = "Could not delete " + name + ": " + ir.msg + "."
	case lacksRoute(err):
		s.noDelete.Store(on, version)
		msg = on + " needs monworker v1.1.0 to delete a model."
	case errors.As(err, &se) && se.Msg != "":
		msg = "Could not delete " + name + " from " + on + ": " + se.Msg + "."
	}
	if !errors.As(err, &ir) {
		logx.Warnf("settings: delete %q from %s: %v", name, on, err)
	}
	shell.WriteInlineFlash(w, "err", msg)
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

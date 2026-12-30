package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/moncore/logx"
)

// The click-for-more is bounded too: a {md5} template hashes each file
// that has no digest yet.
const (
	NamePreviewRows    = 5
	NamePreviewRowsMax = 25
	// What fits the narrower column at the dialog's declared width, so
	// the CSS ellipsis never adds a second one.
	namePreviewFrom = 36
)

// Each surface's submit parses with these same scopes, so the preview
// refuses what the submit would.
var namePreviewScopes = map[string]struct{ folder, name files.Scope }{
	"place":       {files.ScopeMove, files.ScopeRename},
	"place-batch": {files.ScopeMoveBatch, files.ScopeRenameBatch},
}

// An empty body, not a 204, when there is nothing to show: htmx does not
// swap on No Content and would leave the last render standing.
func (s *Library[C]) NamePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("scope") == "upload" {
		s.uploadDestPreview(r.Context(), w, q.Get("folder"), q.Get("name"))
		return
	}
	scope, known := namePreviewScopes[q.Get("scope")]
	if !known {
		return
	}
	rawFolder, wantFolder := strings.TrimSpace(q.Get("folder")), q.Has("folder")
	rawName := strings.TrimSpace(q.Get("name"))
	folderTmpl, err := files.ParseNameTemplate(rawFolder, scope.folder)
	if err != nil {
		s.renderNamePreviewError(w, "folder", err.Error())
		return
	}
	var nameTmpl *files.NameTemplate
	if scope.name == files.ScopeRenameBatch {
		// The job's own parser, so a plain base name gets the implicit
		// {n} here too.
		nameTmpl, err = files.ParseBatchRenameTemplate(rawName)
	} else {
		nameTmpl, err = files.ParseNameTemplate(rawName, scope.name)
	}
	if err != nil {
		s.renderNamePreviewError(w, "name", err.Error())
		return
	}
	if !wantFolder && nameTmpl == nil {
		return
	}

	want := NamePreviewRows
	if n, _ := strconv.Atoi(q.Get("rows")); n > want {
		want = min(n, NamePreviewRowsMax)
	}
	var ids []int64
	if q.Get("kind") == "search" {
		ids = s.searchPreviewIDs(r, want)
	} else {
		ids = s.namePreviewIDs(q["ids"], want)
	}
	if len(ids) == 0 {
		return
	}
	total, _ := strconv.Atoi(q.Get("total"))
	if total == 0 && q.Get("kind") == "search" {
		total = s.searchPreviewTotal(r)
	}
	total = max(total, len(ids))

	rows := make([]namePreviewRow, 0, len(ids))
	var rowErr error
	var changed bool
	md5Cap := s.previewMD5Cap()
	cx := s.Active()
	// Rows arrive in scope order, so the run's collision numbering is
	// replayed: a preview the run then renames differently would mislead.
	planned := make(map[string]bool, len(ids))
	for i, id := range ids {
		facts, factErr := cx.NameFacts(r.Context(), id, md5Cap, folderTmpl, nameTmpl)
		if factErr != nil {
			rowErr = factErr
			continue
		}
		facts.N, facts.NWidth = i+1, max(len(strconv.Itoa(total)), 2)

		var folder, name *string
		if wantFolder {
			rendered, renderErr := renderOrLiteral(folderTmpl, rawFolder, facts)
			if renderErr != nil {
				rowErr = renderErr
				continue
			}
			// Checked here because a refused submit answers with a status
			// htmx discards, leaving the dialog silent.
			if _, resolveErr := s.Boundary().ResolveSubdir(rendered); resolveErr != nil {
				s.renderNamePreviewError(w, "folder", resolveErr.Error())
				return
			}
			folder = &rendered
		}
		if nameTmpl != nil {
			rendered, renderErr := renderOrLiteral(nameTmpl, rawName, facts)
			if renderErr != nil {
				rowErr = renderErr
				continue
			}
			name = &rendered
		}
		dest, _, destErr := files.PlannedPath(s.Db(), s.Boundary(), id, folder, name, planned)
		if destErr != nil {
			rowErr = destErr
			continue
		}
		from := namePath(facts.Folder, facts.Base)
		to := namePath(files.FolderPath(cx.GalleryPath, dest), filepath.Base(dest))
		changed = changed || from != to
		rows = append(rows, namePreviewRow{From: elideMiddle(from, namePreviewFrom), FromFull: from, To: to})
	}
	if len(rows) == 0 {
		if rowErr != nil {
			s.renderNamePreviewError(w, "", rowErr.Error())
		}
		return
	}
	if !changed {
		return
	}
	caption := ""
	if total > len(rows) {
		caption = fmt.Sprintf("first %d of %d, in scope order", len(rows), total)
	}
	more := len(rows) == want && total > len(rows) && want < NamePreviewRowsMax
	note := ""
	if total > 1 && wantFolder && folderTmpl.PerImage() {
		note = fmt.Sprintf("a folder per image, up to %d new ones", total)
	}
	s.renderNamePreview(w, caption, note, rows, more)
}

// Counted in runes: a byte cut could split a character.
func elideMiddle(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	head := max / 3
	return string(r[:head]) + "..." + string(r[len(r)-(max-head-3):])
}

func renderOrLiteral(tmpl *files.NameTemplate, literal string, facts files.NameFacts) (string, error) {
	if !tmpl.HasTokens() {
		return literal, nil
	}
	return tmpl.Render(facts)
}

type namePreviewRow struct{ From, FromFull, To string }

// Previews run per keystroke, so a file past the size cap is not hashed
// for {md5}.
func (s *Library[C]) previewMD5Cap() int64 { return int64(s.MaxFileSizeMB()) * 1024 * 1024 }

func namePath(dir, base string) string {
	if dir == "" {
		return base
	}
	return dir + "/" + base
}

func (s *Library[C]) renderNamePreview(w http.ResponseWriter, caption, note string, rows []namePreviewRow, more bool) {
	s.RenderTemplate(w, "partials/name_preview.html", map[string]any{
		"Caption":  caption,
		"Note":     note,
		"Rows":     rows,
		"More":     more,
		"NextRows": NamePreviewRowsMax,
	})
}

func (s *Library[C]) renderNamePreviewError(w http.ResponseWriter, field, msg string) {
	s.RenderTemplate(w, "partials/name_preview.html", map[string]any{
		"Field": field,
		"Error": msg,
	})
}

func (s *Library[C]) uploadDestPreview(ctx context.Context, w http.ResponseWriter, folder, name string) {
	folderTmpl, err := files.ParseNameTemplate(folder, files.ScopeUploadFolder)
	if err != nil {
		s.renderNamePreviewError(w, "folder", err.Error())
		return
	}
	nameTmpl, err := files.ParseNameTemplate(name, files.ScopeUploadName)
	if err != nil {
		s.renderNamePreviewError(w, "name", err.Error())
		return
	}
	ids := s.namePreviewIDs(nil, 1)
	if (folderTmpl == nil && nameTmpl == nil) || len(ids) == 0 {
		return
	}
	facts, err := s.Active().NameFacts(ctx, ids[0], s.previewMD5Cap(), folderTmpl, nameTmpl)
	if err != nil {
		s.renderNamePreviewError(w, "", err.Error())
		return
	}

	base := facts.Base
	if nameTmpl != nil {
		if base, err = nameTmpl.Render(facts); err != nil {
			s.renderNamePreviewError(w, "name", err.Error())
			return
		}
		if onDisk := filepath.Ext(facts.Base); !strings.EqualFold(filepath.Ext(base), onDisk) {
			base += onDisk
		}
	}
	to := base
	if folderTmpl != nil {
		dir, dirErr := folderTmpl.Render(facts)
		if dirErr != nil {
			s.renderNamePreviewError(w, "folder", dirErr.Error())
			return
		}
		to = namePath(dir, base)
	}
	s.renderNamePreview(w, "a file arriving now", "", []namePreviewRow{{From: facts.Base, FromFull: facts.Base, To: to}}, false)
}

func (s *Library[C]) IngestNaming(galleryName string) files.Naming {
	g := s.conf().Gallery
	on, folder, name := g.RenameOnIngest, g.DefaultUploadFolder, g.DefaultUploadName
	if !on {
		return files.Naming{}
	}
	return files.IngestNaming(galleryName, folder, name)
}

// No name half: the extract, the generated pages and the collection's
// archive name their own output, carrying page order or generation time.
func (s *Library[C]) ReceivedNaming(galleryName string) (writeDir string, n files.Naming) {
	folder := s.conf().Gallery.DefaultUploadFolder
	return files.ReceivedNaming(galleryName, "", strings.TrimSpace(folder), "")
}

// A search scope is read from its first match in view order, as the run
// numbers it, rather than from whatever page the grid shows.
func (s *Library[C]) searchPreviewIDs(r *http.Request, want int) []int64 {
	q := r.URL.Query()
	seed, _ := strconv.ParseInt(q.Get("seed"), 10, 64)
	sortStr, orderStr := search.ResolveSort(q.Get("q"), q.Get("sort"), q.Get("order"))
	sc := search.NewScope(search.Parse(q.Get("q")), s.ReadRatingCookie(r)).InViewOrder(sortStr, orderStr, seed)
	ids, err := sc.FirstIDs(s.Source(), want)
	if err != nil {
		logx.Warnf("name preview search: %v", err)
	}
	return ids
}

// The page sends no total while its count loads; {n}'s width needs one.
func (s *Library[C]) searchPreviewTotal(r *http.Request) int {
	q := r.URL.Query()
	queryStr := q.Get("q")
	sortStr, orderStr := search.ResolveSort(queryStr, q.Get("sort"), q.Get("order"))
	sortStr = cmp.Or(sortStr, search.DefaultSort)
	sq := viewQuery(search.Parse(queryStr), queryStr, sortStr, cmp.Or(orderStr, search.DefaultOrder(sortStr)), s.ResolveCeiling(r, s.Active()))
	sq.RandomSeed, _ = strconv.ParseInt(q.Get("seed"), 10, 64)
	n, err := search.Count(r.Context(), s.Source(), sq)
	if err != nil {
		logx.Warnf("name preview count: %v", err)
	}
	return n
}

func (s *Library[C]) namePreviewIDs(raw []string, want int) []int64 {
	ids := parseIDList(raw)
	if len(ids) > want {
		ids = ids[:want]
	}
	if len(ids) > 0 {
		return ids
	}
	var id int64
	if err := s.Db().Read.QueryRow(
		`SELECT id FROM images WHERE is_missing = 0 ORDER BY id DESC LIMIT 1`,
	).Scan(&id); err != nil {
		return nil
	}
	return []int64{id}
}

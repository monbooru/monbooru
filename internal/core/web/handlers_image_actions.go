package web

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/jobs"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/loader"
)

func (s *Library[C]) RatingCeilingPost(w http.ResponseWriter, r *http.Request) {
	level := cmp.Or(r.URL.Query().Get("level"), r.FormValue("level"))
	s.WriteRatingCookie(w, r, level)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) ViewPrefsPost(w http.ResponseWriter, r *http.Request) {
	if v := r.FormValue("page_size"); v != "" {
		if v == "default" {
			v = ""
		} else if n, err := strconv.Atoi(v); err != nil || !slices.Contains(PageSizeOptions, n) {
			http.Error(w, "unknown page size", http.StatusBadRequest)
			return
		}
		setPrefCookie(w, r, s.cookie(pageSizeKey), v)
	}
	if v := r.FormValue("thumb"); v != "" {
		if v != "s" && v != "m" && v != "l" {
			http.Error(w, "unknown thumbnail size", http.StatusBadRequest)
			return
		}
		setPrefCookie(w, r, s.cookie(thumbSizeKey), v)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Library[C]) toggleBoolColumn(w http.ResponseWriter, r *http.Request, flag item.ImageFlag, button func(on bool), oob func(*http.Request, *gallery.Gallery) string) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	cx := s.Active()
	on, err := cx.ToggleFlag(id, flag)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			shell.HXRefuse(w, r, http.StatusNotFound, "This image is gone; reload the page.")
			return
		}
		shell.HXRefuse(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	button(on)
	if oob != nil {
		_, _ = w.Write([]byte(oob(r, cx)))
	}
}

func (s *Library[C]) ToggleFavorite(w http.ResponseWriter, r *http.Request) {
	s.toggleBoolColumn(w, r, item.FlagFavorited, func(on bool) {
		s.RenderTemplate(w, "fav_btn", map[string]any{"On": on, "Burst": on})
	}, nil)
}

func (s *Library[C]) ToggleInbox(w http.ResponseWriter, r *http.Request) {
	s.toggleBoolColumn(w, r, item.FlagInbox, func(on bool) {
		button := `<button type="submit" id="inbox-btn" class="btn-inbox" title="Send to inbox (i)">Back to inbox</button>`
		if on {
			button = `<button type="submit" id="inbox-btn" class="btn-inbox active" title="Archive (i)">Archive</button>`
		}
		_, _ = w.Write([]byte(button))
	}, s.InboxNavOOB)
}

// Only the count span is swapped: the link's classes depend on a search
// this POST doesn't carry.
func (s *Library[C]) InboxNavOOB(r *http.Request, cx *gallery.Gallery) string {
	n, err := cx.InboxCountUnder(s.ResolveCeiling(r, cx))
	if err != nil {
		return ""
	}
	suffix := ""
	if n > 0 {
		suffix = fmt.Sprintf(" (%d)", n)
	}
	return fmt.Sprintf(`<span id="inbox-nav-count" hx-swap-oob="true">%s</span>`, suffix)
}

func (s *Library[C]) DeleteImage(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}

	back := ParseBackContext(r)

	// Before the delete: the neighbours can't be found once this row is gone.
	var prevID, nextID *int64
	refID, sortStr, orderStr, walk := back.Walk(r, id)
	if walk {
		prevID, nextID = s.FindAdjacentImages(r.Context(), id, back.Q, sortStr, orderStr, back.Seed, s.ResolveCeiling(r, s.Active()))
	}

	res, err := s.Active().DeleteImages(context.Background(), []int64{id}, gallery.DeleteOptions{}, nil)
	if errors.Is(err, files.ErrRootUnreadable) {
		shell.FlashHeaderErr(w, http.StatusServiceUnavailable, "Delete unavailable: gallery path is unreadable.")
		return
	}
	if err != nil {
		logx.Errorf("delete image %d: %v", id, err)
		shell.FlashHeaderErr(w, http.StatusInternalServerError, "Delete failed; check server log.")
		return
	}
	if len(res.Deleted) == 0 {
		shell.FlashHeaderErr(w, http.StatusNotFound, fmt.Sprintf("Image #%d is already gone.", id))
		return
	}

	redirectURL := ""
	switch {
	case refID != nil:
		redirectURL = back.DetailURL(*refID)
	case nextID != nil:
		redirectURL = back.DetailURL(*nextID)
	case prevID != nil:
		redirectURL = back.DetailURL(*prevID)
	default:
		redirectURL = back.GalleryURL()
	}

	flashText := fmt.Sprintf("Deleted image #%d%s.", id, keptChanged(res.Changed))
	if shell.IsHTMXRequest(r) {
		// A redirect would push a history entry that drops the ref chain; the
		// client goes back instead, the fallback serving a tab with no history.
		if refID != nil {
			shell.SetFlashHeader(w, flashText, "ok", map[string]any{
				"delete-go-back": map[string]any{"fallback": redirectURL},
			})
			w.WriteHeader(http.StatusOK)
			return
		}
		shell.SetFlashHeader(w, flashText, "ok", nil)
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

func (s *Library[C]) PromoteCanonical(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	// Not shell.ExternalErr: the form is hx-swap="none", so htmx shows only the header.
	requested := r.FormValue("path")
	if requested == "" {
		shell.HXRefuse(w, r, http.StatusBadRequest, "path required")
		return
	}

	// Tracked aliases only: any other path lets serveImageFile serve that file.
	var newCanonical string
	err := s.Db().Read.QueryRow(
		`SELECT path FROM image_paths WHERE image_id = ? AND path = ?`,
		id, requested,
	).Scan(&newCanonical)
	if errors.Is(err, sql.ErrNoRows) {
		shell.HXRefuse(w, r, http.StatusBadRequest, "path is not an alias of this image")
		return
	}
	if err != nil {
		shell.HXRefuse(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	if _, statErr := os.Stat(newCanonical); statErr != nil {
		shell.HXRefuse(w, r, http.StatusBadRequest, "cannot set canonical: file is missing on disk")
		return
	}

	if err := s.Active().Edit(func(d *db.DB) error { return files.PromoteCanonicalByPath(d, s.Boundary(), id, newCanonical) }); err != nil {
		code := http.StatusInternalServerError
		if errors.As(err, new(files.Exclusion)) {
			code = http.StatusBadRequest
		}
		shell.HXRefuse(w, r, code, err.Error())
		return
	}
	shell.HXDone(w, r, "Canonical path updated.", "", fmt.Sprintf("/images/%d", id))
}

const MaxImageNoteLen = 10000

func (s *Library[C]) SourceMembershipAction(w http.ResponseWriter, r *http.Request, successMsg string, action func(d *db.DB, id int64, site, postID string) error) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	site := strings.TrimSpace(r.FormValue("site"))
	postID := strings.TrimSpace(r.FormValue("post_id"))
	s.ApplyImageEdit(w, r, id, successMsg, func(d *db.DB) error { return action(d, id, site, postID) })
}

// Free routes hold no lock across a peer call, so they snapshot the name.
func (s *Library[C]) ImageAndGallery(w http.ResponseWriter, r *http.Request) (int64, *gallery.Gallery, string, bool) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return 0, nil, "", false
	}
	cx := s.Active()
	if cx == nil {
		shell.ExternalErr(w, r, "no active gallery", http.StatusServiceUnavailable)
		return 0, nil, "", false
	}
	if s.PageGalleryStale(w, r, cx.Name) {
		return 0, nil, "", false
	}
	return id, cx, cx.Name, true
}

func (s *Library[C]) ImageEditDone(w http.ResponseWriter, r *http.Request, id int64, msg string) {
	shell.HXDone(w, r, msg, "", "/images/"+strconv.FormatInt(id, 10))
}

func (s *Library[C]) ApplyImageEdit(w http.ResponseWriter, r *http.Request, id int64, msg string, edit func(*db.DB) error) {
	if !s.ImageExists(id) {
		shell.ExternalErr(w, r, "image not found", http.StatusNotFound)
		return
	}
	if err := s.Active().Edit(edit); err != nil {
		shell.ExternalErr(w, r, err.Error(), s.ImageEditStatus(err))
		return
	}
	s.ImageEditDone(w, r, id, msg)
}

func (s *Library[C]) ImageEditStatus(err error) int {
	if s.O.EditStatus != nil {
		if status := s.O.EditStatus(err); status != 0 {
			return status
		}
	}
	return http.StatusInternalServerError
}

func (s *Library[C]) ImageExists(id int64) bool {
	var one int
	return s.Db().Read.QueryRow(`SELECT 1 FROM images WHERE id = ?`, id).Scan(&one) == nil
}

func (s *Library[C]) SetNote(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	if utf8.RuneCountInString(note) > MaxImageNoteLen {
		shell.ExternalErr(w, r, fmt.Sprintf("note too long (max %d chars)", MaxImageNoteLen), http.StatusBadRequest)
		return
	}
	if err := item.SetNote(s.Db(), id, note); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			shell.ExternalErr(w, r, "image not found", http.StatusNotFound)
			return
		}
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	shell.HXDone(w, r, "Note updated.", "", "/images/"+strconv.FormatInt(id, 10))
}

func (s *Library[C]) PreviewMarkup(w http.ResponseWriter, r *http.Request) {
	if _, ok := shell.IDAndForm(w, r); !ok {
		return
	}
	s.RenderTemplate(w, "partials/markup_preview.html", s.renderMarkup(r.FormValue("body")))
}

func (s *Library[C]) SetCollection(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	name, ok := shell.RequiredFormExternal(w, r, "collection", "collection label required")
	if !ok {
		return
	}
	if utf8.RuneCountInString(name) > loader.MaxCollection {
		shell.ExternalErr(w, r, fmt.Sprintf("collection too long (max %d chars)", loader.MaxCollection), http.StatusBadRequest)
		return
	}
	var order *int
	if raw := strings.TrimSpace(r.FormValue("collection_order")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			shell.ExternalErr(w, r, "order must be an integer or empty", http.StatusBadRequest)
			return
		}
		if n < 1 {
			shell.ExternalErr(w, r, "order must be 1 or higher", http.StatusBadRequest)
			return
		}
		order = &n
	}
	prev := strings.TrimSpace(r.FormValue("prev"))
	if err := s.Active().Edit(func(d *db.DB) error {
		if prev != "" && !strings.EqualFold(prev, name) {
			return collections.RenameCollectionMembership(d, id, prev, name, order)
		}
		return collections.AddCollectionMembership(d, id, name, order)
	}); err != nil {
		shell.ExternalErr(w, r, err.Error(), http.StatusInternalServerError)
		return
	}
	s.ImageEditDone(w, r, id, "Collection updated.")
}

func (s *Library[C]) RemoveCollection(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	name, ok := shell.RequiredFormExternal(w, r, "collection", "collection label required")
	if !ok {
		return
	}
	s.ApplyImageEdit(w, r, id, "Collection removed.", func(d *db.DB) error { return collections.RemoveCollectionMembership(d, id, name) })
}

func (s *Library[C]) DeleteAlias(w http.ResponseWriter, r *http.Request) {
	id, ok := shell.PathInt64(w, r, "id")
	if !ok {
		return
	}
	pathID, ok := shell.PathInt64(w, r, "pathID")
	if !ok {
		return
	}

	var isCanon int
	if err := s.Db().Read.QueryRow(
		`SELECT is_canonical FROM image_paths WHERE id = ? AND image_id = ?`, pathID, id,
	).Scan(&isCanon); err != nil {
		shell.FlashHeaderErr(w, http.StatusNotFound, "That copy is no longer listed.")
		return
	}
	if isCanon == 1 {
		shell.FlashHeaderErr(w, http.StatusBadRequest, "The canonical path cannot be deleted.")
		return
	}

	res, err := s.Active().DeleteCopies(context.Background(), []int64{pathID}, nil)
	if err != nil {
		logx.Warnf("delete alias %d: %v", pathID, err)
		shell.FlashHeaderErr(w, http.StatusInternalServerError, "Delete failed; check server log.")
		return
	}
	if len(res.Kept) > 0 {
		replyKeptCopy(w, r, res.Kept[0])
		return
	}

	if shell.IsHTMXRequest(r) {
		// Empty body for HTMX outerHTML swap - removes the row.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(""))
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/images/%d", id), http.StatusSeeOther)
}

// A 204 under htmx swaps nothing, so the refused copy's row stays listed.
func replyKeptCopy(w http.ResponseWriter, r *http.Request, k gallery.KeptCopy) {
	msg := fmt.Sprintf("Kept %s: %v.", k.Path, k.Reason)
	if !shell.IsHTMXRequest(r) {
		shell.FlashStatus(w, http.StatusConflict, msg)
		return
	}
	shell.SetFlashHeader(w, msg, "err", nil)
	w.WriteHeader(http.StatusNoContent)
}

// A move job even for one image: the watcher suppression hangs off it.
func (s *Library[C]) singleImageMoveJob(w http.ResponseWriter, r *http.Request, op func(id int64) (summary string, answered bool, err error)) {
	id, ok := shell.IDAndForm(w, r)
	if !ok {
		return
	}
	if !s.StartJob(w, jobs.JobTypeMove) {
		return
	}
	s.Active().WaitIngests(s.Jobs.Context())
	summary, answered, err := op(id)
	if err != nil {
		s.Jobs.Fail(err.Error())
		shell.ExternalErr(w, r, err.Error(), http.StatusBadRequest)
		return
	}
	s.Jobs.Complete(summary)
	if answered {
		return
	}
	if shell.IsHTMXRequest(r) {
		shell.SetFlashHeader(w, summary, "ok", nil)
		w.Header().Set("HX-Redirect", fmt.Sprintf("/images/%d", id))
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/images/%d", id), http.StatusSeeOther)
}

// No folder field keeps the folder; an empty one means the gallery root.
func (s *Library[C]) PlaceImage(w http.ResponseWriter, r *http.Request) {
	if !shell.ParseFormOK(w, r) {
		return
	}
	var rawFolder *string
	if r.Form.Has("folder") {
		v := r.FormValue("folder")
		rawFolder = &v
	}
	inline := r.FormValue("inline") == "1"
	p, parseErr := gallery.ParsePlacement(rawFolder, r.FormValue("name"), false)

	s.singleImageMoveJob(w, r, func(id int64) (string, bool, error) {
		if parseErr != nil {
			return "", false, parseErr
		}
		folder, name, err := s.Active().Destination(r.Context(), p, 0, 1, id)
		if err != nil {
			return "", false, err
		}
		res, err := s.Active().PlaceImage(id, folder, name)
		if err != nil {
			return "", false, err
		}
		newBase := filepath.Base(res.NewCanonicalPath)
		// From the result: a plain move still submits the row's name.
		_, _, past := placeVerbs(res.Moved, res.Renamed)
		summary := fmt.Sprintf("%s image to %s.", titleCase(past), namePath(res.NewFolderPath, newBase))
		if inline {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(newBase))
			return summary, true, nil
		}
		return summary, false, nil
	})
}

func placeVerbs(folder, name bool) (verb, gerund, past string) {
	switch {
	case folder && name:
		return "file", "filing", "moved and renamed"
	case name:
		return "rename", "renaming", "renamed"
	default:
		return "move", "moving", "moved"
	}
}

func titleCase(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

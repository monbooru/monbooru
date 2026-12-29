package web

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monbooru/internal/core/relations"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/app/shell"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/plugin"
)

var ValidOrderModes = map[string]bool{
	"smallest_distance_first": true,
	"largest_file_first":      true,
	"random":                  true,
}

var validDetectors = map[string]bool{
	"phash": true,
	"tags":  true,
	"both":  true,
}

type SessionPairView struct {
	A               sessionImageView
	B               sessionImageView
	Distance        int
	Source          string
	Score           float64
	LeftID          int64
	SharedAncestor  int64
	AncestorHidden  bool
	LeftAOriginalID int64
	LeftAHasTags    bool
	LeftAHasSources bool
	LeftBOriginalID int64
	LeftBHasTags    bool
	LeftBHasSources bool
	LeftAGroupNote  string
	LeftBGroupNote  string
}

func (v SessionPairView) ScorePercent() int { return int(math.Round(v.Score * 100)) }

func (v SessionPairView) FromTags() bool {
	return v.Source == relations.SourceTags || v.Source == relations.SourceBoth
}

type sessionImageView struct {
	ID int64
	// Ext is the medium's part of the side, as the core reads it.
	Ext      any
	FileSize int64
	Filename string
	FileType string
}

func (s *Library[C]) SessionPage(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.RequireActive(w, r)
	if !ok {
		return
	}
	order := r.URL.Query().Get("order")
	if order == "" {
		order = cx.RelationsSvc.SessionOrder()
	}
	if !ValidOrderModes[order] {
		order = "smallest_distance_first"
	}
	if ValidOrderModes[r.URL.Query().Get("order")] {
		// Only a valid ?order= is saved, so a bogus one cannot replace
		// the stored mode with the fallback.
		cx.RelationsSvc.SetSessionOrder(order)
	}
	// Unlike the order, the scope is not stored: it lasts one sitting.
	tagPairs := s.O.TagPairs != nil && s.O.TagPairs()
	detector := "phash"
	if tagPairs {
		detector = "both"
		if v := r.URL.Query().Get("detector"); validDetectors[v] {
			detector = v
		}
	}
	ceiling := s.ResolveCeiling(r, cx)
	pinA, _ := strconv.ParseInt(r.URL.Query().Get("a"), 10, 64)
	pinB, _ := strconv.ParseInt(r.URL.Query().Get("b"), 10, 64)
	pair, counts, err := LoadNextPair(cx, order, detector, ceiling, pinA, pinB)
	if err != nil {
		logx.Warnf("session next pair: %v", err)
		http.Error(w, "load pair", http.StatusInternalServerError)
		return
	}
	var leftFacts, rightFacts RelationCompareFacts
	var sharedTags []tags.SharedTag
	var sharedTotal int
	if pair != nil {
		leftID := pair.LeftID
		rightID := pair.A.ID
		if leftID == pair.A.ID {
			rightID = pair.B.ID
		}
		leftFacts, rightFacts, err = LoadCompareFacts(cx, leftID, rightID)
		if err != nil {
			logx.Debugf("session compare facts: %v", err)
		}
		if pair.FromTags() {
			visible, _ := cx.VisibleCount()
			shared, total, sErr := tags.SharedTags(cx.DB, leftID, rightID, sharedTagsShown, visible)
			if sErr != nil {
				logx.Debugf("session shared tags: %v", sErr)
			}
			sharedTags, sharedTotal = shared, total
		}
		if src, ok, sErr := relations.CommonDerivativeAncestor(cx.DB, pair.A.ID, pair.B.ID); sErr != nil {
			logx.Debugf("session shared ancestor: %v", sErr)
		} else if ok {
			pair.SharedAncestor = src
			pair.AncestorHidden = s.aboveCeiling(r, 0, []int64{src})[src]
		}
		origA, hasTagsA, hasSourcesA, err := cx.RelationsSvc.DuplicateCandidateDetails(pair.A.ID, pair.B.ID)
		if err != nil {
			logx.Debugf("session duplicate preview: %v", err)
		}
		origB, hasTagsB, hasSourcesB, err := cx.RelationsSvc.DuplicateCandidateDetails(pair.B.ID, pair.A.ID)
		if err != nil {
			logx.Debugf("session duplicate preview: %v", err)
		}
		pair.LeftAOriginalID = origA
		pair.LeftAHasTags = hasTagsA
		pair.LeftAHasSources = hasSourcesA
		pair.LeftBOriginalID = origB
		pair.LeftBHasTags = hasTagsB
		pair.LeftBHasSources = hasSourcesB
		groupA, err := cx.RelationsSvc.DuplicateOriginalOf(pair.A.ID)
		if err != nil {
			logx.Debugf("session duplicate preview: %v", err)
		}
		groupB, err := cx.RelationsSvc.DuplicateOriginalOf(pair.B.ID)
		if err != nil {
			logx.Debugf("session duplicate preview: %v", err)
		}
		pair.LeftAGroupNote = duplicateGroupNote(pair.A.ID, pair.B.ID, origA, groupA, groupB)
		pair.LeftBGroupNote = duplicateGroupNote(pair.B.ID, pair.A.ID, origB, groupB, groupA)
	}
	s.RenderTemplate(w, "relations_session.html", sessionPageData{
		BaseData:        s.Base(r, "relations", "Session - "+s.AppName()),
		Pair:            pair,
		Remaining:       counts.Open,
		HiddenByCeiling: counts.HiddenByCeiling,
		Skipped:         counts.Skipped,
		Ceiling:         ceiling.Level(),
		Order:           order,
		Detector:        detector,
		TagPairs:        tagPairs,
		CanRollback:     cx.RelationsSvc.HasUndo(),
		Left:            leftFacts,
		Right:           rightFacts,
		SharedTags:      sharedTags,
		SharedTagsTotal: sharedTotal,
		Plugins:         s.PluginSlots(r, plugins.Place{}, plugin.SlotRelationsActions, plugin.SlotRelationsPanel),
	})
}

func duplicateGroupNote(left, right, original, leftOriginal, rightOriginal int64) string {
	switch {
	case original == 0 || original == left || leftOriginal == rightOriginal:
		return ""
	case leftOriginal != 0 && rightOriginal != 0:
		return fmt.Sprintf("#%d and #%d are in two duplicate groups. The groups merge and #%d stays the original.", left, right, original)
	case rightOriginal != 0:
		return fmt.Sprintf("#%d is already a duplicate of #%d. #%d joins that group and #%d stays the original.", right, original, left, original)
	default:
		return fmt.Sprintf("#%d is already a duplicate of #%d. #%d joins that group and #%d stays the original.", left, original, right, original)
	}
}

const sharedTagsShown = 6

type sessionPageData struct {
	BaseData
	Pair            *SessionPairView
	Remaining       int
	HiddenByCeiling int
	Skipped         int
	Ceiling         string
	CanRollback     bool
	Order           string
	Detector        string
	TagPairs        bool
	Left            RelationCompareFacts
	Right           RelationCompareFacts
	SharedTags      []tags.SharedTag
	SharedTagsTotal int
	Plugins         PluginSlotView
}

func LoadNextPair(cx *gallery.Gallery, order, detector string, ceiling *Ceiling, pinA, pinB int64) (*SessionPairView, relations.QueueCounts, error) {
	var rank *int
	if r, active := ceiling.RankCeiling(); active {
		rank = &r
	}
	counts, err := cx.RelationsSvc.QueueCountsFor(detector, rank)
	if err != nil {
		return nil, counts, err
	}
	pinned := pinA > 0 && pinB > 0
	if counts.Open == 0 && !pinned {
		return nil, counts, nil
	}
	pair, err := cx.RelationsSvc.NextPair(order, detector, rank, pinA, pinB)
	if err != nil || pair == nil {
		return nil, counts, err
	}

	view := SessionPairView{
		Distance: pair.Distance, Source: pair.Source, Score: pair.Score,
		A: sessionImageView{
			ID: pair.A.ID, Ext: pair.A.Ext,
			FileSize: pair.A.FileSize, FileType: pair.A.FileType,
			Filename: filepath.Base(pair.A.CanonicalPath),
		},
		B: sessionImageView{
			ID: pair.B.ID, Ext: pair.B.Ext,
			FileSize: pair.B.FileSize, FileType: pair.B.FileType,
			Filename: filepath.Base(pair.B.CanonicalPath),
		},
	}
	// The larger file is the likelier original; a tag match is more
	// likely a derivative, so the older image leads - A, as the queue
	// stores a pair in id order.
	view.LeftID = view.A.ID
	if view.Source != relations.SourceTags &&
		(view.B.FileSize > view.A.FileSize ||
			(view.B.FileSize == view.A.FileSize && view.B.ID < view.A.ID)) {
		view.LeftID = view.B.ID
	}
	return &view, counts, nil
}

type RelationCompareFacts struct {
	ImageID         int64
	ResolutionW     int64
	ResolutionH     int64
	FileSize        int64
	Path            string
	AddedAt         string
	TagCount        int
	UniqueTags      []compareTag
	UniqueTagsTotal int
	Format          string
	Collection      string
	PageCount       int
}

type compareTag struct {
	Name     string
	Category string
	Color    string
}

func LoadCompareFacts(cx *gallery.Gallery, leftID, rightID int64) (RelationCompareFacts, RelationCompareFacts, error) {
	left := RelationCompareFacts{ImageID: leftID}
	right := RelationCompareFacts{ImageID: rightID}
	if err := scanCompareFacts(cx, leftID, &left); err != nil {
		return left, right, err
	}
	if err := scanCompareFacts(cx, rightID, &right); err != nil {
		return left, right, err
	}
	const shown = 5
	var err error
	left.UniqueTags, right.UniqueTags, left.UniqueTagsTotal, right.UniqueTagsTotal, err = loadTagDelta(cx, leftID, rightID, shown)
	return left, right, err
}

func scanCompareFacts(cx *gallery.Gallery, id int64, dst *RelationCompareFacts) error {
	var addedAt, canonical string
	if err := cx.DB.Read.QueryRow(
		`SELECT COALESCE(width, 0), COALESCE(height, 0), file_size, ingested_at, canonical_path, series, COALESCE(page_count, 0)
		 FROM images WHERE id = ?`, id,
	).Scan(&dst.ResolutionW, &dst.ResolutionH, &dst.FileSize, &addedAt, &canonical, &dst.Collection, &dst.PageCount); err != nil {
		return err
	}
	dst.AddedAt = HumanISODate(addedAt)
	dst.Path = canonical
	if dot := strings.LastIndexByte(canonical, '.'); dot >= 0 {
		dst.Format = strings.ToLower(canonical[dot:])
	}
	dst.TagCount = countTags(cx, id)
	return nil
}

// limit caps each side's list; the totals count every tag the side holds alone.
func loadTagDelta(cx *gallery.Gallery, leftID, rightID int64, limit int) (left, right []compareTag, leftTotal, rightTotal int, err error) {
	type deltaRow struct {
		owner int64
		total int
		compareTag
	}
	rows, err := db.QueryAll(cx.DB.Read, db.ScanRow(func(r *deltaRow) []any {
		return []any{&r.owner, &r.total, &r.Name, &r.Category, &r.Color}
	}), `
		WITH delta AS (
			SELECT it.tag_id, MAX(it.image_id) AS owner_id
			FROM image_tags it
			LEFT JOIN tags t ON t.id = it.tag_id
			LEFT JOIN tag_categories tc ON tc.id = t.category_id
			WHERE it.image_id IN (?, ?)
			  AND (tc.name IS NULL OR tc.name != 'rating')
			GROUP BY it.tag_id
			HAVING COUNT(*) = 1
		), ranked AS (
			SELECT delta.owner_id, t.name, COALESCE(tc.name, '') AS category, COALESCE(tc.color, '') AS color,
			       ROW_NUMBER() OVER (PARTITION BY delta.owner_id ORDER BY t.name) AS rn,
			       COUNT(*) OVER (PARTITION BY delta.owner_id) AS total
			FROM delta
			JOIN tags t ON t.id = delta.tag_id
			LEFT JOIN tag_categories tc ON tc.id = t.category_id
		)
		SELECT owner_id, total, name, category, color
		FROM ranked
		WHERE rn <= ?
		ORDER BY owner_id, rn`, leftID, rightID, limit)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	for _, r := range rows {
		r.Color = tags.SafeCategoryColor(r.Color)
		switch r.owner {
		case leftID:
			left = append(left, r.compareTag)
			leftTotal = r.total
		case rightID:
			right = append(right, r.compareTag)
			rightTotal = r.total
		}
	}
	return left, right, leftTotal, rightTotal, nil
}

func countTags(cx *gallery.Gallery, id int64) int {
	var n int
	if err := cx.DB.Read.QueryRow(`SELECT COUNT(*) FROM image_tags WHERE image_id = ?`, id).Scan(&n); err != nil {
		return 0
	}
	return n
}

func (s *Library[C]) SessionDecidePost(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.RelationsForm(w, r)
	if !ok {
		return
	}
	a, ok := shell.FormInt64(w, r, "a")
	if !ok {
		return
	}
	b, ok := shell.FormInt64(w, r, "b")
	if !ok {
		return
	}
	decision := r.FormValue("type")
	left := a
	if raw := r.FormValue("left"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || (v != a && v != b) {
			shell.ExternalErr(w, r, "The left image is not one of this pair. Reload the page.", http.StatusBadRequest)
			return
		}
		left = v
	}
	right := a
	if left == a {
		right = b
	}

	if decision == "skip" {
		if err := cx.RelationsSvc.SessionDecide("skip", a, b); err != nil {
			logx.Warnf("session skip: %v", err)
			writeRelationError(w, err)
			return
		}
		sessionRedirect(w, r)
		return
	}

	// Left is the original, the parent or the source; the symmetric kinds
	// ignore the order.
	err := cx.RelationsSvc.SessionDecide(decision, left, right)
	if errors.Is(err, relations.ErrUnknownKind) {
		shell.ExternalErr(w, r, "Unknown decision.", http.StatusBadRequest)
		return
	}
	if err != nil {
		writeRelationError(w, err)
		return
	}
	if err := cx.RelationsSvc.DropQueuedPair(a, b); err != nil {
		logx.Warnf("session queue drop: %v", err)
	}
	if decision == "duplicate" && writeDuplicatePostDecideHeaders(w, cx, left, right) {
		return
	}
	sessionRedirect(w, r)
}

func writeDuplicatePostDecideHeaders(w http.ResponseWriter, cx *gallery.Gallery, left, right int64) bool {
	var gid int64
	if err := cx.DB.Read.QueryRow(`
		SELECT g.id
		FROM dup_group_members ma
		JOIN dup_group_members mb ON ma.group_id = mb.group_id
		JOIN dup_groups g ON g.id = ma.group_id
		WHERE ma.image_id = ? AND mb.image_id = ?
		LIMIT 1`, left, right,
	).Scan(&gid); err != nil {
		logx.Debugf("dup post-decide group lookup: %v", err)
		return false
	}
	nonOriginal := right
	w.Header().Set("X-Relations-Post-Decision", "duplicate-cleanup")
	w.Header().Set("X-Relations-Duplicate-ID", strconv.FormatInt(nonOriginal, 10))
	w.Header().Set("X-Relations-Duplicate-GroupID", strconv.FormatInt(gid, 10))
	w.WriteHeader(http.StatusNoContent)
	return true
}

// SessionRollbackPost puts back what the last decision changed. The pair it
// touched is pinned, and the walk keeps its order and its Found by scope.
func (s *Library[C]) SessionRollbackPost(w http.ResponseWriter, r *http.Request) {
	cx, ok := s.RelationsForm(w, r)
	if !ok {
		return
	}
	a, b, undone, err := cx.RelationsSvc.UndoLastSessionDecision()
	if err != nil {
		writeRelationError(w, err)
		return
	}
	q := url.Values{}
	if undone {
		q.Set("a", strconv.FormatInt(min(a, b), 10))
		q.Set("b", strconv.FormatInt(max(a, b), 10))
	}
	if order := r.FormValue("order"); ValidOrderModes[order] {
		q.Set("order", order)
	}
	if detector := r.FormValue("detector"); validDetectors[detector] {
		q.Set("detector", detector)
	}
	dest := "/relations/session"
	if enc := q.Encode(); enc != "" {
		dest += "?" + enc
	}
	shell.HXRedirect(w, r, dest)
}

func sessionRedirect(w http.ResponseWriter, r *http.Request) {
	dest := "/relations/session?order=" + url.QueryEscape(r.FormValue("order"))
	// Carried through, or a decision inside one detector's walk drops
	// back to both.
	if d := r.FormValue("detector"); validDetectors[d] {
		dest += "&detector=" + url.QueryEscape(d)
	}
	shell.HXRedirect(w, r, dest)
}

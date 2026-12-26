package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	coregallery "github.com/monbooru/monbooru/internal/core/gallery"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/gallery"
	"github.com/monbooru/monbooru/internal/markup"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monwire/loader"
)

const (
	maxAnnotationBodyLen = gallery.MaxAnnotationBodyLen
	maxAnnotations       = 500
)

func validateMaxLen(field, s string, max int) error {
	if utf8.RuneCountInString(s) > max {
		return fmt.Errorf("%s must be %d characters or less", field, max)
	}
	return nil
}

func validateImageSource(s string) error { return validateMaxLen("source", s, loader.MaxSourceLabel) }

func validateImageURL(s string) error {
	if s == "" {
		return nil
	}
	if utf8.RuneCountInString(s) > loader.MaxURL {
		return fmt.Errorf("url must be %d characters or less", loader.MaxURL)
	}
	if !gallery.ValidExternalURL(s) {
		return fmt.Errorf("url must start with http:// or https://")
	}
	return nil
}

func validateImageCollection(s string) error {
	return validateMaxLen("collection", s, loader.MaxCollection)
}

// validateCollectionName is for a name the caller picks; a push keeps a
// site's pool name as it came.
func validateCollectionName(s string) error {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return fmt.Errorf("collection must not hold a control character")
	}
	return validateImageCollection(s)
}

type provenanceJSON struct {
	loader.PostFields
}

func provenanceFromForm(r *http.Request) provenanceJSON {
	p := provenanceJSON{loader.PostFields{
		Source:                    r.FormValue(loader.FieldSource),
		PostID:                    r.FormValue(loader.FieldPostID),
		URL:                       r.FormValue(loader.FieldURL),
		ParentURL:                 r.FormValue(loader.FieldParentURL),
		Commentary:                r.FormValue(loader.FieldCommentary),
		CommentaryTranslated:      r.FormValue(loader.FieldCommentaryTranslated),
		CommentaryDText:           r.FormValue(loader.FieldCommentaryDText),
		CommentaryTranslatedDText: r.FormValue(loader.FieldCommentaryTranslatedDText),
		Original:                  r.FormValue(loader.FieldOriginal),
		PostWidth:                 atoiOrZero(r.FormValue(loader.FieldPostWidth)),
		PostHeight:                atoiOrZero(r.FormValue(loader.FieldPostHeight)),
		PostSize:                  int64(atoiOrZero(r.FormValue(loader.FieldPostSize))),
		PostExt:                   r.FormValue(loader.FieldPostExt),
	}}
	if raw := r.FormValue(loader.FieldNotes); strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &p.Notes); err != nil {
			p.Notes = nil
		}
	}
	for field, list := range map[string]*[]string{
		loader.FieldWithheldCategories: &p.WithheldCategories,
		loader.FieldWithheldTags:       &p.WithheldTags,
	} {
		if raw := r.FormValue(field); raw != "" {
			if err := json.Unmarshal([]byte(raw), list); err != nil {
				*list = nil
			}
		}
	}
	return p
}

type provenance struct {
	source     string
	postID     string
	url        string
	parentURL  string
	commentary string
	translated string
	original   string
	notes      []models.Annotation
	postFile   gallery.PostFile
	withheld   gallery.Withheld
}

// The limits apply to what is stored, after a DText body has superseded
// the plain one.
func (p provenanceJSON) read() (provenance, error) {
	if err := validateMaxLen("commentary_dtext", p.CommentaryDText, loader.MaxDText); err != nil {
		return provenance{}, err
	}
	if err := validateMaxLen("commentary_translated_dtext", p.CommentaryTranslatedDText, loader.MaxDText); err != nil {
		return provenance{}, err
	}
	v := provenance{
		source:     strings.TrimSpace(p.Source),
		postID:     strings.TrimSpace(p.PostID),
		url:        strings.TrimSpace(p.URL),
		parentURL:  strings.TrimSpace(p.ParentURL),
		commentary: commentaryFromInput(p.Commentary, p.CommentaryDText),
		translated: commentaryFromInput(p.CommentaryTranslated, p.CommentaryTranslatedDText),
		original:   strings.TrimSpace(p.Original),
		postFile:   postFileFrom(p.PostWidth, p.PostHeight, p.PostSize, p.PostExt),
		withheld:   gallery.Withheld{Categories: p.WithheldCategories, Tags: p.WithheldTags},
	}
	v.notes = annotationsFromInput(p.Notes, v.url)
	if err := validateImageSource(v.source); err != nil {
		return v, err
	}
	if err := validateMaxLen("post_id", v.postID, loader.MaxPostID); err != nil {
		return v, err
	}
	if err := validateImageURL(v.url); err != nil {
		return v, err
	}
	if err := validateImageURL(v.parentURL); err != nil {
		return v, fmt.Errorf("parent_url: %v", err)
	}
	if err := validateMaxLen("commentary", v.commentary, loader.MaxCommentary); err != nil {
		return v, err
	}
	if err := validateMaxLen("commentary_translated", v.translated, loader.MaxCommentary); err != nil {
		return v, err
	}
	if err := validateMaxLen("original", v.original, loader.MaxOriginal); err != nil {
		return v, err
	}
	if err := validateMaxLen("post_ext", v.postFile.Ext, loader.MaxPostExt); err != nil {
		return v, err
	}
	return v, nil
}

func validateCollection(collection string, order *int) error {
	if err := validateImageCollection(collection); err != nil {
		return err
	}
	if order != nil {
		if *order < 1 {
			return fmt.Errorf("collection_order must be 1 or higher")
		}
		if collection == "" {
			return fmt.Errorf("collection_order requires a non-empty collection")
		}
	}
	return nil
}

type imageResponse struct {
	ID                 int64                 `json:"id"`
	SHA256             string                `json:"sha256"`
	MD5                string                `json:"md5"`
	CanonicalPath      string                `json:"canonical_path"`
	Aliases            []string              `json:"aliases"`
	FileType           string                `json:"file_type"`
	Width              *int                  `json:"width"`
	Height             *int                  `json:"height"`
	FileSize           int64                 `json:"file_size"`
	IsFavorited        bool                  `json:"is_favorited"`
	IsInbox            bool                  `json:"is_inbox"`
	IsMissing          bool                  `json:"is_missing"`
	AutoTaggedAt       *time.Time            `json:"auto_tagged_at"`
	SourceType         string                `json:"source_type"`
	Origin             string                `json:"origin"`
	Source             string                `json:"source"`
	URL                string                `json:"url"`
	Note               string                `json:"note"`
	OriginalSource     string                `json:"original_source"`
	PageCount          *int                  `json:"page_count"`
	Series             string                `json:"collection"`
	SeriesOrder        *int                  `json:"collection_order"`
	Collections        []collectionJSON      `json:"collections,omitempty"`
	Sources            []sourceJSON          `json:"sources,omitempty"`
	Annotations        []annotationJSON      `json:"annotations,omitempty"`
	Phash              *string               `json:"phash"`
	IngestedAt         time.Time             `json:"ingested_at"`
	ThumbnailURL       string                `json:"thumbnail_url"`
	Tags               []imageTagJSON        `json:"tags"`
	TagSources         map[string][]string   `json:"tag_sources,omitempty"`
	ScheduledLookup    *bool                 `json:"scheduled_lookup,omitempty"`
	ScheduledLookupPTR *bool                 `json:"scheduled_lookup_ptr,omitempty"`
	Lookup             map[string]lookupJSON `json:"lookup,omitempty"`

	Data map[string]item.DataValue `json:"data,omitempty"`
}

type lookupJSON struct {
	LastAt     string `json:"last_at,omitempty"`
	LastResult string `json:"last_result,omitempty"`
	Attempts   int    `json:"attempts"`
	NextDueAt  string `json:"next_due_at,omitempty"`
}

type collectionJSON struct {
	Name  string `json:"name"`
	Order *int   `json:"order"`
}

type sourceJSON struct {
	Site                 string  `json:"site"`
	PostID               string  `json:"post_id,omitempty"`
	URL                  string  `json:"url"`
	Commentary           string  `json:"commentary,omitempty"`
	CommentaryTranslated string  `json:"commentary_translated,omitempty"`
	Original             string  `json:"original,omitempty"`
	Similarity           float64 `json:"similarity,omitempty"`
}

type annotationJSON struct {
	Site     string `json:"site,omitempty"`
	PostID   string `json:"post_id,omitempty"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	W        int    `json:"w"`
	H        int    `json:"h"`
	Body     string `json:"body"`
	BodyText string `json:"body_text,omitempty"`
}

const maxAnnotationBodyHTMLLen = 4 * maxAnnotationBodyLen

const maxFetchMessageLen = 1000

func firstRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// DText wins over the plain rendering: only a booru's own markup still
// says what the artist wrote.
func commentaryFromInput(plain, dtext string) string {
	if strings.TrimSpace(dtext) == "" {
		return strings.TrimSpace(plain)
	}
	body := markup.FromDText(dtext)
	// Converting can grow a body, so the cap applies to what is stored.
	return firstRunes(body, loader.MaxCommentary)
}

func annotationsFromInput(in []loader.NoteBox, postURL string) []models.Annotation {
	if len(in) > maxAnnotations {
		in = in[:maxAnnotations]
	}
	var base *url.URL
	if postURL != "" {
		base, _ = url.Parse(postURL)
	}
	out := make([]models.Annotation, 0, len(in))
	for _, n := range in {
		body := n.Body
		if n.BodyHTML != "" {
			body = markup.FromHTML(firstRunes(n.BodyHTML, maxAnnotationBodyHTMLLen), base)
		}
		body = firstRunes(body, maxAnnotationBodyLen)
		out = append(out, models.Annotation{
			X: max(n.X, 0), Y: max(n.Y, 0), W: max(n.W, 0), H: max(n.H, 0), Body: body,
		})
	}
	return out
}

type imageTagJSON struct {
	Name       string   `json:"name"`
	Category   string   `json:"category"`
	IsAuto     bool     `json:"is_auto"`
	Confidence *float64 `json:"confidence"`
	TaggerName *string  `json:"tagger_name"`
}

func makeImageResponse(g *coregallery.Gallery, img item.Image, tags []imageTagJSON, aliases []string) imageResponse {
	if tags == nil {
		tags = []imageTagJSON{}
	}
	if aliases == nil {
		aliases = []string{}
	}
	pic := models.PictureOf(img)
	return imageResponse{
		ID:             img.ID,
		SHA256:         img.SHA256,
		MD5:            img.MD5,
		CanonicalPath:  img.CanonicalPath,
		Aliases:        aliases,
		FileType:       img.FileType,
		Width:          pic.Width,
		Height:         pic.Height,
		FileSize:       img.FileSize,
		IsFavorited:    img.IsFavorited,
		IsInbox:        img.IsInbox,
		IsMissing:      img.IsMissing,
		AutoTaggedAt:   pic.AutoTaggedAt,
		SourceType:     pic.SourceType,
		Origin:         img.Origin,
		Source:         pic.Source,
		URL:            pic.URL,
		Note:           img.Note,
		OriginalSource: pic.OriginalSource,
		PageCount:      img.PageCount,
		Series:         img.Series,
		SeriesOrder:    img.SeriesOrder,
		Phash:          phashHexPtr(pic.Phash),
		IngestedAt:     img.IngestedAt,
		ThumbnailURL:   "/thumbnails/" + g.Name + "/" + strconv.FormatInt(img.ID, 10) + ".jpg",
		Tags:           tags,
	}
}

func phashHexPtr(p *int64) *string {
	if p == nil {
		return nil
	}
	s := fmt.Sprintf("%016x", uint64(*p))
	return &s
}

package galleryio

import (
	"strings"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/picture"
	"github.com/monbooru/moncore/logx"
)

// Fills only an empty note or original source and only ever raises
// is_favorited, so an existing target row keeps what it curated.
func transferProvenance(srcCx, dstCx files.Handle, srcID, dstID int64, note, originalSource string, isFav int) error {
	sources, err := picture.SourcesForImage(srcCx.DB, srcID)
	if err != nil {
		return err
	}
	for _, src := range sources {
		if src.Site == "" && src.URL == "" {
			continue
		}
		if err := picture.AddSourceMembership(dstCx.DB, dstID, src.Site, src.PostID, src.URL); err != nil {
			return err
		}
		if err := picture.SetSourceSimilarity(dstCx.DB, dstID, src.Site, src.PostID, src.Similarity); err != nil {
			return err
		}
		if _, err := picture.ApplySourceProvenance(dstCx.DB, dstID, src.Site, src.PostID, src.Commentary, src.CommentaryTranslated, src.Original, nil); err != nil {
			return err
		}
	}

	anns, err := picture.AnnotationsForImage(srcCx.DB, srcID)
	if err != nil {
		return err
	}
	// Manual boxes have no source key, so dedupe on geometry and body to
	// keep a re-transfer idempotent.
	dstAnns, err := picture.AnnotationsForImage(dstCx.DB, dstID)
	if err != nil {
		return err
	}
	type manualBox struct {
		x, y, w, h int
		body       string
	}
	haveManual := map[manualBox]bool{}
	for _, a := range dstAnns {
		if a.Manual {
			haveManual[manualBox{a.X, a.Y, a.W, a.H, a.Body}] = true
		}
	}
	byKey := map[[2]string][]models.Annotation{}
	var order [][2]string
	for _, a := range anns {
		if a.Manual {
			box := manualBox{a.X, a.Y, a.W, a.H, a.Body}
			if haveManual[box] {
				continue
			}
			if err := picture.AddManualAnnotation(dstCx.DB, dstID, a.X, a.Y, a.W, a.H, a.Body); err != nil {
				return err
			}
			haveManual[box] = true
			continue
		}
		k := [2]string{a.Site, a.PostID}
		if _, seen := byKey[k]; !seen {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], a)
	}
	for _, k := range order {
		if err := picture.ReplaceSourceAnnotations(dstCx.DB, dstID, k[0], k[1], byKey[k]); err != nil {
			return err
		}
	}

	if _, err := dstCx.DB.Write.Exec(
		`UPDATE images SET note = CASE WHEN note = '' THEN ? ELSE note END,
		                   original_source = CASE WHEN original_source = '' THEN ? ELSE original_source END,
		                   is_favorited = MAX(is_favorited, ?) WHERE id = ?`, note, originalSource, isFav, dstID); err != nil {
		return err
	}
	left, err := item.CopyPluginData(srcCx.DB, dstCx.DB, srcID, dstID)
	if err != nil {
		logx.Warnf("transfer: image %d: plugin data: %v", srcID, err)
	}
	if len(left) > 0 {
		logx.Warnf("transfer: image %d: plugin data left behind, its plugin keeps %d keys there already: %s", srcID, item.MaxPluginDataKeys, strings.Join(left, ", "))
	}
	return nil
}

package web

import (
	"context"
	"os"
	"slices"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/tags"
)

func LoadImage(ctx context.Context, database *db.DB, id int64) (*item.Image, error) {
	img, err := item.ScanImageRow(database.Read.QueryRowContext(ctx,
		`SELECT `+item.ImageRowColumns()+` FROM images i WHERE i.id = ?`, id))
	if err != nil {
		return nil, err
	}
	return &img, nil
}

func UserAndStaleTags(imageTags []tags.ImageTag) (hasUser, hasStale bool) {
	for _, t := range imageTags {
		if !t.IsAuto && t.TaggerName == "" && !t.IsImplied {
			hasUser = true
		}
		if t.Stale {
			hasStale = true
		}
		if hasUser && hasStale {
			break
		}
	}
	return hasUser, hasStale
}

func ExtraImagePaths(paths []item.ImagePath) int {
	return max(len(paths)-1, 0)
}

func LoadImagePaths(ctx context.Context, database *db.DB, b *files.Boundary, id int64) []item.ImagePath {
	paths, err := db.QueryAllContext(ctx, database.Read, db.ScanRow(func(p *item.ImagePath) []any {
		return []any{&p.ID, &p.ImageID, &p.Path, &p.IsCanonical}
	}), `SELECT id, image_id, path, is_canonical FROM image_paths WHERE image_id = ? ORDER BY is_canonical DESC, id`, id)
	if err != nil {
		return nil
	}
	// A gone file is move history, and one outside the boundary is
	// another gallery's; neither is a live duplicate.
	return slices.DeleteFunc(paths, func(p item.ImagePath) bool {
		if p.IsCanonical {
			return false
		}
		_, statErr := os.Stat(p.Path)
		return os.IsNotExist(statErr) || b.Check(p.Path) != nil
	})
}

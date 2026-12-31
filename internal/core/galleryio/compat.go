package galleryio

import (
	"archive/zip"
	"context"
	"maps"
	"slices"

	"github.com/monbooru/monbooru/internal/core/files"
	"github.com/monbooru/monbooru/internal/core/gallery"
)

func replaceFromCompatArchive(files []*zip.File, format, dbPath, thumbsPath string, b *files.Boundary, maxFileSizeMB int, run ReplaceRun) (int, error) {
	result, err := Translate(files, format)
	if err != nil {
		return 0, err
	}
	return ApplyLightReplace(
		toLightManifest(result.Manifest),
		translatedFilesFromCompat(result.Files),
		dbPath, thumbsPath, b, format, maxFileSizeMB, run,
	)
}

func mergeFromCompatArchive(ctx context.Context, cx *gallery.Gallery, files []*zip.File, format string, maxFileSizeMB int, progress func(done, total int)) (MergeResult, error) {
	result, err := Translate(files, format)
	if err != nil {
		return MergeResult{}, err
	}
	return mergeLightImages(ctx, cx, result.Manifest.Images, result.Files, format, maxFileSizeMB, progress)
}

func toLightManifest(m Manifest) LightManifest {
	return LightManifest{Version: LightManifestVersion, Images: m.Images}
}

func translatedFilesFromCompat(in map[string]*zip.File) []TranslatedFile {
	rels := slices.Sorted(maps.Keys(in))
	out := make([]TranslatedFile, 0, len(rels))
	for _, r := range rels {
		out = append(out, TranslatedFile{Rel: r, File: in[r]})
	}
	return out
}

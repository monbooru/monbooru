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
	records := make([]mergeRecord, 0, len(result.Manifest.Images))
	for _, m := range result.Manifest.Images {
		records = append(records, mergeRecord{
			SHA256:     m.SHA256,
			Tags:       m.Tags,
			SourcePath: m.Path,
			zipEntry:   result.Files[m.Path],
		})
	}
	return applyMergeRecords(ctx, cx, records, format, maxFileSizeMB, progress)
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

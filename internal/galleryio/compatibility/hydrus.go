// Package compatibility translates foreign gallery exports into the
// light-import manifest. Each application is one file whose Provider Wire
// registers.
package compatibility

import (
	"archive/zip"
	"bufio"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/monbooru/monbooru/internal/core/galleryio"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/core/tags"
	"github.com/monbooru/moncore/logx"
)

var hydrus = galleryio.Provider{
	Name:      "hydrus",
	Detect:    detectHydrus,
	Translate: translateHydrus,
}

func detectHydrus(entries []galleryio.NormalizedEntry) bool {
	hasImage, hasSidecar := false, false
	for _, e := range entries {
		switch {
		case item.ExtFileType(e.Rel) != "":
			hasImage = true
		case strings.HasSuffix(strings.ToLower(e.Rel), ".txt"):
			hasSidecar = true
		}
		if hasImage && hasSidecar {
			return true
		}
	}
	return false
}

func translateHydrus(entries []galleryio.NormalizedEntry) (galleryio.Result, error) {
	images := map[string]*zip.File{}
	sidecars := map[string]*zip.File{}
	for _, e := range entries {
		if item.ExtFileType(e.Rel) != "" {
			images[e.Rel] = e.File
			continue
		}
		if strings.HasSuffix(strings.ToLower(e.Rel), ".txt") {
			// Sliced by length: TrimSuffix would miss a .Txt suffix.
			imgRel := e.Rel[:len(e.Rel)-len(".txt")]
			if item.ExtFileType(imgRel) != "" {
				sidecars[imgRel] = e.File
			}
		}
	}

	rels := slices.Sorted(maps.Keys(images))

	out := galleryio.Result{Files: map[string]*zip.File{}}
	for _, rel := range rels {
		zf := images[rel]
		base := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
		var tagsList []string
		if sc, ok := sidecars[rel]; ok {
			t, err := readHydrusSidecar(sc)
			if errors.Is(err, galleryio.ErrDocumentTooLarge) {
				return galleryio.Result{}, err
			}
			if err != nil {
				logx.Warnf("hydrus import: read sidecar %q: %v", rel+".txt", err)
			}
			tagsList = t
		}
		out.Manifest.Images = append(out.Manifest.Images, galleryio.ManifestImage{
			SHA256: galleryio.PickValidSHA256(base),
			Path:   rel,
			Tags:   tagsList,
		})
		out.Files[rel] = zf
	}
	return out, nil
}

func readHydrusSidecar(f *zip.File) ([]string, error) {
	rc, err := galleryio.OpenDocument(f)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	var tagsList []string
	sc := bufio.NewScanner(rc)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "creator:"):
			line = "artist:" + line[len("creator:"):]
		case strings.HasPrefix(line, "series:"):
			line = "copyright:" + line[len("series:"):]
		case strings.HasPrefix(line, "studio:"):
			line = "copyright:" + line[len("studio:"):]
		}
		if norm := tags.NormalizeName(line); norm != "" {
			tagsList = append(tagsList, norm)
		}
	}
	return tagsList, sc.Err()
}

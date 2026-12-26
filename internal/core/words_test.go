package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var pictureWords = regexp.MustCompile(`(?i)booru|phash|cbz|manga|comic|comfy|a1111|ffmpeg|video|mp4|webm|jpeg|jpg|png|webp|avif|jxl|gif|exif|pixel|picture|photo|hydrus|\bptr\b`)

var modulePath = regexp.MustCompile(`"github\.com/monbooru/[^"]*"`)

var notWords = regexp.MustCompile(`stringify|/thumbnails/.*?\.jpg`)

var saidIn = []string{".go", ".sql", ".html", ".css", ".js"}

var pictureWordsKept = map[string][]string{
	"db/schema.sql": {
		"-- 'user', a booru site, 'ptr', a tagger or an import; set once at insert.",
		"-- 1 = PTR alias the latest refresh dropped; kept until the operator acts.",
		"-- NULL = unknown (not a video, or not probed), never read as zero.",
		"-- Mirror-canonical DCT pHash; NULL = not yet computed or nothing to hash.",
		"phash          INTEGER,",
		"-- 1 = a PTR edge the latest refresh no longer carries.",
		"source     TEXT NOT NULL DEFAULT 'phash',",
	},
	"files/sync.go":                  {"`UPDATE images SET sha256 = ?, md5 = ?, file_size = ?, file_type = ?, width = ?, height = ?, page_count = ?, duration_seconds = ?, source_type = ?, phash = NULL,"},
	"files/replace.go":               {"width = ?, height = ?, source_type = ?, phash = NULL, auto_tagged_at = NULL WHERE id = ?`,"},
	"relations/job_tagpairs_test.go": {"func TestTagPairDistance_BandedAbovePhash(t *testing.T) {"},
	"web/handlers_collection_generate.go": {
		`// Leaves room under the 255-byte name limit for the timestamp, ".cbz" and`,
		"const maxCBZStemBytes = 180",
		"out := files.TruncateFilename(fsx.SanitizeFilename(name), maxCBZStemBytes)",
	},
	"web/handlers_session.go": {`"phash": true,`, `detector := "phash"`},
	"web/handlers_suggest.go": {`case "collection", "source", "name", "prompt", "model", "sampler", "comfyui":`},
	"web/handlers_tags.go": {
		`case "user", "ptr", "auto":`,
		"// tag-relations-changed makes the tag page's PTR panel refetch its diff.",
	},
	"web/router.go":        {"var thumbnailNameRe = regexp.MustCompile(`^\\d+(?:_hover\\.webp|\\.jpg)$`)"},
	"web/templatefuncs.go": {`case kinds[origin] == "ptr" || strings.EqualFold(origin, "ptr"):`},
	"web/templates/relations_image.html": {
		`<ul class="manga-pages-grid">`,
		`<li class="manga-page-cell">`,
		`<a href="/images/{{.ID}}" class="manga-page-link{{if eq .ID $.Self}} relations-tree-current{{end}}" title="Image {{.ID}}{{if eq .ID $.Self}} (this image){{end}}">`,
		`<img src="/thumbnails/{{$.ActiveGallery}}/{{.ID}}.jpg" alt="image {{.ID}}" loading="lazy" class="manga-page-thumb">`,
		`<span class="manga-page-num">{{.Series}}{{if .Order}} #{{deref64 .Order}}{{end}}</span>`,
		`{{if .More}}<li class="manga-page-cell"><a class="field-hint" href="{{.MoreURL}}">+{{.More}} more in {{.Series}}</a></li>{{end}}`,
		`<li class="manga-page-cell{{if eq $id $.Relations.DupGroup.Original}} relations-cell-original{{end}}">`,
		`<a href="/images/{{$id}}" class="manga-page-link{{if eq $id $.Self}} relations-tree-current{{end}}" title="Image {{$id}}{{if eq $id $.Self}} (this image){{end}}">`,
		`<img src="/thumbnails/{{$.ActiveGallery}}/{{$id}}.jpg" alt="image {{$id}}" loading="lazy" class="manga-page-thumb">`,
		`<span class="manga-page-num">{{if eq $id $.Relations.DupGroup.Original}}Original{{else}}Duplicate{{end}} · #{{$id}}</span>`,
		`<span class="manga-page-num">Alternate · #{{$id}}</span>`,
	},
	"web/static/main.css": {
		".relations-cell-original .manga-page-link { border-color: var(--accent); }",
		".manga-pages-grid {",
		".manga-page-link {",
		".manga-page-link:hover { border-color: var(--accent); }",
		".manga-page-cell.focused .manga-page-link {",
		".manga-page-thumb { width: 100%; height: auto; display: block; max-height: 180px; object-fit: contain; background: var(--media-bg); }",
		".manga-page-num { display: block; font-size: 11px; color: var(--fg-dim); padding: 2px; }",
		"#relations-image-page .manga-pages-grid {",
		"#relations-image-page .manga-page-thumb {",
	},
	"web/static/main.js": {"if (e.pointerType !== 'touch' || !e.isPrimary || e.target.closest('video[controls]')) return;"},
}

var pictureWordsInTests = []string{
	"imports_test.go", "words_test.go",
	"db/db_test.go", "db/events_since_test.go", "db/events_test.go", "db/placeholders_test.go", "db/wiring_test.go",
	"search/cache_test.go", "search/counts_test.go", "search/search_test.go", "search/tagwalk_test.go", "search/wiring_test.go",
	"tags/changes_test.go", "tags/forms_test.go", "tags/image_tag_sources_test.go", "tags/reject_test.go",
	"tags/service_test.go", "tags/strip_test.go", "tags/sync_test.go", "tags/wiring_test.go",
	"plugins/effective_names_test.go", "plugins/effective_test.go", "plugins/identity_test.go", "plugins/main_test.go", "plugins/slot_test.go",
	"web/handlers_collection_generate_test.go", "web/handlers_gallery_test.go", "web/handlers_nametmpl_test.go",
	"textapp/pages/pages_test.go",
}

func TestCoreSaysNoPictureWord(t *testing.T) {
	used := map[string]bool{}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !slices.Contains(saidIn, filepath.Ext(p)) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(p)
		if slices.Contains(pictureWordsInTests, rel) {
			if !pictureWords.MatchString(notWords.ReplaceAllString(modulePath.ReplaceAllString(string(b), `""`), "")) {
				t.Errorf("%s says no picture word: drop it from pictureWordsInTests", rel)
			}
			return nil
		}
		for i, line := range strings.Split(string(b), "\n") {
			said := notWords.ReplaceAllString(modulePath.ReplaceAllString(line, `""`), "")
			w := pictureWords.FindString(said)
			if w == "" {
				continue
			}
			if kept := keptLine(rel, line); kept != "" {
				used[rel+"\x00"+kept] = true
				continue
			}
			t.Errorf("%s:%d says %q: the medium's words stay in the app", rel, i+1, w)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, lines := range pictureWordsKept {
		if !here(file) {
			continue
		}
		for _, l := range lines {
			if !used[file+"\x00"+l] {
				t.Errorf("%s no longer holds %q: drop it from pictureWordsKept", file, l)
			}
		}
	}
}

func keptLine(file, line string) string {
	for _, l := range pictureWordsKept[file] {
		if strings.TrimSpace(line) == l {
			return l
		}
	}
	return ""
}

func here(file string) bool {
	_, err := os.Stat(strings.SplitN(file, "/", 2)[0])
	return err == nil
}

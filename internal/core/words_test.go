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
}

var pictureWordsInTests = []string{
	"imports_test.go", "words_test.go",
	"db/db_test.go", "db/events_since_test.go", "db/events_test.go", "db/placeholders_test.go", "db/wiring_test.go",
	"search/cache_test.go", "search/counts_test.go", "search/search_test.go", "search/tagwalk_test.go", "search/wiring_test.go",
	"tags/changes_test.go", "tags/forms_test.go", "tags/image_tag_sources_test.go", "tags/reject_test.go",
	"tags/service_test.go", "tags/strip_test.go", "tags/sync_test.go", "tags/wiring_test.go",
	"plugins/effective_names_test.go", "plugins/effective_test.go", "plugins/identity_test.go", "plugins/main_test.go", "plugins/slot_test.go",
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
		if d.IsDir() || (!strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, ".sql")) {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(p)
		if slices.Contains(pictureWordsInTests, rel) {
			if !pictureWords.MatchString(modulePath.ReplaceAllString(string(b), `""`)) {
				t.Errorf("%s says no picture word: drop it from pictureWordsInTests", rel)
			}
			return nil
		}
		for i, line := range strings.Split(string(b), "\n") {
			said := modulePath.ReplaceAllString(line, `""`)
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

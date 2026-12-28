package files

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseNameTemplate_Refusals(t *testing.T) {
	tests := []struct {
		tmpl  string
		scope Scope
		want  string
	}{
		{"{artist}", ScopeRename, "tags are not known at ingest time"},
		{"{tag:artist}", ScopeRename, "tags are not known at ingest time"},
		{"{collection}", ScopeRename, "not a fact about the file"},
		{"{rating}", ScopeRename, "a tag by another name"},
		{"{inbox}", ScopeRename, "triage state"},
		{"{nope}", ScopeRename, "unknown token {nope}"},
		{"sub/dir", ScopeRename, "set that in the folder field"},
		{"sub/dir", ScopeUploadName, "set that in the folder field"},
		{"{n}", ScopeRename, "{n} needs a batch"},
		{"{n}", ScopeUploadName, "{n} needs a batch"},
		{"{folder}", ScopeRename, "{folder} is a destination"},
		{"{folder}", ScopeUploadName, "{folder} is a destination"},
		{"{sender}", ScopeRename, "only available for received files"},
		{"{sender}", ScopeMoveBatch, "only available for received files"},
		{"{hash:0}", ScopeRename, "between 4 and 64"},
		{"{hash:65}", ScopeRename, "between 4 and 64"},
		{"{hash:x}", ScopeRename, "between 4 and 64"},
		{"{n:0}", ScopeRenameBatch, "between 1 and 12"},
		{"{name:2}", ScopeRename, "{name} takes no width"},
		{"{name", ScopeRename, "unclosed {"},
	}
	for _, tc := range tests {
		_, err := ParseNameTemplate(tc.tmpl, tc.scope)
		if err == nil {
			t.Errorf("parse %q: no error, want %q", tc.tmpl, tc.want)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parse %q = %q, want it to mention %q", tc.tmpl, err, tc.want)
		}
	}
}

func TestTruncateFilename(t *testing.T) {
	if got := TruncateFilename("short", 10); got != "short" {
		t.Errorf("under budget = %q, want short", got)
	}

	if got := TruncateFilename("ééé", 3); got != "é" {
		t.Errorf("rune boundary = %q, want é", got)
	}
	if got := TruncateFilename("ab .", 3); got != "ab" {
		t.Errorf("trailing dot = %q, want ab", got)
	}
}

func TestSanitizeReceivedName_DecodesTheFormEncodedQuote(t *testing.T) {
	for in, want := range map[string]string{
		"new %22one%22.txt": "new _one_.txt",
		"two%0Alines.txt":   "two_lines.txt",
		"100%.txt":          "100%.txt",
	} {
		if got := SanitizeReceivedName(in); got != want {
			t.Errorf("SanitizeReceivedName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeReceivedName_BoundsALongName(t *testing.T) {
	long := strings.Repeat("a", 300)
	atLimit := strings.Repeat("b", MaxNameBytes) + ".txt"
	for _, tc := range []struct{ in, want string }{
		{long + ".txt", strings.Repeat("a", MaxNameBytes) + ".txt"},
		{strings.Repeat("é", 130) + ".zip", strings.Repeat("é", MaxNameBytes/2) + ".zip"},
		{"x" + strings.Repeat("é", 130) + ".zip", "x" + strings.Repeat("é", (MaxNameBytes-1)/2) + ".zip"},
		{"a." + long, "a." + strings.Repeat("a", MaxNameBytes-2)},
		{"." + long + ".txt", "." + strings.Repeat("a", MaxNameBytes-1) + ".txt"},
		{atLimit, atLimit},
	} {
		got := SanitizeReceivedName(tc.in)
		if got != tc.want {
			t.Errorf("SanitizeReceivedName(%d bytes) = %q (%d bytes), want %q", len(tc.in), got, len(got), tc.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("SanitizeReceivedName(%d bytes) is not valid UTF-8", len(tc.in))
		}
	}
}

func TestReceivedNaming(t *testing.T) {

	dir, n := ReceivedNaming("default", "", "inbox", "{id}")
	if dir != "inbox" || n.Folder != nil || n.Name == nil {
		t.Errorf("literal folder: dir=%q folder=%v name=%v", dir, n.Folder, n.Name)
	}

	dir, n = ReceivedNaming("default", "", "inbox/{year}", "")
	if dir != "" || n.Folder == nil || n.Name != nil {
		t.Errorf("token folder: dir=%q folder=%v name=%v", dir, n.Folder, n.Name)
	}

	dir, n = ReceivedNaming("default", "pushed", "inbox/{year}", "{id}")
	if dir != "pushed" || n.Folder != nil || n.Name == nil {
		t.Errorf("request folder: dir=%q folder=%v name=%v", dir, n.Folder, n.Name)
	}
	if n.Gallery != "default" {
		t.Errorf("gallery = %q, want default", n.Gallery)
	}
}

func TestIngestNaming(t *testing.T) {

	n := IngestNaming("default", "inbox", "{id}")
	if n.Folder == nil || n.Name == nil || n.Gallery != "default" {
		t.Errorf("literal folder: %+v", n)
	}

	n = IngestNaming("default", "", "{id}")
	if n.Folder != nil || n.Name == nil {
		t.Errorf("blank folder: folder=%v name=%v", n.Folder, n.Name)
	}
	if !IngestNaming("default", "", "").Empty() {
		t.Error("blank settings should be an empty naming")
	}
}

package web

import "testing"

func TestLinkLabel(t *testing.T) {
	for raw, want := range map[string]string{
		"https://www.pixiv.net/users/4461829":   "pixiv.net/users/4461829",
		"https://x.com/kurobane_i/":             "x.com/kurobane_i",
		"https://www.pixiv.net/member.php?id=5": "pixiv.net/member.php?id=5",
		"https://example.com":                   "example.com",
		"not a url":                             "not a url",
	} {
		if got := linkLabel(raw); got != want {
			t.Errorf("linkLabel(%q) = %q, want %q", raw, got, want)
		}
	}
}

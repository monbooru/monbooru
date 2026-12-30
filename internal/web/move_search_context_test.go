package web

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"
)

func TestMoveImage_KeepsBackContext(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "move-context.png", 10, 10)
	page := fmt.Sprintf(
		"http://example.com/images/%d?back_q=artist%%3Aalice&back_order=desc&back_page=2&back_seed=42&back_sort=random",
		id,
	)
	w := postForm(t, srv, fmt.Sprintf("/images/%d/place", id), url.Values{"folder": {"archive"}},
		[2]string{"HX-Request", "true"}, [2]string{"HX-Current-URL", page})

	wantCode(t, w, http.StatusOK)
	want := fmt.Sprintf("/images/%d?back_order=desc&back_page=2&back_q=artist%%3Aalice&back_seed=42&back_sort=random", id)
	if got := w.Header().Get("HX-Redirect"); got != want {
		t.Errorf("HX-Redirect = %q, want %q", got, want)
	}
}

func TestMoveImage_WithoutContextKeepsImageURL(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "move-plain.png", 10, 10)
	w := postForm(t, srv, fmt.Sprintf("/images/%d/place", id), url.Values{"folder": {"archive"}},
		[2]string{"HX-Request", "true"})

	wantCode(t, w, http.StatusOK)
	if got, want := w.Header().Get("HX-Redirect"), fmt.Sprintf("/images/%d", id); got != want {
		t.Errorf("HX-Redirect = %q, want %q", got, want)
	}
}

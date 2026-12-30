package web

import (
	"fmt"
	"net/url"
	"testing"
)

func TestImagesNav_UsesBackContextOnlyWhenPresent(t *testing.T) {
	srv := newTestServer(t)
	id := seedImage(t, srv, "nav.png", 10, 10)
	back := url.Values{
		"back_q":     {"cat OR dog"},
		"back_sort":  {"random"},
		"back_order": {"desc"},
		"back_page":  {"2"},
		"back_seed":  {"42"},
	}
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "image keeps the search it came from",
			path: fmt.Sprintf("/images/%d?%s", id, back.Encode()),
			want: "/?order=desc&amp;page=2&amp;q=cat&#43;OR&#43;dog&amp;seed=42&amp;sort=random",
		},
		{
			name: "image without search context",
			path: fmt.Sprintf("/images/%d", id),
			want: "/",
		},
		{
			name: "Images on the gallery itself",
			path: "/?q=cat",
			want: "/",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := mustGetBody(t, srv, tt.path)
			wantIn(t, body, `<a href="`+tt.want+`" class="nav-images`)
		})
	}
}

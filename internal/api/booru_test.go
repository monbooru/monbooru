package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/monbooru/monbooru/internal/core/collections"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/moncore/apitoken"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/monwire"
)

func TestBooruKey(t *testing.T) {
	a, b := BooruKey(apitoken.Hash("secret_a"), "main"), BooruKey(apitoken.Hash("secret_b"), "main")
	if len(a) != 32 || a == b || a != BooruKey(apitoken.Hash("secret_a"), "main") {
		t.Errorf("keys %q and %q: want 32 hex characters, one per token, the same every time", a, b)
	}
	if a == BooruKey(apitoken.Hash("secret_a"), "other") {
		t.Error("two galleries share a key")
	}
	if strings.Contains(apitoken.Hash("secret_a"), a) {
		t.Error("the key must not be part of the stored hash")
	}
}

func TestBooruToken(t *testing.T) {
	endpoint := apitoken.Token{ID: "endpoint", TokenHash: apitoken.Hash("secret_a"), Scopes: []string{monwire.ScopeRead}, Class: BooruClass}
	reader := apitoken.Token{ID: "reader", TokenHash: apitoken.Hash("secret_b"), Scopes: []string{monwire.ScopeRead}}
	readless := endpoint
	readless.Scopes = []string{monwire.ScopeWrite}
	cases := []struct {
		name   string
		tokens apitoken.List
		want   string
	}{
		{"no endpoint", apitoken.List{reader}, ""},
		{"the endpoint's token", apitoken.List{reader, endpoint}, "endpoint"},
		{"its read taken away by hand", apitoken.List{reader, readless}, ""},
	}
	for _, tc := range cases {
		got := BooruToken(appconfig.Auth{Tokens: tc.tokens})
		if id := ""; got != nil {
			id = got.ID
			if id != tc.want {
				t.Errorf("%s: BooruToken = %q, want %q", tc.name, id, tc.want)
			}
		} else if tc.want != "" {
			t.Errorf("%s: no BooruToken, want %q", tc.name, tc.want)
		}
	}
	if booruKeyValid(appconfig.Auth{Tokens: apitoken.List{reader, endpoint}}, "main", BooruKey(reader.TokenHash, "main")) {
		t.Error("a read token that is not the endpoint's opened the layer")
	}
}

func TestBooruPaths(t *testing.T) {
	cases := []struct {
		path, redacted string
		file           bool
	}{
		{"/booru/main/0123abcd/posts.json", "/booru/main/<key>/posts.json", false},
		{"/booru/main/0123abcd/thumb/7.jpg", "/booru/main/<key>/thumb/7.jpg", true},
		{"/booru/main/0123abcd/file/7.png", "/booru/main/<key>/file/7.png", true},
		{"/booru/main/0123abcd/sample/7.jpg", "/booru/main/<key>/sample/7.jpg", true},
		{"/booru/main/0123abcd/mid/7.jpg", "/booru/main/<key>/mid/7.jpg", true},
		{"/booru/file/0123abcd/posts.json", "/booru/file/<key>/posts.json", false},
		{"/booru/thumb/0123abcd/thumb/7.jpg", "/booru/thumb/<key>/thumb/7.jpg", true},
		{"/booru/main/0123abcd/", "/booru/main/<key>/", false},
		{"/api/v1/images/file", "/api/v1/images/file", false},
	}
	for _, tc := range cases {
		if got := RedactBooruPath(tc.path); got != tc.redacted {
			t.Errorf("RedactBooruPath(%q) = %q, want %q", tc.path, got, tc.redacted)
		}
		if got := IsBooruFile(tc.path); got != tc.file {
			t.Errorf("IsBooruFile(%q) = %v, want %v", tc.path, got, tc.file)
		}
	}
}

func TestTranslateBooruQuery(t *testing.T) {
	vocab := booruVocabulary{
		known: func(key string) bool { return slices.Contains([]string{"width", "date", "md5", "artist", "sort"}, key) },
		tag:   func(name string) bool { return name == "re:zero" },
		collection: func(name string) string {
			if name == "trip_a" {
				return "trip a"
			}
			return name
		},
	}
	cases := []struct {
		in, text, sort, order string
	}{
		{"pool:trip_a", `collection:"trip a"`, "newest", "desc"},
		{"pool:trip_b", `collection:"trip_b"`, "newest", "desc"},
		{"-pool:trip_a", `-collection:"trip a"`, "newest", "desc"},
		{"pool:Any", "collection:any", "newest", "desc"},
		{"pool:series", "collection:any", "newest", "desc"},
		{"pool:none", "-collection:any", "newest", "desc"},
		{"-pool:none", "collection:any", "newest", "desc"},
		{"ordpool:trip_a", `collection:"trip a"`, "order", "asc"},
		{"ordpool:trip_a order:filesize", `collection:"trip a"`, "order", "asc"},
		{"order:filesize ordpool:trip_a", `collection:"trip a"`, "order", "asc"},
		{"ordpool:any", "collection:any", "newest", "desc"},
		{"-ordpool:trip_a", `-collection:"trip a"`, "newest", "desc"},
		{"", "", "newest", "desc"},
		{"blue_sky -cloud", "blue_sky -cloud", "newest", "desc"},
		{"~cat ~dog sky", "sky ( cat OR dog )", "newest", "desc"},
		{"~cat", "cat", "newest", "desc"},
		{"sky sort:score:desc", "sky", "newest", "desc"},
		{"rating:g", "rating:general", "newest", "desc"},
		{"rating:safe", "rating:sensitive", "newest", "desc"},
		{"-rating:q,E", "-( rating:questionable OR rating:explicit )", "newest", "desc"},
		{"rating:nope", "", "newest", "desc"},
		{"id:1,2,3", "( id:1 OR id:2 OR id:3 )", "newest", "desc"},
		{"id:>5", "id:>5", "newest", "desc"},
		{"id:>=5", "id:>=5", "newest", "desc"},
		{"id:5..8", "id:5..8", "newest", "desc"},
		{"id:..8", "id:..8", "newest", "desc"},
		{"id:5..", "id:5..", "newest", "desc"},
		{"id:5,>10", "( id:5 OR id:>10 )", "newest", "desc"},
		{"id:>5..8", "", "newest", "desc"},
		{"id:..", "", "newest", "desc"},
		{"id:><5", "", "newest", "desc"},
		{"id:>x", "", "newest", "desc"},
		{"id:0", "", "newest", "desc"},
		{"filetype:jpg,zip", "( mime:jpeg OR mime:cbz )", "newest", "desc"},
		{"filesize:1mb..2mb", "size:1mb..2mb", "newest", "desc"},
		{"source:https://a.example/*", "sourceurl:https://a.example/*", "newest", "desc"},
		{"fav:user_a", "fav:true", "newest", "desc"},
		{"-fav:user_a", "-fav:true", "newest", "desc"},
		{"ordfav:user_a order:id", "fav:true", "id", "asc"},
		{"ratio:16:9", "ratio:1.7777777777777777", "newest", "desc"},
		{"ratio:>=4:3", "ratio:>=1.3333333333333333", "newest", "desc"},
		{"ratio:1:1..2:1", "ratio:1..2", "newest", "desc"},
		{"ratio:1.5", "ratio:1.5", "newest", "desc"},
		{"ratio:1:0", "ratio:1:0", "newest", "desc"},
		{"ratio:..16:9", "ratio:..1.7777777777777777", "newest", "desc"},
		{"ratio:<1:2", "ratio:<0.5", "newest", "desc"},
		{"ratio:a:9", "ratio:a:9", "newest", "desc"},
		{"score:>5 user:user_a status:any", "", "newest", "desc"},
		{"status:Active sky", "sky", "newest", "desc"},
		{"status:deleted", "id:0", "newest", "desc"},
		{"-status:deleted", "-id:0", "newest", "desc"},
		{"status:nope", "id:0", "newest", "desc"},
		{"-status:active", "id:0", "newest", "desc"},
		{"-status:any", "id:0", "newest", "desc"},
		{"status:deleted,active", "", "newest", "desc"},
		{"status:deleted,pending", "id:0", "newest", "desc"},
		{"-status:deleted,pending", "-id:0", "newest", "desc"},
		{"width:>100 date:2024-01-01..2024-02-01 artist:user_a", "width:>100 date:2024-01-01..2024-02-01 artist:user_a", "newest", "desc"},
		{"re:zero -re:zero", "re:zero -re:zero", "newest", "desc"},
		{"order:id", "", "id", "asc"},
		{"order:id_desc", "", "id", "desc"},
		{"order:created_at_asc", "", "newest", "asc"},
		{"order:filesize_asc sky", "sky", "filesize", "asc"},
		{"order:random", "", "random", "desc"},
		{"order:score", "", "newest", "desc"},
		{"-order:id", "", "newest", "desc"},
		{"- ~", "- ~", "newest", "desc"},
		{"*", "", "newest", "desc"},
		{"** sky", "sky", "newest", "desc"},
		{"sky*", "sky*", "newest", "desc"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got := translateBooruQuery(tc.in, vocab)
			if got.text != tc.text || got.sort != tc.sort || got.order != tc.order {
				t.Errorf("translate(%q) = %q sort %s %s, want %q sort %s %s", tc.in, got.text, got.sort, got.order, tc.text, tc.sort, tc.order)
			}
		})
	}
}

func TestTranslateBooruPageSize(t *testing.T) {
	vocab := booruVocabulary{known: func(string) bool { return false }, tag: func(string) bool { return false }}
	cases := []struct {
		in, text, sort string
		limit, random  int
	}{
		{"sky", "sky", "newest", 0, 0},
		{"limit:5 sky", "sky", "newest", 5, 0},
		{"LIMIT:5", "", "newest", 5, 0},
		{"-limit:5", "", "newest", 0, 0},
		{"limit:0", "", "newest", 0, 0},
		{"limit:x", "", "newest", 0, 0},
		{"random:3 sky", "sky", "random", 0, 3},
		{"random:3 limit:2", "", "random", 2, 3},
		{"-random:3", "", "newest", 0, 0},
		{"random:x", "", "newest", 0, 0},
	}
	for _, tc := range cases {
		got := translateBooruQuery(tc.in, vocab)
		if got.text != tc.text || got.sort != tc.sort || got.limit != tc.limit || got.random != tc.random {
			t.Errorf("translate(%q) = %q sort %s limit %d random %d, want %q sort %s limit %d random %d",
				tc.in, got.text, got.sort, got.limit, got.random, tc.text, tc.sort, tc.limit, tc.random)
		}
	}
}

func TestBooruAge(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct{ in, want string }{
		{"<1w", ">2026-06-08T12:00:00"},
		{"<=1d", ">=2026-06-14T12:00:00"},
		{">=2h30mi", "<=2026-06-15T09:30:00"},
		{"<1.5hours", ">2026-06-15T10:30:00"},
		{"<90", ">2026-06-15T11:58:30"},
		{"<5m", ">2026-06-15T11:55:00"},
		{"<1mo", ">2026-05-16T01:30:00"},
		{">1y", "<2025-06-15T06:00:00"},
		{"..1d", ">=2026-06-14T12:00:00"},
		{"1d..", "<=2026-06-14T12:00:00"},
		{"1w..1d", "2026-06-08T12:00:00..2026-06-14T12:00:00"},
		{"1d..1w", "2026-06-08T12:00:00..2026-06-14T12:00:00"},
		{"3d", "2026-06-12"},
		{"<1x", ""},
		{"<1d1w", ""},
		{"<1m1s", ">2026-06-15T11:58:59"},
		{"<", ""},
		{"mo", ""},
		{"..", ""},
		{"<99999999y", ""},
	}
	for _, tc := range cases {
		if got := booruAgeAt(tc.in, now); got != tc.want {
			t.Errorf("age:%s = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBooruObjectRoute(t *testing.T) {
	for route, want := range map[string]bool{
		"profile": true, "users/12": true, "comments/5": true, "wiki_pages/sky": true, "related_tag": true,
		"pools": false, "forum_topics": false, "explore/posts/popular": false, "comments": false,
	} {
		if got := booruObjectRoute(route); got != want {
			t.Errorf("booruObjectRoute(%q) = %v, want %v", route, got, want)
		}
	}
}

func booruEnv(t *testing.T) (*testEnv, string, int64) {
	t.Helper()
	env := newTestEnv(t)
	env.cfg.Auth.Tokens[0].Class = BooruClass
	env.cfg.FindGallery(env.cfg.DefaultGallery).Booru = true
	id := env.createTestImage(t, "booru.png", 40, 30)
	body, _ := json.Marshal(map[string]any{"tags": []string{"blue_sky", "artist:user_a", "character:char_a", "rating:explicit"}})
	mustCode(t, doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/tags", id), body), http.StatusOK)
	mustExec(t, env.database.Write, `INSERT INTO image_annotations (image_id, site, post_id, x, y, w, h, body, manual) VALUES (?, '', '', 1, 2, 3, 4, 'a note', 1)`, id)
	return env, BooruPath(env.cfg.DefaultGallery, BooruKey(apitoken.Hash(testAPIToken), env.cfg.DefaultGallery)), id
}

func TestBooruAuth(t *testing.T) {
	env, base, _ := booruEnv(t)
	gallery := env.cfg.DefaultGallery
	cases := []struct {
		name, path string
		code       int
	}{
		{"the address", base + "/posts.json", http.StatusOK},
		{"a wrong key", BooruPath(gallery, strings.Repeat("0", 32)) + "/posts.json", http.StatusUnauthorized},
		{"a wrong key on a file", BooruPath(gallery, strings.Repeat("0", 32)) + "/thumb/1.jpg", http.StatusUnauthorized},
		{"another gallery's key", BooruPath(gallery, BooruKey(apitoken.Hash(testAPIToken), "no_such")) + "/posts.json", http.StatusUnauthorized},
		{"an unknown gallery", BooruPath("no_such", BooruKey(apitoken.Hash(testAPIToken), "no_such")) + "/posts.json", http.StatusNotFound},
	}
	for _, tc := range cases {
		if w := env.do("GET", tc.path); w.Code != tc.code {
			t.Errorf("%s: %d, want %d", tc.name, w.Code, tc.code)
		}
	}
	if w := env.do("POST", base+"/posts.json"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("a write answered %d, want 405", w.Code)
	}

	env.cfg.Auth.Tokens[0].Class = ""
	if w := env.do("GET", base+"/posts.json"); w.Code != http.StatusUnauthorized {
		t.Errorf("no endpoint: %d, want 401", w.Code)
	}
	env.cfg.Auth.Tokens[0].Class = BooruClass
	env.cfg.Auth.Tokens[0].Scopes = []string{monwire.ScopeWrite}
	if w := env.do("GET", base+"/posts.json"); w.Code != http.StatusUnauthorized {
		t.Errorf("a token without read: %d, want 401", w.Code)
	}

	env.cfg.Auth.Tokens[0].Scopes = []string{monwire.ScopeRead}
	env.cfg.FindGallery(gallery).Booru = false
	unknown := env.do("GET", BooruPath("no_such", BooruKey(apitoken.Hash(testAPIToken), "no_such"))+"/posts.json").Body.String()
	for _, path := range []string{"/posts.json", "/thumb/1.jpg"} {
		w := env.do("GET", base+path)
		if w.Code != http.StatusNotFound || w.Body.String() != unknown {
			t.Errorf("a gallery turned off, %s: %d %s, want 404 %s", path, w.Code, w.Body.String(), unknown)
		}
	}
}

func TestBooruPosts(t *testing.T) {
	env, base, id := booruEnv(t)
	other := env.createTestImage(t, "other.png", 20, 20)
	mustExec(t, env.database.Write, `UPDATE images SET is_favorited = 1 WHERE id = ?`, id)
	for i, img := range []int64{id, other} {
		pos := i + 1
		if err := collections.AddCollectionMembership(env.database, img, "trip a", &pos); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		query string
		want  []int64
	}{
		{"", []int64{other, id}},
		{"?tags=blue_sky", []int64{id}},
		{"?tags=rating:e", []int64{id}},
		{"?tags=-blue_sky", []int64{other}},
		{"?tags=order:id", []int64{id, other}},
		{"?tags=ratio:4:3", []int64{id}},
		{"?tags=score:>5+blue_sky", []int64{id}},
		{"?limit=1", []int64{other}},
		{"?limit=1&page=2", []int64{id}},
		{fmt.Sprintf("?page=b%d", id), nil},
		{"?page=a1", []int64{other}},

		{"?page=a0", []int64{other, id}},
		{fmt.Sprintf("?page=b%d", other), []int64{id}},
		{fmt.Sprintf("?page=a%d&limit=1", id), []int64{other}},

		{fmt.Sprintf("?tags=order:id&page=b%d", other+1), []int64{other, id}},
		{fmt.Sprintf("?tags=id:%d..%d", id, other), []int64{other, id}},
		{fmt.Sprintf("?tags=id:>%d", id), []int64{other}},
		{"?page=bx", []int64{other, id}},

		{"?tags=*&page=1&limit=30", []int64{other, id}},
		{fmt.Sprintf("?tags=id:%d,%d", id, other), []int64{other, id}},
		{"?tags=status:deleted", nil},
		{"?tags=-status:deleted", []int64{other, id}},
		{"?tags=-status:active", nil},
		{"?tags=status:deleted,active", []int64{other, id}},
		{"?tags=fav:user_a", []int64{id}},
		{"?tags=ordfav:user_a", []int64{id}},
		{"?tags=-fav:user_a", []int64{other}},
		{"?tags=limit:1", []int64{other}},
		{"?tags=limit:1&page=2", []int64{id}},
		{"?tags=limit:1&limit=2", []int64{other, id}},
		{"?tags=random:1+blue_sky", []int64{id}},
		{"?tags=random:1&limit=1&page=2", nil},
		{"?tags=age:<1d", []int64{other, id}},
		{"?tags=age:>1d", nil},
		{"?tags=age:nope", []int64{other, id}},
		{"?tags=pool:trip_a", []int64{other, id}},
		{"?tags=ordpool:trip_a", []int64{id, other}},
		{"?tags=ordpool:TRIP_A", []int64{id, other}},
		{"?tags=pool:none", nil},
		{"?tags=pool:trip_b", nil},
	}
	for _, tc := range cases {
		w := env.do("GET", base+"/posts.json"+tc.query)
		mustCode(t, w, http.StatusOK)
		var posts []booruPost
		mustDecode(t, w, &posts)
		var got []int64
		for _, p := range posts {
			got = append(got, p.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("posts.json%s = %v, want %v", tc.query, got, tc.want)
		}
	}

	var drawn []booruPost
	mustDecode(t, env.do("GET", base+"/posts.json?tags=random:1"), &drawn)
	if len(drawn) != 1 {
		t.Errorf("posts.json?tags=random:1 = %d posts, want 1", len(drawn))
	}

	w := env.do("GET", fmt.Sprintf("%s/posts/%d.json", base, id))
	mustCode(t, w, http.StatusOK)
	var p booruPost
	mustDecode(t, w, &p)
	host := "http://example.com" + base
	checks := []struct {
		field     string
		got, want any
	}{
		{"rating", p.Rating, "e"},

		{"tag_string", p.TagString, "blue_sky char_a greyscale lowres user_a"},
		{"tag_string_general", p.TagStringGeneral, "blue_sky"},
		{"tag_string_artist", p.TagStringArtist, "user_a"},
		{"tag_string_character", p.TagStringCharacter, "char_a"},
		{"tag_string_meta", p.TagStringMeta, "greyscale lowres"},
		{"tag_count", p.TagCount, 5},
		{"tag_count_meta", p.TagCountMeta, 2},
		{"size", fmt.Sprint(p.ImageWidth, "x", p.ImageHeight), "40x30"},
		{"file_ext", p.FileExt, "png"},
		{"file_url", p.FileURL, fmt.Sprintf("%s/file/%d.png", host, id)},
		{"large_file_url", p.LargeFileURL, p.FileURL},
		{"preview_file_url", p.PreviewFileURL, fmt.Sprintf("%s/thumb/%d.jpg", host, id)},
		{"noted", p.LastNotedAt != nil && *p.LastNotedAt == p.CreatedAt, true},
		{"time zone", strings.HasSuffix(p.CreatedAt, "+00:00") || p.CreatedAt[len(p.CreatedAt)-6] == '+' || p.CreatedAt[len(p.CreatedAt)-6] == '-', true},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.field, c.got, c.want)
		}
	}

	for _, path := range []string{"/posts/999999.json", "/posts/x.json", "/posts/x", "/posts/random.json?tags=no_such_tag"} {
		if w := env.do("GET", base+path); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", path, w.Code)
		}
	}

	pages := []struct {
		path, want string
	}{
		{fmt.Sprintf("/posts/%d", id), fmt.Sprintf(`"id":%d`, id)},
		{"/posts/100", `{}`},
	}
	for _, tc := range pages {
		w := env.do("GET", base+tc.path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want 200 with %s", tc.path, w.Code, w.Body.String(), tc.want)
		}
	}

	randoms := []struct {
		query string
		want  []int64
	}{
		{"", []int64{id, other}},
		{"?tags=blue_sky", []int64{id}},
		{"?tags=-blue_sky", []int64{other}},
		{"?tags=rating:e", []int64{id}},
	}
	var md5 string
	if err := env.database.Read.QueryRow(`SELECT md5 FROM images WHERE id = ?`, id).Scan(&md5); err != nil || md5 == "" {
		t.Fatalf("md5 of the image: %q, %v", md5, err)
	}
	md5s := []struct {
		md5  string
		code int
	}{
		{md5, http.StatusOK},
		{strings.ToUpper(md5), http.StatusOK},
		{strings.Repeat("0", 32), http.StatusNotFound},
	}
	for _, tc := range md5s {
		w := env.do("GET", base+"/posts.json?tags=-blue_sky&md5="+tc.md5)
		if w.Code != tc.code {
			t.Errorf("posts.json?md5=%s: %d, want %d", tc.md5, w.Code, tc.code)
			continue
		}
		if tc.code == http.StatusOK {
			var p booruPost
			mustDecode(t, w, &p)
			if p.ID != id {
				t.Errorf("posts.json?md5=%s = post %d, want %d", tc.md5, p.ID, id)
			}
		}
	}

	for _, tc := range randoms {
		w := env.do("GET", base+"/posts/random.json"+tc.query)
		mustCode(t, w, http.StatusOK)
		var p booruPost
		mustDecode(t, w, &p)
		if !slices.Contains(tc.want, p.ID) {
			t.Errorf("posts/random.json%s = %d, want one of %v", tc.query, p.ID, tc.want)
		}
	}
}

var danbooruPostTypes = map[string]string{
	"approver_id": "null", "bit_flags": "number", "created_at": "string", "down_score": "number",
	"fav_count": "number", "file_ext": "string", "file_size": "number", "file_url": "string",
	"has_active_children": "bool", "has_children": "bool", "has_large": "bool", "has_visible_children": "bool",
	"id": "number", "image_height": "number", "image_width": "number", "is_banned": "bool",
	"is_deleted": "bool", "is_flagged": "bool", "is_pending": "bool", "large_file_url": "string",
	"last_comment_bumped_at": "null", "last_commented_at": "null", "last_noted_at": "null", "md5": "string",
	"media_asset": "object", "parent_id": "null", "pixiv_id": "null", "preview_file_url": "string",
	"rating": "string", "score": "number", "source": "string", "tag_count": "number",
	"tag_count_artist": "number", "tag_count_character": "number", "tag_count_copyright": "number",
	"tag_count_general": "number", "tag_count_meta": "number", "tag_string": "string",
	"tag_string_artist": "string", "tag_string_character": "string", "tag_string_copyright": "string",
	"tag_string_general": "string", "tag_string_meta": "string", "up_score": "number", "updated_at": "string",
	"uploader_id": "number",
}

var danbooruMediaAssetTypes = map[string]string{
	"created_at": "string", "duration": "null", "file_ext": "string", "file_key": "string", "file_size": "number",
	"id": "number", "image_height": "number", "image_width": "number", "is_public": "bool", "md5": "string",
	"pixel_hash": "string", "status": "string", "updated_at": "string", "variants": "array",
}

var danbooruVariantTypes = map[string]string{
	"type": "string", "url": "string", "width": "number", "height": "number", "file_ext": "string",
}

func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case float64:
		return "number"
	case string:
		return "string"
	case map[string]any:
		return "object"
	}
	return "array"
}

func TestBooruPostMatchesDanbooruTypes(t *testing.T) {
	env, base, _ := booruEnv(t)
	plain := env.createTestImage(t, "plain.png", 20, 20)
	w := env.do("GET", fmt.Sprintf("%s/posts/%d.json", base, plain))
	mustCode(t, w, http.StatusOK)
	var post map[string]any
	mustDecode(t, w, &post)
	compare := func(where string, got map[string]any, want map[string]string) {
		for field, kind := range want {
			v, ok := got[field]
			if !ok {
				t.Errorf("%s%s is missing", where, field)
			} else if jsonKind(v) != kind {
				t.Errorf("%s%s is %s, Danbooru's is %s", where, field, jsonKind(v), kind)
			}
		}
		for field := range got {
			if _, ok := want[field]; !ok {
				t.Errorf("%s%s is not a Danbooru field", where, field)
			}
		}
	}
	compare("", post, danbooruPostTypes)
	if asset, ok := post["media_asset"].(map[string]any); ok {
		compare("media_asset.", asset, danbooruMediaAssetTypes)
		variants, _ := asset["variants"].([]any)
		for _, v := range variants {
			compare("media_asset.variants[].", v.(map[string]any), danbooruVariantTypes)
		}
	}
}

func TestBooruLookups(t *testing.T) {
	env, base, id := booruEnv(t)
	cases := []struct {
		name, path, want string
	}{
		{"count", "/counts/posts.json?tags=blue_sky", `{"counts":{"posts":1}}`},
		{"count none", "/counts/posts.json?tags=no_such_tag", `{"counts":{"posts":0}}`},
		{"autocomplete", "/autocomplete.json?search[query]=blue&search[type]=tag_query&limit=5",
			`[{"type":"tag","label":"blue sky","value":"blue_sky","category":0,"post_count":1}]`},
		{"autocomplete in wildcards", "/autocomplete.json?search[query]=*user*",
			`[{"type":"tag","label":"user a","value":"user_a","category":1,"post_count":1}]`},
		{"autocomplete leaves ratings out", "/autocomplete.json?search[query]=expl", `[]`},
		{"tags by name", "/tags.json?search[name_comma]=user_a,char_a,explicit&search[order]=count",
			`[{"id":%d,"name":"char_a","post_count":1,"category":4,"created_at":null,"updated_at":null,"is_deprecated":false,"words":["char","a"]},{"id":%d,"name":"user_a","post_count":1,"category":1,"created_at":null,"updated_at":null,"is_deprecated":false,"words":["user","a"]}]`},
		{"notes", fmt.Sprintf("/notes.json?search[post_id]=%d", id),
			`[{"id":%d,"created_at":null,"updated_at":null,"x":1,"y":2,"width":3,"height":4,"is_active":true,"post_id":%d,"body":"a note","version":1}]`},
		{"notes of nothing", "/notes.json", `[]`},
		{"a list route", "/pools.json?search[name_matches]=x", `[]`},
		{"a record route", "/profile.json", `{}`},
		{"a record by id", "/users/3.json", `{}`},
	}
	tagID := func(name string) int64 {
		var n int64
		if err := env.database.Read.QueryRow(`SELECT id FROM tags WHERE name = ?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var noteID int64
	if err := env.database.Read.QueryRow(`SELECT id FROM image_annotations WHERE image_id = ?`, id).Scan(&noteID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		want := tc.want
		switch tc.name {
		case "tags by name":
			want = fmt.Sprintf(want, tagID("char_a"), tagID("user_a"))
		case "notes":
			want = fmt.Sprintf(want, noteID, id)
		}
		w := env.do("GET", base+tc.path)
		mustCode(t, w, http.StatusOK)
		if got := strings.TrimSpace(w.Body.String()); got != want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, want)
		}
	}
	if w := env.do("GET", base+"/posts"); w.Code != http.StatusNotFound {
		t.Errorf("a route without .json: %d, want 404", w.Code)
	}
}

func TestBooruTagList(t *testing.T) {
	env, base, _ := booruEnv(t)
	second := env.createTestImage(t, "second.png", 20, 20)
	body, _ := json.Marshal(map[string]any{"tags": []string{"blue_sky", "sky_b"}})
	mustCode(t, doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/tags", second), body), http.StatusOK)
	cases := []struct {
		query string
		want  []string
	}{

		{"search[order]=count&limit=3", []string{"blue_sky", "greyscale", "lowres"}},
		{"search[order]=count&limit=3&page=2", []string{"char_a", "sky_b", "user_a"}},
		{"search[order]=name&limit=2", []string{"blue_sky", "char_a"}},
		{"search[name_matches]=b*", []string{"blue_sky"}},
		{"search[name_matches]=*b*&search[order]=count", []string{"blue_sky", "sky_b"}},
		{"search[name_matches]=*_b", []string{"sky_b"}},
		{"search[name_matches]=sky_b", []string{"sky_b"}},
		{"search[name_matches]=sky", nil},
		{"search[name_matches]=Blue Sky", []string{"blue_sky"}},
		{"search[name_comma]=user_a,blue_sky&search[order]=count", []string{"blue_sky", "user_a"}},
		{"search[name_comma]=user_a,blue_sky&search[order]=name", []string{"blue_sky", "user_a"}},

		{"search[name_matches]=expl*", nil},
	}
	for _, tc := range cases {
		w := env.do("GET", base+"/tags.json?"+strings.ReplaceAll(tc.query, " ", "%20"))
		mustCode(t, w, http.StatusOK)
		var got []booruTagJSON
		mustDecode(t, w, &got)
		var names []string
		for _, tag := range got {
			names = append(names, tag.Name)
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("tags.json?%s = %v, want %v", tc.query, names, tc.want)
		}
	}
}

func TestBooruTagListPageSize(t *testing.T) {
	env, base, id := booruEnv(t)
	var names []string
	for i := range 30 {
		names = append(names, fmt.Sprintf("filler_%02d", i))
	}
	body, _ := json.Marshal(map[string]any{"tags": names})
	mustCode(t, doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/tags", id), body), http.StatusOK)
	for query, want := range map[string]int{"": booruPageLimit, "?limit=25": 25, "?limit=500": 30 + 5} {
		w := env.do("GET", base+"/tags.json"+query)
		mustCode(t, w, http.StatusOK)
		var got []booruTagJSON
		mustDecode(t, w, &got)
		if len(got) != want {
			t.Errorf("tags.json%s = %d tags, want %d", query, len(got), want)
		}
	}
}

func TestBooruTagNamesCap(t *testing.T) {
	env, base, _ := booruEnv(t)
	filler := func(n int) []string {
		names := make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf("no_such_%d", i)
		}
		return names
	}
	cases := []struct {
		name  string
		names []string
		found bool
	}{
		{"last within the cap", append(filler(booruMaxNames-1), "blue_sky"), true},
		{"past the cap", append(filler(booruMaxNames), "blue_sky"), false},
		{"repeats take no room", append(slices.Repeat([]string{"no_such_0"}, 5000), "blue_sky"), true},
	}
	for _, tc := range cases {
		w := env.do("GET", base+"/tags.json?search[name_comma]="+strings.Join(tc.names, ","))
		mustCode(t, w, http.StatusOK)
		if got := strings.Contains(w.Body.String(), `"name":"blue_sky"`); got != tc.found {
			t.Errorf("%s: blue_sky found = %v, want %v", tc.name, got, tc.found)
		}
	}
}

func TestBooruFavicon(t *testing.T) {
	env, base, _ := booruEnv(t)
	if w := env.do("GET", base+"/favicon.ico"); w.Code != http.StatusNotFound {
		t.Errorf("favicon.ico with no icon given: %d, want 404", w.Code)
	}
	env.handler.WithFavicon(func() string { return "/static/favicon.png?v=1" })
	w := env.do("GET", base+"/favicon.ico")
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/static/favicon.png?v=1" {
		t.Errorf("favicon.ico: %d to %q, want 302 to the web UI's icon", w.Code, w.Header().Get("Location"))
	}
	wrong := BooruPath(env.cfg.DefaultGallery, strings.Repeat("0", 32)) + "/favicon.ico"
	if w := env.do("GET", wrong); w.Code != http.StatusUnauthorized {
		t.Errorf("favicon.ico under a wrong key: %d, want 401", w.Code)
	}
}

func TestBooruFiles(t *testing.T) {
	env, base, id := booruEnv(t)
	wide := env.createTestImage(t, "wide.png", 1440, 900)
	cases := []struct {
		path        string
		code        int
		contentType string
	}{
		{fmt.Sprintf("/file/%d.png", id), http.StatusOK, "image/png"},
		{fmt.Sprintf("/thumb/%d.jpg", id), http.StatusOK, "image/jpeg"},
		{fmt.Sprintf("/sample/%d.jpg", id), http.StatusOK, "image/png"},
		{fmt.Sprintf("/mid/%d.jpg", id), http.StatusOK, "image/png"},
		{fmt.Sprintf("/mid/%d.jpg", wide), http.StatusOK, "image/jpeg"},
		{"/mid/999999.jpg", http.StatusNotFound, ""},
		{"/file/999999.png", http.StatusNotFound, ""},
		{"/thumb/x.jpg", http.StatusNotFound, ""},
	}
	for _, tc := range cases {
		w := env.do("GET", base+tc.path)
		if w.Code != tc.code || tc.contentType != "" && w.Header().Get("Content-Type") != tc.contentType {
			t.Errorf("%s: %d %q, want %d %q", tc.path, w.Code, w.Header().Get("Content-Type"), tc.code, tc.contentType)
		}
	}

	for _, path := range []string{fmt.Sprintf("/file/%d.png", id), fmt.Sprintf("/thumb/%d.jpg", id)} {
		w := env.do("GET", base+path)
		tag := w.Header().Get("ETag")
		if tag == "" || w.Header().Get("Cache-Control") != "private, no-cache" {
			t.Errorf("%s: ETag %q, Cache-Control %q", path, tag, w.Header().Get("Cache-Control"))
			continue
		}
		req := httptest.NewRequest("GET", base+path, nil)
		req.Header.Set("If-None-Match", tag)
		again := httptest.NewRecorder()
		env.mux.ServeHTTP(again, req)
		if again.Code != http.StatusNotModified {
			t.Errorf("%s with its ETag: %d, want 304", path, again.Code)
		}
	}
	if a, b := env.do("GET", fmt.Sprintf("%s/file/%d.png", base, id)), env.do("GET", fmt.Sprintf("%s/thumb/%d.jpg", base, id)); a.Header().Get("ETag") == b.Header().Get("ETag") {
		t.Error("the file and its thumbnail share an ETag")
	}

	if _, err := os.Stat(filepath.Join(env.thumbDir, fmt.Sprintf("%d_mid.jpg", wide))); err != nil {
		t.Errorf("the mid rendition was not kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.thumbDir, fmt.Sprintf("%d_mid.jpg", id))); err == nil {
		t.Error("a small image got a mid rendition")
	}

	mustExec(t, env.database.Write, `UPDATE images SET width = 20000, height = 10000 WHERE id = ?`, id)
	w := env.do("GET", fmt.Sprintf("%s/sample/%d.jpg", base, id))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("oversized sample: %d %q, want 200 image/jpeg", w.Code, w.Header().Get("Content-Type"))
	}
	if _, err := os.Stat(filepath.Join(env.thumbDir, fmt.Sprintf("%d_view.jpg", id))); err != nil {
		t.Errorf("the sample was not kept: %v", err)
	}
}

type lockSeen struct {
	*httptest.ResponseRecorder
	held     *bool
	began    bool
	heldThen bool
}

func (l *lockSeen) WriteHeader(code int) {
	if !l.began {
		l.began, l.heldThen = true, *l.held
	}
	l.ResponseRecorder.WriteHeader(code)
}

func (l *lockSeen) Write(b []byte) (int, error) {
	l.WriteHeader(http.StatusOK)
	return l.ResponseRecorder.Write(b)
}

func TestBooruLetsGoOfTheLockForFiles(t *testing.T) {
	env, base, id := booruEnv(t)
	var held bool
	env.handler.WithGalleryLock(func() func() {
		held = true
		return func() { held = false }
	})
	cases := []struct {
		path string
		held bool
	}{
		{"/posts.json", true},
		{fmt.Sprintf("/file/%d.png", id), false},
		{fmt.Sprintf("/thumb/%d.jpg", id), false},
		{fmt.Sprintf("/sample/%d.jpg", id), false},
		{fmt.Sprintf("/mid/%d.jpg", id), false},
	}
	for _, tc := range cases {
		w := &lockSeen{ResponseRecorder: httptest.NewRecorder(), held: &held}
		env.mux.ServeHTTP(w, httptest.NewRequest("GET", base+tc.path, nil))
		if w.Code != http.StatusOK || w.heldThen != tc.held {
			t.Errorf("%s: %d, lock held = %v, want 200 and %v", tc.path, w.Code, w.heldThen, tc.held)
		}
		if held {
			t.Errorf("%s: the lock was never let go", tc.path)
		}
	}
}

func TestBooruBuildsRenditionsAfterTheLock(t *testing.T) {
	env, base, id := booruEnv(t)
	wide := env.createTestImage(t, "wide.png", 1440, 900)
	mustExec(t, env.database.Write, `UPDATE images SET width = 20000, height = 10000 WHERE id = ?`, id)
	var built string
	var underLock bool
	env.handler.WithGalleryLock(func() func() {
		return func() {
			if _, err := os.Stat(built); err == nil {
				underLock = true
			}
		}
	})
	for _, tc := range []struct{ path, built string }{
		{fmt.Sprintf("/mid/%d.jpg", wide), fmt.Sprintf("%d_mid.jpg", wide)},
		{fmt.Sprintf("/sample/%d.jpg", id), fmt.Sprintf("%d_view.jpg", id)},
	} {
		built, underLock = filepath.Join(env.thumbDir, tc.built), false
		w := env.do("GET", base+tc.path)
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Errorf("%s: %d %q, want 200 image/jpeg", tc.path, w.Code, w.Header().Get("Content-Type"))
		}
		if underLock {
			t.Errorf("%s: the rendition was built under the gallery lock", tc.path)
		}
	}
}

func TestBooruBuildsNoRenditionForARequestGone(t *testing.T) {
	env, base, _ := booruEnv(t)
	wide := env.createTestImage(t, "wide.png", 1440, 900)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("GET", fmt.Sprintf("%s/mid/%d.jpg", base, wide), nil).WithContext(ctx)
	env.mux.ServeHTTP(httptest.NewRecorder(), req)
	if _, err := os.Stat(filepath.Join(env.thumbDir, fmt.Sprintf("%d_mid.jpg", wide))); err == nil {
		t.Error("a rendition was built for an app that had gone")
	}
}

func TestBooruRenditionOfAGalleryClosedMeanwhileIsNotKept(t *testing.T) {
	env, base, _ := booruEnv(t)
	wide := env.createTestImage(t, "wide.png", 1440, 900)
	env.handler.WithGalleryLock(func() func() { return env.gallery.Close })
	w := env.do("GET", fmt.Sprintf("%s/mid/%d.jpg", base, wide))
	if w.Code != http.StatusNotFound {
		t.Errorf("mid of a gallery closed during the build: %d, want 404", w.Code)
	}
	if _, err := os.Stat(filepath.Join(env.thumbDir, fmt.Sprintf("%d_mid.jpg", wide))); err == nil {
		t.Error("the rendition was left in the closed gallery's folder")
	}
}

func TestBooruRandomPagesAgree(t *testing.T) {
	env, base, _ := booruEnv(t)
	for i := range 29 {
		env.createTestImage(t, fmt.Sprintf("r%02d.png", i), 10+i, 10)
	}
	for _, tags := range []string{"random:30", "order:random"} {
		seen := map[int64]bool{}
		for page := 1; page <= 3; page++ {
			w := env.do("GET", fmt.Sprintf("%s/posts.json?tags=%s&limit=10&page=%d", base, tags, page))
			mustCode(t, w, http.StatusOK)
			var posts []booruPost
			mustDecode(t, w, &posts)
			for _, p := range posts {
				seen[p.ID] = true
			}
		}
		if len(seen) != 30 {
			t.Errorf("%s over three pages of 10: %d distinct posts, want 30", tags, len(seen))
		}
	}
	at := time.Date(2026, 11, 30, 10, 5, 0, 0, time.UTC)
	if booruRandomSeed("cat", at) != booruRandomSeed("cat", at.Add(50*time.Minute)) {
		t.Error("two pages within the hour drew apart")
	}
	if booruRandomSeed("cat", at) == booruRandomSeed("cat", at.Add(time.Hour)) || booruRandomSeed("cat", at) == booruRandomSeed("dog", at) {
		t.Error("another hour or another query drew the same")
	}
}

func TestBooruOrderIDPagesAnImportedGallery(t *testing.T) {
	env, base, id := booruEnv(t)
	other := env.createTestImage(t, "other.png", 20, 20)
	mustExec(t, env.database.Write, `UPDATE images SET ingested_at = '2001-01-01T00:00:00Z' WHERE id = ?`, other)
	var seen []int64
	page := "1"
	for range 5 {
		w := env.do("GET", base+"/posts.json?tags=order:id&limit=1&page="+page)
		mustCode(t, w, http.StatusOK)
		var posts []booruPost
		mustDecode(t, w, &posts)
		if len(posts) == 0 {
			break
		}
		for _, p := range posts {
			seen = append(seen, p.ID)
		}
		page = fmt.Sprintf("a%d", posts[len(posts)-1].ID)
	}
	if !slices.Equal(seen, []int64{id, other}) {
		t.Errorf("order:id paging saw %v, want %v", seen, []int64{id, other})
	}
}

func TestBooruSampleFallsBackToTheFile(t *testing.T) {
	env, base, id := booruEnv(t)
	var canonPath string
	if err := env.database.Read.QueryRow(`SELECT canonical_path FROM images WHERE id = ?`, id).Scan(&canonPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(canonPath, []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustExec(t, env.database.Write, `UPDATE images SET width = 20000, height = 10000 WHERE id = ?`, id)
	w := env.do("GET", fmt.Sprintf("%s/sample/%d.jpg", base, id))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.String() != "not an image" {
		t.Errorf("sample of an undecodable image: %d %q %q, want 200 image/png and the file", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

func TestBooruDuration(t *testing.T) {
	seconds := func(f float64) *float64 { return &f }
	cases := []struct {
		name string
		dur  *float64
		want string
	}{
		{"whole seconds", seconds(5), `"duration":5.0`},
		{"no length", seconds(0), `"duration":0.0`},
		{"a fraction", seconds(5.005), `"duration":5.005`},
		{"half", seconds(12.5), `"duration":12.5`},
		{"none measured", nil, `"duration":null`},
	}
	for _, tc := range cases {
		b, err := json.Marshal(booruPostOf("http://a.example", item.Image{ID: 1, FileType: models.FileTypeMP4, DurationSec: tc.dur}, nil, false))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), tc.want) {
			t.Errorf("%s: post has no %s in %s", tc.name, tc.want, b)
		}
	}
}

func TestBooruPostListsANameOnce(t *testing.T) {
	cases := []struct {
		name    string
		tags    []imageTagJSON
		all     string
		general string
		count   int
	}{
		{"in two categories", []imageTagJSON{{Name: "cat", Category: "general"}, {Name: "cat", Category: "species"}, {Name: "sky", Category: "general"}},
			"cat sky", "cat sky", 2},
		{"in an artist's and another", []imageTagJSON{{Name: "user_a", Category: "artist"}, {Name: "user_a", Category: "general"}},
			"user_a", "", 1},
		{"once each", []imageTagJSON{{Name: "cat", Category: "general"}, {Name: "dog", Category: "species"}},
			"cat dog", "cat dog", 2},
	}
	for _, tc := range cases {
		p := booruPostOf("http://a.example", item.Image{ID: 1, FileType: models.FileTypePNG}, tc.tags, false)
		if p.TagString != tc.all || p.TagStringGeneral != tc.general || p.TagCount != tc.count {
			t.Errorf("%s: tag_string %q, general %q, count %d; want %q, %q, %d",
				tc.name, p.TagString, p.TagStringGeneral, p.TagCount, tc.all, tc.general, tc.count)
		}
	}
}

func TestBooruNotesOfAHiddenPostAreNotServed(t *testing.T) {
	env, base, id := booruEnv(t)
	mustExec(t, env.database.Write, `UPDATE images SET is_missing = 1 WHERE id = ?`, id)
	wantCode(t, env.do("GET", fmt.Sprintf("%s/posts/%d.json", base, id)), http.StatusNotFound)
	w := env.do("GET", fmt.Sprintf("%s/notes.json?search[post_id]=%d", base, id))
	mustCode(t, w, http.StatusOK)
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Errorf("notes of a hidden post = %s, want []", got)
	}
}

func TestBooruNameInTwoCategoriesAnswersUnderTheSameOneEverywhere(t *testing.T) {
	env, base, id := booruEnv(t)
	body, _ := json.Marshal(map[string]any{"tags": []string{"meta:sky_c", "sky_c"}})
	mustCode(t, doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/tags", id), body), http.StatusOK)
	second := env.createTestImage(t, "second.png", 20, 20)
	body, _ = json.Marshal(map[string]any{"tags": []string{"sky_c"}})
	mustCode(t, doJSON(env.mux, "POST", fmt.Sprintf("/api/v1/images/%d/tags", second), body), http.StatusOK)

	var suggested []booruAutocompleteJSON
	mustDecode(t, env.do("GET", base+"/autocomplete.json?search[query]=sky_c"), &suggested)
	if len(suggested) != 1 || suggested[0].Category != 5 {
		t.Errorf("autocomplete = %+v, want sky_c once, as meta", suggested)
	}
	var listed []booruTagJSON
	mustDecode(t, env.do("GET", base+"/tags.json?search[name]=sky_c"), &listed)
	if len(listed) != 1 || listed[0].Category != 5 {
		t.Errorf("tags.json = %+v, want sky_c once, as meta", listed)
	}
	var post booruPost
	mustDecode(t, env.do("GET", fmt.Sprintf("%s/posts/%d.json", base, id)), &post)
	if !slices.Contains(strings.Fields(post.TagStringMeta), "sky_c") || slices.Contains(strings.Fields(post.TagStringGeneral), "sky_c") {
		t.Errorf("post meta %q, general %q, want sky_c under meta only", post.TagStringMeta, post.TagStringGeneral)
	}
}

func TestBooruVariants(t *testing.T) {
	const m = "m"
	post := func(w, h int, ext string, large bool) booruPost {
		p := booruPost{ImageWidth: w, ImageHeight: h, FileExt: ext, HasLarge: large,
			FileURL: "f", LargeFileURL: "f", PreviewFileURL: "t"}
		if large {
			p.LargeFileURL = "s"
		}
		return p
	}
	cases := []struct {
		name  string
		post  booruPost
		video bool
		mid   string
		want  string
	}{
		{"a small image", post(40, 30, "png", false), false, "",
			"180x180 t 40x30 jpg, 360x360 t 40x30 jpg, 720x720 f 40x30 png, original f 40x30 png"},
		{"a wide image", post(1200, 600, "png", false), false, m,
			"180x180 t 300x150 jpg, 360x360 t 300x150 jpg, 720x720 m 720x360 jpg, original f 1200x600 png"},
		{"an image past the pixel cap", post(20000, 10000, "png", true), false, m,
			"180x180 t 300x150 jpg, 360x360 t 300x150 jpg, 720x720 m 720x360 jpg, sample s 4000x2000 jpg, original f 20000x10000 png"},
		{"a format phones do not decode", post(600, 900, "jxl", true), false, m,
			"180x180 t 200x300 jpg, 360x360 t 200x300 jpg, 720x720 m 480x720 jpg, sample s 600x900 jpg, original f 600x900 jxl"},
		{"a small one of those", post(600, 700, "jxl", true), false, "",
			"180x180 t 257x300 jpg, 360x360 t 257x300 jpg, 720x720 s 600x700 jpg, sample s 600x700 jpg, original f 600x700 jxl"},
		{"a video", post(1920, 1080, "mp4", false), true, "",
			"180x180 t 300x168 jpg, 360x360 t 300x168 jpg, 720x720 t 300x168 jpg, original f 1920x1080 mp4"},
	}
	for _, tc := range cases {
		var got []string
		for _, v := range booruVariants(tc.post, tc.video, tc.mid) {
			got = append(got, fmt.Sprintf("%s %s %dx%d %s", v.Type, v.URL, v.Width, v.Height, v.FileExt))
		}
		if s := strings.Join(got, ", "); s != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, s, tc.want)
		}
	}
}

func TestBooruMidSized(t *testing.T) {
	cases := []struct {
		name          string
		fileType      string
		width, height int
		want          bool
	}{
		{"a small image", models.FileTypePNG, 720, 400, false},
		{"a wide image", models.FileTypePNG, 1200, 600, true},
		{"a tall AVIF", models.FileTypeAVIF, 600, 900, true},
		{"an archive", models.FileTypeCBZ, 2000, 3000, false},
		{"a video", models.FileTypeMP4, 1920, 1080, false},
	}
	for _, tc := range cases {
		if got := booruMidSized(tc.fileType, tc.width, tc.height); got != tc.want {
			t.Errorf("%s: mid sized = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBooruSampled(t *testing.T) {
	cases := []struct {
		name          string
		fileType      string
		width, height int
		want          bool
	}{
		{"a plain image", models.FileTypePNG, 1000, 1000, false},
		{"an image past the cap", models.FileTypePNG, 20000, 10000, true},
		{"an AVIF", models.FileTypeAVIF, 100, 100, true},
		{"an archive", models.FileTypeCBZ, 0, 0, true},
		{"a large video", models.FileTypeMP4, 20000, 10000, false},
	}
	for _, tc := range cases {
		if got := booruSampled(tc.fileType, tc.width, tc.height); got != tc.want {
			t.Errorf("%s: sampled = %v, want %v", tc.name, got, tc.want)
		}
	}
}

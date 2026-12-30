package web

import (
	"cmp"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"

	"github.com/monbooru/monbooru/internal/core/search"
	"github.com/monbooru/moncore/session"
)

type backContext struct {
	Q     string
	Sort  string
	Order string
	Page  string
	Seed  string
}

func ParseBackContext(r *http.Request) backContext {
	return backContextFrom(r.URL.Query())
}

// pageBackContext reads the context of the page an htmx form was posted from.
// A direct request still falls back to its own query for other callers.
func pageBackContext(r *http.Request) backContext {
	q := r.URL.Query()
	if u, err := url.Parse(r.Header.Get("HX-Current-URL")); err == nil && u.RawQuery != "" {
		q = u.Query()
	}
	return backContextFrom(q)
}

func backContextFrom(q url.Values) backContext {
	return backContext{
		Q:     q.Get("back_q"),
		Sort:  q.Get("back_sort"),
		Order: q.Get("back_order"),
		Page:  q.Get("back_page"),
		Seed:  q.Get("back_seed"),
	}
}

func (b backContext) values(prefix string) url.Values {
	return setNonEmpty(url.Values{}, prefix+"q", b.Q, prefix+"sort", b.Sort, prefix+"order", b.Order,
		prefix+"page", b.Page, prefix+"seed", b.Seed)
}

// pairs alternate key and value; a pair with an empty value is skipped.
func setNonEmpty(v url.Values, pairs ...string) url.Values {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			v.Set(pairs[i], pairs[i+1])
		}
	}
	return v
}

// setPrefCookie keeps a preference for a year; an empty value deletes it.
func setPrefCookie(w http.ResponseWriter, r *http.Request, name, value string) {
	age := 31_536_000
	if value == "" {
		age = -1
	}
	session.SetCookie(w, r, name, value, age)
}

// With a ref, back_* describes the source's search, not this image's.
func (b backContext) Walk(r *http.Request, id int64) (ref *int64, sort, order string, ok bool) {
	if s := r.URL.Query().Get("ref"); s != "" {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n != id {
			return &n, b.Sort, b.Order, false
		}
	}
	if b.Sort == "" && b.Q == "" {
		return nil, b.Sort, b.Order, false
	}
	sort, order = search.ResolveSort(b.Q, b.Sort, b.Order)
	sort = cmp.Or(sort, "newest")
	return nil, sort, cmp.Or(order, search.DefaultOrder(sort)), true
}

func (b backContext) URLValues() url.Values { return b.values("back_") }

// template.URL so html/template does not escape the & separators.
func (b backContext) QueryString(sep string) template.URL {
	v := b.URLValues()
	if len(v) == 0 {
		return ""
	}
	return template.URL(sep + v.Encode())
}

func (b backContext) DetailURL(id int64) string {
	return fmt.Sprintf("/images/%d", id) + string(b.QueryString("?"))
}

func (b backContext) GalleryURL() string {
	if b == (backContext{}) {
		return "/"
	}
	return "/?" + b.values("").Encode()
}

func (b backContext) ReaderQS(fromPages bool) (template.URL, template.URL) {
	v := b.URLValues()
	if fromPages {
		v.Set("from", "pages")
	}
	if len(v) == 0 {
		return "", ""
	}
	enc := v.Encode()
	return template.URL("?" + enc), template.URL("&" + enc)
}

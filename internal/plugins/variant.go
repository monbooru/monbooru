package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/peer"
)

const (
	VariantTimeout = 5 * time.Second
	maxVariant     = 256 << 20
	// A viewer asks again a second after each answer, so a want outlives the
	// request it came with.
	wantKept = 3 * time.Second
)

// A Variant is a plugin's answer for a copy of an image: the copy, how far
// the work on it is, or, with neither, nothing for this image.
type Variant struct {
	Body     io.ReadCloser
	Type     string
	Length   int64
	Working  bool
	Progress float64
}

// CallVariant asks for a copy. The limit is on the answer, not on the time the
// browser takes to read the copy.
func CallVariant(ctx context.Context, name, target, token string) (Variant, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	timer := time.AfterFunc(VariantTimeout, func() { cancel(context.DeadlineExceeded) })
	resp, err := sendWith(streamClient, ctx, http.MethodGet, target, token, nil)
	if !timer.Stop() && err == nil {
		_ = resp.Body.Close()
		err = context.DeadlineExceeded
	}
	if err != nil {
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			err = context.DeadlineExceeded
		}
		cancel(nil)
		return Variant{}, err
	}
	done := func() { _ = resp.Body.Close(); cancel(nil) }
	switch resp.StatusCode {
	case http.StatusNoContent:
		done()
		return Variant{}, nil
	case http.StatusAccepted:
		defer done()
		var wire struct {
			Progress float64 `json:"progress"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&wire); err != nil && !errors.Is(err, io.EOF) {
			return Variant{}, errors.New("the progress is not one")
		}
		return Variant{Working: true, Progress: min(max(wire.Progress, 0), 1)}, nil
	case http.StatusOK:
	default:
		defer done()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return Variant{}, refusedCopy(name, resp)
		}
		return Variant{}, fmt.Errorf("%s answered %s", name, resp.Status)
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !slices.Contains(variantTypes, kind) {
		done()
		return Variant{}, fmt.Errorf("%q is no image type monbooru shows", kind)
	}
	if resp.ContentLength > maxVariant {
		done()
		return Variant{}, fmt.Errorf("the copy is over %d MiB", maxVariant>>20)
	}
	return Variant{Body: &variantBody{Reader: io.LimitReader(resp.Body, maxVariant), done: done}, Type: kind, Length: resp.ContentLength}, nil
}

// VariantRefused is an answer with no copy that says why in a line of text.
type VariantRefused struct {
	Status error
	Why    string
}

func (e VariantRefused) Error() string { return e.Status.Error() + ": " + e.Why }
func (e VariantRefused) Unwrap() error { return e.Status }

const refusalMax = 200

func refusedCopy(name string, resp *http.Response) error {
	status := peer.StatusError{Peer: name, Status: resp.Status}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "text/plain" {
		return status
	}
	text, _ := io.ReadAll(io.LimitReader(resp.Body, 4*refusalMax))
	line, _, _ := strings.Cut(string(text), "\n")
	line = strings.TrimSpace(strings.ToValidUTF8(line, ""))
	if r := []rune(line); len(r) > refusalMax {
		line = string(r[:refusalMax]) + "..."
	}
	if line == "" {
		return status
	}
	return VariantRefused{Status: status, Why: line}
}

type variantBody struct {
	io.Reader
	done func()
}

func (b *variantBody) Close() error {
	b.done()
	return nil
}

// variantTypes are the types of the stills monbooru keeps: never a page, nor
// an SVG, which can hold one.
var variantTypes = func() []string {
	var out []string
	for _, ft := range models.FileTypes {
		if ft.PageImage {
			out = append(out, ft.MIME)
		}
	}
	return out
}()

// LeaveVariant tells the plugin that the copy is no longer waited for.
func LeaveVariant(ctx context.Context, name, target, token string) error {
	ctx, cancel := context.WithTimeout(ctx, VariantTimeout)
	defer cancel()
	resp, err := call(ctx, name, http.MethodDelete, target, token, nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// wants are the images a viewer waits a copy of, by plugin: work a plugin asks
// for one of them comes before its other work.
type wants struct {
	mu   sync.Mutex
	open map[want]*wanted
}

type want struct {
	plugin, gallery string
	image           int64
}

type wanted struct {
	requests int
	last     time.Time
}

// Want marks the image for as long as the request is open and a little after,
// for the next one.
func (p *Peers) Want(plugin, gallery string, image int64) (done func()) {
	w := &p.wants
	key := want{plugin, gallery, image}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.open == nil {
		w.open = map[want]*wanted{}
	}
	for k, o := range w.open {
		if o.requests == 0 && time.Since(o.last) >= wantKept {
			delete(w.open, k)
		}
	}
	o := w.open[key]
	if o == nil {
		o = &wanted{}
		w.open[key] = o
	}
	o.requests++
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		o.requests--
		o.last = time.Now()
	}
}

// Unwant drops the mark: the viewer left the image.
func (p *Peers) Unwant(plugin, gallery string, image int64) {
	p.wants.mu.Lock()
	defer p.wants.mu.Unlock()
	delete(p.wants.open, want{plugin, gallery, image})
}

func (p *Peers) Wanted(plugin, gallery string, image int64) bool {
	p.wants.mu.Lock()
	defer p.wants.mu.Unlock()
	o := p.wants.open[want{plugin, gallery, image}]
	return o != nil && (o.requests > 0 || time.Since(o.last) < wantKept)
}

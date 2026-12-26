package peer

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/monbooru/moncore/pairing"
	"github.com/monbooru/moncore/webui"
	"github.com/monbooru/monwire"
)

// The connection a probe leaves a peer in; "" is a cold cache.
const (
	ConnOK       = webui.ConnOK
	ConnDown     = webui.ConnDown
	ConnRejected = webui.ConnRejected
	ConnPaused   = webui.ConnPaused
)

// Direct carries every call to a peer or a worker. It takes no proxy from the
// environment, which would be handed their tokens and the images.
var Direct = pairing.DirectTransport()

// A backstop for callers with an unbounded context: it must stay above every
// per-call deadline, or it cuts off a send the peer may still commit. A
// redirect is not followed, since it could point at any host.
var Client = &http.Client{
	Transport:     Direct,
	Timeout:       15 * time.Second,
	CheckRedirect: pairing.NoRedirect,
}

// SlowClient backs calls whose own deadline outlasts Client's backstop.
var SlowClient = &http.Client{
	Transport:     Direct,
	Timeout:       5 * time.Minute,
	CheckRedirect: pairing.NoRedirect,
}

// A refused request, not a sign the peer is down, so a batch skips the
// row. It carries the peer's name: a plugin's refusal must not read as
// monloader's.
type StatusError struct{ Peer, Status, Code string }

func (e StatusError) Error() string {
	if e.Code != "" {
		return e.Peer + " returned " + e.Status + " (" + e.Code + ")"
	}
	return e.Peer + " returned " + e.Status
}

func IsStatusError(err error) bool {
	var se StatusError
	return errors.As(err, &se)
}

// APIVersion moves on any change to /api/v1 a paired peer would trip
// over: a path or field gone, a status code or a vocabulary word changed.
// MinPeerAPI is the oldest peer API this side still drives.
const (
	APIVersion = 3
	MinPeerAPI = 1
)

func Health(ctx context.Context, base string) (monwire.Health, bool) {
	h, err := HealthOf(ctx, "", base, "")
	return h, err == nil
}

// HealthOf sends token when there is one, and says why app's health is none.
// A 200 with any body passes; every field is optional.
func HealthOf(ctx context.Context, app, base, token string) (monwire.Health, error) {
	var h monwire.Health
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+monwire.PathHealth, nil)
	if err != nil {
		return h, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := Client.Do(req)
	if err != nil {
		return h, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return h, StatusError{Peer: app, Status: resp.Status}
	}
	_ = json.NewDecoder(resp.Body).Decode(&h)
	return h, nil
}

func Reachable(ctx context.Context, base string) bool { return ReachableWith(ctx, base, "") }

func ReachableWith(ctx context.Context, base, token string) bool {
	if strings.TrimRight(base, "/") == "" {
		return false
	}
	_, err := HealthOf(ctx, "", base, token)
	return err == nil
}

const TeardownTimeout = 4 * time.Second

func NotifyTeardown(app, baseURL, token string) error {
	base := strings.TrimRight(baseURL, "/")
	if base == "" || token == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TeardownTimeout)
	defer cancel()
	err := pairing.Client{Base: base, HTTP: Client}.Remove(ctx, token)
	if se, ok := errors.AsType[*pairing.StatusError](err); ok {
		return StatusError{Peer: app, Status: se.Line}
	}
	return err
}

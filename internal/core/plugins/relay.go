package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/moncore/logx"
	"github.com/monbooru/monwire/plugin"
)

const (
	// Bumps only on a breaking change to RelayRequest.
	PayloadVersion = 1
	// No retry: the peer may have committed the work, and a second call
	// would repeat it.
	RelayTimeout = 10 * time.Second
	MessageMax   = 200
)

// RelayRequest carries Version, the app's, under the host's name.
type RelayRequest struct {
	Payload  int     `json:"payload"`
	Version  string  `json:"-"`
	Gallery  string  `json:"gallery"`
	Slot     string  `json:"slot"`
	Button   string  `json:"button"`
	ImageIDs []int64 `json:"image_ids"`
	// Scope goes to a contract 2 plugin alone.
	Scope *RelayScope `json:"scope,omitempty"`
	// Form are the values of a panel's form, each of its field's type.
	Form map[string]any `json:"form,omitempty"`
}

func (r RelayRequest) MarshalJSON() ([]byte, error) {
	type fields RelayRequest
	rest, err := json.Marshal(fields(r))
	if err != nil {
		return nil, err
	}
	name, _ := json.Marshal(Host().Name)
	version, _ := json.Marshal(r.Version)
	payload, rest, _ := bytes.Cut(rest, []byte(","))
	return slices.Concat(payload, []byte(","), name, []byte(":"), version, []byte(","), rest), nil
}

// RelayScope is what a click was about. The slot says which one it holds.
type RelayScope struct {
	ImageIDs   []int64          `json:"image_ids,omitempty"`
	Tag        *TagScope        `json:"tag,omitempty"`
	Collection *CollectionScope `json:"collection,omitempty"`
	Pair       *PairScope       `json:"pair,omitempty"`
}

type TagScope struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

type CollectionScope struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// PairScope is the left image and the right one.
type PairScope struct {
	A int64 `json:"a"`
	B int64 `json:"b"`
}

// Fitting are the rows of ids whose media kind applies takes; fileTypes reads
// their file types.
func Fitting(ids []int64, applies func(kind string) bool, fileTypes func([]int64) (map[int64]string, error)) []int64 {
	types, err := fileTypes(ids)
	// A partial read knows nothing of the rows it never reached; dropping
	// them would quietly shrink the scope.
	if err != nil {
		logx.Warnf("plugin scope: %v", err)
		return ids
	}
	return slices.DeleteFunc(ids, func(id int64) bool {
		fileType, ok := types[id]
		return !ok || !applies(item.MediaKind(fileType))
	})
}

type RelayAnswer struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Refresh bool   `json:"refresh"`
	Level   string `json:"level"`
}

func CallRelay(ctx context.Context, name, target, token string, payload RelayRequest) (RelayAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, RelayTimeout)
	defer cancel()
	resp, err := call(ctx, name, http.MethodPost, target, token, payload)
	if err != nil {
		return RelayAnswer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer RelayAnswer
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<16)).Decode(&answer); err != nil {
		return RelayAnswer{}, link.StatusError{Peer: name, Status: "an unreadable answer"}
	}
	return answer, nil
}

// CeilingHeader tells a plugin the highest rating shown to whoever the call is
// for, so that its answer leaves out what the app hides.
func CeilingHeader() string { return Host().Header(plugin.HeaderCeiling) }

type ceilingKey struct{}

// WithCeiling has the calls made for a viewer's page carry its ceiling.
func WithCeiling(ctx context.Context, level string) context.Context {
	return context.WithValue(ctx, ceilingKey{}, level)
}

// call sends body, when there is one, as JSON, with the secret the plugin gave
// the app. An answer outside 2xx is a link.StatusError.
func call(ctx context.Context, name, method, target, token string, body any) (*http.Response, error) {
	return callWith(link.Client, ctx, name, method, target, token, body)
}

// streamClient has no limit on the whole of an answer: its caller has one on
// the start, and the browser that reads the rest sets the pace.
var streamClient = &http.Client{Transport: link.Direct, CheckRedirect: link.Client.CheckRedirect}

func callWith(client *http.Client, ctx context.Context, name, method, target, token string, body any) (*http.Response, error) {
	resp, err := sendWith(client, ctx, method, target, token, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = resp.Body.Close()
		return nil, link.StatusError{Peer: name, Status: resp.Status}
	}
	return resp, nil
}

func sendWith(client *http.Client, ctx context.Context, method, target, token string, body any) (*http.Response, error) {
	var sent io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		sent = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, sent)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if level, ok := ctx.Value(ceilingKey{}).(string); ok {
		req.Header.Set(CeilingHeader(), level)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return client.Do(req)
}

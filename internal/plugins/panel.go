package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/monbooru/monbooru/internal/shared/plugin"
)

const (
	PanelTimeout = 2 * time.Second
	maxPanel     = 256 << 10
	maxBlocks    = 64
	maxImages    = 24
	maxTags      = 100
	maxColumns   = 8
	maxRows      = 100
	// A longer text is cut to it, in characters.
	maxText = 4096
	maxCell = 512
)

// A Panel is what a plugin answers for one of its boxes: data monbooru draws.
type Panel struct {
	Blocks []Block
	// Refresh is in seconds, 0 for a box that is asked for once.
	Refresh int
}

// Block is one of the types Blocks lists, told by Kind; the rest is what that
// type holds.
type Block struct {
	Kind string
	// Text is a text, a notice, a pair's value, a link's words or a button's
	// label.
	Text, Label         string
	Level               string
	Search              string
	Mode, Path, Confirm string
	Tags                []string
	Images              []int64
	Meter               float64
	Head                []string
	Rows                [][]string
	Fields              plugin.Settings
}

// CallPanel asks the plugin for a box. A nil Panel is a 204: nothing to draw.
// With one, err names the blocks left out.
func CallPanel(ctx context.Context, name, target, token string) (*Panel, error) {
	ctx, cancel := context.WithTimeout(ctx, PanelTimeout)
	defer cancel()
	resp, err := call(ctx, name, http.MethodGet, target, token, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPanel+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPanel {
		return nil, fmt.Errorf("the box is over %d KiB", maxPanel>>10)
	}
	return readPanel(data)
}

func readPanel(data []byte) (*Panel, error) {
	var wire struct {
		Blocks  []json.RawMessage `json:"blocks"`
		Refresh float64           `json:"refresh"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return nil, errors.New("the answer is not a box: " + err.Error())
	}
	p := &Panel{Blocks: []Block{}}
	if wire.Refresh > 0 {
		p.Refresh = int(min(max(wire.Refresh, 2), 60))
	}
	var out []string
	if len(wire.Blocks) > maxBlocks {
		out = append(out, fmt.Sprintf("%d blocks, %d at most", len(wire.Blocks), maxBlocks))
		wire.Blocks = wire.Blocks[:maxBlocks]
	}
	for i, raw := range wire.Blocks {
		b, err := readBlock(raw)
		switch {
		case err != nil:
			out = append(out, fmt.Sprintf("block %d left out: %v", i+1, err))
		case b.Kind != "":
			p.Blocks = append(p.Blocks, b)
		}
	}
	if len(out) > 0 {
		return p, errors.New(strings.Join(out, "; "))
	}
	return p, nil
}

// words takes a number or a bool where a text is meant: a plugin sends the
// value it has.
type words string

func (w *words) UnmarshalJSON(data []byte) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	switch v := v.(type) {
	case nil:
	case string:
		*w = words(v)
	case bool, float64:
		*w = words(data)
	default:
		return errors.New("a text is needed")
	}
	return nil
}

func (w words) cut(n int) string {
	if r := []rune(w); len(r) > n {
		return string(r[:n]) + "..."
	}
	return string(w)
}

func cells(in []words) []string {
	out := make([]string, len(in))
	for i, w := range in {
		out[i] = w.cut(maxCell)
	}
	return out
}

// readBlock gives a Block without a Kind for a type this monbooru has not.
func readBlock(data []byte) (Block, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return Block{}, errors.New("it is not an object")
	}
	var b Block
	for _, kind := range Blocks {
		if _, ok := keys[kind]; ok {
			b.Kind = kind
			break
		}
	}
	var raw struct {
		Text    words
		Pair    []words
		Label   words
		Tags    []string
		Images  []int64
		Meter   float64
		Table   struct{ Head, Rows json.RawMessage }
		Button  words
		Mode    string
		Path    string
		Confirm words
		Form    []map[string]json.RawMessage
		Submit  words
		Notice  words
		Link    words
		Search  string
		Level   string
	}
	if b.Kind == "" {
		return b, nil
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return b, fmt.Errorf("%s: %w", b.Kind, err)
	}
	b.Label = raw.Label.cut(maxCell)
	var err error
	switch b.Kind {
	case "text":
		b.Text = raw.Text.cut(maxText)
	case "notice":
		b.Text, b.Level = raw.Notice.cut(maxText), raw.Level
	case "link":
		b.Text, b.Search = raw.Link.cut(maxCell), strings.TrimSpace(raw.Search)
		if b.Text == "" || b.Search == "" || len(b.Search) > maxText {
			err = errors.New("a text, and the search it opens")
		}
	case "pair":
		if len(raw.Pair) != 2 {
			return b, errors.New("pair: a label and a value")
		}
		b.Label, b.Text = raw.Pair[0].cut(maxCell), raw.Pair[1].cut(maxText)
	case "tags":
		b.Tags = raw.Tags[:min(len(raw.Tags), maxTags)]
	case "images":
		b.Images = raw.Images[:min(len(raw.Images), maxImages)]
	case "meter":
		b.Meter = min(max(raw.Meter, 0), 1)
	case "table":
		err = b.readTable(raw.Table.Head, raw.Table.Rows)
	case "button":
		b.Text, b.Mode, b.Path, b.Confirm = string(raw.Button), raw.Mode, raw.Path, raw.Confirm.cut(maxCell)
		if b.Mode != plugin.ModeOpen && b.Mode != plugin.ModeRelay {
			err = fmt.Errorf("mode %q is neither relay nor open", b.Mode)
		}
	case "form":
		b.Text, b.Path = string(raw.Submit), raw.Path
		b.Fields, err = readFields(raw.Form)
	}
	if b.Kind == "button" || b.Kind == "form" {
		err = errors.Join(err, checkAction(b))
	}
	if err != nil {
		return b, fmt.Errorf("%s: %w", b.Kind, err)
	}
	return b, nil
}

func checkAction(b Block) error {
	if n := len([]rune(b.Text)); n == 0 || n > plugin.MaxLabel {
		return fmt.Errorf("its button's label must be 1-%d characters", plugin.MaxLabel)
	}
	if b.Path == "" {
		return errors.New("it needs a path")
	}
	return plugin.CheckBlockPath(b.Path)
}

func (b *Block) readTable(head, rows json.RawMessage) error {
	var h []words
	var rs [][]words
	if len(head) > 0 && json.Unmarshal(head, &h) != nil || len(rows) > 0 && json.Unmarshal(rows, &rs) != nil {
		return errors.New("head is a list of texts, rows a list of those")
	}
	if len(h) > maxColumns || slices.ContainsFunc(rs, func(r []words) bool { return len(r) > maxColumns }) {
		return fmt.Errorf("%d columns at most", maxColumns)
	}
	b.Head = cells(h)
	for _, r := range rs[:min(len(rs), maxRows)] {
		b.Rows = append(b.Rows, cells(r))
	}
	return nil
}

// readFields reads a form's fields as the settings of a manifest, whose types
// and checks they share, the value each starts with as its default.
func readFields(form []map[string]json.RawMessage) (plugin.Settings, error) {
	if len(form) == 0 || len(form) > plugin.MaxSettings {
		return nil, fmt.Errorf("1 to %d fields", plugin.MaxSettings)
	}
	var fields plugin.Settings
	for _, f := range form {
		var key string
		if err := json.Unmarshal(f["key"], &key); err != nil || !plugin.ValidKey(key) {
			return nil, errors.New("a field's key must match [a-z][a-z0-9_]{0,31}")
		}
		if _, twice := fields.Find(key); twice {
			return nil, fmt.Errorf("the field %s is there twice", key)
		}
		delete(f, "key")
		if v, ok := f["value"]; ok {
			f["default"] = v
			delete(f, "value")
		}
		data, err := json.Marshal(map[string]any{key: f})
		if err != nil {
			return nil, err
		}
		one, err := ParseFields(data)
		if err != nil {
			return nil, err
		}
		fields = append(fields, one...)
	}
	return fields, nil
}

// ParseFields reads fields back from the JSON of a plugin.Settings.
func ParseFields(data []byte) (plugin.Settings, error) {
	m, report := plugin.ParseJSON([]byte(fmt.Sprintf(`{"contract":%d,"settings":%s}`, Contract, data)))
	return m.Settings, report.Err()
}

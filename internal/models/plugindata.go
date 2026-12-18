package models

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxDataText = 256
	// DataSortPrefix starts a sort by plugin data: data:PLUGIN.KEY.
	DataSortPrefix = "data:"
)

var (
	dataKeyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	dataPluginRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

func ValidDataKey(key string) bool { return dataKeyRe.MatchString(key) }

// ParseDataRef reads PLUGIN.KEY.
func ParseDataRef(s string) (plugin, key string, ok bool) {
	plugin, key, ok = strings.Cut(s, ".")
	key = strings.ToLower(key)
	return plugin, key, ok && dataPluginRe.MatchString(plugin) && ValidDataKey(key)
}

// DataValue is what a plugin keeps on an image under a key: a number or a
// short text. One read from JSON that is neither holds nothing, which
// Check refuses.
type DataValue struct {
	Num  *float64
	Text *string
}

func (v DataValue) MarshalJSON() ([]byte, error) {
	if v.Num != nil {
		return json.Marshal(*v.Num)
	}
	return json.Marshal(v.Text)
}

func (v *DataValue) UnmarshalJSON(b []byte) error {
	*v = DataValue{}
	var x any
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	switch x := x.(type) {
	case float64:
		v.Num = &x
	case string:
		v.Text = &x
	}
	return nil
}

func (v DataValue) Check() error {
	switch {
	case v.Num == nil && v.Text == nil:
		return errors.New("a value is a number or a text")
	case v.Text != nil && utf8.RuneCountInString(*v.Text) > MaxDataText:
		return errors.New("a text is at most 256 characters")
	}
	return nil
}

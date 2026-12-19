package api

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/plugins"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

func lacking(calls map[string]any) []string {
	var out []string
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	for _, name := range append([]string{"health", "relay", "settings", "panel"}, plugins.Providers...) {
		if calls[name] == nil {
			say("%s is not there", name)
		}
	}
	for name, v := range calls {
		call, _ := v.(map[string]any)
		for _, key := range []string{"summary", "method", "path", "timeout"} {
			if s, _ := call[key].(string); s == "" {
				say("%s has no %s", name, key)
			}
		}
		if dig(call, "request", "schema") == nil {
			say("%s has no request schema", name)
		}
		answers, _ := call["responses"].(map[string]any)
		if len(answers) == 0 {
			say("%s has no answer", name)
		}
		for code, v := range answers {
			answer, _ := v.(map[string]any)
			if answer["description"] == nil {
				say("%s: %s has no description", name, code)
			}
			content, _ := answer["content"].(map[string]any)
			if code != "204" && code != "2XX" && len(content) == 0 {
				say("%s: %s has no content", name, code)
			}
			for kind := range content {
				if dig(content, kind, "schema") == nil {
					say("%s: %s has no schema for %s", name, code, kind)
				}
			}
		}
	}
	return out
}

func TestOpenAPIDeclaresEveryCallToAPlugin(t *testing.T) {
	calls := dig(openAPIDoc(t), "x-plugin-calls")
	for _, line := range lacking(calls) {
		t.Error(line)
	}

	for name, cut := range map[string]func(map[string]any){
		"relay has no request schema": func(c map[string]any) { delete(dig(c, "relay", "request"), "schema") },
		"panel: 200 has no schema for application/json": func(c map[string]any) {
			delete(dig(c, "panel", "responses", "200", "content", "application/json"), "schema")
		},
		"status is not there":          func(c map[string]any) { delete(c, "status") },
		"schedule: 202 has no content": func(c map[string]any) { delete(dig(c, "schedule", "responses", "202"), "content") },
		"viewer-variant: 200 has no schema for image/*": func(c map[string]any) {
			delete(dig(c, "viewer-variant", "responses", "200", "content", "image/*"), "schema")
		},
	} {
		broken := dig(openAPIDoc(t), "x-plugin-calls")
		cut(broken)
		if !slices.Contains(lacking(broken), name) {
			t.Errorf("a document where %s passes", name)
		}
	}
}

func TestTheCallsToAPluginAreTheOnesTheCodeMakes(t *testing.T) {
	calls := dig(openAPIDoc(t), "x-plugin-calls")
	declared := func(at ...string) []string {
		return slices.Sorted(maps.Keys(dig(calls, append(at, "properties")...)))
	}
	fields := func(v any) []string {
		var out []string
		for f := range reflect.TypeOf(v).Fields() {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			out = append(out, name)
		}
		slices.Sort(out)
		return out
	}
	if got, want := declared("relay", "request", "schema"), fields(plugins.RelayRequest{}); !slices.Equal(got, want) {
		t.Errorf("relay declares %v, sends %v", got, want)
	}
	if got, want := declared("relay", "request", "schema", "properties", "scope"), fields(plugins.RelayScope{}); !slices.Equal(got, want) {
		t.Errorf("a scope declares %v, holds %v", got, want)
	}
	if got, want := declared("relay", "responses", "200", "content", "application/json", "schema"), fields(plugins.RelayAnswer{}); !slices.Equal(got, want) {
		t.Errorf("a relay's answer declares %v, is read for %v", got, want)
	}
	blocks := declared("panel", "responses", "200", "content", "application/json", "schema", "properties", "blocks", "items")
	for _, kind := range plugins.Blocks {
		if !slices.Contains(blocks, kind) {
			t.Errorf("the block %s is not declared", kind)
		}
	}
	for _, slot := range plugins.Providers {
		if !slices.Contains(plugin.Slots(), slot) {
			t.Errorf("%s is no slot", slot)
		}
	}
}

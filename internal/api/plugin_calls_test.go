package api

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/monwire/plugin"
)

func lacking(calls map[string]any) []string {
	var out []string
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	for _, name := range append([]string{"health", "page", "panel", "relay", "removed", "settings"}, plugins.Providers...) {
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
		if !slices.ContainsFunc(params(call), func(p map[string]any) bool { return p["name"] == "Authorization" && p["in"] == "header" }) {
			say("%s does not name the Authorization header", name)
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

func params(call map[string]any) []map[string]any {
	list, _ := call["parameters"].([]any)
	var out []map[string]any
	for _, p := range list {
		out = append(out, p.(map[string]any))
	}
	return out
}

func TestTheCallsForAPageNameTheCeiling(t *testing.T) {
	var got []string
	calls := dig(openAPIDoc(t), "x-plugin-calls")
	for _, name := range slices.Sorted(maps.Keys(calls)) {
		if slices.ContainsFunc(params(dig(calls, name)), func(p map[string]any) bool { return p["name"] == "X-Monbooru-Ceiling" }) {
			got = append(got, name)
		}
	}
	if want := []string{"page", "panel", "relay", "viewer-variant", "viewer-variant-left"}; !slices.Equal(got, want) {
		t.Errorf("the ceiling is on %v, want %v", got, want)
	}
}

func TestTheDocsDrawTheCallsToAPlugin(t *testing.T) {
	body := newTestEnv(t).do("GET", "/api/v1/docs").Body.String()
	_, body, found := strings.Cut(body, `<h2 id="plugin-calls">`)
	section, _, _ := strings.Cut(body, "<h2>Schemas</h2>")
	if !found {
		t.Fatal("no section for the calls to a plugin")
	}
	for name := range dig(openAPIDoc(t), "x-plugin-calls") {
		wantIn(t, section, `href="#call-`+name+`"`)
		wantIn(t, section, `<h2 id="call-`+name+`">`)
	}
	for _, want := range []string{"/health", "Authorization", "X-Monbooru-Ceiling", "scope.tag.name", "blocks[].form[].label", "1 to 40 characters", "10s", "A lower-case letter"} {
		wantIn(t, section, want)
	}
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
			if name == "-" {
				name = plugin.Monbooru.Name
			}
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
		if !slices.Contains(plugin.Monbooru.SlotNames(), slot) {
			t.Errorf("%s is no slot", slot)
		}
	}
}

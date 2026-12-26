package plugins

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/monbooru/monbooru/internal/config"
	"github.com/monbooru/moncore/apitoken"
	appconfig "github.com/monbooru/moncore/app/config"
	"github.com/monbooru/monwire/plugin"
)

func TestSlotOffersEachPeersButtonsInNameOrder(t *testing.T) {
	c := &config.Config{Plugins: []config.PluginConfig{
		{Name: "zed", APIURL: "http://zed:1", Buttons: []config.PluginButton{
			{Slot: config.SlotDetailActions, Label: "archives", Mode: config.ModeRelay, Media: "archive"},
			{Slot: config.SlotDetailActions, Label: "view", Mode: config.ModeOpen, Path: "/v?id={image_id}&g={gallery}"},
			{Slot: config.SlotBatchBar, Label: "elsewhere", Mode: config.ModeRelay},
		}},
		{Name: "alpha", APIURL: "http://alpha:1", Paused: true, Buttons: []config.PluginButton{
			{Slot: config.SlotDetailActions, Label: "edit", Mode: config.ModeRelay},
		}},
		{Name: "gone", Buttons: []config.PluginButton{{Slot: config.SlotDetailActions, Label: "x", Mode: config.ModeRelay}}},
	}}
	peers := NewPeers(func() string { return "" }, make(chan struct{}))
	peers.MarkDown("zed")

	at := Place{Values: map[string]string{config.PluginVarImageID: "7", config.PluginVarGallery: "my pics"}, FileType: "png"}
	got := peers.Slots(c, at, mountOf, config.SlotDetailActions)
	want := []SlotPeer{
		{Name: "alpha", OffState: "paused", Buttons: []SlotButton{{Key: "0", Label: "edit", Mode: config.ModeRelay}}},
		{Name: "zed", OffState: "not responding", Buttons: []SlotButton{
			{Key: "1", Label: "view", Mode: config.ModeOpen, Href: "/plugins/zed/v?id=7&g=my+pics"},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("slot = %+v, want %+v", got, want)
	}
	if got := peers.Ready(c); len(got) != 0 {
		t.Errorf("ready with one paused, one down and one with no address = %v", got)
	}
	peers.ClearProbe("zed")
	if got := peers.Ready(c); !slices.Equal(got, []string{"zed"}) {
		t.Errorf("ready once zed is up = %v", got)
	}
}

func mountOf(name string) string { return "/plugins/" + name }

func contract2(t *testing.T, name, class, manifest string) *config.Config {
	t.Helper()
	if _, r := plugin.ParseJSON([]byte(manifest)); r.Err() != nil {
		t.Fatal(r.Err())
	}
	return &config.Config{
		Plugins: []config.PluginConfig{{Name: name, Contract: 2, Manifest: manifest, PeerToken: "sek"}},
		Auth:    appconfig.Auth{Tokens: apitoken.List{{ID: "1", Paired: name, Class: class, PeerURL: "http://q:1"}}},
	}
}

func TestSlotsDrawAContract2PluginsManifest(t *testing.T) {
	c := contract2(t, "quality", apitoken.ClassPluginPaired, `{"contract":2,"slot":[
		{"id":"see","slot":"detail-actions","label":"See","mode":"open","path":"/see/{image_id}/{sha256}?back={back_url}"},
		{"id":"score","slot":"detail-actions","label":"Score","mode":"relay","path":"/score","media":"image"},
		{"id":"all","slot":"batch-bar","label":"All","mode":"relay","path":"/all"}]}`)
	peers := NewPeers(func() string { return "" }, make(chan struct{}))
	at := Place{Values: map[string]string{plugin.VarImageID: "7", plugin.VarSHA256: "ab", plugin.VarBackURL: "/i?a=1"}, FileType: "cbz"}
	want := []SlotPeer{{Name: "quality", Buttons: []SlotButton{
		{Key: "see", Label: "See", Mode: plugin.ModeOpen, Href: "/plugins/quality/see/7/ab?back=%2Fi%3Fa%3D1"},
	}}}
	if got := peers.Slots(c, at, mountOf, plugin.SlotDetailActions); !reflect.DeepEqual(got, want) {
		t.Errorf("on an archive = %+v, want %+v", got, want)
	}
	at.FileType = "png"
	if got := peers.Slots(c, at, mountOf, plugin.SlotDetailActions); len(got) != 1 || len(got[0].Buttons) != 2 || got[0].Buttons[1].Key != "score" {
		t.Errorf("on an image = %+v, want both buttons", got)
	}
}

func TestStandingOfAContract2Plugin(t *testing.T) {
	const manifest = `{"contract":2}`
	peers := NewPeers(func() string { return "" }, make(chan struct{}))
	for _, tc := range []struct {
		name, class string
		edit        func(*config.Config)
		why         string
		shown       bool
	}{
		{"before its hello", apitoken.ClassPlugin, func(*config.Config) {}, "starting", true},
		{"self-managed, no hello to wait for", apitoken.ClassPluginPaired, func(*config.Config) {}, "", true},
		{"paused", apitoken.ClassPluginPaired, func(c *config.Config) { c.Plugins[0].Paused = true }, "paused", true},
		{"turned off, its token gone", apitoken.ClassPlugin, func(c *config.Config) { c.Auth.Tokens = nil }, "", false},
	} {
		c := contract2(t, "quality", tc.class, manifest)
		tc.edit(c)
		if why, shown := peers.Standing(c, c.Plugins[0]); why != tc.why || shown != tc.shown {
			t.Errorf("%s: %q, %v, want %q, %v", tc.name, why, shown, tc.why, tc.shown)
		}
	}
}

func TestSlotsFollowTheRowsOfSettings(t *testing.T) {
	block := func(name string, managed bool) config.PluginConfig {
		return config.PluginConfig{Name: name, Enabled: managed, APIURL: "http://" + name,
			Buttons: []config.PluginButton{{Slot: config.SlotBatchBar, Label: "x", Mode: config.ModeRelay}}}
	}
	c := &config.Config{Plugins: []config.PluginConfig{block("alone", false), block("zed", true), block("mid", true)}}
	var got []string
	for _, p := range NewPeers(func() string { return "" }, make(chan struct{})).Slots(c, Place{}, mountOf, config.SlotBatchBar) {
		got = append(got, p.Name)
	}
	if want := []string{"mid", "zed", "alone"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestFittingKeepsTheFilesAButtonTakes(t *testing.T) {
	archives := func(fileType string) bool { return fileType == "cbz" }
	types := func([]int64) (map[int64]string, error) { return map[int64]string{1: "png", 2: "cbz"}, nil }
	if got := Fitting([]int64{1, 2, 404}, archives, types); !slices.Equal(got, []int64{2}) {
		t.Errorf("archive scope = %v, want [2]", got)
	}
	failed := func([]int64) (map[int64]string, error) {
		return map[int64]string{2: "cbz"}, errors.New("read cut short")
	}
	if got := Fitting([]int64{1, 2}, archives, failed); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("scope after a failed read = %v, want every id kept", got)
	}
}

func TestSubstituteVarsReplacesEveryDeclaredVariable(t *testing.T) {
	values := map[string]string{config.PluginVarImageID: "7", config.PluginVarGallery: "my pics", config.PluginVarBackURL: "http://b/?q=a b"}
	for _, v := range config.PluginVars {
		if got := SubstituteVars("/x"+v, values); got == "/x" || strings.Contains(got, v) {
			t.Errorf("%s substitutes to %q, want a value", v, got)
		}
	}
	if got := SubstituteVars("/v?id={image_id}&g={gallery}&back={back_url}", values); got != "/v?id=7&g=my+pics&back=http%3A%2F%2Fb%2F%3Fq%3Da+b" {
		t.Errorf("substituted = %q", got)
	}
}

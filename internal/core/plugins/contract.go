package plugins

import "github.com/monbooru/monwire/plugin"

// Blocks are the block types a panel may hold.
var Blocks = []string{"button", "form", "images", "link", "meter", "notice", "pair", "table", "tags", "text"}

// Providers are the slots the app asks the plugin for something through.
var Providers = []string{plugin.SlotSchedule, plugin.SlotStatus, plugin.SlotViewerVariant}

// Offer is what this version of the app has for a plugin, at /health and to
// a hello, so that one written for a later version can tell.
type Offer struct {
	Contract  int      `json:"contract"`
	Slots     []string `json:"slots"`
	Blocks    []string `json:"blocks"`
	Events    []string `json:"events"`
	Providers []string `json:"providers"`
}

func Offered() Offer {
	return Offer{Contract: Contract, Slots: Host().SlotNames(), Blocks: Blocks, Events: Host().Events, Providers: Providers}
}

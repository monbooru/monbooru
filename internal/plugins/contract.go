package plugins

import (
	"github.com/monbooru/monbooru/internal/shared/contract"
	"github.com/monbooru/monbooru/internal/shared/plugin"
)

// Blocks are the block types a panel may hold.
var Blocks = []string{"button", "form", "images", "meter", "notice", "pair", "table", "tags", "text"}

// Providers are the slots monbooru asks the plugin for something through.
var Providers = []string{plugin.SlotSchedule, plugin.SlotStatus, plugin.SlotViewerVariant}

// Offer is what this monbooru has for a plugin, at /health and to a hello.
func Offer() contract.PluginOffer {
	return contract.PluginOffer{Contract: Contract, Slots: plugin.Slots(), Blocks: Blocks, Events: plugin.Events, Providers: Providers}
}

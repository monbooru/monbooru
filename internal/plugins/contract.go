package plugins

import "github.com/monbooru/monbooru/internal/shared/plugin"

// Blocks are the block types a panel may hold.
var Blocks = []string{"button", "form", "images", "meter", "notice", "pair", "table", "tags", "text"}

// Providers are the slots monbooru asks the plugin for something through.
var Providers = []string{plugin.SlotSchedule, plugin.SlotStatus, plugin.SlotViewerVariant}

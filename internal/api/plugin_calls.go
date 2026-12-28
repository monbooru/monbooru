package api

import (
	"fmt"
	"slices"

	"github.com/monbooru/monbooru/internal/core/plugins"
	"github.com/monbooru/moncore/app/link"
	"github.com/monbooru/monwire/pair"
	"github.com/monbooru/monwire/plugin"
)

// pluginCalls are the calls monbooru makes to a contract 2 plugin, on the base
// its hello or its pairing gave, each with the plugin's peer_token as bearer.
// OpenAPI 3.0 has no place for them, so they are an extension.
func pluginCalls() map[string]any {
	str := func(desc string) map[string]any {
		s := map[string]any{"type": "string"}
		if desc != "" {
			s["description"] = desc
		}
		return s
	}
	integer := map[string]any{"type": "integer"}
	list := func(items any) map[string]any { return map[string]any{"type": "array", "items": items} }
	enum := func(values ...string) map[string]any { return map[string]any{"type": "string", "enum": values} }
	progress := map[string]any{"type": "number", "minimum": 0, "maximum": 1}
	imageVars := map[string]any{"gallery": str(""), "image_id": integer, "sha256": str("")}
	body := func(required []string, props map[string]any) map[string]any {
		return map[string]any{"in": "body", "schema": objectSchema(required, props)}
	}
	// A call without a body says which variables its path may take.
	path := func(vars map[string]any) map[string]any {
		return map[string]any{"in": "path", "schema": objectSchema(nil, vars)}
	}
	answer := func(desc string, schema map[string]any) map[string]any {
		return map[string]any{"description": desc, "content": map[string]any{"application/json": map[string]any{"schema": schema}}}
	}
	nothing := func(desc string) map[string]any { return map[string]any{"description": desc} }
	slotPath := "the path of the slot, its variables filled in"

	pairScope := objectSchema([]string{"a", "b"}, map[string]any{"a": integer, "b": integer})
	pairScope["description"] = "The left image and the right one of the relations session"
	scope := objectSchema(nil, map[string]any{
		"image_ids":  list(integer),
		"tag":        objectSchema([]string{"id", "name", "category"}, map[string]any{"id": integer, "name": str(""), "category": str("")}),
		"collection": objectSchema([]string{"id", "name"}, map[string]any{"id": integer, "name": str("")}),
		"pair":       pairScope,
	})
	scope["description"] = "What the click was about: the one of them the slot goes with"

	label := fmt.Sprintf("1 to %d characters", plugin.MaxLabel)
	field := objectSchema([]string{"key", "type", "label"}, map[string]any{
		"key": str("A lower-case letter, then up to 31 of a-z, 0-9 and _"),
		"type": enum(plugin.TypeText, plugin.TypeSecret, plugin.TypeInt, plugin.TypeBool, plugin.TypeChoice, plugin.TypeTags,
			plugin.TypeSearch, plugin.TypeFolder, plugin.TypeGallery, plugin.TypeCollection),
		"label": str(label), "hint": str(fmt.Sprintf("%d characters", plugin.MaxHint)), "required": map[string]any{"type": "boolean", "description": "It cannot be sent empty"},
		"value":   map[string]any{"description": fmt.Sprintf("What the field starts with, of its type and within its own checks; a text is %d bytes", plugin.MaxValue)},
		"min":     map[string]any{"type": "integer", "description": "Of an int"},
		"max":     map[string]any{"type": "integer", "description": "Of an int"},
		"pattern": str(fmt.Sprintf("An expression a text must match, %d bytes", plugin.MaxPattern)),
		"choices": map[string]any{"type": "array", "minItems": 1, "maxItems": plugin.MaxChoices, "items": str(""), "description": fmt.Sprintf("Of a choice, 1 to %d, none empty", plugin.MaxChoices)},
	})
	block := objectSchema(nil, map[string]any{
		"text":    str("A paragraph, 4096 characters"),
		"pair":    map[string]any{"type": "array", "minItems": 2, "maxItems": 2, "items": str(""), "description": "A label, 512 characters, and a value, 4096: a row of the box's table"},
		"meter":   map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		"label":   str("Of a meter, tags or a link, 512 characters: it is then a row of the table"),
		"link":    str("Words that open a search in the gallery, 512 characters; right after a row, they close it"),
		"search":  str("The search a link opens, as the search box takes it, 4096 bytes"),
		"tags":    map[string]any{"type": "array", "maxItems": 100, "items": str(""), "description": "The first 100, each as the API writes it: character:hakurei_reimu"},
		"images":  map[string]any{"type": "array", "maxItems": 24, "items": integer, "description": "The ids of the first 24; one the gallery lacks or the viewer hides is left out"},
		"table":   objectSchema(nil, map[string]any{"head": list(str("")), "rows": map[string]any{"type": "array", "maxItems": 100, "items": map[string]any{"type": "array", "maxItems": 8, "items": str("")}, "description": "The first 100, 8 cells each, 512 characters a cell"}}),
		"notice":  str("A line, 4096 characters"),
		"level":   enum("info", "warn"),
		"button":  str("A button's label, " + label),
		"mode":    enum(plugin.ModeRelay, plugin.ModeOpen),
		"path":    str(fmt.Sprintf("Of a button or a form: it starts with / and stays under the plugin's own pages, %d bytes", plugin.MaxPath)),
		"confirm": str("What a button asks first, 512 characters"),
		"form":    map[string]any{"type": "array", "maxItems": plugin.MaxSettings, "items": field, "description": fmt.Sprintf("1 to %d fields, each key once", plugin.MaxSettings)},
		"submit":  str("A form's button, " + label),
	})
	block["description"] = "One of the types at /health under plugins.blocks, told by its key; another is skipped"

	calls := map[string]any{
		"relay": map[string]any{
			"summary": "A button was pressed, or a panel's form sent", "method": "POST", "path": "the button's path, or the base without one", "timeout": plugins.RelayTimeout.String(),
			"request": body([]string{"payload", "monbooru", "gallery", "slot", "button", "image_ids"}, map[string]any{
				"payload":   map[string]any{"type": "integer", "enum": []int{plugins.PayloadVersion}},
				"monbooru":  str("This monbooru's version"),
				"gallery":   str(""),
				"slot":      str("The place's name"),
				"button":    str("The button's label"),
				"image_ids": list(integer),
				"scope":     scope,
				"form":      map[string]any{"type": "object", "additionalProperties": true, "description": "By field key, each value of its field's type"},
			}),
			"responses": map[string]any{"200": answer("What to say to whoever clicked", objectSchema([]string{"ok"}, map[string]any{
				"ok":      map[string]any{"type": "boolean"},
				"message": str("200 characters; an http or https address in it is a link"),
				"refresh": map[string]any{"type": "boolean", "description": "Load the page again"},
				"level":   map[string]any{"type": "string", "enum": []string{"warn"}, "description": "With ok false: a refusal the person can act on, shown as a warning"},
			}))},
		},
		"health": map[string]any{
			"summary": "Whether the plugin is up, after its hello and every " + plugins.ProbeInterval.String(), "method": "GET", "path": "/health", "timeout": plugins.ProbeTimeout.String(),
			"request": path(map[string]any{}),
			"responses": map[string]any{"200": answer("It is up, whatever the body. Another status or no answer greys the plugin, the reason on its row and in the log", objectSchema(nil, map[string]any{
				"version": str("Shown on the plugin's row"),
			}))},
		},
		"settings": map[string]any{
			"summary": "The plugin's settings, after its hello and after each save, when its manifest has some", "method": "POST", "path": "/settings", "timeout": plugins.SettingsTimeout.String(),
			"request": body([]string{"values"}, map[string]any{
				"values": map[string]any{"type": "object", "additionalProperties": true, "description": "As GET /plugin/settings answers them"},
			}),
			"responses": map[string]any{"2XX": nothing("Taken")},
		},
		"panel": map[string]any{
			"summary": "What a box holds, once its page is drawn and on each refresh", "method": "GET", "path": slotPath, "timeout": plugins.PanelTimeout.String(),
			"request": path(map[string]any{"gallery": str(""), "image_id": integer, "sha256": str(""), "tag": str(""), "a": integer, "b": integer}),
			"responses": map[string]any{
				"200": answer("The box, 256 KiB at most", objectSchema([]string{"blocks"}, map[string]any{
					"blocks":  map[string]any{"type": "array", "maxItems": 64, "items": block, "description": "The first 64. A text past its limit is cut; a block with another thing past its own is left out whole, the reason on the plugin's row"},
					"refresh": map[string]any{"type": "number", "description": "Seconds until the next call, 2 to 60; 0 for none"},
				})),
				"204": nothing("No box here"),
			},
		},
		plugin.SlotViewerVariant: map[string]any{
			"summary": "A copy of the image in the viewer", "method": "GET", "path": slotPath, "timeout": plugins.VariantTimeout.String(),
			"request": path(imageVars),
			"responses": map[string]any{
				"200": map[string]any{"description": "The copy, an image of a type monbooru keeps and not SVG", "content": binaryContent("image/*")},
				"202": answer("Being made: asked again a second later", objectSchema(nil, map[string]any{"progress": progress})),
				"204": nothing("No copy of this image"),
			},
		},
		"viewer-variant-left": map[string]any{
			"summary": "The viewer left the image before its copy came", "method": "DELETE", "path": slotPath, "timeout": plugins.VariantTimeout.String(),
			"request":   path(imageVars),
			"responses": map[string]any{"2XX": nothing("The work can stop")},
		},
		plugin.SlotSchedule: map[string]any{
			"summary": "The plugin's step of the daily schedule, on one gallery", "method": "POST", "path": slotPath, "timeout": plugins.PhaseStart.String(),
			"request": body([]string{"gallery", "phase", "run"}, map[string]any{
				"gallery": str(""),
				"phase":   str("The slot's id"),
				"run":     str("The start of the run, the same for each of its steps"),
			}),
			"responses": map[string]any{
				"202": answer("The step lasts as long as the task", objectSchema([]string{"task"}, map[string]any{"task": map[string]any{"type": "integer", "description": "A task of the plugin's own, from POST /tasks"}})),
				"204": nothing("Nothing to do"),
			},
		},
		plugin.SlotStatus: map[string]any{
			"summary": "The plugin's line in the footer, every " + plugins.StatusInterval.String(), "method": "GET", "path": slotPath, "timeout": plugins.StatusTimeout.String(),
			"request": path(map[string]any{}),
			"responses": map[string]any{"200": answer("The line", objectSchema([]string{"level"}, map[string]any{
				"level": enum(plugins.LevelOK, plugins.LevelWarn, plugins.LevelOff),
				"text":  str("40 characters"),
			}))},
		},
		"page": map[string]any{
			"summary": "A page of the plugin's own, of a nav slot or an open button, and whatever it asks for under its mount", "method": "GET", "path": "the page's path; POST and DELETE under the mount are passed on too", "timeout": "no limit",
			"request":   path(map[string]any{}),
			"responses": map[string]any{"2XX": nothing("Passed on to the browser, without its cookies. A redirect to the plugin's own address lands on its mount")},
		},
		"removed": map[string]any{
			"summary": "The pairing was removed, for a plugin that runs on its own", "method": "POST", "path": pair.PathRemove, "timeout": link.TeardownTimeout.String(),
			"request":   body(nil, map[string]any{}),
			"responses": map[string]any{"2XX": nothing("Its token opens nothing any more")},
		},
	}
	forViewer := []string{"relay", "panel", "page", plugin.SlotViewerVariant, "viewer-variant-left"}
	for name, call := range calls {
		headers := []map[string]any{headerParam("Authorization", "Bearer and the peer_token of the hello or the offer: what tells the plugin that monbooru calls")}
		if slices.Contains(forViewer, name) {
			headers = append(headers, headerParam(plugin.Monbooru.Header(plugin.HeaderCeiling), "general, sensitive, questionable or explicit: the highest rating shown to whoever looks, so that the answer leaves the rest out"))
		}
		if name == "page" {
			headers = append(headers, headerParam(plugin.Monbooru.Header(plugin.HeaderPluginBase), "The mount the page is served under, for the links it writes"))
		}
		call.(map[string]any)["parameters"] = headers
	}
	return calls
}

func headerParam(name, desc string) map[string]any {
	p := requiredParam(name, desc)
	p["in"] = "header"
	return p
}

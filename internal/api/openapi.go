package api

import (
	"cmp"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/monbooru/monbooru/internal/core/api"
	"github.com/monbooru/monbooru/internal/core/item"
	"github.com/monbooru/monbooru/internal/models"
	"github.com/monbooru/monbooru/internal/peer"
	"github.com/monbooru/moncore/httpx"
	"github.com/monbooru/monwire"
	"github.com/monbooru/monwire/install"
	"github.com/monbooru/monwire/loader"
	"github.com/monbooru/monwire/plugin"
)

func buildSpec(baseURL string) map[string]any {
	tagRowProps := map[string]any{
		"id":           map[string]any{"type": "integer"},
		"name":         map[string]any{"type": "string"},
		"category":     map[string]any{"type": "string"},
		"color":        map[string]any{"type": "string"},
		"usage_count":  map[string]any{"type": "integer"},
		"is_alias":     map[string]any{"type": "boolean"},
		"rejected":     map[string]any{"type": "boolean", "description": "True when the name is rejected: every add path drops it until it is un-rejected."},
		"global":       map[string]any{"type": "boolean", "description": "True when the tag is global, the same tag in every gallery; an alias carries its canonical's mark."},
		"origin":       map[string]any{"type": "string", "description": "Creation provenance label: 'user', a booru site, 'ptr', an auto-tagger name, an import label. Empty on rows predating the column."},
		"last_used_at": map[string]any{"type": "string", "description": "ISO 8601; most recent application to an image. Absent when never applied."},
	}
	tagDetailProps := maps.Clone(tagRowProps)
	maps.Copy(tagDetailProps, map[string]any{
		"note":  map[string]any{"type": "string", "description": "The operator's note on the tag, in annotation markup; empty when none. An alias has none."},
		"links": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The tag's links as stored, one entry per line; a leading '-' marks a dead link."},
		"distinct_from": map[string]any{"type": "array", "description": "The same-name tags in other categories the operator marked as different things; they stop counting as a category conflict. Empty when none.", "items": objectSchema(nil, map[string]any{
			"id":       map[string]any{"type": "integer"},
			"category": map[string]any{"type": "string"},
		})},
	})
	spec := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "Monbooru API",
			"description": "REST API for monbooru image library. Any operation can answer 500 internal_error on a server-side failure, and every authenticated one 503 api_disabled while no API token exists. On a desktop install whose first-run setup is not finished, every /api/v1 path answers 409 setup_required.",
			"version":     strconv.Itoa(peer.APIVersion),
		},
		"servers": []map[string]any{
			{"url": baseURL + "/api/v1", "description": "This server"},
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":         "http",
					"scheme":       "bearer",
					"bearerFormat": "token",
					"description":  "Named, scoped token from Settings -> Authentication. Scopes: read (GET), write (POST/PUT/PATCH), delete (DELETE); a token missing the scope gets 403 insufficient_scope.",
				},
			},
			"schemas": map[string]any{
				"Error": objectSchema(nil, map[string]any{
					"error": map[string]any{"type": "string"},
					"code":  map[string]any{"type": "string"},
				}),
				"Tag": objectSchema(nil, map[string]any{
					"name":        map[string]any{"type": "string"},
					"category":    map[string]any{"type": "string"},
					"is_auto":     map[string]any{"type": "boolean"},
					"confidence":  map[string]any{"type": "number", "nullable": true},
					"tagger_name": map[string]any{"type": "string", "nullable": true, "description": "Provenance identifier: auto-tagger subfolder name when is_auto, caller-supplied 'via' (e.g. app name) when manual, null for UI-driven user adds"},
				}),
				"TagRow":    objectSchema(nil, tagRowProps),
				"TagDetail": objectSchema(nil, tagDetailProps),
				"Implication": objectSchema(nil, map[string]any{
					"parent_id":        map[string]any{"type": "integer"},
					"implied_id":       map[string]any{"type": "integer"},
					"implied_name":     map[string]any{"type": "string"},
					"implied_category": map[string]any{"type": "string"},
				}),
				"Category": objectSchema(nil, map[string]any{
					"id":         map[string]any{"type": "integer"},
					"name":       map[string]any{"type": "string"},
					"color":      map[string]any{"type": "string"},
					"is_builtin": map[string]any{"type": "boolean"},
					"position":   map[string]any{"type": "integer", "description": "Place in the order set on the Categories page, lowest first; list responses come in this order"},
				}),
				"Gallery": objectSchema(nil, map[string]any{
					"name":   map[string]any{"type": "string", "description": "What ?gallery= takes. It is the gallery's only handle and the operator may change it, which no event tells: the old one then answers invalid_gallery"},
					"images": map[string]any{"type": "integer", "description": "Visible (non-missing) image count"},
					"tags":   map[string]any{"type": "integer", "description": "Non-alias tag count"},
					"active": map[string]any{"type": "boolean", "description": "True for the gallery used when no ?gallery= selector is given"},
				}),
				"Folder": objectSchema(nil, map[string]any{
					"path":    map[string]any{"type": "string", "description": "Relative to the gallery, /-separated; what a folder field and path take"},
					"name":    map[string]any{"type": "string", "description": "The last path segment"},
					"images":  map[string]any{"type": "integer", "description": "Visible (non-missing) images in this folder and every folder under it"},
					"folders": map[string]any{"type": "integer", "description": "How many subfolders it has; 0 for a leaf"},
				}),
				"Tagger": objectSchema(nil, map[string]any{
					"name":      map[string]any{"type": "string", "description": "The tagger's folder name under paths.model_path; what tagger_name takes"},
					"enabled":   map[string]any{"type": "boolean", "description": "Turned on in Settings"},
					"available": map[string]any{"type": "boolean", "description": "Its model loads in this build"},
					"applies":   map[string]any{"type": "boolean", "description": "An auto-tag in the selected gallery runs it: enabled, available, in scope for the gallery and not held by on-demand workers alone"},
					"reason":    map[string]any{"type": "string", "description": "Why it is unavailable; absent when it is"},
				}),
				"TaggerRule": objectSchema(nil, map[string]any{
					"set":      map[string]any{"type": "string", "description": "Always empty: the rule is this install's, not a set's"},
					"tagger":   map[string]any{"type": "string", "description": "The tagger the rule is for"},
					"label":    map[string]any{"type": "string", "description": "The model's label it routes"},
					"category": map[string]any{"type": "string", "description": "A built-in category the label goes to; absent drops the label"},
					"name":     map[string]any{"type": "string", "description": "The tag name it becomes; absent keeps the label"},
				}),
				"PluginHello": objectSchema([]string{"contract", "settings", "slots", "blocks", "events", "providers"}, map[string]any{
					"contract":  map[string]any{"type": "integer", "description": "The plugin contract this monbooru speaks"},
					"settings":  map[string]any{"type": "object", "additionalProperties": true, "description": "The plugin's settings, secrets included"},
					"slots":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The slots a manifest can name here"},
					"blocks":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The block types a panel can hold here"},
					"events":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The event types a manifest can name here"},
					"providers": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The slots monbooru asks the plugin for something through"},
				}),
				"InstallState": objectSchema([]string{"allowed"}, map[string]any{
					"allowed":  map[string]any{"type": "boolean", "description": "false while installs are off on monloader's row; only signed and the plugins monloader installed are sent then"},
					"version":  map[string]any{"type": "string"},
					"platform": map[string]any{"type": "string", "description": "GOOS_GOARCH, the key of a plugin's assets"},
					"themes":   map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/InstallTheme"}},
					"plugins":  map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/InstallPlugin"}},
					"signed":   map[string]any{"type": "boolean", "description": "true: an install rests on the registry's signed manifest passed with PUT /install/manifest"},
					"workers":  map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/InstallWorker"}},
				}),
				"InstallTheme": objectSchema(nil, map[string]any{
					"name":    map[string]any{"type": "string"},
					"builtin": map[string]any{"type": "boolean"},
					"active":  map[string]any{"type": "boolean"},
					"sha256":  map[string]any{"type": "string", "description": "Of an installed theme's theme.css"},
					"edited":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The files of the theme's folder that its install did not write as they are, every file of one put there by hand: what an install over it loses"},
				}),
				"InstallPlugin": objectSchema(nil, map[string]any{
					"name":   map[string]any{"type": "string"},
					"state":  map[string]any{"type": "string", "enum": []install.State{install.Installed, install.Waiting, install.Starting, install.Running, install.Stopped, install.Failing, install.AsksMore}, "description": "waiting is a contract 1 plugin whose pairing request waits for a click, starting a contract 2 one that did not say hello yet, asks_more one whose update asks for more than was approved"},
					"reason": map[string]any{"type": "string", "description": "Why it is failing, what it asks for more, or withdrawn by the registry for one turned off that the kept manifest withdraws"},
					"sha256": map[string]any{"type": "string", "description": "Of the archive it was installed from; absent for a folder put there by hand"},
				}),
				"PluginAsset": objectSchema(nil, map[string]any{
					"url":    map[string]any{"type": "string"},
					"size":   map[string]any{"type": "integer"},
					"sha256": map[string]any{"type": "string"},
				}),
				"InstallWorker": objectSchema(nil, map[string]any{
					"name":       map[string]any{"type": "string"},
					"state":      map[string]any{"type": "string", "enum": []install.WorkerState{install.WorkerOnline, install.WorkerOffline, install.WorkerPaused, install.WorkerAsleep}},
					"version":    map[string]any{"type": "string"},
					"free_bytes": map[string]any{"type": "integer", "description": "When the worker says"},
					"writable":   map[string]any{"type": "boolean"},
					"catalog":    map[string]any{"type": "array", "description": "The worker's own /v1/catalog; an entry's kind is absent for a tagger, and its registry is the sha256 of each registry file the worker runs the model with, by file name, its differs the files a received model's folder lacks or holds with other bytes", "items": map[string]any{"type": "object"}},
					"models":     map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/InstallModel"}},
				}),
				"InstallModel": objectSchema(nil, map[string]any{
					"name":    map[string]any{"type": "string"},
					"kind":    map[string]any{"type": "string", "description": "What the model does when it is no tagger; absent for a tagger"},
					"state":   map[string]any{"type": "string", "enum": []install.State{install.Installed, install.Partial, install.Failing}},
					"reason":  map[string]any{"type": "string", "description": "Why it is failing, reading the weights for one installed, or withdrawn by the registry for a tagger turned off that the kept manifest withdraws"},
					"enabled": map[string]any{"type": "boolean", "description": "Of a tagger; false for another kind, which has no switch"},
				}),
				"InstallCheck": objectSchema([]string{"ok"}, map[string]any{
					"ok":     map[string]any{"type": "boolean"},
					"reason": map[string]any{"type": "string", "description": "Why the check failed"},
				}),
				"CurrentJob": objectSchema(nil, map[string]any{
					"running":  map[string]any{"type": "boolean", "description": "The job slot is held: a job runs, or a scheduled run sits between its phases. A job started now would wait or be refused"},
					"finished": map[string]any{"type": "integer", "description": "Jobs finished since the server started. It only grows, so a poller that saw it below this value knows a job ended even after the status bar dropped it"},
					"queued":   map[string]any{"type": "integer", "description": "Images waiting in the auto-tag queue for the slot"},
					"job": objectSchema(nil, map[string]any{
						"type":        map[string]any{"type": "string", "description": "sync, autotag, tag, delete, move, relations, ..."},
						"processed":   map[string]any{"type": "integer"},
						"total":       map[string]any{"type": "integer"},
						"message":     map[string]any{"type": "string", "description": "The progress line"},
						"summary":     map[string]any{"type": "string", "description": "The outcome, once finished"},
						"error":       map[string]any{"type": "string", "description": "Why it failed, once finished"},
						"partial":     map[string]any{"type": "boolean", "description": "Finished with part of the work left undone"},
						"started_at":  map[string]any{"type": "string", "format": "date-time"},
						"finished_at": map[string]any{"type": "string", "format": "date-time", "nullable": true},
						"galleries":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The galleries it writes to; empty stands for all of them"},
					}),
				}),
				"Collection": objectSchema(nil, map[string]any{
					"id":    map[string]any{"type": "integer", "description": "Stable across a rename, and gone with the last member. Absent in a list while a rename is moving the members left under this name"},
					"name":  map[string]any{"type": "string", "description": "The label; images/search?q=collection:\"<name>\"&sort=order pages its members in reading order"},
					"count": map[string]any{"type": "integer", "description": "Members whose file is present"},
				}),
				"JobStarted": objectSchema([]string{"job"}, map[string]any{
					"job": map[string]any{"type": "string", "description": "GET /jobs/current follows the run"},
				}),
				"Events": objectSchema([]string{"log_id", "events", "next", "newest"}, map[string]any{
					"log_id": map[string]any{"type": "string", "description": "Changes when an import replaces the library, and not when the gallery is renamed"},
					"next":   map[string]any{"type": "integer", "minimum": 1, "description": "The after of the next call"},
					"newest": map[string]any{"type": "integer", "minimum": 1, "description": "The cursor past the last event kept: the after that reads from now on, without what came before"},
					"events": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Event"}},
				}),
				"Event": objectSchema([]string{"seq", "at", "type", "data"}, map[string]any{
					"seq":      map[string]any{"type": "integer"},
					"at":       map[string]any{"type": "string", "format": "date-time"},
					"type":     map[string]any{"type": "string", "enum": plugin.Monbooru.Events},
					"image_id": map[string]any{"type": "integer", "description": "Of an image.* event. An id comes back once its image is deleted; sha256 does not"},
					"source":   map[string]any{"type": "string", "description": "Whose call caused it: plugin:NAME, a paired app's name or token:NAME. Absent for the web UI and monbooru's own work"},
					"data": map[string]any{"type": "object", "description": "image.added {path, origin, sha256, type, transfer?}; image.tags {added?, removed?}, each a list of {tag, category}, a run of one image and source folded into one; " +
						"image.changed {fields}; image.moved {from, to}; image.replaced {old, new}, sha256s; image.missing and image.found {path}; image.deleted {path, sha256, transfer?}; " +
						"collection.created and collection.dissolved {id, name}; collection.renamed {id, name, from}; collection.members {id, name, ids, removed?}; " +
						"tag.renamed {id, name, category, from}, from {name, category}; tag.merged {id, name, category, merged, count}; tag.deleted {id, name, category, count}; tag.aliased {id, name, category, alias}; tag.implied {id, name, category, implied, removed?}; " +
						"relation.changed {kind, ids, removed?}. merged, alias and implied are {id, name, category}, a key marked ? is absent when it has nothing to say, and transfer names the gallery at the other end"},
				}),
				"EventsGone": objectSchema([]string{"error", "code", "oldest", "log_id"}, map[string]any{
					"error":  map[string]any{"type": "string"},
					"code":   map[string]any{"type": "string", "enum": []string{"gone"}},
					"oldest": map[string]any{"type": "integer", "minimum": 1, "description": "The cursor that reads all the log keeps"},
					"log_id": map[string]any{"type": "string"},
				}),
				"PaginatedCollections": paginatedSchema("#/components/schemas/Collection"),
				"PaginatedFolders":     paginatedSchema("#/components/schemas/Folder"),
				"ImplicationJob": objectSchema(nil, map[string]any{
					"created": map[string]any{"type": "boolean", "description": "Declare only: false when the edge already existed and is re-applied"},
					"job":     map[string]any{"type": "string", "description": "GET /jobs/current follows the run"},
				}),
				"PaginatedTags":   paginatedSchema("#/components/schemas/TagRow"),
				"PaginatedImages": paginatedSchema("#/components/schemas/Image"),
				"APIInfo": objectSchema(nil, map[string]any{
					"api":           map[string]any{"type": "string"},
					"version":       map[string]any{"type": "string", "description": "monbooru version"},
					"docs":          map[string]any{"type": "string"},
					"openapi":       map[string]any{"type": "string"},
					"monbooru_url":  map[string]any{"type": "string", "description": "monbooru's own address: server.base_url, or the one this request came to while base_url is a localhost address. Its API is under /api/v1/ there"},
					"monloader_url": map[string]any{"type": "string", "description": "monloader's address as a browser reaches it, its API under /api/v1/ there; the web url of Settings, or without one the localhost address monbooru calls it at, given only to a caller on the same machine, no proxy between; empty otherwise, or when the web url is a localhost address and the request came to another host"},
				}),
				"Health": objectSchema(nil, map[string]any{
					"app":          map[string]any{"type": "string", "description": "Always monbooru, so a second launch can tell its own instance from another program on the port"},
					"status":       map[string]any{"type": "string"},
					"version":      map[string]any{"type": "string", "description": "monbooru version"},
					"api":          map[string]any{"type": "integer", "description": "The API version this monbooru speaks"},
					"min_peer_api": map[string]any{"type": "integer", "description": "The oldest monloader API version it works with"},
					"plugins": objectSchema([]string{"contract", "slots", "blocks", "events", "providers"}, map[string]any{
						"contract":  map[string]any{"type": "integer", "description": "The plugin contract this monbooru speaks"},
						"slots":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The places a plugin can add to"},
						"blocks":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The block types a panel can hold"},
						"events":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The event types a plugin can read"},
						"providers": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The slots monbooru asks the plugin for something through"},
					}),
				}),
				"PairAccepted": objectSchema(nil, map[string]any{
					"request_id": map[string]any{"type": "string", "description": "The id to poll GET /pair/status with"},
					"status":     map[string]any{"type": "string", "enum": []string{"pending"}},
				}),
				"PairStatus": objectSchema(nil, map[string]any{
					"status": map[string]any{"type": "string", "enum": []string{"pending", "approved", "denied"}},
					"token":  map[string]any{"type": "string", "description": "The issued token, on the first poll after approval only"},
				}),
				"DeleteImageResponse": objectSchema(nil, map[string]any{
					"folder_deleted":     map[string]any{"type": "boolean", "description": "True when delete_empty_folder removed the emptied folder"},
					"folder":             map[string]any{"type": "string", "description": "The removed folder, relative to the gallery root"},
					"kept_changed_files": map[string]any{"type": "integer", "description": "The image's files kept on disk because they no longer hold its bytes"},
				}),
				"AutotagResponse": objectSchema(nil, map[string]any{
					"autotag": map[string]any{"type": "string", "description": "autotag job started, or autotag queued while another job holds the slot"},
					"images":  map[string]any{"type": "integer", "description": "How many images were queued"},
				}),
				"CreateImageResponse": map[string]any{
					"type":        "object",
					"description": "Bare Image on success; wrapped in {image, tag_warnings?, rejected_tags?, autotag?} when a tag was refused, a name is rejected in the gallery or autotag was requested.",
					"properties": map[string]any{
						"image":         map[string]any{"$ref": "#/components/schemas/Image"},
						"tag_warnings":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true},
						"rejected_tags": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true, "description": "Pushed names the gallery rejects, dropped and counted; the rest landed."},
						"autotag":       map[string]any{"type": "string", "nullable": true, "description": "Human-readable status about the auto-tag job"},
					},
				},
				"DuplicateImageResponse": map[string]any{
					"type":        "object",
					"description": "Returned when the posted file's SHA-256 is already known. The existing image is returned with the pushed tags and provenance merged in. A multipart upload's redundant copy is discarded; a JSON path-reference at a new path is recorded as an alias.",
					"properties": map[string]any{
						"image":         map[string]any{"$ref": "#/components/schemas/Image"},
						"alias_added":   map[string]any{"type": "boolean", "description": "True when the posted path was recorded as an alias of the existing image (JSON path-reference); false when a redundant multipart upload was discarded"},
						"merge":         map[string]any{"$ref": "#/components/schemas/MergeSummary"},
						"tag_warnings":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true},
						"rejected_tags": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true, "description": "Pushed names the gallery rejects, dropped and counted."},
					},
				},
				"MergeSummary": map[string]any{
					"type":        "object",
					"description": "What a duplicate push or enrich folded into the existing image. The merge reconciles the source's own tag slice to the pushed set; tags owned by the operator, the auto-tagger, or another source are never touched. Tags pushed without a source are only added, and tags_added counts them too.",
					"properties": map[string]any{
						"tags_added":    map[string]any{"type": "integer"},
						"tags_retired":  map[string]any{"type": "integer", "description": "Tags this source contributed earlier and no longer lists, kept but flagged stale"},
						"rating_filled": map[string]any{"type": "boolean", "description": "True when the push supplied a rating and the image had none; an existing rating is never displaced"},
						"source_added":  map[string]any{"type": "boolean"},
						"rejected_tags": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true, "description": "Pushed names the gallery rejects, dropped and counted; absent when none."},
					},
				},
				"ReplaceFileResponse": objectSchema(nil, map[string]any{
					"replaced":     map[string]any{"type": "boolean", "description": "False when the uploaded bytes already matched the stored file; the metadata merge still applied"},
					"merge":        map[string]any{"$ref": "#/components/schemas/MergeSummary"},
					"tag_warnings": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true},
				}),
				"EnrichResponse": objectSchema(nil, map[string]any{
					"merge":        map[string]any{"$ref": "#/components/schemas/MergeSummary"},
					"verified":     map[string]any{"type": "boolean", "description": "False when verify was requested but the source reported no md5, or when a similarity-matched origin's differing file was applied unverified"},
					"tag_warnings": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "nullable": true},
				}),
				"TagArray": map[string]any{
					"type":  "array",
					"items": map[string]any{"$ref": "#/components/schemas/Tag"},
				},
				"Image": objectSchema(nil, map[string]any{
					"id":                   map[string]any{"type": "integer"},
					"sha256":               map[string]any{"type": "string"},
					"md5":                  map[string]any{"type": "string", "description": "md5 of the stored file, \"\" until computed. The local digest, not the md5 an origin claims"},
					"canonical_path":       map[string]any{"type": "string"},
					"aliases":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"file_type":            map[string]any{"type": "string", "enum": fileTypeNames()},
					"width":                map[string]any{"type": "integer", "nullable": true},
					"height":               map[string]any{"type": "integer", "nullable": true},
					"file_size":            map[string]any{"type": "integer"},
					"is_favorited":         map[string]any{"type": "boolean"},
					"is_inbox":             map[string]any{"type": "boolean", "description": "true = needs triage (sits in the inbox); false = curated. New ingests default to true."},
					"is_missing":           map[string]any{"type": "boolean"},
					"scheduled_lookup":     map[string]any{"type": "boolean", "description": "Whether the nightly online-booru lookup considers this image. Absent from search results. Settable via PATCH /images/{id}; setting it true also resets an exhausted retry ladder."},
					"data":                 map[string]any{"type": "object", "additionalProperties": dataValueSchema(), "description": "What plugins keep on the image, by PLUGIN.KEY; absent without any. q takes it as data:PLUGIN.KEY, data:PLUGIN.KEY:>0.4 or data:PLUGIN.KEY:text"},
					"scheduled_lookup_ptr": map[string]any{"type": "boolean", "description": "The same opt-in for the nightly PTR lookup, which is free per image and has its own ladder. Absent from search results, settable the same way."},
					"lookup": map[string]any{
						"type":        "object",
						"description": "Recorded lookup history per backend ('ptr' / 'booru'), absent when nothing has ever been tried. Absent from search results.",
						"additionalProperties": objectSchema(nil, map[string]any{
							"last_at":     map[string]any{"type": "string", "format": "date-time", "description": "When the last attempt concluded"},
							"last_result": map[string]any{"type": "string", "description": "'hit' or 'miss'; absent while nothing has concluded"},
							"attempts":    map[string]any{"type": "integer", "description": "Consecutive concluded misses"},
							"next_due_at": map[string]any{"type": "string", "format": "date-time", "description": "When the backend may try again; absent when no scheduled run will try it"},
						}),
					},
					"auto_tagged_at":   map[string]any{"type": "string", "format": "date-time", "nullable": true},
					"source_type":      map[string]any{"type": "string", "description": "Generation-tool source: 'a1111', 'comfyui', 'a1111,comfyui', or 'none'. Filtered by the search keyword 'ai:'."},
					"origin":           map[string]any{"type": "string", "description": "How the image got into the gallery: 'ingest' for watcher/sync, 'upload' for the web UI, or any caller-supplied string (app name, URL...) set via POST /images with 'via'"},
					"source":           map[string]any{"type": "string", "description": "Site label of the primary (first) entry of 'sources'. Empty string when the image has no origin. Filtered by the search keyword 'source:' which matches any of the image's sources. Settable on create and via PATCH /images/{id}."},
					"url":              map[string]any{"type": "string", "description": "URL of the primary (first) entry of 'sources'. Empty string when the image has no origin. Must start with http:// or https://. Settable on create and via PATCH /images/{id}."},
					"page_count":       map[string]any{"type": "integer", "nullable": true, "description": "Number of pages for cbz / manga rows; null on every other file type."},
					"collection":       map[string]any{"type": "string", "description": "Home collection label - mirrors the first entry of 'collections'. Empty string when unset. Filtered by the search keyword 'collection:' (exact match). Settable on create and via PATCH /images/{id}."},
					"collection_order": map[string]any{"type": "integer", "nullable": true, "description": "1-based position within the home collection. Null when unset. Settable on create and via PATCH /images/{id}."},
					"collections": map[string]any{
						"type":        "array",
						"description": "Every collection the image belongs to. The scalar collection / collection_order fields mirror the home membership. Managed through the web UI; the API sets the home via collection / collection_order, and a duplicate push files the image into its collection as a further membership. Absent from search results.",
						"items": objectSchema(nil, map[string]any{
							"name":  map[string]any{"type": "string"},
							"order": map[string]any{"type": "integer", "nullable": true, "description": "1-based position within this collection. Null when unset."},
						}),
					},
					"sources": map[string]any{
						"type":        "array",
						"description": "Every origin the image came from. The scalar source / url fields mirror the primary (first) origin. PATCH edits the primary through source / url; a push or enrich adds or updates the origin it names.",
						"items": objectSchema(nil, map[string]any{
							"site":                  map[string]any{"type": "string", "description": "Site label, e.g. \"danbooru\"; empty for a url-only origin."},
							"post_id":               map[string]any{"type": "string", "description": "Upstream post id; omitted for a manually-added origin."},
							"url":                   map[string]any{"type": "string"},
							"commentary":            map[string]any{"type": "string", "description": "Artist commentary pulled from (or hand-entered for) this origin; omitted when empty."},
							"commentary_translated": map[string]any{"type": "string", "description": "Translation of that commentary where the source published one; omitted when empty."},
							"original":              map[string]any{"type": "string", "description": "Upstream artist source the post declared (usually a URL, newline-joined when several); omitted when empty."},
							"similarity":            map[string]any{"type": "number", "description": "The latest positive similarity-service score a lookup matched this origin with: a percentage as the service reports it (0-100), not range-checked. Omitted for an exact or manual origin. A matched origin's refetches skip the md5 verify."},
						}),
					},
					"note":            map[string]any{"type": "string", "description": "Operator's freeform note. Never written by a push or enrich."},
					"original_source": map[string]any{"type": "string", "description": "Legacy image-level original source URL. Read-only: only a gallery transfer still carries it."},
					"annotations": map[string]any{
						"type":        "array",
						"description": "Positional note boxes pulled per source, in original-image pixel coordinates. Omitted when empty. Absent from search results.",
						"items": objectSchema(nil, map[string]any{
							"site":      map[string]any{"type": "string", "description": "The source site the note came from."},
							"post_id":   map[string]any{"type": "string", "description": "The post on that site; omitted when the source has none."},
							"x":         map[string]any{"type": "integer"},
							"y":         map[string]any{"type": "integer"},
							"w":         map[string]any{"type": "integer"},
							"h":         map[string]any{"type": "integer"},
							"body":      map[string]any{"type": "string", "description": "The stored body, in monbooru's annotation markup."},
							"body_text": map[string]any{"type": "string", "description": "The body flattened to plain text. Present only when the body carries markup."},
						}),
					},
					"ingested_at":   map[string]any{"type": "string", "format": "date-time"},
					"thumbnail_url": map[string]any{"type": "string"},
					"phash":         map[string]any{"type": "string", "nullable": true, "description": "16-char hex perceptual hash; null until the phash backfill or ingest has populated it."},
					"tags":          map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Tag"}},
					"tag_sources": map[string]any{
						"type":                 "object",
						"description":          "Per-tag source ledger keyed by the tag's category:name form (bare for general): every source that applied or re-confirmed the tag. Absent from search results.",
						"additionalProperties": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
				}),
				"ImageRelations": map[string]any{
					"type":        "object",
					"description": "Declared relations centred on one image. duplicate_group / alternate_group are null when the image is not part of a group; version_parent / version_child are null and derivative_sources / derivatives empty when no edge exists.",
					"properties": map[string]any{
						"duplicate_group": map[string]any{
							"type":     "object",
							"nullable": true,
							"properties": map[string]any{
								"id":                map[string]any{"type": "integer"},
								"original_image_id": map[string]any{"type": "integer"},
								"member_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
							},
						},
						"alternate_group": map[string]any{
							"type":     "object",
							"nullable": true,
							"properties": map[string]any{
								"id":         map[string]any{"type": "integer"},
								"member_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
							},
						},
						"version_parent":     map[string]any{"type": "integer", "nullable": true, "description": "id of the older revision; null when this image is the chain root."},
						"version_child":      map[string]any{"type": "integer", "nullable": true, "description": "id of the newer revision; null when this image is the chain leaf."},
						"derivative_sources": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "ids of the images this image is based on; empty when it is based on none."},
						"derivatives":        map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
					},
				},
			},
		},
		"security": []map[string]any{
			{"bearerAuth": []string{}},
		},
		"paths": map[string]any{
			"/": map[string]any{
				"get": op("API info", "apiInfo",
					nil,
					map[string]any{
						"200": resp("API metadata", "#/components/schemas/APIInfo"),
						"503": resp("API disabled (no token configured)", "#/components/schemas/Error"),
					}),
			},
			"/images": map[string]any{
				"post": opBody("Add an image", "createImage",
					[]map[string]any{galleryParam()},
					map[string]any{
						"required": true,
						"content": map[string]any{
							"multipart/form-data": map[string]any{
								"schema": objectSchema([]string{"file"}, map[string]any{
									"file":                        map[string]any{"type": "string", "format": "binary", "description": "Image, video, or cbz/zip archive"},
									"tags":                        map[string]any{"type": "string", "description": "JSON-encoded array of tag names"},
									"client_tags":                 map[string]any{"type": "string", "description": "Optional JSON array of the sender's own tags, attributed to via rather than the source, so a refetch of that source does not read them as dropped."},
									"folder":                      map[string]any{"type": "string", "description": "Destination subfolder under the gallery root; missing directories are created. Blank uses gallery.default_upload_folder (the gallery root when that is unset)."},
									"autotag":                     map[string]any{"type": "string", "description": "Set to \"true\" to auto-tag the new image, queued while another job runs"},
									"tagger_name":                 map[string]any{"type": "string", "description": "Optional auto-tagger name; when set with autotag, restricts the job to that tagger"},
									"via":                         map[string]any{"type": "string", "description": "Optional caller-supplied identifier (app name, URL...). Stored as images.origin and attached to each initial tag via image_tags.tagger_name, unless a non-empty source is sent, which takes the attribution instead so each source owns a prunable slice. A contract 2 plugin's is plugin:NAME, whatever it sends as via or source. Blank defaults images.origin to 'upload' for multipart mode."},
									"source":                      map[string]any{"type": "string", "description": "Optional site label for the image's origin (site name, scraper...). Recorded as a source; on a duplicate-SHA push its tags and provenance merge into the existing image instead of being discarded."},
									"url":                         map[string]any{"type": "string", "description": "Optional canonical web URL the image came from. Must start with http:// or https://. Recorded on the same origin as 'source'."},
									"md5":                         map[string]any{"type": "string", "description": "Optional md5 the source claims for the file (<=64 chars). Recorded on the origin row as an audit trail; never a dedup key."},
									"post_id":                     map[string]any{"type": "string", "description": "Optional post id at that source, recorded on the origin row."},
									"post_width":                  map[string]any{"type": "string", "description": "What the post says its own file's width is; recorded on the origin row beside the md5, never measured from the bytes."},
									"post_height":                 map[string]any{"type": "string", "description": "The same for height."},
									"post_size":                   map[string]any{"type": "string", "description": "The same for the file size in bytes."},
									"post_ext":                    map[string]any{"type": "string", "description": "The same for the extension the post declares."},
									"withheld_categories":         map[string]any{"type": "string", "description": "Optional JSON array of tag categories the sender left out of tags by choice: the source reconcile does not read their tags as gone from the post."},
									"withheld_tags":               map[string]any{"type": "string", "description": "Optional JSON array of tags the post still lists that the sender left out of tags by choice: the source reconcile does not read them as gone from the post."},
									"parent_url":                  map[string]any{"type": "string", "description": "Optional canonical URL of the post this post declares as its parent. Must start with http:// or https://. Recorded on the same origin as 'source'; when the parent's post lands in the gallery too, the pair is linked as a derivative relation."},
									"commentary":                  map[string]any{"type": "string", "description": "Optional artist commentary for the pushed source (<=10000 chars)."},
									"commentary_translated":       map[string]any{"type": "string", "description": "Optional translation of that commentary (<=10000 chars)."},
									"commentary_dtext":            map[string]any{"type": "string", "description": "The source's own DText for that commentary, converted to monbooru's markup on the way in and preferred over the plain rendering beside it. Same idea as a note's body_html."},
									"commentary_translated_dtext": map[string]any{"type": "string", "description": "The same for the translation."},
									"original":                    map[string]any{"type": "string", "description": "Optional upstream artist source the post declared (<=2048 chars, newline-joined when several). Recorded on the same origin as 'source'."},
									"notes":                       map[string]any{"type": "string", "description": "Optional JSON-encoded array of positional note boxes ({x, y, w, h, body}; a box may carry body_html instead, the source's own HTML, cut to its first 16000 characters and converted to monbooru's markup on the way in; a body keeps its first 4000 characters) for the pushed source."},
									"collection":                  map[string]any{"type": "string", "description": "Optional collection label (images.series). Written on the new row; on a duplicate-SHA push added as a membership that never displaces the existing home."},
									"collection_order":            map[string]any{"type": "string", "description": "Optional 1-based position within the collection. Requires a non-empty collection in the same request."},
								}),
							},
							"application/json": map[string]any{
								"schema": objectSchema([]string{"path"}, map[string]any{
									"path":                        map[string]any{"type": "string", "description": "Path to a file already inside the gallery. Absolute paths are used as given; a relative path resolves under gallery/<folder> when folder is set, and otherwise against the server's working directory, so send an absolute path or a folder. The file must sit inside the gallery root, in a folder the gallery indexes, or the request is refused with 400."},
									"tags":                        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									"client_tags":                 map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The sender's own tags, attributed to via rather than the source, so a refetch of that source does not read them as dropped."},
									"folder":                      map[string]any{"type": "string", "description": "Destination subfolder for relative paths"},
									"autotag":                     map[string]any{"type": "boolean", "description": "Auto-tag the new image, queued while another job runs"},
									"tagger_name":                 map[string]any{"type": "string", "description": "Optional auto-tagger name"},
									"via":                         map[string]any{"type": "string", "description": "Optional caller-supplied identifier. Stored as images.origin and attached to each initial tag, unless a non-empty source is sent, which takes the attribution instead. Blank defaults images.origin to 'ingest' for JSON path-reference mode."},
									"source":                      map[string]any{"type": "string", "description": "Optional site label for the image's origin (site name, scraper...). Recorded as a source; on a duplicate-SHA push its tags and provenance merge into the existing image instead of being discarded."},
									"url":                         map[string]any{"type": "string", "description": "Optional canonical web URL the image came from. Must start with http:// or https://. Recorded on the same origin as 'source'."},
									"md5":                         map[string]any{"type": "string", "description": "Optional md5 the source claims for the file (<=64 chars). Recorded on the origin row as an audit trail; never a dedup key."},
									"post_id":                     map[string]any{"type": "string", "description": "Optional post id at that source, recorded on the origin row."},
									"post_width":                  map[string]any{"type": "integer", "description": "What the post says its own file's width is; recorded on the origin row beside the md5, never measured from the bytes."},
									"post_height":                 map[string]any{"type": "integer", "description": "The same for height."},
									"post_size":                   map[string]any{"type": "integer", "description": "The same for the file size in bytes."},
									"post_ext":                    map[string]any{"type": "string", "description": "The same for the extension the post declares."},
									"withheld_categories":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tag categories the sender left out of tags by choice: the source reconcile does not read their tags as gone from the post."},
									"withheld_tags":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags the post still lists that the sender left out of tags by choice: the source reconcile does not read them as gone from the post."},
									"parent_url":                  map[string]any{"type": "string", "description": "Optional canonical URL of the post this post declares as its parent. Must start with http:// or https://. Recorded on the same origin as 'source'; when the parent's post lands in the gallery too, the pair is linked as a derivative relation."},
									"commentary":                  map[string]any{"type": "string", "description": "Optional artist commentary for the pushed source (<=10000 chars)."},
									"commentary_translated":       map[string]any{"type": "string", "description": "Optional translation of that commentary (<=10000 chars)."},
									"commentary_dtext":            map[string]any{"type": "string", "description": "The source's own DText for that commentary, converted to monbooru's markup on the way in and preferred over the plain rendering beside it. Same idea as a note's body_html."},
									"commentary_translated_dtext": map[string]any{"type": "string", "description": "The same for the translation."},
									"original":                    map[string]any{"type": "string", "description": "Optional upstream artist source the post declared (<=2048 chars, newline-joined when several). Recorded on the same origin as 'source'."},
									"notes":                       map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Optional positional note boxes ({x, y, w, h, body}; a box may carry body_html instead, the source's own HTML, cut to its first 16000 characters and converted to monbooru's markup on the way in; a body keeps its first 4000 characters) for the pushed source."},
									"collection":                  map[string]any{"type": "string", "description": "Optional collection label (images.series). Written on the new row; on a duplicate-SHA push added as a membership that never displaces the existing home."},
									"collection_order":            map[string]any{"type": "integer", "description": "Optional 1-based position within the collection. Requires a non-empty collection in the same request."},
								}),
							},
						},
					},
					map[string]any{
						"200": resp("Duplicate SHA-256: existing image returned with the pushed tags and provenance merged; alias_added is true only when a JSON path-reference recorded a new alias", "#/components/schemas/DuplicateImageResponse"),
						"201": resp("Image created", "#/components/schemas/CreateImageResponse"),
						"400": resp("Invalid request or unsupported file type", "#/components/schemas/Error"),
						"413": resp("File exceeds max size", "#/components/schemas/Error"),
						"415": resp("The file does not decode as an image", "#/components/schemas/Error"),
						"422": resp("via or source starts with plugin: or automation:, which names a tag source of theirs (reserved_source)", "#/components/schemas/Error"),
						"500": resp("Ingest failure", "#/components/schemas/Error"),
						"503": resp("No active gallery; gallery_unavailable when the gallery folder cannot be read", "#/components/schemas/Error"),
					}),
			},
			"/images/search": map[string]any{
				"get": op("Search images", "searchImages",
					[]map[string]any{
						galleryParam(),
						queryParam("q", "Search query (tag list, filters, wildcards). A sort: term in it, such as sort:filesize or sort:filesize:asc, wins over sort and order"),
						queryParam("sort", "Sort field: newest, filesize, created, modified, resolution, width, height, color, filename, tagcount, order, random, similarity (ranks by tag overlap with the image a similar: term names; newest without one), id, data:PLUGIN.KEY (a plugin's data; an image without it goes last, and pages go by offset)"),
						queryParam("order", "Sort order: asc, desc"),
						queryParam("seed", "Random-sort seed for stable pagination when sort=random"),
						queryParam("page", "Page number (1-based)"),
						queryParam("after", "Image id: reads the results past that image and ignores page, so a walk misses none when one is added or gone meanwhile. For the sorts newest, filesize, created, modified, resolution, width, height, color, filename, tagcount and, outside a collection, order"),
						queryParam("limit", "Results per page (max 200)"),
						queryParam("page_size", "Synonym for limit"),
					},
					map[string]any{
						"200": resp("Paginated image list", "#/components/schemas/PaginatedImages"),
						"400": resp("after that is no image id, under another sort, or naming an image that is gone (bad_cursor)", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}": map[string]any{
				"get": op("Get image metadata", "getImage",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					map[string]any{
						"200": resp("Image metadata", "#/components/schemas/Image"),
						"404": resp("Not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
				"patch": opBody("Edit image fields", "patchImage",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					jsonBodySchema(true, map[string]any{
						"type":        "object",
						"description": "Any subset of the editable fields. An absent or null field is left unchanged; an empty string clears a text field. Clearing collection also clears collection_order, and collection_order sent with an empty collection is refused; to clear collection_order on its own, clear the collection.",
						"properties": map[string]any{
							"source":               map[string]any{"type": "string", "description": "Operator-edited provenance label (<=200 chars). Empty clears."},
							"url":                  map[string]any{"type": "string", "description": "Canonical web URL (<=2048 chars, http:// or https://). Empty clears."},
							"collection":           map[string]any{"type": "string", "description": "Collection label (images.series), without a control character. Empty clears."},
							"collection_order":     map[string]any{"type": "integer", "description": "1-based position within the collection. Requires a non-empty collection (incoming or already stored)."},
							"is_favorited":         map[string]any{"type": "boolean"},
							"is_inbox":             map[string]any{"type": "boolean", "description": "true = sits in the inbox (needs triage); false = curated."},
							"scheduled_lookup":     map[string]any{"type": "boolean", "description": "Whether the nightly online-booru lookup considers this image. Setting it true also resets an exhausted retry ladder, exactly like the detail page's [look again]."},
							"scheduled_lookup_ptr": map[string]any{"type": "boolean", "description": "The same opt-in for the nightly PTR lookup. Setting it true resets that backend's ladder."},
						},
					}),
					map[string]any{
						"200": resp("Updated image", "#/components/schemas/Image"),
						"400": resp("Invalid request (bad url, a control character in collection, order without a collection, or no editable fields supplied)", "#/components/schemas/Error"),
						"404": resp("Not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
						"409": resp("Relabel collides with another origin the image already carries", "#/components/schemas/Error"),
						"422": resp("source starts with plugin: or automation:, which names a tag source of theirs (reserved_source)", "#/components/schemas/Error"),
					}),
				"delete": op("Delete image from library", "deleteImage",
					[]map[string]any{
						pathParam("id", "Image ID"),
						galleryParam(),
						queryParam("delete_empty_folder", "Remove containing folder if empty after deletion"),
					},
					map[string]any{
						"200": resp("Deleted, with what else the delete did", "#/components/schemas/DeleteImageResponse"),
						"204": map[string]any{"description": "Deleted"},
						"404": resp("Not found", "#/components/schemas/Error"),
						"500": resp("Delete failed server-side", "#/components/schemas/Error"),
						"503": resp("No active gallery; gallery_unavailable when the gallery folder cannot be read", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/enrich": map[string]any{
				"post": map[string]any{
					"summary":     "Apply fetched metadata to an existing image",
					"operationId": "enrichImage",
					"description": "Metadata-only counterpart of a duplicate push, used by monloader's source refetch. Shares the duplicate-push merge semantics: the origin upserts, the source's own tag slice reconciles to the pushed set, and empty url / md5 / commentary / commentary_translated / original / notes leave the stored values be.",
					"parameters":  []map[string]any{pathParam("id", "Image ID"), galleryParam()},
					"requestBody": jsonBodySchema(true, objectSchema(nil, map[string]any{
						"tags":                        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"source":                      map[string]any{"type": "string", "description": "Site label of the origin being refetched"},
						"post_id":                     map[string]any{"type": "string", "description": "Optional post id at that source, recorded on the origin row."},
						"url":                         map[string]any{"type": "string"},
						"source_md5":                  map[string]any{"type": "string", "description": "md5 the source claims (<=64 chars). Compared against the stored file when verify is set; recorded on the origin row."},
						"parent_url":                  map[string]any{"type": "string", "description": "Canonical URL of the post this post declares as its parent. Recorded on the origin row; when both sides are in the gallery the pair is linked as a derivative relation. Empty keeps the stored value."},
						"post_width":                  map[string]any{"type": "integer", "description": "What the post says the file it serves is. Recorded on the origin row and rendered beside the origin; drives upgrade:bigger. 0 or absent keeps the stored value."},
						"post_height":                 map[string]any{"type": "integer"},
						"post_size":                   map[string]any{"type": "integer", "description": "Byte size the post declares. Used for the gain test when the post publishes no dimensions."},
						"post_ext":                    map[string]any{"type": "string", "description": "File extension the post serves, no dot."},
						"withheld_categories":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tag categories the sender left out of tags by choice: the source reconcile does not read their tags as gone from the post."},
						"withheld_tags":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags the post still lists that the sender left out of tags by choice: the source reconcile does not read them as gone from the post."},
						"verify":                      map[string]any{"type": "boolean", "description": "When true and source_md5 is non-empty, the stored file is hashed and compared first; a mismatch applies nothing and returns 409 - unless the origin is similarity-matched, whose file differs by design."},
						"similarity":                  map[string]any{"type": "number", "description": "Similarity-service score when the post was found by image similarity rather than an exact hash: a percentage as the service reports it (0-100), not range-checked. Recorded on the origin row over the stored score; a matched origin's refetches skip the md5 verify. 0, negative or absent keeps the stored score."},
						"commentary":                  map[string]any{"type": "string"},
						"commentary_translated":       map[string]any{"type": "string", "description": "Translation of the commentary. A non-empty value overwrites the stored one."},
						"commentary_dtext":            map[string]any{"type": "string", "description": "The source's own DText for that commentary, converted to monbooru's markup on the way in and preferred over the plain rendering beside it. Same idea as a note's body_html."},
						"commentary_translated_dtext": map[string]any{"type": "string", "description": "The same for the translation."},
						"original":                    map[string]any{"type": "string", "description": "Upstream artist source the post declared (<=2048 chars, newline-joined when several). A non-empty value overwrites the stored one."},
						"notes":                       map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "Positional note boxes ({x, y, w, h, body}; a box may carry body_html instead, the source's own HTML, cut to its first 16000 characters and converted to monbooru's markup on the way in; a body keeps its first 4000 characters); a non-empty array replaces the set this origin contributed."},
					})),
					"responses": map[string]any{
						"200": resp("Metadata applied", "#/components/schemas/EnrichResponse"),
						"404": resp("Not found", "#/components/schemas/Error"),
						"409": resp("Hash mismatch: the source returned a different file; nothing was changed. Not raised for a similarity-matched origin", "#/components/schemas/Error"),
						"403": resp("The token of a contract 2 plugin, whose tags go under its own source (forbidden)", "#/components/schemas/Error"),
						"422": resp("source starts with plugin: or automation:, which names a tag source of theirs (reserved_source)", "#/components/schemas/Error"),
						"500": resp("A merge write failed (recorded as an error fetch status)", "#/components/schemas/Error"),
					},
				},
			},
			"/images/{id}/fetch-status": map[string]any{
				"post": map[string]any{
					"summary":     "Report a source-fetch outcome",
					"operationId": "reportFetchStatus",
					"description": "Lets monloader report a fetch that failed before it could enrich (unsupported URL, timeout, blocked) so the detail page's pending pill resolves instead of polling to its cap.",
					"parameters":  []map[string]any{pathParam("id", "Image ID"), galleryParam()},
					"requestBody": jsonBodySchema(true, objectSchema([]string{"state"}, map[string]any{
						"state":   map[string]any{"type": "string", "description": "Outcome state, e.g. \"error\""},
						"message": map[string]any{"type": "string", "description": "Operator-facing detail shown on the image's fetch pill"},
						"kind":    map[string]any{"type": "string", "description": "The reporting job's kind (lookup, metadata or replace): a report of any kind but lookup concludes no scheduled lookup"},
						"backend": map[string]any{"type": "string", "description": "The lookup job's backend (ptr, booru or all): a terminal state concludes only that backend's in-flight scheduled lookup, all both. Without kind and backend every in-flight lookup on the image concludes"},
					})),
					"responses": map[string]any{
						"200": map[string]any{"description": "Recorded"},
						"400": resp("Missing state", "#/components/schemas/Error"),
					},
				},
			},
			"/images/{id}/autotag": map[string]any{
				"post": opBody("Auto-tag an image", "autotagImage",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					jsonBodySchema(false, objectSchema(nil, map[string]any{
						"tagger_name": map[string]any{"type": "string", "description": "Run only this tagger (a name GET /taggers lists as applying). Empty runs every tagger that applies."},
					})),
					autotagResponses("Not found")),
			},
			"/images/autotag": map[string]any{
				"post": opBody("Auto-tag several images", "autotagImages",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"ids"}, map[string]any{
						"ids":         map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "1 to 5000 image ids; nothing is queued when one names no image"},
						"tagger_name": map[string]any{"type": "string", "description": "Run only this tagger. Empty runs every tagger that applies."},
					})),
					autotagResponses("An id names no image")),
			},
			"/images/data/{key}": map[string]any{
				"put": opBody("Write plugin data on images", "putPluginData",
					[]map[string]any{pathParam("key", dataKeyDescription), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"values"}, map[string]any{
						"values": map[string]any{"type": "object", "maxProperties": maxDataValues, "additionalProperties": dataValueSchema(), "description": "Image id to value. An unknown image is skipped"},
					})),
					map[string]any{
						"200": map[string]any{"description": "Written", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"written"}, map[string]any{
							"written": map[string]any{"type": "integer", "description": "Images that hold the value now"},
						})}}},
						"400": resp("No values", "#/components/schemas/Error"),
						"403": resp("The token is no plugin's (no_plugin)", "#/components/schemas/Error"),
						"422": resp("A bad key, id or value, over 10000 values (too_many_values), or a 33rd key for the plugin in the gallery (too_many_keys)", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/data/{key}": map[string]any{
				"put": opBody("Write plugin data on an image", "putImageData",
					[]map[string]any{pathParam("id", "Image ID"), pathParam("key", dataKeyDescription), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"value"}, map[string]any{"value": dataValueSchema()})),
					map[string]any{
						"204": map[string]any{"description": "Written"},
						"403": resp("The token is no plugin's (no_plugin)", "#/components/schemas/Error"),
						"404": resp("Image not found", "#/components/schemas/Error"),
						"422": resp("A bad key or value, or a 33rd key for the plugin in the gallery (too_many_keys)", "#/components/schemas/Error"),
					}),
				"delete": op("Drop plugin data from an image, with the write scope", "deleteImageData",
					[]map[string]any{pathParam("id", "Image ID"), pathParam("key", dataKeyDescription), galleryParam()},
					map[string]any{
						"204": map[string]any{"description": "The image holds no such value now"},
						"403": resp("The token is no plugin's (no_plugin), or lacks the write scope (insufficient_scope)", "#/components/schemas/Error"),
						"404": resp("Image not found", "#/components/schemas/Error"),
						"422": resp("A bad key", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/move": map[string]any{
				"post": opBody("Move or rename an image", "moveImage",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					jsonBodySchema(true, objectSchema(nil, map[string]any{
						"folder": map[string]any{"type": "string", "description": "Destination folder relative to the gallery, or a template; empty is the gallery root, absent keeps the folder. Created when it does not exist"},
						"name":   map[string]any{"type": "string", "description": "New file name, or a template; absent or empty keeps the name. The extension stays"},
					})),
					map[string]any{
						"200": map[string]any{"description": "The file is there", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"path"}, map[string]any{
							"path": map[string]any{"type": "string", "description": "The image's new canonical_path; a name already taken there is numbered"},
						})}}},
						"400": resp("Neither folder nor name", "#/components/schemas/Error"),
						"404": resp("Image not found", "#/components/schemas/Error"),
						"409": resp("Another background job is running", "#/components/schemas/Error"),
						"422": resp("A folder outside the gallery, a name or a template monbooru refuses, or a missing file", "#/components/schemas/Error"),
					}),
			},
			"/images/move": map[string]any{
				"post": opBody("Move or rename several images", "moveImages",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"ids"}, map[string]any{
						"ids":      idListSchema("Image ids, in the order {n} counts, an id given twice counted once; one that cannot be moved is counted as failed"),
						"folder":   map[string]any{"type": "string", "description": "As on /images/{id}/move"},
						"template": map[string]any{"type": "string", "description": "File name template; one without a token is numbered. One of folder and template is required"},
					})),
					map[string]any{
						"202": resp("The move runs as one job", "#/components/schemas/JobStarted"),
						"400": resp("No ids or over 1000, or neither folder nor template", "#/components/schemas/Error"),
						"404": resp("An id names no image; nothing is moved", "#/components/schemas/Error"),
						"409": resp("Another background job is running", "#/components/schemas/Error"),
						"422": resp("A folder outside the gallery, or a template monbooru refuses", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/tags": map[string]any{
				"get": op("List image tags", "listImageTags",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					map[string]any{
						"200": resp("Image tag list", "#/components/schemas/TagArray"),
						"404": resp("Not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
				"post": opBody("Add tags to image, or take the caller's own off", "addImageTags",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					jsonBodySchema(true, objectSchema(nil, map[string]any{
						"tags": map[string]any{
							"type":        "array",
							"items":       map[string]any{"type": "string"},
							"description": "Tag names to add; one of tags, items and remove is required",
						},
						"items": map[string]any{
							"type":        "array",
							"description": "Tags to add with what the caller knows of them; a tag the same via gave before takes its new confidence",
							"items": objectSchema([]string{"name"}, map[string]any{
								"name":       map[string]any{"type": "string"},
								"confidence": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
								"is_auto":    map[string]any{"type": "boolean", "description": "Adds it as an auto-tagger's: needs confidence, counts the image as auto-tagged, goes with Remove auto tags, and as a rating yields to one no tagger gave"},
							}),
						},
						"remove": map[string]any{
							"type":        "array",
							"items":       map[string]any{"type": "string"},
							"description": "For the token of a contract 2 plugin alone: tag names to take off before the adds, each only as far as its own source, plugin:NAME, gave it. A tag another source gives too stays",
						},
						"via": map[string]any{
							"type":        "string",
							"description": "Optional caller-supplied identifier attached to each added tag (app name, URL...); stored in image_tags.tagger_name so the detail page can surface which third party contributed them. A contract 2 plugin's tags go under plugin:NAME whatever it sends",
						},
					})),
					map[string]any{
						"400": resp("Invalid request (invalid JSON, no tags, or a malformed via)", "#/components/schemas/Error"),
						"403": resp("remove on a token that is no contract 2 plugin's (no_plugin)", "#/components/schemas/Error"),
						"404": resp("Image not found", "#/components/schemas/Error"),
						"422": resp("An item without a name, with is_auto and no confidence, or with one outside 0 to 1; or a via that starts with plugin: or automation:, which names a tag source of theirs (reserved_source)", "#/components/schemas/Error"),
						"409": resp("A name in remove matches more than one tag on the image: name it category:name", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
						"200": map[string]any{
							"description": "Bare TagArray on success; wrapped in {tags, tag_warnings?, rejected_tags?} when any tag failed validation or a name is rejected in the gallery.",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"oneOf": []map[string]any{
											{"$ref": "#/components/schemas/TagArray"},
											objectSchema(nil, map[string]any{
												"tags":          map[string]any{"$ref": "#/components/schemas/TagArray"},
												"tag_warnings":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
												"rejected_tags": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
											}),
										},
									},
								},
							},
						},
					}),
				"delete": opBody("Remove tags from image", "removeImageTags",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"tags"}, map[string]any{
						"tags": map[string]any{
							"type":        "array",
							"items":       map[string]any{"type": "string"},
							"description": "Tag names to remove",
						},
					})),
					map[string]any{
						"200": resp("Updated tag list", "#/components/schemas/TagArray"),
						"400": resp("Empty `tags`", "#/components/schemas/Error"),
						"404": resp("Not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
						"409": resp("conflict for a name matching more than one tag on the image; tag_implied when another tag on the image implies the one being removed", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/file": map[string]any{
				"get": op("Download original image/video bytes", "getImageFile",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "Original file bytes", "content": binaryContent("application/octet-stream")},
						"404": resp("Not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
				"post": map[string]any{
					"summary":     "Replace the image's file in place",
					"description": "The file-carrying sibling of enrich: the uploaded bytes replace the existing row's file while the row and everything attached to it survive. Content-derived state (sha256, dimensions, size, type, embedded metadata, thumbnail, phash) is re-derived, annotation boxes scale to the new dimensions, and the accompanying metadata fields land through the same merge as a push. The driving origin is marked exact (similarity reset, md5 refreshed), except after a JPEG rescue (the upload re-encoded because it does not decode): that origin keeps the md5 the source served, a similarity mark of 100 and upgrade_kept, so a verified refresh applies unverified instead of answering 409 hash_mismatch. An upload whose sha256 matches the stored file applies the metadata only and answers replaced=false. Still-image and GIF rows only; a video or archive row, or a video or archive upload, is 409 wrong_type.",
					"operationId": "replaceImageFile",
					"parameters":  []map[string]any{pathParam("id", "Image ID"), galleryParam()},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"multipart/form-data": map[string]any{
								"schema": objectSchema([]string{"file"}, map[string]any{
									"file":                        map[string]any{"type": "string", "format": "binary"},
									"tags":                        map[string]any{"type": "string", "description": "JSON array of tag names, merged like an enrich"},
									"source":                      map[string]any{"type": "string"},
									"post_id":                     map[string]any{"type": "string"},
									"url":                         map[string]any{"type": "string"},
									"md5":                         map[string]any{"type": "string", "description": "md5 the source claims; recorded on the origin row"},
									"post_width":                  map[string]any{"type": "string", "description": "What the post says its own file's width is; recorded on the origin row beside the md5, never measured from the bytes."},
									"post_height":                 map[string]any{"type": "string", "description": "The same for height."},
									"post_size":                   map[string]any{"type": "string", "description": "The same for the file size in bytes."},
									"post_ext":                    map[string]any{"type": "string", "description": "The same for the extension the post declares."},
									"withheld_categories":         map[string]any{"type": "string", "description": "Optional JSON array of tag categories the sender left out of tags by choice: the source reconcile does not read their tags as gone from the post."},
									"withheld_tags":               map[string]any{"type": "string", "description": "Optional JSON array of tags the post still lists that the sender left out of tags by choice: the source reconcile does not read them as gone from the post."},
									"parent_url":                  map[string]any{"type": "string"},
									"commentary":                  map[string]any{"type": "string"},
									"commentary_translated":       map[string]any{"type": "string"},
									"commentary_dtext":            map[string]any{"type": "string", "description": "The source's own DText for that commentary, converted to monbooru's markup on the way in and preferred over the plain rendering beside it. Same idea as a note's body_html."},
									"commentary_translated_dtext": map[string]any{"type": "string", "description": "The same for the translation."},
									"original":                    map[string]any{"type": "string"},
									"notes":                       map[string]any{"type": "string", "description": "JSON array of positional note boxes"},
								}),
							},
						},
					},
					"responses": map[string]any{
						"200": resp("Replace outcome", "#/components/schemas/ReplaceFileResponse"),
						"400": resp("Invalid request (not multipart, no file field, a field over its limit, or an unsupported file type)", "#/components/schemas/Error"),
						"404": resp("Not found", "#/components/schemas/Error"),
						"413": resp("File exceeds max size", "#/components/schemas/Error"),
						"415": resp("The file does not decode as an image", "#/components/schemas/Error"),
						"422": resp("source starts with plugin: or automation:, which names a tag source of theirs (reserved_source)", "#/components/schemas/Error"),
						"500": resp("The replacement failed server-side", "#/components/schemas/Error"),
						"503": resp("No active gallery; gallery_unavailable when the gallery folder cannot be read", "#/components/schemas/Error"),
						"409": resp("wrong_type for an archive/video row or a non-image upload; already_exists when the uploaded bytes are another image (the pair is recorded as potential duplicates); conflict when the image's file is not this gallery's to rewrite (outside its root, or in a folder it leaves out)", "#/components/schemas/Error"),
					},
				},
			},
			"/images/{id}/still": map[string]any{
				"get": map[string]any{
					"summary":     "Download the image in a format any decoder reads",
					"description": "An AVIF or JPEG XL is rendered by ffmpeg to a lossless WebP at its own size, a JPEG XL's alpha kept, which fails without ffmpeg or past WebP's 16383 px a side. Any other image answers its original bytes, as getImageFile does.",
					"operationId": "getImageStill",
					"parameters":  []map[string]any{pathParam("id", "Image ID"), galleryParam()},
					"responses": map[string]any{
						"200": map[string]any{"description": "Image bytes: the original, or a lossless WebP for an AVIF or JPEG XL", "content": binaryContent("application/octet-stream")},
						"404": resp("Not found, or a video or archive row", "#/components/schemas/Error"),
						"500": resp("Database read failed, or the still could not be rendered", "#/components/schemas/Error"),
					},
				},
			},
			"/images/{id}/thumbnail": map[string]any{
				"get": op("Download the static thumbnail", "getImageThumbnail",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "JPEG thumbnail", "content": binaryContent("image/jpeg")},
						"404": resp("Image or thumbnail not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/page/{n}": map[string]any{
				"get": op("Download a manga page (cbz rows)", "getMangaPage",
					[]map[string]any{pathParam("id", "Image ID"), pathParam("n", "1-based page number"), galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "Page bytes (lazily extracted from the archive)", "content": binaryContent("application/octet-stream")},
						"400": resp("Invalid page number", "#/components/schemas/Error"),
						"404": resp("Not a manga row, or page out of range", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/page/{n}/thumb": map[string]any{
				"get": op("Download a manga page thumbnail (cbz rows)", "getMangaPageThumb",
					[]map[string]any{pathParam("id", "Image ID"), pathParam("n", "1-based page number"), galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "Page thumbnail (JPEG)", "content": binaryContent("image/jpeg")},
						"400": resp("Invalid page number", "#/components/schemas/Error"),
						"404": resp("Not a manga row, or page out of range", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
			},
			"/images/{id}/relations": map[string]any{
				"get": op("Get declared relations for an image", "getImageRelations",
					[]map[string]any{pathParam("id", "Image ID"), galleryParam()},
					map[string]any{
						"200": resp("Declared relations", "#/components/schemas/ImageRelations"),
						"404": resp("Image not found", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
			},
			"/relations": map[string]any{
				"post": opBody("Declare a relation", "addRelation",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"type", "a", "b"}, map[string]any{
						"type":      map[string]any{"type": "string", "description": "One of: duplicate, alternate, version, derivative, not_related"},
						"a":         map[string]any{"type": "integer", "description": "Left image id. For directed types (version, derivative), `a` is the parent / source (older revision, derived-from)."},
						"b":         map[string]any{"type": "integer", "description": "Right image id. For directed types, the child / derivative."},
						"direction": map[string]any{"type": "string", "description": "Optional `ba` swaps left/right; default `ab` treats `a` as the parent/source side."},
					})),
					map[string]any{
						"201": map[string]any{"description": "Relation created"},
						"400": resp("Invalid request (self-relation, unknown type, missing ids)", "#/components/schemas/Error"),
						"404": resp("a or b names no image", "#/components/schemas/Error"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
						"409": resp("Pair carries a conflicting relation already; remove it first.", "#/components/schemas/Error"),
					}),
				"delete": opBody("Remove a declared relation", "removeRelation",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"type"}, map[string]any{
						"type":     map[string]any{"type": "string", "description": "One of: duplicate, alternate, version, derivative, not_related, dissolve_dup, dissolve_alt, dissolve_version, dissolve_derivative, promote_original"},
						"image_id": map[string]any{"type": "integer", "description": "Required for duplicate / alternate (the member to unlink); the new original for promote_original."},
						"a":        map[string]any{"type": "integer", "description": "Required for version / derivative / not_related; either order is accepted."},
						"b":        map[string]any{"type": "integer", "description": "Pair partner for a."},
						"group_id": map[string]any{"type": "integer", "description": "Required for dissolve_dup / dissolve_alt / promote_original."},
						"root_id":  map[string]any{"type": "integer", "description": "Required for dissolve_version / dissolve_derivative; any chain or tree member id (the walker locates the root)."},
					})),
					map[string]any{
						"204": map[string]any{"description": "Removed (idempotent)"},
						"400": resp("Invalid request", "#/components/schemas/Error"),
					}),
			},
			"/tags": map[string]any{
				"get": op("List tags", "listTags",
					[]map[string]any{
						galleryParam(),
						queryParam("q", "Name filter; prefix match, or * as a wildcard anywhere"),
						queryParam("category", "Filter by category name. An unknown name matches nothing."),
						queryParam("sort", "Sort field: usage (default), name, created, last_used; alpha is accepted for name"),
						queryParam("order", "Sort order: asc, desc. Empty keeps the sort's default: descending for usage, created and last_used, ascending for name."),
						queryParam("page", "Page number"),
						queryParam("limit", "Results per page (default 100, max 500)"),
						queryParam("page_size", "Synonym for limit"),
						queryParam("show_zero", "'0' hides zero-usage non-alias tags; the default shows them so the API total matches the /tags page total."),
						queryParam("origin", "Filter by stored creation origin ('user', a booru site, 'ptr', an auto-tagger name, ...). The legacy 'alias' value narrows to alias rows. Empty (default) returns every tag."),
						queryParam("type", "Structural filter: 'tag' (plain rows), 'alias' (alias rows), 'rejected' (rejected names). Empty (default) returns all; any other value matches nothing."),
						queryParam("used_by", "Only tags this source applied to at least one image (an auto-tagger name, a booru site, 'user', a via label), whoever created the tag."),
						queryParam("scope", "'global' keeps the global tags and their aliases, 'local' the others. Empty (default) returns both."),
					},
					map[string]any{
						"200": resp("Paginated tag list", "#/components/schemas/PaginatedTags"),
					}),
				"post": opBody("Create a tag (get-or-create)", "createTag",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"name"}, map[string]any{
						"name":     map[string]any{"type": "string", "description": "Tag name. A category:name prefix naming an existing category files the tag there, overriding category; any other prefix stays part of the name."},
						"category": map[string]any{"type": "string", "description": "Category name; defaults to general."},
					})),
					map[string]any{
						"201": resp("The tag (created, or the existing row when the name already exists in the category)", "#/components/schemas/TagRow"),
						"400": resp("Missing name, a name left empty by its category prefix, unknown category, or invalid tag name", "#/components/schemas/Error"),
						"409": resp("rejected: the name is rejected in this gallery", "#/components/schemas/Error"),
					}),
			},
			"/tags/{id}": map[string]any{
				"get": op("Get a tag with its note and links", "getTag",
					[]map[string]any{pathParam("id", "Tag ID"), galleryParam()},
					map[string]any{
						"200": resp("The tag", "#/components/schemas/TagDetail"),
						"404": resp("Tag not found", "#/components/schemas/Error"),
					}),
				"patch": opBody("Rename a tag and/or move it to another category", "patchTag",
					[]map[string]any{pathParam("id", "Tag ID"), galleryParam()},
					jsonBodySchema(true, objectSchema(nil, map[string]any{
						"name":     map[string]any{"type": "string", "description": "New name. A category:name prefix naming an existing category also moves the tag there, overriding category."},
						"category": map[string]any{"type": "string", "description": "Move to this category by name."},
					})),
					map[string]any{
						"200": resp("Updated tag", "#/components/schemas/TagRow"),
						"400": resp("No fields supplied, an edit of one of the four canonical rating rows, or a name left empty by its category prefix", "#/components/schemas/Error"),
						"404": resp("Tag not found", "#/components/schemas/Error"),
						"409": resp("A tag with the new name already exists in the target category", "#/components/schemas/Error"),
					}),
				"delete": op("Delete a tag", "deleteTag",
					[]map[string]any{pathParam("id", "Tag ID"), galleryParam()},
					map[string]any{
						"204": map[string]any{"description": "Deleted (the four canonical rating rows are usage-stripped; the catalog row stays)"},
						"404": resp("Tag not found", "#/components/schemas/Error"),
						"409": resp("conflict: the tag is global; make it local first", "#/components/schemas/Error"),
					}),
			},
			"/tags/aliases": map[string]any{
				"post": opBody("Create an alias", "createAlias",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"name", "canonical_id"}, map[string]any{
						"name":         map[string]any{"type": "string", "description": "Alias name. A category:name prefix naming an existing category files the alias there, overriding category."},
						"category":     map[string]any{"type": "string", "description": "Category for the alias; defaults to general."},
						"canonical_id": map[string]any{"type": "integer", "description": "The tag this alias resolves to."},
					})),
					map[string]any{
						"201": resp("The alias row", "#/components/schemas/TagRow"),
						"400": resp("Missing fields or an invalid alias target", "#/components/schemas/Error"),
						"404": resp("Canonical tag not found", "#/components/schemas/Error"),
						"409": resp("The name already names a tag with image_tags rows, merge it instead; or an alias of another tag, repoint it instead; or rejected for a rejected tag", "#/components/schemas/Error"),
					}),
			},
			"/tags/suggest": map[string]any{
				"get": op("Suggest tags for a word as typed", "suggestTags",
					[]map[string]any{
						galleryParam(),
						queryParam("q", "The word typed. A category:name prefix naming an existing category narrows to it, and a category with no name after it lists that category's most used tags; any other prefix stays part of the name. Empty finds nothing."),
						queryParam("limit", "Results (default 10, max 50)"),
					},
					map[string]any{
						"200": map[string]any{"description": "Tags whose name or an alias of theirs starts with q, most used first, as the web's tag fields list them", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema(nil, map[string]any{
							"results": map[string]any{"type": "array", "items": objectSchema(nil, map[string]any{
								"name":        map[string]any{"type": "string", "description": "As it would be typed: category:name under the category typed or any but general, else the bare name"},
								"category":    map[string]any{"type": "string"},
								"color":       map[string]any{"type": "string", "description": "The category's colour"},
								"usage_count": map[string]any{"type": "integer"},
								"alias":       map[string]any{"type": "string", "description": "The alias q matched, when it matched that and not the tag"},
							})},
						})}}},
						"500": resp("The tags could not be read", "#/components/schemas/Error"),
					}),
			},
			"/tags/resolve": map[string]any{
				"post": opBody("What the gallery does with each name on arrival", "resolveTags",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"names"}, map[string]any{
						"names": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "1 to 500 names as a push would spell them, a category:name prefix read as on create. Nothing is created."},
					})),
					map[string]any{
						"200": map[string]any{"description": "One entry per name, in order", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema(nil, map[string]any{
							"results": map[string]any{"type": "array", "items": objectSchema(nil, map[string]any{
								"name":        map[string]any{"type": "string", "description": "As given"},
								"status":      map[string]any{"type": "string", "description": "exists (the tag is held), alias (resolves_to names what it lands as), rejected (dropped on arrival), new (created on arrival), refused (an invalid name; reason says why)"},
								"resolves_to": map[string]any{"type": "string"},
								"implies":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "What adding it also adds, general names bare and the rest category:name"},
								"reason":      map[string]any{"type": "string"},
							})},
						})}}},
						"400": resp("No names, or over 500", "#/components/schemas/Error"),
					}),
			},
			"/tags/merge": map[string]any{
				"post": opBody("Merge one tag into another", "mergeTags",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"alias_id", "canonical_id"}, map[string]any{
						"alias_id":     map[string]any{"type": "integer", "description": "Tag to retire; becomes an alias of canonical_id and its image_tags move onto it."},
						"canonical_id": map[string]any{"type": "integer", "description": "Surviving tag."},
					})),
					map[string]any{
						"200": resp("The canonical tag", "#/components/schemas/TagRow"),
						"400": resp("Self-merge, missing ids, a merge into an alias, or one of the four canonical rating rows as alias_id", "#/components/schemas/Error"),
						"404": resp("alias_id or canonical_id names no tag", "#/components/schemas/Error"),
						"409": resp("The merge would close an implication cycle, or rejected for a rejected tag", "#/components/schemas/Error"),
					}),
			},
			"/tags/{id}/implications": map[string]any{
				"get": op("List a tag's implications", "listImplications",
					[]map[string]any{pathParam("id", "Parent tag ID"), galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "Direct implications", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Implication"}}}}},
						"404": resp("Parent tag not found", "#/components/schemas/Error"),
					}),
				"post": map[string]any{
					"summary":     "Declare an implication",
					"operationId": "addImplication",
					"description": "Declares parent -> implied. The edge is effective immediately for future tag adds. Images already carrying the parent gain the implied tag only with propagate=true, which runs the background job the web page runs; re-declaring an edge with it re-applies the edge.",
					"parameters":  []map[string]any{pathParam("id", "Parent tag ID"), galleryParam(), propagateParam()},
					"requestBody": jsonBodySchema(true, objectSchema([]string{"implied_id"}, map[string]any{
						"implied_id": map[string]any{"type": "integer", "description": "Existing tag id the parent implies. Both sides must be canonical (non-alias)."},
					})),
					"responses": map[string]any{
						"200": map[string]any{"description": "Edge already declared (no-op)"},
						"201": map[string]any{"description": "Edge created"},
						"202": resp("propagate=true: the edge is declared and the fan-out job started", "#/components/schemas/ImplicationJob"),
						"400": resp("Missing implied_id, self-implication, or an alias on either side", "#/components/schemas/Error"),
						"404": resp("Parent or implied tag not found", "#/components/schemas/Error"),
						"409": resp("Edge would close a cycle, rejected for a rejected tag, or propagate=true while another job runs (nothing is written)", "#/components/schemas/Error"),
					},
				},
			},
			"/tags/{id}/implications/{impliedID}": map[string]any{
				"delete": map[string]any{
					"summary":     "Remove an implication",
					"operationId": "removeImplication",
					"description": "Drops the edge. The tags it implied stay on the images unless propagate=true, which runs the web page's sweep of the rows no other parent still implies.",
					"parameters":  []map[string]any{pathParam("id", "Parent tag ID"), pathParam("impliedID", "Implied tag ID"), galleryParam(), propagateParam()},
					"responses": map[string]any{
						"202": resp("propagate=true: the edge is removed and the sweep job started", "#/components/schemas/ImplicationJob"),
						"204": map[string]any{"description": "Removed"},
						"404": resp("Edge not found", "#/components/schemas/Error"),
						"409": resp("propagate=true while another job runs (nothing is removed)", "#/components/schemas/Error"),
					},
				},
			},
			"/categories": map[string]any{
				"get": op("List tag categories", "listCategories",
					[]map[string]any{galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "Categories", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Category"}}}}},
					}),
				"post": opBody("Create a category", "createCategory",
					[]map[string]any{galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"name"}, map[string]any{
						"name":  map[string]any{"type": "string", "description": "Lowercase letters, digits, underscore, or hyphen, not starting with a hyphen. Search-filter keywords are reserved."},
						"color": map[string]any{"type": "string", "description": "#rgb or #rrggbb; defaults to #888888 when blank."},
					})),
					map[string]any{
						"201": resp("Created category", "#/components/schemas/Category"),
						"400": resp("Invalid or reserved name, or invalid colour", "#/components/schemas/Error"),
						"409": resp("A category with this name already exists", "#/components/schemas/Error"),
					}),
			},
			"/categories/{id}": map[string]any{
				"patch": opBody("Rename and/or recolor a category", "patchCategory",
					[]map[string]any{pathParam("id", "Category ID"), galleryParam()},
					jsonBodySchema(true, objectSchema(nil, map[string]any{
						"name":  map[string]any{"type": "string", "description": "New name. Built-in categories refuse a rename."},
						"color": map[string]any{"type": "string", "description": "#rgb or #rrggbb. Allowed on built-in categories."},
					})),
					map[string]any{
						"200": resp("Updated category", "#/components/schemas/Category"),
						"400": resp("No fields, invalid colour, reserved/invalid name, or a built-in rename", "#/components/schemas/Error"),
						"404": resp("Category not found", "#/components/schemas/Error"),
						"409": resp("A category with the new name already exists", "#/components/schemas/Error"),
					}),
				"delete": opBody("Delete a category", "deleteCategory",
					[]map[string]any{pathParam("id", "Category ID"), galleryParam()},
					jsonBodySchema(false, objectSchema(nil, map[string]any{
						"action":    map[string]any{"type": "string", "description": "'move' (default; reparent the category's tags) or 'delete_all' (drop the tags too)."},
						"target_id": map[string]any{"type": "integer", "description": "Move target category id; defaults to general when omitted."},
					})),
					map[string]any{
						"204": map[string]any{"description": "Deleted"},
						"400": resp("Built-in category, an unknown action, or an unusable move target", "#/components/schemas/Error"),
						"404": resp("Category not found", "#/components/schemas/Error"),
						"409": resp("A moved tag collides with a same-named tag in the target category", "#/components/schemas/Error"),
					}),
			},
			monwire.PathHealth: map[string]any{
				"servers": []map[string]any{{"url": baseURL, "description": "This server, outside /api/v1"}},
				"get": withoutAuth(op("Liveness and API version", "health",
					nil,
					map[string]any{
						"200": resp("Running", "#/components/schemas/Health"),
					})),
			},
			"/pair/request": map[string]any{
				"post": withoutAuth(opBody("Offer a pairing", "pairRequest",
					nil,
					jsonBodySchema(true, objectSchema([]string{"app"}, map[string]any{
						"app":              map[string]any{"type": "string", "description": "The client's name, shown to the operator: [A-Za-z0-9_-]{1,32}; monbooru, api and default are reserved. A plugin's name; monloader pairs as monloader"},
						"url":              map[string]any{"type": "string", "description": "Where monbooru reaches the client"},
						"requested_scopes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Scopes asked for; none asks for read and write"},
						"peer_token":       map[string]any{"type": "string", "description": "The client's own token for monbooru's calls back"},
						"version":          map[string]any{"type": "string", "description": "The client's version, shown on its pairing card"},
						"buttons":          map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "A plugin's buttons"},
						"contract":         map[string]any{"type": "integer", "description": "The plugin contract the client speaks"},
						"manifest":         map[string]any{"oneOf": []map[string]any{{"type": "object"}, {"type": "string"}}, "description": "What a contract 2 plugin that runs on its own asks for: the keys of plugin.toml as an object, or the file's text, its launch line ignored. Its grants are the token's scopes; requested_scopes and buttons are not read"},
					})),
					map[string]any{
						"200": resp("Filed for the operator to approve in Settings", "#/components/schemas/PairAccepted"),
						"400": resp("No JSON body or app, or an invalid offer (invalid_request)", "#/components/schemas/Error"),
						"403": resp("CORS: origin not allowed (forbidden)", "#/components/schemas/Error"),
						"409": resp("A plugin contract newer than this monbooru's (contract_unsupported), the name of a contract 2 plugin monbooru runs (managed_plugin), or another plugin's name but for the case (name_taken)", "#/components/schemas/Error"),
						"429": resp("Too many pending pairing requests, 16 in all or 4 from this address (too_many_requests)", "#/components/schemas/Error"),
					})),
			},
			"/pair/status": map[string]any{
				"get": withoutAuth(op("Poll a pairing request", "pairStatus",
					[]map[string]any{queryParam("id", "The request_id POST /pair/request answered")},
					map[string]any{
						"200": resp("The request's state, and the token once on approval", "#/components/schemas/PairStatus"),
						"403": resp("CORS: origin not allowed (forbidden)", "#/components/schemas/Error"),
						"404": resp("Unknown or expired request (not_found)", "#/components/schemas/Error"),
						"500": resp("The token could not be saved (mint_failed)", "#/components/schemas/Error"),
					})),
			},
			"/pair/remove": map[string]any{
				"post": op("Remove the pairing from the client's side", "pairRemove",
					nil,
					map[string]any{
						"200": map[string]any{"description": "Removed: {\"status\": \"removed\"}", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema(nil, map[string]any{"status": map[string]any{"type": "string", "enum": []string{"removed"}}})}}},
						"401": resp("The bearer is not a paired token (unauthorized)", "#/components/schemas/Error"),
						"403": resp("CORS: origin not allowed (forbidden)", "#/components/schemas/Error"),
						"500": resp("The pairing could not be removed (remove_failed)", "#/components/schemas/Error"),
					}),
			},
			"/pair/check": map[string]any{
				"post": opBody("Check the pairing still holds", "pairCheck",
					nil,
					jsonBodySchema(false, objectSchema(nil, map[string]any{
						"url": map[string]any{"type": "string", "description": "Where monbooru reaches the client now, as in the offer; monbooru follows it on the host the check came from"},
					})),
					map[string]any{
						"200": map[string]any{"description": "Still paired: {\"status\": \"approved\"}", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema(nil, map[string]any{"status": map[string]any{"type": "string", "enum": []string{"approved"}}})}}},
						"401": resp("The bearer is not a paired token: offer again (unauthorized)", "#/components/schemas/Error"),
						"403": resp("CORS: origin not allowed (forbidden)", "#/components/schemas/Error"),
					}),
			},
			"/collections": map[string]any{
				"get": op("List collections", "listCollections",
					[]map[string]any{
						galleryParam(),
						queryParam("q", "Substring of the label, case-insensitive"),
						queryParam("sort", "size (default; most members first) or name (case-insensitive)"),
						queryParam("page", "Page number"),
						queryParam("limit", "Results per page (default 100, max 500)"),
						queryParam("page_size", "Synonym for limit"),
					},
					map[string]any{
						"200": resp("Paginated collection list; a label whose every member is missing is left out", "#/components/schemas/PaginatedCollections"),
						"500": resp("Database read failed", "#/components/schemas/Error"),
					}),
			},
			"/collections/{id}": map[string]any{
				"get": op("Get a collection", "getCollection",
					[]map[string]any{pathParam("id", "Collection ID"), galleryParam()},
					map[string]any{
						"200": resp("The collection", "#/components/schemas/Collection"),
						"404": resp("Unknown collection", "#/components/schemas/Error"),
					}),
				"patch": opBody("Rename a collection", "patchCollection",
					[]map[string]any{pathParam("id", "Collection ID"), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"name"}, map[string]any{
						"name": map[string]any{"type": "string", "maxLength": loader.MaxCollection, "description": "The new label, which keeps the id. One another collection holds merges into it, under that one's id"},
					})),
					map[string]any{
						"200": resp("The name is already that one", "#/components/schemas/Collection"),
						"202": resp("The rename runs as a job", "#/components/schemas/JobStarted"),
						"400": resp("Empty or too long name, or one with a control character", "#/components/schemas/Error"),
						"404": resp("Unknown collection", "#/components/schemas/Error"),
						"409": resp("Another background job is running", "#/components/schemas/Error"),
					}),
				"delete": op("Dissolve a collection", "deleteCollection",
					[]map[string]any{pathParam("id", "Collection ID"), galleryParam()},
					map[string]any{
						"202": resp("Its members leave it as a job; the images stay", "#/components/schemas/JobStarted"),
						"404": resp("Unknown collection", "#/components/schemas/Error"),
						"409": resp("Another background job is running", "#/components/schemas/Error"),
					}),
			},
			"/collections/{id}/images": map[string]any{
				"post": opBody("Add images to a collection", "addCollectionImages",
					[]map[string]any{pathParam("id", "Collection ID"), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"ids"}, map[string]any{
						"ids":      idListSchema("Image ids; an unknown one is skipped"),
						"position": map[string]any{"type": "integer", "minimum": 1, "maximum": api.MaxPosition, "description": "Where the first id goes, the others after it in the order given, an unknown id taking no place; a member already there moves, and the members from there on move down. Omitted, a new member has no position and a present one keeps its own"},
					})),
					map[string]any{
						"200": resp("The collection, with its new count", "#/components/schemas/Collection"),
						"400": resp("No ids, or over 1000; a position out of bounds", "#/components/schemas/Error"),
						"404": resp("Unknown collection", "#/components/schemas/Error"),
					}),
				"delete": opBody("Take images out of a collection", "removeCollectionImages",
					[]map[string]any{pathParam("id", "Collection ID"), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"ids"}, map[string]any{
						"ids": idListSchema("Image ids; one that is no member is skipped"),
					})),
					map[string]any{
						"200": resp("The collection, with its new count; at 0 with no missing member left, its id is gone", "#/components/schemas/Collection"),
						"400": resp("No ids, or over 1000", "#/components/schemas/Error"),
						"404": resp("Unknown collection", "#/components/schemas/Error"),
					}),
			},
			"/collections/{id}/order": map[string]any{
				"put": opBody("Order a collection", "orderCollection",
					[]map[string]any{pathParam("id", "Collection ID"), galleryParam()},
					jsonBodySchema(true, objectSchema([]string{"ids"}, map[string]any{
						"ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Members in reading order, positions 1 and up; a member left out loses its position"},
					})),
					map[string]any{
						"200": resp("The collection", "#/components/schemas/Collection"),
						"400": resp("No ids", "#/components/schemas/Error"),
						"404": resp("Unknown collection", "#/components/schemas/Error"),
					}),
			},
			"/sources/{source}": map[string]any{
				"delete": op("Take a plugin's tags off a gallery", "deleteSource",
					[]map[string]any{pathParam("source", "plugin: and the calling plugin's name"), galleryParam()},
					map[string]any{
						"202": resp("Every tag that source alone gives comes off, as a job; one another source gives too stays, and a rating the source's displaced does not come back", "#/components/schemas/JobStarted"),
						"403": resp("The source is not the calling plugin's own (not_yours)", "#/components/schemas/Error"),
						"409": resp("Another background job is running", "#/components/schemas/Error"),
					}),
			},
			"/events": map[string]any{
				"get": op("Read what happened in a gallery", "listEvents",
					[]map[string]any{
						requiredParam("gallery", "Gallery name, also accepted as X-Monbooru-Gallery header"),
						queryParam("after", "Cursor: the next of the last answer, or 0 (default) for the oldest event kept"),
						queryParam("types", "Comma-separated event types; when empty every type logged, for a contract 2 plugin those its manifest was approved for: "+strings.Join(plugin.Monbooru.Events, ", ")),
						queryParam("self", "1 includes the events this token caused; without it they are left out, a plugin's own from its earlier runs too"),
						queryParam("log_id", "The log_id of the answer after comes from; another log now answers 410"),
						queryParam("wait", "Seconds to wait for an event, 0 (default) to 30; a token may keep a call waiting per gallery and one more, 16 at least"),
						queryParam("limit", "Events read per call (default 500, max 1000)"),
					},
					map[string]any{
						"200": resp("The events past the cursor, oldest first, none when the wait ended without one. A type is logged while an enabled plugin was approved to hear it, and every type is from the first read by a token that is no plugin's, this one's included, until a week after the last such read; an event is kept 7 days", "#/components/schemas/Events"),
						"400": resp("No gallery, an unknown one (invalid_gallery), an unknown type or a bad number", "#/components/schemas/Error"),
						"403": resp("A contract 2 plugin named a type its manifest was not approved for (event_not_approved)", "#/components/schemas/Error"),
						"410": resp("Events past the cursor are gone, a type asked for is not logged or was not logged all the time since, log_id names another log, or the gallery closed during the wait (gone): rescan, then read on from oldest", "#/components/schemas/EventsGone"),
						"429": resp("This token already has a call waiting per gallery and one more, or 16 (too_many_waits)", "#/components/schemas/Error"),
					}),
			},
			"/galleries": map[string]any{
				"get": op("List configured galleries", "listGalleries",
					nil,
					map[string]any{
						"200": map[string]any{"description": "Galleries with counts and the active flag", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Gallery"}}}}},
						"500": resp("A gallery's counts could not be read", "#/components/schemas/Error"),
					}),
			},
			"/folders": map[string]any{
				"get": op("List a folder's subfolders", "listFolders",
					[]map[string]any{
						galleryParam(),
						queryParam("path", "The folder to list, relative to the gallery; empty for the top level"),
						queryParam("page", "Page number"),
						queryParam("limit", "Results per page (default and max 500)"),
						queryParam("page_size", "Synonym for limit"),
					},
					map[string]any{
						"200": resp("One level, in path order; only folders holding a visible image, or a folder under them, are listed", "#/components/schemas/PaginatedFolders"),
						"404": resp("No visible image sits at or under path (folder_not_found)", "#/components/schemas/Error"),
						"500": resp("The folders could not be read", "#/components/schemas/Error"),
					}),
			},
			"/folders/search": map[string]any{
				"get": op("Search a gallery's folders", "searchFolders",
					[]map[string]any{
						galleryParam(),
						queryParam("q", "Part of the path, case-insensitive; empty finds nothing"),
						queryParam("limit", "Results (default 10, max 100)"),
					},
					map[string]any{
						"200": map[string]any{"description": "Folders whose path starts with q, then those holding it elsewhere, each in path order", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema(nil, map[string]any{
							"results": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Folder"}},
						})}}},
						"500": resp("The folders could not be read", "#/components/schemas/Error"),
					}),
			},
			"/jobs/current": map[string]any{
				"get": op("Read the background job state", "currentJob",
					nil,
					map[string]any{
						"200": resp("The job slot, the current or last job while the status bar still shows it, and the auto-tag queue", "#/components/schemas/CurrentJob"),
					}),
			},
			"/taggers": map[string]any{
				"get": op("List the auto-taggers", "listTaggers",
					[]map[string]any{galleryParam()},
					map[string]any{
						"200": map[string]any{"description": "Every tagger found under paths.model_path or configured, in the Settings order", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Tagger"}}}}},
					}),
			},
			"/tagger/rules": map[string]any{
				"get": op("List your tagger rules", "listTaggerRules",
					nil,
					map[string]any{
						"200": map[string]any{"description": "Your rules for every tagger (Settings -> Models -> Configure -> rules) in the taggers' order, each tagger's by label, those a rule set may not hold included: a rule on a rating label, into rating, or into a category that is not built in", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema(nil, map[string]any{
							"rules": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/TaggerRule"}},
						})}}},
					}),
			},
			"/plugin/hello": map[string]any{
				"post": opBody("Say where a plugin monbooru runs answers", "pluginHello",
					nil,
					jsonBodySchema(true, objectSchema([]string{"base", "peer_token"}, map[string]any{
						"base":       map[string]any{"type": "string", "description": "The address the plugin serves on, on this machine: http://127.0.0.1:PORT"},
						"peer_token": map[string]any{"type": "string", "description": "The secret monbooru sends as bearer on every call to the plugin"},
						"version":    map[string]any{"type": "string", "maxLength": 32},
					})),
					map[string]any{
						"200": resp("monbooru calls the plugin from now on", "#/components/schemas/PluginHello"),
						"400": resp("base is not an address of this machine, peer_token is missing, or version is too long", "#/components/schemas/Error"),
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("Not the token monbooru gave a plugin it runs, MONBOORU_TOKEN (no_plugin)", "#/components/schemas/Error"),
						"409": resp("The address of an earlier hello still answers (already_running)", "#/components/schemas/Error"),
					}),
			},
			"/plugin/settings": map[string]any{
				"get": op("Read the plugin's settings", "pluginSettings",
					nil,
					map[string]any{
						"200": map[string]any{"description": "What the plugin gets after its hello and after each save, as POST /settings on its own address", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"values"}, map[string]any{
							"values": map[string]any{"type": "object", "additionalProperties": true, "description": "By key: what the operator saved, else the manifest's default, else the type's empty value, null for an int; secrets included"},
						})}}},
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("Not the token of a contract 2 plugin (no_plugin)", "#/components/schemas/Error"),
					}),
			},
			"/tasks": map[string]any{
				"post": opBody("Show a plugin's long work", "addPluginTask",
					nil,
					jsonBodySchema(true, objectSchema([]string{"label"}, map[string]any{
						"label": map[string]any{"type": "string", "maxLength": 40},
						"total": map[string]any{"type": "integer", "minimum": 0, "description": "How much there is to do, 0 when it is not known"},
					})),
					map[string]any{
						"201": map[string]any{"description": "The task, shown beside the job until it is ended or the plugin stops. It does not take the job's place", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"id"}, map[string]any{
							"id": map[string]any{"type": "integer"},
						})}}},
						"400": resp("No label, one over 40 characters, or a total below 0", "#/components/schemas/Error"),
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("Not the token of a contract 2 plugin (no_plugin)", "#/components/schemas/Error"),
						"409": resp("The plugin has 4 tasks already (too_many_tasks)", "#/components/schemas/Error"),
					}),
			},
			"/tasks/{id}": map[string]any{
				"patch": opBody("Say how far a task is", "editPluginTask",
					[]map[string]any{pathParam("id", "The task's id, as its POST answered it")},
					jsonBodySchema(true, objectSchema(nil, map[string]any{
						"done":    map[string]any{"type": "integer", "minimum": 0},
						"message": map[string]any{"type": "string", "maxLength": 120},
					})),
					map[string]any{
						"200": map[string]any{"description": "Whether the operator cancelled it: the plugin stops and ends the task", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"cancel"}, map[string]any{
							"cancel": map[string]any{"type": "boolean"},
						})}}},
						"400": resp("done below 0, or a message over 120 characters", "#/components/schemas/Error"),
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("Not the token of a contract 2 plugin (no_plugin)", "#/components/schemas/Error"),
						"404": resp("Not a task of this plugin", "#/components/schemas/Error"),
					}),
				"delete": op("End a task", "endPluginTask",
					[]map[string]any{pathParam("id", "The task's id, as its POST answered it")},
					map[string]any{
						"204": map[string]any{"description": "Ended"},
						"400": resp("The id is not a number", "#/components/schemas/Error"),
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("Not the token of a contract 2 plugin (no_plugin)", "#/components/schemas/Error"),
						"404": resp("Not a task of this plugin", "#/components/schemas/Error"),
					}),
			},
			"/notices": map[string]any{
				"post": opBody("Say something to whoever has monbooru open", "addPluginNotice",
					nil,
					jsonBodySchema(true, objectSchema([]string{"text"}, map[string]any{
						"text":  map[string]any{"type": "string", "maxLength": 200, "description": "An http or https address in it is a link"},
						"level": map[string]any{"type": "string", "enum": []string{"info", "warn"}, "default": "info"},
					})),
					map[string]any{
						"204": map[string]any{"description": "Each browser shows it once, under the plugin's name, on its open page or the next one within a day"},
						"400": resp("No text, one over 200 characters, or another level", "#/components/schemas/Error"),
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("Not the token of a contract 2 plugin (no_plugin)", "#/components/schemas/Error"),
						"429": resp("Over five in a minute (too_many_notices)", "#/components/schemas/Error"),
					}),
			},
			"/infer": map[string]any{
				"post": opBody("Run a model on a worker", "startInfer",
					[]map[string]any{queryParam("gallery", "The image's gallery; the active one when absent")},
					map[string]any{"required": true, "content": map[string]any{
						"application/json": map[string]any{"schema": objectSchema([]string{"model", "image_id"}, map[string]any{
							"model":    map[string]any{"type": "string", "description": "One the plugin's approved manifest names, an upscaler"},
							"image_id": map[string]any{"type": "integer"},
						})},
						"multipart/form-data": map[string]any{"schema": objectSchema([]string{"model", "file"}, map[string]any{
							"model": map[string]any{"type": "string"},
							"file":  map[string]any{"type": "string", "format": "binary", "description": "A picture of the plugin's own, 64 MiB at most"},
						})},
					}},
					map[string]any{
						"202": map[string]any{"description": "The job, for GET, GET .../result and DELETE. The worker gets the picture turned upright, at its own size, its transparency flattened, an animation's first frame. A plugin has one job running and at most 8 waiting. A job waits while the workers that hold the model tag, 5 minutes at most, except while monbooru waits for the plugin's viewer variant of that image", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"job"}, map[string]any{
							"job": map[string]any{"type": "string"},
						})}}},
						"400": resp("No model, no image_id or no file", "#/components/schemas/Error"),
						"401": resp("The token is no longer one of monbooru's", "#/components/schemas/Error"),
						"403": resp("no_plugin: not the token of a contract 2 plugin; insufficient_scope: it was not approved with the infer grant; model_not_approved: its approved manifest does not name the model", "#/components/schemas/Error"),
						"404": resp("No such image, or its file is missing", "#/components/schemas/Error"),
						"409": resp("No worker can run it now, with the reason: no_model, worker_too_old (it needs monworker v1.1.0), worker_asleep (an on-demand worker the plugin's row does not name), worker_paused, worker_offline, not_ready, or withdrawn by the registry", "#/components/schemas/Error"),
						"413": resp("file_too_large: the file is over 64 MiB; too_large: the upscaled picture would pass 8192 px a side", "#/components/schemas/Error"),
						"415": resp("unsupported_type: a video, an archive, or no picture", "#/components/schemas/Error"),
						"422": resp("unreadable_picture", "#/components/schemas/Error"),
						"429": resp("too_many_jobs: 8 wait already", "#/components/schemas/Error"),
					}),
			},
			"/infer/{job}": map[string]any{
				"get": op("Follow an infer job", "inferProgress",
					[]map[string]any{inferJobParam()},
					map[string]any{
						"200": map[string]any{"description": "How far it is, in tiles. A job that waits has none done of one", "content": map[string]any{"application/json": map[string]any{"schema": objectSchema([]string{"done", "total"}, map[string]any{
							"done":  map[string]any{"type": "integer", "description": "Reaches total once the result can be read"},
							"total": map[string]any{"type": "integer"},
							"error": map[string]any{"type": "string", "description": "Why it failed; it is over then"},
						})}}},
						"403": resp("no_plugin or insufficient_scope", "#/components/schemas/Error"),
						"404": inferJobGone(),
					}),
				"delete": op("Stop an infer job or free its result", "deleteInfer",
					[]map[string]any{inferJobParam()},
					map[string]any{
						"204": map[string]any{"description": "Stopped on its worker too"},
						"403": resp("no_plugin or insufficient_scope", "#/components/schemas/Error"),
						"404": inferJobGone(),
					}),
			},
			"/infer/{job}/result": map[string]any{
				"get": op("Read what an infer job made", "inferResult",
					[]map[string]any{inferJobParam()},
					map[string]any{
						"200": map[string]any{"description": "The PNG, passed on from the worker; it can be read again until DELETE or for 10 minutes", "content": binaryContent("image/png")},
						"403": resp("no_plugin or insufficient_scope", "#/components/schemas/Error"),
						"404": inferJobGone(),
						"409": resp("not_done: it waits, runs or failed", "#/components/schemas/Error"),
						"502": resp("worker_refused: the worker that holds it stopped answering", "#/components/schemas/Error"),
					}),
			},
			"/install": map[string]any{
				"get": op("Read what monloader may install here", "installState",
					nil,
					map[string]any{
						"200": map[string]any{"description": "For monloader's paired token: {\"allowed\": false} while installs are off on its row in Settings -> Plugins and themes; otherwise allowed, version, platform, themes, plugins, signed and workers, each worker with its state (online, offline, paused, asleep), free_bytes when it says, writable, its own catalog and its models (installed, also while the worker reads the weights of a folder that misses no file, partial or failing, and enabled)", "content": jsonContent("#/components/schemas/InstallState")},
						"403": resp("Any token but monloader's paired one: install_not_allowed", "#/components/schemas/Error"),
					}),
			},
			"/install/manifest": map[string]any{
				"put": op("Pass the registry's signed manifest and an entry's registry files", "installManifest",
					nil,
					map[string]any{
						"204": map[string]any{"description": "Body: {\"manifest\", \"signature\", \"files\"}, the manifest's bytes, their ed25519 signature and each registry file by its path, base64. Checked with the registry's key built into this release and kept, in memory and on disk, for the installs that follow: a plugin whose plugins/<name>.json lists the archive, a tagger whose files, or an upscaler whose plugin's file, go to the worker first. An installed plugin and a tagger the manifest withdraws are turned off, a plugin it withdraws runs no model, and a manifest newer than the one kept goes on, without files, to every worker online"},
						"400": resp("invalid_request: not a bundle", "#/components/schemas/Error"),
						"403": resp("Not monloader's paired token, or files sent while installs are off; the manifest alone is taken then, for what it withdraws", "#/components/schemas/Error"),
						"409": resp("older_manifest: older than the newest manifest taken; stale_manifest: more than 7 days old", "#/components/schemas/Error"),
						"413": resp("The bundle is over 4 MiB", "#/components/schemas/Error"),
						"422": resp("bad_manifest: the signature, the format or a file's sha256 does not check", "#/components/schemas/Error"),
					}),
			},
			"/install/themes/{name}": map[string]any{
				"put": op("Install a theme sent by monloader", "installTheme",
					[]map[string]any{pathParam("name", "The theme's folder name, as the registry names it; light and dark are refused, and so is a Windows device name or one ending in a dot")},
					map[string]any{
						"204": map[string]any{"description": "Written through a temporary folder; it is in the theme picker at once"},
						"403": resp("Installs are off, or not monloader's paired token", "#/components/schemas/Error"),
						"409": resp("read_only: the themes folder cannot be written; name_taken: a CSS-only theme holds the name", "#/components/schemas/Error"),
						"413": resp("too_large: the tar is over 1 MiB", "#/components/schemas/Error"),
						"422": resp("A link, a file a theme does not hold, a name twice, a theme.css the check refuses, an image that is not a PNG, or a built-in's name", "#/components/schemas/Error"),
					}),
			},
			"/install/plugins/{name}": map[string]any{
				"put": op("Install a plugin the signed manifest lists", "installPlugin",
					[]map[string]any{pathParam("name", "The plugin's name, as the registry names it")},
					map[string]any{
						"204": map[string]any{"description": "Unpacked into the plugins folder through a temporary folder, the top folder taken off; not enabled. What the folder held beyond the files of its last archive is kept. One whose plugin.toml is refused reads failing in GET /install, with the reason, and can be removed"},
						"409": resp("running: the plugin runs; read_only: the plugins folder cannot be written", "#/components/schemas/Error"),
						"413": resp("The archive is over 64 MiB", "#/components/schemas/Error"),
						"422": resp("not_listed: no asset of the kept signed manifest for this platform; withdrawn: the manifest withdraws it; stale_manifest: the kept manifest is more than 7 days old; hash_mismatch: not the listed archive; bad_archive: a link, a path leaving the folder, a name twice, letter case aside, a name both a file and a folder, a name Windows or macOS would not keep as written, no plugin.toml, or over 256 MiB unpacked", "#/components/schemas/Error"),
					}),
			},
			"/install/plugins/{name}/remove": map[string]any{
				"post": op("Remove an installed plugin", "removePlugin",
					[]map[string]any{pathParam("name", "The plugin's folder name")},
					map[string]any{
						"204": map[string]any{"description": "The folder is gone; an enabled plugin that is not running, a crashing one waiting to restart, is turned off and stopped first, and a paired one's pairing ends: its token is revoked and its buttons go. The code folder alone goes: the tags, data and settings of a contract 2 plugin stay until Remove on its row in Settings -> Plugins and themes"},
						"404": resp("No such plugin folder", "#/components/schemas/Error"),
						"409": resp("running: stop it first", "#/components/schemas/Error"),
					}),
			},
			"/install/plugins/{name}/stop": map[string]any{
				"post": op("Stop an installed plugin", "stopPlugin",
					[]map[string]any{pathParam("name", "The plugin's folder name")},
					map[string]any{
						"204": map[string]any{"description": "The plugin is off, as Disable on its row in Settings -> Plugins and themes turns it off: it is stopped, and not started again at the next start of monbooru, until Enable there"},
						"404": resp("not_installed: no such plugin folder", "#/components/schemas/Error"),
					}),
			},
			"/install/workers/{worker}/models/{model}/files/{file}": map[string]any{
				"put": op("Send a model file to a worker", "installModelFile",
					[]map[string]any{pathParam("worker", "A worker of monbooru's own list"), pathParam("model", "A model of that worker's catalog"), pathParam("file", "One of that model's files in the catalog")},
					map[string]any{
						"204": map[string]any{"description": "The worker kept the file: its size and sha256 match its catalog's. Passed on as it arrives, never stored here; an asleep on-demand worker is woken first. A model the worker's catalog lacks whose registry files the kept signed manifest holds has them sent to the worker first"},
						"404": resp("unknown_worker, unknown_model or unknown_file, before the worker is called; or the worker's own 404", "#/components/schemas/Error"),
						"408": resp("idle: no byte moved for 60 seconds", "#/components/schemas/Error"),
						"409": resp("worker_offline, worker_paused, worker_too_old (a model out of the worker's catalog, whose registry files the kept manifest holds, and a worker older than monworker v1.1.0), or the worker's in_use, older_manifest or stale_manifest", "#/components/schemas/Error"),
						"411": resp("length_required", "#/components/schemas/Error"),
						"422": resp("stale_manifest: the kept manifest that holds the model's registry files is more than 7 days old; or the worker's bad_hash, bad_manifest or withdrawn", "#/components/schemas/Error"),
						"502": resp("worker_refused: any other answer of the worker, or a worker that stopped answering", "#/components/schemas/Error"),
						"504": resp("worker_asleep: the on-demand worker did not come up", "#/components/schemas/Error"),
						"507": resp("The worker's no_space", "#/components/schemas/Error"),
					}),
			},
			"/install/workers/{worker}/models/{model}/registry": map[string]any{
				"post": op("Send a model's registry files to a worker", "updateModelRegistry",
					[]map[string]any{pathParam("worker", "A worker of monbooru's own list"), pathParam("model", "A tagger whose registry files the kept signed manifest holds, or an upscaler a plugin's file held there declares")},
					map[string]any{
						"204": map[string]any{"description": "The kept signed manifest with the files under taggers/<model>/, or the plugins/<plugin>.json of each plugin that declares the model, went to the worker, which runs the model with them from then on, one its catalog already lists or its release ships included; the worker's catalog is read again, its registry hashes the new files'. Files the new list has and the folder lacks are then sent with the file route"},
						"404": resp("unknown_worker; or the worker's own 404", "#/components/schemas/Error"),
						"409": resp("not_kept: no kept file lists the model; worker_offline, worker_paused, worker_too_old (a worker older than monworker v1.1.0), or the worker's older_manifest or stale_manifest", "#/components/schemas/Error"),
						"422": resp("stale_manifest: the kept manifest is more than 7 days old; or the worker's bad_manifest or withdrawn", "#/components/schemas/Error"),
						"502": resp("worker_refused: any other answer of the worker, or a worker that stopped answering", "#/components/schemas/Error"),
						"504": resp("worker_asleep: the on-demand worker did not come up", "#/components/schemas/Error"),
					}),
			},
			"/install/workers/{worker}/models/{model}/check": map[string]any{
				"post": op("Check a model on a worker", "checkModel",
					[]map[string]any{pathParam("worker", "A worker of monbooru's own list"), pathParam("model", "A model that worker lists")},
					map[string]any{
						"200": map[string]any{"description": "{\"ok\": true}, or {\"ok\": false, \"reason\"}: the worker's models are read again, then a tagger tags a built-in picture on it alone, or an upscaler upscales it, made 64 px a side, within 5 minutes. A failure marks that copy failing until a check or an install passes; a failing copy takes no call", "content": jsonContent("#/components/schemas/InstallCheck")},
					}),
			},
			"/install/workers/{worker}/models/{model}/remove": map[string]any{
				"post": op("Remove a model from a worker", "removeModel",
					[]map[string]any{pathParam("worker", "A worker of monbooru's own list"), pathParam("model", "A model that worker lists")},
					map[string]any{
						"204": map[string]any{"description": "The worker removed the folder; a tagger whose last working copy went is turned off, and its entry goes once no worker holds it"},
						"409": resp("job_running, for a tagger; in_use: the worker runs the upscaler for a plugin now; or the worker's own in_use", "#/components/schemas/Error"),
					}),
			},
			"/install/themes/{name}/remove": map[string]any{
				"post": op("Remove a theme monloader installed", "removeTheme",
					[]map[string]any{pathParam("name", "The theme's folder name")},
					map[string]any{
						"204": map[string]any{"description": "The folder is gone"},
						"404": resp("No such theme, or a built-in", "#/components/schemas/Error"),
						"409": resp("in_use: the theme is the one in use", "#/components/schemas/Error"),
					}),
			},
		},
	}
	spec["x-plugin-calls"] = pluginCalls()
	declareRequestErrors(spec["paths"].(map[string]any))
	return spec
}

func declareRequestErrors(paths map[string]any) {
	for _, item := range paths {
		for _, raw := range item.(map[string]any) {
			op, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			body, _ := op["requestBody"].(map[string]any)
			if content, _ := body["content"].(map[string]any); content["application/json"] != nil && !isWithoutAuth(op) {
				declareJSONBodyCap(op["responses"].(map[string]any))
			}
			params, _ := op["parameters"].([]map[string]any)
			var reasons []string
			scoped := false
			for _, p := range params {
				switch {
				case p["name"] == "gallery" && p["required"] == false:
					scoped = true
					reasons = append(reasons, "an unknown gallery (invalid_gallery)")
				case p["in"] == "path" && slices.Contains([]string{"id", "impliedID", "n"}, p["name"].(string)):
					reasons = append(reasons, "a non-numeric "+p["name"].(string))
				}
			}
			if len(reasons) == 0 {
				continue
			}
			responses := op["responses"].(map[string]any)
			if bad, ok := responses["400"].(map[string]any); ok {
				bad["description"] = bad["description"].(string) + "; also " + strings.Join(reasons, " or ")
			} else {
				responses["400"] = resp("Invalid request: "+strings.Join(reasons, " or "), "#/components/schemas/Error")
			}
			if _, ok := responses["503"]; scoped && !ok {
				responses["503"] = resp("No active gallery", "#/components/schemas/Error")
			}
		}
	}
}

func declareJSONBodyCap(responses map[string]any) {
	if big, ok := responses["413"].(map[string]any); ok {
		big["description"] = big["description"].(string) + "; also a JSON body over 16 MiB"
		return
	}
	responses["413"] = resp("JSON body exceeds 16 MiB", "#/components/schemas/Error")
}

func withoutAuth(op map[string]any) map[string]any {
	op["security"] = []map[string]any{}
	return op
}

func isWithoutAuth(op map[string]any) bool {
	sec, ok := op["security"].([]map[string]any)
	return ok && len(sec) == 0
}

func opBody(summary, id string, params []map[string]any, body, responses map[string]any) map[string]any {
	m := op(summary, id, params, responses)
	m["requestBody"] = body
	return m
}

func op(summary, id string, params []map[string]any, responses map[string]any) map[string]any {
	m := map[string]any{"summary": summary, "operationId": id, "responses": responses}
	if len(params) > 0 {
		m["parameters"] = params
	}
	return m
}

func inferJobParam() map[string]any { return pathParam("job", "The job POST /infer answered") }

func inferJobGone() map[string]any {
	return resp("job_gone: another plugin's, deleted, past its 10 minutes, or lost with a restart of monbooru or of the worker", "#/components/schemas/Error")
}

const dataKeyDescription = "A key of the calling plugin's own: a lower-case letter, then up to 31 of a-z, 0-9 and _"

func dataValueSchema() map[string]any {
	return map[string]any{"oneOf": []map[string]any{{"type": "number"}, {"type": "string", "maxLength": item.MaxDataText}}}
}

func idListSchema(desc string) map[string]any {
	return map[string]any{"type": "array", "minItems": 1, "maxItems": api.MaxBatchIDs, "items": map[string]any{"type": "integer"}, "description": desc}
}

func propagateParam() map[string]any {
	return queryParam("propagate", "true runs the fan-out across the images already carrying the parent as a background job")
}

func autotagResponses(notFound string) map[string]any {
	return map[string]any{
		"202": resp("Queued; GET /jobs/current follows the run", "#/components/schemas/AutotagResponse"),
		"400": resp("Invalid ids, no enabled tagger (or not the named one) applies to the gallery, or only an on-demand worker could run it", "#/components/schemas/Error"),
		"404": resp(notFound, "#/components/schemas/Error"),
		"503": resp("No tagger can run in this build or configuration (tagger_unavailable)", "#/components/schemas/Error"),
	}
}

func resp(desc, ref string) map[string]any {
	return map[string]any{"description": desc, "content": jsonContent(ref)}
}

func jsonBodySchema(required bool, schema map[string]any) map[string]any {
	return map[string]any{
		"required": required,
		"content":  map[string]any{"application/json": map[string]any{"schema": schema}},
	}
}

func objectSchema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if required != nil {
		s["required"] = required
	}
	return s
}

func paginatedSchema(itemRef string) map[string]any {
	return objectSchema(nil, map[string]any{
		"page":    map[string]any{"type": "integer"},
		"limit":   map[string]any{"type": "integer"},
		"total":   map[string]any{"type": "integer"},
		"results": map[string]any{"type": "array", "items": map[string]any{"$ref": itemRef}},
	})
}

func jsonContent(ref string) map[string]any {
	return map[string]any{
		"application/json": map[string]any{
			"schema": map[string]any{"$ref": ref},
		},
	}
}

func binaryContent(mime string) map[string]any {
	return map[string]any{
		mime: map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}},
	}
}

func pathParam(name, desc string) map[string]any {
	return map[string]any{
		"name": name, "in": "path", "required": true,
		"description": desc,
		"schema":      map[string]any{"type": "string"},
	}
}

func queryParam(name, desc string) map[string]any {
	return map[string]any{
		"name": name, "in": "query", "required": false,
		"description": desc,
		"schema":      map[string]any{"type": "string"},
	}
}

func requiredParam(name, desc string) map[string]any {
	p := queryParam(name, desc)
	p["required"] = true
	return p
}

func galleryParam() map[string]any {
	return queryParam("gallery", "Target gallery name; omit for the active gallery (also accepted as X-Monbooru-Gallery header)")
}

func (h *Handler) openAPIJSON(w http.ResponseWriter, r *http.Request) {
	cfg := h.cfg()
	if !CORSOK(w, r, cfg) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, buildSpec(cfg.Server.BaseURL))
}

// No external assets, so the page works offline.
func (h *Handler) openAPIDocs(w http.ResponseWriter, r *http.Request) {
	cfg := h.cfg()
	if !CORSOK(w, r, cfg) {
		return
	}
	view := extractDocsView(buildSpec(cfg.Server.BaseURL))
	view.APIEnabled = len(cfg.Auth.Tokens) > 0
	view.CORSOrigins = cfg.Server.CORSOrigins
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := docsTemplate.Execute(w, view); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

type docsView struct {
	Title       string
	Version     string
	BaseURL     string
	APIEnabled  bool
	CORSOrigins []string
	Endpoints   []endpointView
	PluginCalls []endpointView
	Schemas     []schemaView
}

type endpointView struct {
	Method      string
	MethodLower string
	Path        string
	Summary     string
	Note        string
	Anchor      string
	Params      []paramView
	Request     *requestView
	Responses   []responseView
}

type paramView struct {
	Name, In, Description string
	Required              bool
}

type requestView struct {
	MediaTypes []mediaTypeView
}

type mediaTypeView struct {
	ContentType string
	Required    []string
	Properties  []propertyView
	Ref         string
	RefAnchor   string
}

type propertyView struct {
	Name, Type, Description string
	Nullable                bool
}

type responseView struct {
	Status, Description, Ref, RefAnchor string
	Properties                          []propertyView
}

type schemaView struct {
	Name       string
	Anchor     string
	Properties []propertyView
}

var methodOrder = []string{"get", "post", "put", "patch", "delete"}

func extractDocsView(spec map[string]any) docsView {
	view := docsView{}
	if info, ok := spec["info"].(map[string]any); ok {
		view.Title, _ = info["title"].(string)
		view.Version, _ = info["version"].(string)
	}
	if servers, ok := spec["servers"].([]map[string]any); ok && len(servers) > 0 {
		view.BaseURL, _ = servers[0]["url"].(string)
	}

	paths, _ := spec["paths"].(map[string]any)
	sortedPaths := slices.Sorted(maps.Keys(paths))
	for _, p := range sortedPaths {
		methods, _ := paths[p].(map[string]any)
		shown := p
		if servers, ok := methods["servers"].([]map[string]any); ok && len(servers) > 0 {
			base, _ := servers[0]["url"].(string)
			shown = base + p
		}
		for _, m := range methodOrder {
			op, ok := methods[m].(map[string]any)
			if !ok {
				continue
			}
			e := endpointView{
				Method:      strings.ToUpper(m),
				MethodLower: m,
				Path:        shown,
				Anchor:      m + "-" + anchorize(p),
			}
			e.Summary, _ = op["summary"].(string)
			e.Params = extractParams(op)
			if body, ok := op["requestBody"].(map[string]any); ok {
				e.Request = extractRequest(body)
			}
			if resps, ok := op["responses"].(map[string]any); ok {
				e.Responses = extractResponses(resps)
			}
			view.Endpoints = append(view.Endpoints, e)
		}
	}

	calls, _ := spec["x-plugin-calls"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(calls)) {
		view.PluginCalls = append(view.PluginCalls, extractPluginCall(name, calls[name].(map[string]any)))
	}

	if comps, ok := spec["components"].(map[string]any); ok {
		if schemas, ok := comps["schemas"].(map[string]any); ok {
			names := slices.Sorted(maps.Keys(schemas))
			for _, n := range names {
				s, _ := schemas[n].(map[string]any)
				sv := schemaView{Name: n, Anchor: anchorize(n)}
				if props, ok := s["properties"].(map[string]any); ok {
					sv.Properties = extractProps(props)
				}
				view.Schemas = append(view.Schemas, sv)
			}
		}
	}

	return view
}

func extractParams(op map[string]any) []paramView {
	params, _ := op["parameters"].([]map[string]any)
	out := make([]paramView, 0, len(params))
	for _, pp := range params {
		name, _ := pp["name"].(string)
		in, _ := pp["in"].(string)
		desc, _ := pp["description"].(string)
		req, _ := pp["required"].(bool)
		out = append(out, paramView{Name: name, In: in, Description: desc, Required: req})
	}
	return out
}

// extractPluginCall titles a call with its name: the plugin's manifest says
// the path of most.
func extractPluginCall(name string, call map[string]any) endpointView {
	method, _ := call["method"].(string)
	e := endpointView{Method: method, MethodLower: strings.ToLower(method), Path: name, Anchor: "call-" + name, Params: extractParams(call)}
	e.Summary, _ = call["summary"].(string)
	e.Note = fmt.Sprintf("Path: %s. Time to answer: %s.", call["path"], call["timeout"])
	request, _ := call["request"].(map[string]any)
	schema, _ := request["schema"].(map[string]any)
	fields := flatProps("", schema)
	if request["in"] == "path" {
		for _, f := range fields {
			e.Params = append(e.Params, paramView{Name: f.Name, In: "path", Description: f.Description})
		}
	} else if len(fields) > 0 {
		required, _ := schema["required"].([]string)
		e.Request = &requestView{MediaTypes: []mediaTypeView{{ContentType: "application/json", Required: required, Properties: fields}}}
	}
	responses, _ := call["responses"].(map[string]any)
	e.Responses = extractResponses(responses)
	for i, r := range e.Responses {
		answer, _ := responses[r.Status].(map[string]any)
		content, _ := answer["content"].(map[string]any)
		body, _ := content["application/json"].(map[string]any)
		schema, _ := body["schema"].(map[string]any)
		e.Responses[i].Properties = flatProps("", schema)
	}
	return e
}

func flatProps(prefix string, schema map[string]any) []propertyView {
	var out []propertyView
	props, _ := schema["properties"].(map[string]any)
	for _, f := range extractProps(props) {
		p, _ := props[f.Name].(map[string]any)
		f.Name = prefix + f.Name
		inside := f.Name + "."
		if items, ok := p["items"].(map[string]any); ok {
			p, inside = items, f.Name+"[]."
		}
		if values, ok := p["enum"].([]string); ok && f.Description == "" {
			f.Description = "One of " + strings.Join(values, ", ")
		}
		out = append(append(out, f), flatProps(inside, p)...)
	}
	return out
}

func extractRequest(body map[string]any) *requestView {
	rv := &requestView{}
	content, ok := body["content"].(map[string]any)
	if !ok {
		return rv
	}
	cts := slices.Sorted(maps.Keys(content))
	for _, ct := range cts {
		mt, _ := content[ct].(map[string]any)
		schema, _ := mt["schema"].(map[string]any)
		mtv := mediaTypeView{ContentType: ct}
		if ref, ok := schema["$ref"].(string); ok {
			mtv.Ref = strings.TrimPrefix(ref, "#/components/schemas/")
			mtv.RefAnchor = anchorize(mtv.Ref)
		} else {
			if req, ok := schema["required"].([]string); ok {
				mtv.Required = req
			}
			if props, ok := schema["properties"].(map[string]any); ok {
				mtv.Properties = extractProps(props)
			}
		}
		rv.MediaTypes = append(rv.MediaTypes, mtv)
	}
	return rv
}

func extractResponses(resps map[string]any) []responseView {
	codes := slices.Sorted(maps.Keys(resps))
	out := make([]responseView, 0, len(codes))
	for _, c := range codes {
		r, _ := resps[c].(map[string]any)
		rv := responseView{Status: c}
		rv.Description, _ = r["description"].(string)
		if content, ok := r["content"].(map[string]any); ok {
			if app, ok := content["application/json"].(map[string]any); ok {
				if schema, ok := app["schema"].(map[string]any); ok {
					if ref, ok := schema["$ref"].(string); ok {
						rv.Ref = strings.TrimPrefix(ref, "#/components/schemas/")
						rv.RefAnchor = anchorize(rv.Ref)
					}
				}
			}
		}
		out = append(out, rv)
	}
	return out
}

func extractProps(props map[string]any) []propertyView {
	names := slices.Sorted(maps.Keys(props))
	out := make([]propertyView, 0, len(names))
	for _, n := range names {
		p, _ := props[n].(map[string]any)
		t, _ := p["type"].(string)
		d, _ := p["description"].(string)
		nullable, _ := p["nullable"].(bool)
		out = append(out, propertyView{Name: n, Type: t, Description: d, Nullable: nullable})
	}
	return out
}

var anchorReplacer = strings.NewReplacer("/", "-", "{", "", "}", "")

func anchorize(s string) string {
	return cmp.Or(strings.Trim(anchorReplacer.Replace(strings.ToLower(s)), "-"), "root")
}

var docsTemplate = template.Must(template.New("api-docs").Parse(`<!DOCTYPE html>
<html lang="en" data-app="monbooru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} - Docs</title>
<style>
 body { background:#0d0d0d; color:#c8c8c8; font-family:"JetBrains Mono","Fira Mono","Courier New",monospace; font-size:14px; line-height:1.5; padding:24px; max-width:1000px; margin:0 auto; }
 h1 { font-size:20px; font-weight:bold; margin-bottom:4px; }
 h2 { font-size:16px; color:#c8c8c8; border-bottom:1px solid #2a2a2a; padding-bottom:4px; margin:24px 0 8px; }
 h3 { font-size:13px; color:#666; margin:12px 0 4px; font-weight:normal; text-transform:uppercase; letter-spacing:0.5px; }
 a { color:#9d2235; text-decoration:none; }
 a:hover { text-decoration:underline; }
 code { font-family:inherit; }
 table { border-collapse:collapse; width:100%; margin:6px 0 10px; font-size:13px; }
 th, td { border:1px solid #2a2a2a; padding:4px 8px; text-align:left; vertical-align:top; overflow-wrap:break-word; }
 td.desc { overflow-wrap:anywhere; }
 @media (max-width:600px) { th, td { padding:4px; } td:first-child, td:last-child { overflow-wrap:anywhere; } }
 th { color:#666; font-weight:normal; background:#111; }
 .muted { color:#666; font-size:12px; }
 .method { display:inline-block; padding:1px 6px; border:1px solid; font-weight:bold; margin-right:8px; font-size:12px; min-width:52px; text-align:center; }
 .method-get    { color:#22aa44; border-color:#22aa44; }
 .method-post   { color:#3d90e3; border-color:#3d90e3; }
 .method-put    { color:#ffaa00; border-color:#ffaa00; }
 .method-patch  { color:#ffaa00; border-color:#ffaa00; }
 .method-delete { color:#cc3333; border-color:#cc3333; }
 .path { color:#c8c8c8; overflow-wrap:anywhere; }
 ul.toc { list-style:none; padding:0; margin:8px 0 20px; }
 ul.toc li { padding:2px 0; }
 .tag { color:#ffaa00; }
 .endpoint { padding-bottom:6px; }
 .hdr { position:sticky; top:0; background:#0d0d0d; padding:4px 0; }
</style>
</head>
{{define "proptable"}}<table>
 <thead><tr><th>Field</th><th>Type</th><th>Description</th></tr></thead>
 <tbody>
 {{range .}}
  <tr><td><code>{{.Name}}</code></td><td>{{.Type}}{{if .Nullable}} · nullable{{end}}</td><td class="desc">{{.Description}}</td></tr>
 {{end}}
 </tbody>
</table>{{end}}
{{define "toc"}}<ul class="toc">
 {{range .}}
  <li><a href="#{{.Anchor}}"><span class="method method-{{.MethodLower}}">{{.Method}}</span><span class="path">{{.Path}}</span></a>{{if .Summary}} <span class="muted">- {{.Summary}}</span>{{end}}</li>
 {{end}}
 </ul>{{end}}
{{define "endpoints"}}{{range .}}
 <div class="endpoint">
  <h2 id="{{.Anchor}}"><span class="method method-{{.MethodLower}}">{{.Method}}</span><span class="path">{{.Path}}</span></h2>
  {{if .Summary}}<p>{{.Summary}}</p>{{end}}
  {{if .Note}}<p class="muted">{{.Note}}</p>{{end}}

  {{if .Params}}
  <h3>Parameters</h3>
  <table>
   <thead><tr><th>Name</th><th>In</th><th>Required</th><th>Description</th></tr></thead>
   <tbody>
   {{range .Params}}
    <tr><td><code>{{.Name}}</code></td><td>{{.In}}</td><td>{{if .Required}}yes{{else}}no{{end}}</td><td class="desc">{{.Description}}</td></tr>
   {{end}}
   </tbody>
  </table>
  {{end}}

  {{if .Request}}
  <h3>Request body</h3>
  {{range .Request.MediaTypes}}
   <p class="muted">Content-Type: <code>{{.ContentType}}</code>{{if .Ref}} - schema <a href="#schema-{{.RefAnchor}}"><code>{{.Ref}}</code></a>{{end}}</p>
   {{if .Required}}<p class="muted">Required: {{range .Required}}<code>{{.}}</code> {{end}}</p>{{end}}
   {{if .Properties}}
   {{template "proptable" .Properties}}
   {{end}}
  {{end}}
  {{end}}

  {{if .Responses}}
  <h3>Responses</h3>
  <table>
   <thead><tr><th>Status</th><th>Description</th><th>Schema</th></tr></thead>
   <tbody>
   {{range .Responses}}
    <tr><td><code>{{.Status}}</code></td><td class="desc">{{.Description}}</td><td>{{if .Ref}}<a href="#schema-{{.RefAnchor}}"><code>{{.Ref}}</code></a>{{end}}</td></tr>
   {{end}}
   </tbody>
  </table>
  {{range .Responses}}{{if .Properties}}
  <p class="muted">Body of <code>{{.Status}}</code></p>
  {{template "proptable" .Properties}}
  {{end}}{{end}}
  {{end}}
 </div>
 {{end}}{{end}}
<body>
 <p class="muted"><a href="/">‹ Back</a></p>
 <h1>{{.Title}}</h1>
 <p class="muted">Version {{.Version}} · base URL <code>{{.BaseURL}}</code></p>
 {{if .APIEnabled}}
 <p style="color:#22aa44;border:1px solid #22aa44;padding:4px 8px;">API is active - authenticate with your bearer token from Settings -&gt; Authentication.</p>
 {{else}}
 <p style="color:#ffaa00;border:1px solid #ffaa00;padding:4px 8px;">API is disabled - generate a token in Settings -&gt; Authentication to enable it. All endpoints currently return <code>503 api_disabled</code>.</p>
 {{end}}
 <p>Every endpoint except <code>/docs</code> and <code>/openapi.json</code> requires <code>Authorization: Bearer &lt;token&gt;</code>. Create a named token in Settings -&gt; Authentication; while none exists every authenticated endpoint returns <code>503 api_disabled</code>. Tokens are scoped (read/write/delete); a request whose token lacks the scope gets <code>403 insufficient_scope</code>.</p>
 <p>Endpoints take an optional <code>?gallery=&lt;name&gt;</code> (or <code>X-Monbooru-Gallery</code> header) to target a specific gallery; omit both for the active one.</p>
 <p>From a browser, the address you reached this page on can call the API. {{if .CORSOrigins}}So can: {{range $i, $o := .CORSOrigins}}{{if $i}}, {{end}}<code>{{$o}}</code>{{end}}.{{else}}Add others to <code>server.cors_origins</code> in <code>monbooru.toml</code>.{{end}}</p>
 <p>What monbooru asks a plugin is under <a href="#plugin-calls">Calls to a plugin</a>.</p>
 <p class="muted">Raw spec: <a href="/api/v1/openapi.json">openapi.json</a></p>

 <h2>Endpoints</h2>
 {{template "toc" .Endpoints}}
 {{template "endpoints" .Endpoints}}

 <h2 id="plugin-calls">Calls to a plugin</h2>
 <p>What monbooru asks a contract 2 plugin, at the base its hello or its offer gave.</p>
 {{template "toc" .PluginCalls}}
 {{template "endpoints" .PluginCalls}}

 <h2>Schemas</h2>
 {{range .Schemas}}
  <h3 id="schema-{{.Anchor}}" style="color:#c8c8c8; font-size:14px; text-transform:none; letter-spacing:0; margin-top:14px">{{.Name}}</h3>
  {{if .Properties}}
  {{template "proptable" .Properties}}
  {{else}}
  <p class="muted">(no fields)</p>
  {{end}}
 {{end}}
</body>
</html>`))

func fileTypeNames() []string {
	names := make([]string, len(models.FileTypes))
	for i, ft := range models.FileTypes {
		names[i] = ft.Name
	}
	return names
}

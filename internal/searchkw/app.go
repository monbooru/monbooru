// Package searchkw holds monbooru's words for the core's filter keywords
// and the cheat sheet's order.
package searchkw

import (
	"github.com/monbooru/monbooru/internal/core/search/keys"
	"github.com/monbooru/monbooru/internal/models"
)

// Words are monbooru's words for the core's keys; its own keys come with
// their filters.
var Words = []keys.Key{
	// archive is cbz alone: ingest stores zip archives as cbz too.
	{Name: "type", Desc: "image / archive / animated",
		Values: models.MediaKinds,
		ValueDescs: map[string]string{
			"image":    "regular images (jpeg / png / webp / avif / jxl)",
			"archive":  "cbz / zip archives",
			"animated": "gif / mp4 / webm",
		}},
	{Name: "duration", Desc: "video duration in seconds"},
}

// Order is the cheat sheet's.
var Order = []string{"fav", "inbox", "ai", "source", "sourceurl", "cat", "width",
	"height", "date", "missing", "tagged", "autotagged", "stale",
	"folder", "folderonly", "generated", "rating", "type", "collection",
	"pages", "name", "size", "mime", "ratio", "tagcount", "duration",
	"hash", "md5", "prompt", "comfyui", "model", "sampler", "seed", "via",
	"phash", "relation", "similar", "id", "batch", "lookup", "upgrade",
	"data"}

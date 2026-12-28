package appdb

import (
	_ "embed"
	"strings"

	"github.com/monbooru/monbooru/internal/core/db"
	"github.com/monbooru/monwire/booru"
	"github.com/monbooru/monwire/plugin"
)

// App is monbooru's own steps, rating rank, events and category order for
// every library it opens.
func App() db.App {
	return db.App{
		Name:           "monbooru",
		RatingLevels:   booru.RatingLevels,
		AfterSchema:    afterSchema,
		BeforeTagCount: beforeTagCount,
		RatingRank:     ratingRankExpr,
		Events:         sourceEventTriggers(),
		EventTypes:     eventTypes,
		CategoryOrder:  DefaultCategoryOrder,
	}
}

var eventTypes = db.EventTypes{
	ImageAdded: plugin.EventImageAdded, ImageDeleted: plugin.EventImageDeleted, ImageMoved: plugin.EventImageMoved,
	ImageReplaced: plugin.EventImageReplaced, ImageMissing: plugin.EventImageMissing, ImageFound: plugin.EventImageFound,
	ImageChanged: plugin.EventImageChanged, ImageTags: plugin.EventImageTags,
	CollectionCreated: plugin.EventCollectionCreated, CollectionRenamed: plugin.EventCollectionRenamed,
	CollectionMembers: plugin.EventCollectionMembers, CollectionDissolved: plugin.EventCollectionDissolved,
	TagRenamed: plugin.EventTagRenamed, TagMerged: plugin.EventTagMerged, TagDeleted: plugin.EventTagDeleted,
	TagAliased: plugin.EventTagAliased, TagImplied: plugin.EventTagImplied,
	RelationChanged: plugin.EventRelationChanged,
}

// state is monbooru's own value of an open library.
type state struct {
	unturnedThumbs bool
}

// UnturnedThumbs says the library was upgraded from before its thumbnails
// were stored upright, so its one-shot redraws them.
func UnturnedThumbs(d *db.DB) bool {
	s, _ := d.Ext.(state)
	return s.unturnedThumbs
}

func sourceEventTriggers() []db.Trigger {
	const sources = `json_object('fields', json_array('sources'))`
	return []db.Trigger{
		{Name: "trg_events_image_sources_ai", Event: db.WhenWanted("AFTER INSERT ON image_sources", plugin.EventImageChanged, ""),
			Body: db.EventRow(plugin.EventImageChanged, "NEW.image_id", sources)},
		{Name: "trg_events_image_sources_ad", Event: db.WhenWanted("AFTER DELETE ON image_sources", plugin.EventImageChanged, db.ImageThere),
			Body: db.EventRow(plugin.EventImageChanged, "OLD.image_id", sources)},
		{Name: "trg_events_image_sources_au", Event: db.WhenWanted("AFTER UPDATE OF "+strings.Join(sourceFields, ", ")+" ON image_sources", plugin.EventImageChanged, "("+db.AnyMoved(sourceFields)+")"),
			Body: db.EventRow(plugin.EventImageChanged, "NEW.image_id", sources)},
	}
}

//go:embed schema.sql
var schemaSQL string

func afterSchema(b *db.Bootstrapper) {
	b.Exec("bootstrapping monbooru's schema", schemaSQL)
	if b.Marker < 15 {
		// images.source is the primary origin's mirror, read by id only:
		// the source: filter runs on image_sources.
		b.Exec("drop idx_images_source", `DROP INDEX IF EXISTS idx_images_source`)
		b.Exec("drop idx_images_source_visible", `DROP INDEX IF EXISTS idx_images_source_visible`)
		b.Exec("drop idx_images_source_nocase_visible", `DROP INDEX IF EXISTS idx_images_source_nocase_visible`)
	}
	if b.Marker < 16 {
		b.Exec("null infinite sd cfg_scale", `UPDATE sd_metadata SET cfg_scale = NULL WHERE cfg_scale IN (9e999, -9e999)`)
		b.Exec("null infinite comfyui cfg_scale", `UPDATE comfyui_metadata SET cfg_scale = NULL WHERE cfg_scale IN (9e999, -9e999)`)
		b.Exec("null infinite community_rating", `UPDATE manga_metadata SET community_rating = NULL WHERE community_rating IN (9e999, -9e999)`)
	}
	if b.Existing && b.Marker < 17 {
		b.Db.Ext = state{unturnedThumbs: true}
	}
	b.EnsureColumn("image_sources", "commentary_translated", `ALTER TABLE image_sources ADD COLUMN commentary_translated TEXT NOT NULL DEFAULT ''`)
	b.Exec("create idx_image_sources_parent_url", `CREATE INDEX IF NOT EXISTS idx_image_sources_parent_url ON image_sources(parent_url) WHERE parent_url != ''`)
	// Must match upgrade.CandidateWhere, or the planner stops using it.
	b.Exec("create idx_image_sources_upgradable", `CREATE INDEX IF NOT EXISTS idx_image_sources_upgradable ON image_sources(image_id)
		WHERE url <> '' AND upgrade_kept = 0 AND (md5_match = 'differ' OR (similarity > 0 AND md5_match = ''))`)
	// Triggers, not the write sites: many paths write either digest.
	// Neither side rules while a digest is empty, so a fetch's verdict
	// stands. Only the claim is lowercased: images.md5 already is.
	b.Exec("create trg_image_sources_verdict_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_sources_verdict_ai
		AFTER INSERT ON image_sources
		WHEN NEW.md5 != '' AND (SELECT md5 FROM images WHERE id = NEW.image_id) != ''
		BEGIN
			UPDATE image_sources SET md5_match = CASE
				WHEN lower(NEW.md5) = (SELECT md5 FROM images WHERE id = NEW.image_id) THEN 'match' ELSE 'differ' END
			 WHERE image_id = NEW.image_id AND site = NEW.site AND post_id = NEW.post_id;
		END`)
	// A new claim lapses the keep ruling even when no verdict can be written.
	b.Exec("create trg_image_sources_verdict_au", `CREATE TRIGGER IF NOT EXISTS trg_image_sources_verdict_au
		AFTER UPDATE OF md5 ON image_sources
		WHEN NEW.md5 != ''
		BEGIN
			UPDATE image_sources SET upgrade_kept = 0
			 WHERE image_id = NEW.image_id AND site = NEW.site AND post_id = NEW.post_id
			   AND lower(NEW.md5) != lower(OLD.md5);
			UPDATE image_sources SET md5_match = CASE
				WHEN lower(NEW.md5) = (SELECT md5 FROM images WHERE id = NEW.image_id) THEN 'match' ELSE 'differ' END
			 WHERE image_id = NEW.image_id AND site = NEW.site AND post_id = NEW.post_id
			   AND (SELECT md5 FROM images WHERE id = NEW.image_id) != '';
		END`)
	// Only a moved digest re-derives: the lazy fill rewrites the same
	// value on every hit, and must not undo a refused refetch's verdict.
	b.Exec("create trg_images_verdict_au", `CREATE TRIGGER IF NOT EXISTS trg_images_verdict_au
		AFTER UPDATE OF md5 ON images
		WHEN NEW.md5 != '' AND NEW.md5 IS NOT OLD.md5
		BEGIN
			UPDATE image_sources SET md5_match = CASE
				WHEN lower(md5) = NEW.md5 THEN 'match' ELSE 'differ' END
			 WHERE image_id = NEW.id AND md5 != '';
		END`)
	// One row per http(s) URL an image's sources carry, so sourceurl:
	// seeks a prefix instead of scanning the newline-joined originals.
	b.BackfillIfFreshTable("image_source_urls",
		`CREATE TABLE IF NOT EXISTS image_source_urls (
			key      TEXT    NOT NULL COLLATE NOCASE,
			image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
			PRIMARY KEY (key, image_id)
		) WITHOUT ROWID`,
		`INSERT OR IGNORE INTO image_source_urls (image_id, key) `+sourceURLKeys("image_sources"),
		"backfill image_source_urls")
	b.Exec("create idx_image_source_urls_image", `CREATE INDEX IF NOT EXISTS idx_image_source_urls_image ON image_source_urls(image_id)`)
	// Triggers, not the write sites: url and original are written by many
	// paths. A new row only adds its keys; a change or a removal rebuilds
	// the image's, as another of its sources may share a key. One copy of
	// sourceURLKeys each, as every write to image_sources compiles them. An
	// upsert that rewrites the same url fires the update, hence its WHEN.
	addRow := `INSERT OR IGNORE INTO image_source_urls (image_id, key) ` + sourceURLKeys("(SELECT NEW.image_id AS image_id, NEW.url AS url, NEW.original AS original)")
	rebuildImage := `DELETE FROM image_source_urls WHERE image_id = OLD.image_id;
		INSERT OR IGNORE INTO image_source_urls (image_id, key) ` + sourceURLKeys("(SELECT image_id, url, original FROM image_sources WHERE image_id = OLD.image_id)")
	b.Triggers(b.QueryInt("probe the source url triggers", `SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'trigger' AND name LIKE 'trg_image_sources_urls_a_' AND sql NOT LIKE '%GROUP BY%'`) > 0, []db.Trigger{
		{Name: "trg_image_sources_urls_ai", Event: "AFTER INSERT ON image_sources", Body: addRow},
		{Name: "trg_image_sources_urls_au", Event: "AFTER UPDATE OF url, original ON image_sources WHEN NEW.url IS NOT OLD.url OR NEW.original IS NOT OLD.original", Body: rebuildImage},
		{Name: "trg_image_sources_urls_ad", Event: "AFTER DELETE ON image_sources", Body: rebuildImage},
	})
	// The ComfyTermsVersion its terms were derived under; 0 = never indexed.
	b.EnsureColumn("comfyui_metadata", "terms_version",
		`ALTER TABLE comfyui_metadata ADD COLUMN terms_version INTEGER NOT NULL DEFAULT 0`)
	b.Exec("create idx_comfyui_metadata_terms_version",
		`CREATE INDEX IF NOT EXISTS idx_comfyui_metadata_terms_version ON comfyui_metadata(terms_version)`)
}

func beforeTagCount(b *db.Bootstrapper) {
	// 0 = opted out of that backend's scheduled lookup. The PTR flag is
	// seeded from the single flag it split off.
	b.EnsureColumn("images", "scheduled_lookup", `ALTER TABLE images ADD COLUMN scheduled_lookup INTEGER NOT NULL DEFAULT 1`)
	b.BackfillIfFreshColumn("images", "scheduled_lookup_ptr",
		`ALTER TABLE images ADD COLUMN scheduled_lookup_ptr INTEGER NOT NULL DEFAULT 1`,
		`UPDATE images SET scheduled_lookup_ptr = scheduled_lookup`,
		"backfill images.scheduled_lookup_ptr")
	b.Exec("create idx_images_phash", `CREATE INDEX IF NOT EXISTS idx_images_phash ON images(phash) WHERE phash IS NOT NULL`)
}

func ratingRankExpr(imageIDCol string) string {
	return `COALESCE((
				SELECT MAX(CASE t.name
					WHEN 'general' THEN 0
					WHEN 'sensitive' THEN 1
					WHEN 'questionable' THEN 2
					WHEN 'explicit' THEN 3
					ELSE -1 END)
				FROM image_tags it
				JOIN tags t ON t.id = it.tag_id
				JOIN tag_categories tc ON tc.id = t.category_id
				WHERE it.image_id = ` + imageIDCol + ` AND tc.name = 'rating'
			), -1)`
}

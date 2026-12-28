package db

import (
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/monbooru/moncore/logx"
)

// Bootstrap runs every step on every boot, so each must be idempotent.
// Indexes and triggers on migrated columns, and tables with a backfill,
// go here: schema.sql runs before the ALTERs and the freshness probes.
func Bootstrap(db *DB) error {
	b := &Bootstrapper{Db: db}
	// Each one-shot is pinned to the marker that introduced it, or the one
	// it was gated under, so a library past it skips the step.
	b.Marker = b.QueryInt("read user_version", `PRAGMA user_version`)
	b.Existing = b.QueryInt("probe images table", `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'images'`) > 0
	if b.Existing && b.Marker < MinUpgradeUserVersion && b.err == nil {
		return fmt.Errorf("%w: its schema marker is %d and this release opens %d or later; open it once with %s %s, which upgrades it, then with this release",
			ErrLibraryTooOld, b.Marker, MinUpgradeUserVersion, theApp().Name, UpgradeVia)
	}
	if b.Existing {
		b.Exec("bootstrapping schema", schemaSQL)
	} else {
		// A fresh library left at marker 0 by a later failure would be refused as too old.
		b.execTx("bootstrapping schema", schemaSQL+fmt.Sprintf(";\nPRAGMA user_version = %d", MinUpgradeUserVersion))
		db.Created = b.err == nil
	}
	b.Exec("create idx_images_inbox_visible", `CREATE INDEX IF NOT EXISTS idx_images_inbox_visible ON images(is_inbox) WHERE is_missing = 0`)
	b.run(theApp().AfterSchema)
	if b.Marker < 18 {
		// The UNIQUE column's own index already serves every sha256 lookup.
		b.Exec("drop idx_images_sha256", `DROP INDEX IF EXISTS idx_images_sha256`)
	}
	b.EnsureColumn("event_types_on", "since", `ALTER TABLE event_types_on ADD COLUMN since INTEGER NOT NULL DEFAULT 0`)
	b.EnsureColumn("images", "page_count", `ALTER TABLE images ADD COLUMN page_count INTEGER`)
	b.EnsureColumn("images", "last_read_page", `ALTER TABLE images ADD COLUMN last_read_page INTEGER`)
	b.Exec("create idx_images_duration_visible", `CREATE INDEX IF NOT EXISTS idx_images_duration_visible ON images(duration_seconds) WHERE is_missing = 0 AND duration_seconds IS NOT NULL`)
	// Not UNIQUE: a crafted md5 collision would abort an ingest.
	b.Exec("create idx_images_md5", `CREATE INDEX IF NOT EXISTS idx_images_md5 ON images(md5) WHERE md5 != ''`)
	// VIRTUAL: ALTER TABLE cannot add a STORED column, and the index stores it.
	b.EnsureColumn("images", "basename_lower",
		`ALTER TABLE images ADD COLUMN basename_lower TEXT GENERATED ALWAYS AS (lower(basename(canonical_path))) VIRTUAL`)
	b.Exec("create idx_images_basename_lower_visible", `CREATE INDEX IF NOT EXISTS idx_images_basename_lower_visible ON images(basename_lower) WHERE is_missing = 0 AND basename_lower != ''`)
	b.EnsureColumn("image_paths", "basename_lower",
		`ALTER TABLE image_paths ADD COLUMN basename_lower TEXT GENERATED ALWAYS AS (lower(basename(path))) VIRTUAL`)
	b.EnsureColumn("images", "series", `ALTER TABLE images ADD COLUMN series TEXT NOT NULL DEFAULT ''`)
	// NULL = no position; sorts after the numbered members.
	b.EnsureColumn("images", "series_order", `ALTER TABLE images ADD COLUMN series_order INTEGER`)
	b.Exec("create idx_images_series", `CREATE INDEX IF NOT EXISTS idx_images_series ON images(series) WHERE series != ''`)
	b.Exec("create idx_images_series_nocase", `CREATE INDEX IF NOT EXISTS idx_images_series_nocase ON images(series COLLATE NOCASE)`)
	// folder: compares NOCASE, which the BINARY idx_images_folder_visible
	// can't serve; without this the planner walks idx_images_missing and
	// temp-sorts.
	b.Exec("create idx_images_folder_nocase_visible", `CREATE INDEX IF NOT EXISTS idx_images_folder_nocase_visible ON images(folder_path COLLATE NOCASE) WHERE is_missing = 0`)
	b.widenDerivativeEdgesKey()
	// Bulk deletes before the relations hook left groups under two
	// members, and an import replays whatever the export carried.
	b.Exec("dissolve degenerate dup groups",
		`DELETE FROM dup_groups WHERE (SELECT COUNT(*) FROM dup_group_members m WHERE m.group_id = dup_groups.id) < 2`)
	b.Exec("dissolve degenerate alt groups",
		`DELETE FROM alt_groups WHERE (SELECT COUNT(*) FROM alt_group_members m WHERE m.group_id = alt_groups.id) < 2`)
	b.run(theApp().BeforeTagCount)
	// Stored so tagcount: seeks an index instead of counting per visible row.
	b.BackfillIfFreshColumn("images", "tag_count",
		`ALTER TABLE images ADD COLUMN tag_count INTEGER NOT NULL DEFAULT 0`,
		`UPDATE images SET tag_count = (SELECT COUNT(*) FROM image_tags WHERE image_id = images.id)`,
		"backfill images.tag_count")
	b.Exec("create idx_images_tag_count_visible", `CREATE INDEX IF NOT EXISTS idx_images_tag_count_visible ON images(tag_count) WHERE is_missing = 0`)
	b.Exec("create trg_image_tags_count_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_tags_count_ai
		AFTER INSERT ON image_tags
		BEGIN
			UPDATE images SET tag_count = tag_count + 1 WHERE id = NEW.image_id;
		END`)
	b.Exec("create trg_image_tags_count_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_tags_count_ad
		AFTER DELETE ON image_tags
		BEGIN
			UPDATE images SET tag_count = MAX(0, tag_count - 1) WHERE id = OLD.image_id;
		END`)
	// Bumped by every write that moves the active tag total, so a cached
	// total survives the image tag edits that leave it alone.
	b.Exec("create tags_version", `CREATE TABLE IF NOT EXISTS tags_version (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			n  INTEGER NOT NULL
		)`)
	b.Exec("seed tags_version", `INSERT OR IGNORE INTO tags_version (id, n) VALUES (1, 0)`)
	b.Exec("create trg_tags_version_ai", `CREATE TRIGGER IF NOT EXISTS trg_tags_version_ai
		AFTER INSERT ON tags
		WHEN NEW.is_alias = 0 AND NEW.rejected = 0
		BEGIN
			UPDATE tags_version SET n = n + 1;
		END`)
	b.Exec("create trg_tags_version_ad", `CREATE TRIGGER IF NOT EXISTS trg_tags_version_ad
		AFTER DELETE ON tags
		WHEN OLD.is_alias = 0 AND OLD.rejected = 0
		BEGIN
			UPDATE tags_version SET n = n + 1;
		END`)
	b.Exec("create trg_tags_version_au", `CREATE TRIGGER IF NOT EXISTS trg_tags_version_au
		AFTER UPDATE OF is_alias, rejected ON tags
		WHEN OLD.is_alias IS NOT NEW.is_alias OR OLD.rejected IS NOT NEW.rejected
		BEGIN
			UPDATE tags_version SET n = n + 1;
		END`)
	// Trigger-maintained so the listing reads one row per label instead
	// of probing each membership's visibility. Rows at 0 stay; readers
	// filter visible_count > 0.
	b.BackfillIfFreshTable("collection_counts",
		`CREATE TABLE IF NOT EXISTS collection_counts (
			name          TEXT PRIMARY KEY COLLATE NOCASE,
			visible_count INTEGER NOT NULL DEFAULT 0
		)`,
		collectionCountsFill,
		"backfill collection_counts")
	b.Exec("create trg_image_collections_count_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_collections_count_ai
		AFTER INSERT ON image_collections
		WHEN EXISTS (SELECT 1 FROM images i WHERE i.id = NEW.image_id AND i.is_missing = 0)
		BEGIN
			INSERT INTO collection_counts (name, visible_count) VALUES (NEW.name, 1)
			ON CONFLICT(name) DO UPDATE SET visible_count = visible_count + 1;
		END`)
	b.Exec("create trg_image_collections_count_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_collections_count_ad
		AFTER DELETE ON image_collections
		WHEN EXISTS (SELECT 1 FROM images i WHERE i.id = OLD.image_id AND i.is_missing = 0)
		BEGIN
			UPDATE collection_counts SET visible_count = MAX(0, visible_count - 1) WHERE name = OLD.name;
		END`)
	b.Exec("create trg_image_collections_count_au", `CREATE TRIGGER IF NOT EXISTS trg_image_collections_count_au
		AFTER UPDATE OF name ON image_collections
		WHEN EXISTS (SELECT 1 FROM images i WHERE i.id = NEW.image_id AND i.is_missing = 0)
		BEGIN
			UPDATE collection_counts SET visible_count = MAX(0, visible_count - 1) WHERE name = OLD.name;
			INSERT INTO collection_counts (name, visible_count) VALUES (NEW.name, 1)
			ON CONFLICT(name) DO UPDATE SET visible_count = visible_count + 1;
		END`)
	b.Exec("create trg_images_collection_count_hide", `CREATE TRIGGER IF NOT EXISTS trg_images_collection_count_hide
		AFTER UPDATE OF is_missing ON images
		WHEN OLD.is_missing = 0 AND NEW.is_missing != 0
		BEGIN
			UPDATE collection_counts SET visible_count = MAX(0, visible_count - 1)
			WHERE name IN (SELECT name FROM image_collections WHERE image_id = NEW.id);
		END`)
	b.Exec("create trg_images_collection_count_show", `CREATE TRIGGER IF NOT EXISTS trg_images_collection_count_show
		AFTER UPDATE OF is_missing ON images
		WHEN OLD.is_missing != 0 AND NEW.is_missing = 0
		BEGIN
			UPDATE collection_counts SET visible_count = visible_count + 1
			WHERE name IN (SELECT name FROM image_collections WHERE image_id = NEW.id);
		END`)
	// BEFORE, while the memberships are readable: the cascade then finds
	// the image gone, so the membership trigger can't decrement twice.
	b.Exec("create trg_images_collection_count_bd", `CREATE TRIGGER IF NOT EXISTS trg_images_collection_count_bd
		BEFORE DELETE ON images
		WHEN OLD.is_missing = 0
		BEGIN
			UPDATE collection_counts SET visible_count = MAX(0, visible_count - 1)
			WHERE name IN (SELECT name FROM image_collections WHERE image_id = OLD.id);
		END`)
	b.BackfillIfFreshTable("collections",
		`CREATE TABLE IF NOT EXISTS collections (
			id   INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT    NOT NULL UNIQUE COLLATE NOCASE
		)`,
		`INSERT INTO collections (name) SELECT MIN(name) FROM image_collections GROUP BY name ORDER BY name`,
		"backfill collections")
	b.Triggers(false, collectionTriggers())
	// A rename names its collection first and its members after: one killed
	// half-way leaves members under a name with no row, or a row with none.
	b.Exec("settle collections", settleCollections)
	b.Exec("create trg_potential_pairs_hidden_ai", `CREATE TRIGGER IF NOT EXISTS trg_potential_pairs_hidden_ai
		AFTER INSERT ON potential_relation_pairs
		WHEN `+PairHiddenProbe("NEW.a_image_id", "NEW.b_image_id")+`
		BEGIN
			UPDATE potential_relation_pairs SET collection_hidden = 1
			WHERE a_image_id = NEW.a_image_id AND b_image_id = NEW.b_image_id;
		END`)
	b.Exec("create trg_image_collections_pairs_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_collections_pairs_ai
		AFTER INSERT ON image_collections
		BEGIN
			`+pairsResweepBody("a_image_id = NEW.image_id", "b_image_id = NEW.image_id")+`
		END`)
	b.Exec("create trg_image_collections_pairs_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_collections_pairs_ad
		AFTER DELETE ON image_collections
		BEGIN
			`+pairsResweepBody("a_image_id = OLD.image_id", "b_image_id = OLD.image_id")+`
		END`)
	b.Exec("create trg_image_collections_pairs_au", `CREATE TRIGGER IF NOT EXISTS trg_image_collections_pairs_au
		AFTER UPDATE OF name ON image_collections
		BEGIN
			`+pairsResweepBody("a_image_id = NEW.image_id", "b_image_id = NEW.image_id")+`
		END`)
	b.Exec("create trg_collection_find_relations_pairs_ai", `CREATE TRIGGER IF NOT EXISTS trg_collection_find_relations_pairs_ai
		AFTER INSERT ON collection_find_relations
		BEGIN
			`+pairsResweepBody("a_image_id IN (SELECT image_id FROM image_collections WHERE name = NEW.name)", "b_image_id IN (SELECT image_id FROM image_collections WHERE name = NEW.name)")+`
		END`)
	b.Exec("create trg_collection_find_relations_pairs_ad", `CREATE TRIGGER IF NOT EXISTS trg_collection_find_relations_pairs_ad
		AFTER DELETE ON collection_find_relations
		BEGIN
			`+pairsResweepBody("a_image_id IN (SELECT image_id FROM image_collections WHERE name = OLD.name)", "b_image_id IN (SELECT image_id FROM image_collections WHERE name = OLD.name)")+`
		END`)
	// The position IS NULL key must match the member walks' ORDER BY, so
	// a LIMIT stops early instead of sorting the whole label.
	b.Exec("create idx_image_collections_reading", `CREATE INDEX IF NOT EXISTS idx_image_collections_reading
		ON image_collections(name, position IS NULL, position, image_id)`)
	// Stored so the rating ceiling is one indexed range, not a NOT EXISTS
	// per excluded rating. -1 = unrated, not NULL, so rating_rank <= ?
	// passes unrated rows.
	b.BackfillIfFreshColumn("images", "rating_rank",
		`ALTER TABLE images ADD COLUMN rating_rank INTEGER NOT NULL DEFAULT -1`,
		`UPDATE images SET rating_rank = `+theApp().RatingRank("images.id")+``,
		"backfill images.rating_rank")
	b.BackfillIfFreshColumn("tag_categories", "position",
		`ALTER TABLE tag_categories ADD COLUMN position INTEGER NOT NULL DEFAULT 0`,
		ResetCategoryPositions(), "backfill tag_categories.position")
	b.EnsureColumn("tags", "rejected", `ALTER TABLE tags ADD COLUMN rejected INTEGER NOT NULL DEFAULT 0`)
	b.EnsureColumn("tags", "rejected_drops", `ALTER TABLE tags ADD COLUMN rejected_drops INTEGER NOT NULL DEFAULT 0`)
	b.EnsureColumn("tags", "is_global", `ALTER TABLE tags ADD COLUMN is_global INTEGER NOT NULL DEFAULT 0`)
	b.Exec("create idx_tags_global", `CREATE INDEX IF NOT EXISTS idx_tags_global ON tags(id) WHERE is_global = 1`)
	// An earlier build's bodies inserted with OR IGNORE, and its category
	// rename left out the aliases of a global tag.
	b.Triggers(b.QueryInt("probe the global tag triggers", `SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger'
		AND (sql LIKE '%INSERT OR IGNORE INTO global_tag_%' OR (name = 'trg_tag_categories_global_au' AND sql NOT LIKE '%global_tag_removals%'))`) > 0,
		globalTagTriggers())
	b.Exec("create idx_image_tags_stale_tag",
		`CREATE INDEX IF NOT EXISTS idx_image_tags_stale_tag ON image_tags(tag_id, image_id) WHERE stale = 1`)
	b.Exec("create idx_image_tags_stale_image",
		`CREATE INDEX IF NOT EXISTS idx_image_tags_stale_image ON image_tags(image_id) WHERE stale = 1`)
	// Keeps the /tags sidebar's two whole-catalog scans inside an index.
	b.Exec("create idx_tags_active_name_rejected",
		`CREATE INDEX IF NOT EXISTS idx_tags_active_name_rejected ON tags(name, rejected) WHERE is_alias = 0`)
	b.Exec("drop idx_tags_active_name", `DROP INDEX IF EXISTS idx_tags_active_name`)
	b.Exec("create idx_tags_origin",
		`CREATE INDEX IF NOT EXISTS idx_tags_origin ON tags(origin)`)
	// Without it the created_at sort temp-sorts the catalog. last_used_at
	// gets none: every tag application rewrites it.
	b.Exec("create idx_tags_active_created",
		`CREATE INDEX IF NOT EXISTS idx_tags_active_created ON tags(created_at DESC) WHERE is_alias = 0`)
	// One row per source that confirmed a tag, where image_tags keeps
	// only the first. Implied rows get none: their provenance is the
	// implication edge.
	b.BackfillIfFreshTable("image_tag_sources",
		`CREATE TABLE IF NOT EXISTS image_tag_sources (
			image_id   INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
			tag_id     INTEGER NOT NULL REFERENCES tags(id)   ON DELETE CASCADE,
			source     TEXT    NOT NULL,
			created_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
			PRIMARY KEY (image_id, tag_id, source)
		)`,
		`INSERT OR IGNORE INTO image_tag_sources (image_id, tag_id, source, created_at)
		 SELECT it.image_id, it.tag_id, COALESCE(NULLIF(it.tagger_name, ''), 'user'), it.created_at
		 FROM image_tags it
		 JOIN images i ON i.id = it.image_id
		 JOIN tags t ON t.id = it.tag_id
		 WHERE it.is_implied = 0`,
		"backfill image_tag_sources from tagger_name")
	// The PK leads on image_id, so reads keyed by source would scan the table.
	b.Exec("create idx_image_tag_sources_source",
		`CREATE INDEX IF NOT EXISTS idx_image_tag_sources_source ON image_tag_sources(source, tag_id)`)
	b.Exec("create idx_image_tag_sources_tag", "CREATE INDEX IF NOT EXISTS idx_image_tag_sources_tag ON image_tag_sources(tag_id)")
	// A trigger, not per-call cleanup: image_tags rows die through too
	// many paths, FK cascades included.
	b.Exec("create trg_image_tags_sources_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_tags_sources_ad
		AFTER DELETE ON image_tags
		BEGIN
			DELETE FROM image_tag_sources WHERE image_id = OLD.image_id AND tag_id = OLD.tag_id;
		END`)
	// Lets fav:true walk favorites in sort order; with the bare
	// idx_images_favorited the planner may pick idx_images_missing and
	// temp-sort.
	b.Exec("create idx_images_favorited_visible", `CREATE INDEX IF NOT EXISTS idx_images_favorited_visible ON images(ingested_at DESC, id DESC) WHERE is_missing = 0 AND is_favorited = 1`)
	// rating_rank trails the sort key so a cursor walk under the rating
	// ceiling filters in the index, without a table lookup per row.
	b.Exec("create idx_images_ingested_rating_visible", `CREATE INDEX IF NOT EXISTS idx_images_ingested_rating_visible ON images(ingested_at DESC, id DESC, rating_rank) WHERE is_missing = 0`)
	b.Exec("create idx_images_filesize_rating_visible", `CREATE INDEX IF NOT EXISTS idx_images_filesize_rating_visible ON images(file_size DESC, id DESC, rating_rank) WHERE is_missing = 0`)
	// The sort indexes above can't seek a bare rating_rank <= ? range.
	b.Exec("create idx_images_rating_rank_visible", `CREATE INDEX IF NOT EXISTS idx_images_rating_rank_visible ON images(rating_rank) WHERE is_missing = 0`)
	b.Exec("create trg_image_tags_rating_rank_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_tags_rating_rank_ai
		AFTER INSERT ON image_tags
		WHEN NEW.tag_id IN (SELECT t.id FROM tags t JOIN tag_categories tc ON tc.id = t.category_id WHERE tc.name = 'rating')
		BEGIN
			UPDATE images SET rating_rank = `+theApp().RatingRank("NEW.image_id")+` WHERE id = NEW.image_id;
		END`)
	b.Exec("create trg_image_tags_rating_rank_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_tags_rating_rank_ad
		AFTER DELETE ON image_tags
		WHEN OLD.tag_id IN (SELECT t.id FROM tags t JOIN tag_categories tc ON tc.id = t.category_id WHERE tc.name = 'rating')
		BEGIN
			UPDATE images SET rating_rank = `+theApp().RatingRank("OLD.image_id")+` WHERE id = OLD.image_id;
		END`)
	b.Exec("create trg_potential_pairs_rank_ai", `CREATE TRIGGER IF NOT EXISTS trg_potential_pairs_rank_ai
		AFTER INSERT ON potential_relation_pairs
		BEGIN
			UPDATE potential_relation_pairs SET max_rating_rank = max(
				(SELECT rating_rank FROM images WHERE id = NEW.a_image_id),
				(SELECT rating_rank FROM images WHERE id = NEW.b_image_id))
			WHERE a_image_id = NEW.a_image_id AND b_image_id = NEW.b_image_id;
		END`)
	b.Exec("create trg_images_pairs_rank_au", `CREATE TRIGGER IF NOT EXISTS trg_images_pairs_rank_au
		AFTER UPDATE OF rating_rank ON images
		BEGIN
			UPDATE potential_relation_pairs SET max_rating_rank = max(
				NEW.rating_rank,
				(SELECT rating_rank FROM images WHERE id = b_image_id))
			WHERE a_image_id = NEW.id;
			UPDATE potential_relation_pairs SET max_rating_rank = max(
				NEW.rating_rank,
				(SELECT rating_rank FROM images WHERE id = a_image_id))
			WHERE b_image_id = NEW.id;
		END`)
	// Trigram FTS makes name: substrings a seek; a leading-% LIKE can't seek.
	b.Exec("create image_basename_canonical_fts", `CREATE VIRTUAL TABLE IF NOT EXISTS image_basename_canonical_fts USING fts5(basename, tokenize='trigram', content='', contentless_delete=1)`)
	b.Exec("create image_basename_alias_fts", `CREATE VIRTUAL TABLE IF NOT EXISTS image_basename_alias_fts USING fts5(basename, image_id UNINDEXED, tokenize='trigram', content='', contentless_delete=1)`)
	b.Exec("create trg_image_basename_canonical_fts_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_basename_canonical_fts_ai
		AFTER INSERT ON images
		WHEN NEW.basename_lower != ''
		BEGIN
			INSERT OR REPLACE INTO image_basename_canonical_fts (rowid, basename) VALUES (NEW.id, NEW.basename_lower);
		END`)
	b.Exec("create trg_image_basename_canonical_fts_au", `CREATE TRIGGER IF NOT EXISTS trg_image_basename_canonical_fts_au
		AFTER UPDATE OF canonical_path ON images
		BEGIN
			DELETE FROM image_basename_canonical_fts WHERE rowid = OLD.id;
			INSERT INTO image_basename_canonical_fts (rowid, basename) SELECT NEW.id, NEW.basename_lower WHERE NEW.basename_lower != '';
		END`)
	b.Exec("create trg_image_basename_canonical_fts_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_basename_canonical_fts_ad
		AFTER DELETE ON images
		BEGIN
			DELETE FROM image_basename_canonical_fts WHERE rowid = OLD.id;
		END`)
	b.Exec("create trg_image_basename_alias_fts_ai", `CREATE TRIGGER IF NOT EXISTS trg_image_basename_alias_fts_ai
		AFTER INSERT ON image_paths
		WHEN NEW.is_canonical = 0 AND NEW.basename_lower != ''
		BEGIN
			INSERT OR REPLACE INTO image_basename_alias_fts (rowid, basename, image_id) VALUES (NEW.id, NEW.basename_lower, NEW.image_id);
		END`)
	b.Exec("create trg_image_basename_alias_fts_au", `CREATE TRIGGER IF NOT EXISTS trg_image_basename_alias_fts_au
		AFTER UPDATE OF path, is_canonical ON image_paths
		BEGIN
			DELETE FROM image_basename_alias_fts WHERE rowid = OLD.id;
			INSERT INTO image_basename_alias_fts (rowid, basename, image_id)
				SELECT NEW.id, NEW.basename_lower, NEW.image_id
				WHERE NEW.is_canonical = 0 AND NEW.basename_lower != '';
		END`)
	b.Exec("create trg_image_basename_alias_fts_ad", `CREATE TRIGGER IF NOT EXISTS trg_image_basename_alias_fts_ad
		AFTER DELETE ON image_paths
		BEGIN
			DELETE FROM image_basename_alias_fts WHERE rowid = OLD.id;
		END`)
	b.BackfillIfFreshTable("image_tagger_runs", `CREATE TABLE image_tagger_runs (
			image_id    INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
			tagger_name TEXT    NOT NULL,
			tagged_at   TEXT    NOT NULL,
			PRIMARY KEY (image_id, tagger_name)
		) WITHOUT ROWID`, backfillTaggerRunsSQL, "create image_tagger_runs")
	b.Triggers(false, eventTriggers())
	// ANALYZE runs once per marker bump: over image_tags it can blow the
	// start-up budget on a cold cache, and PRAGMA optimize covers the
	// drift in between. 400 is SQLite's recommended analysis_limit; images
	// reads in full, as a sample makes its boolean indexes look selective.
	if b.QueryInt("read user_version", `PRAGMA user_version`) < bootstrapSchemaVersion {
		b.Exec("set analysis_limit", `PRAGMA analysis_limit = 400`)
		b.Exec("analyze image_tags", `ANALYZE image_tags`)
		b.Exec("reset analysis_limit", `PRAGMA analysis_limit = 0`)
		b.Exec("analyze images", `ANALYZE images`)
		b.Exec("set user_version", fmt.Sprintf(`PRAGMA user_version = %d`, bootstrapSchemaVersion))
	} else if b.imagesStatsMissing() {
		b.Exec("analyze images", `ANALYZE images`)
	}
	b.Exec("pragma optimize", `PRAGMA optimize`)
	return b.err
}

// An image whose stamp was cleared has new bytes: its old auto-tags are no
// proof that a tagger read them.
const backfillTaggerRunsSQL = `INSERT OR IGNORE INTO image_tagger_runs (image_id, tagger_name, tagged_at)
	SELECT it.image_id, it.tagger_name, i.auto_tagged_at
	FROM image_tags it JOIN images i ON i.id = it.image_id
	WHERE it.is_auto = 1 AND it.tagger_name IS NOT NULL AND it.tagger_name != '' AND i.auto_tagged_at IS NOT NULL
	GROUP BY it.image_id, it.tagger_name`

type Trigger struct{ Name, Event, Body string }

func globalTagTriggers() []Trigger {
	const quiet = `NOT EXISTS (SELECT 1 FROM global_tag_applying)`
	// Not OR IGNORE: an upsert's update branch runs its triggers under its
	// own conflict policy, so each insert skips a waiting record itself.
	fresh := func(id string) string {
		return ` AND NOT EXISTS (SELECT 1 FROM global_tag_changes WHERE tag_id = ` + id + `)`
	}
	gone := func(id, kind, name, category string) string {
		return ` AND NOT EXISTS (SELECT 1 FROM global_tag_removals r
			 WHERE r.tag_id = ` + id + ` AND r.kind = '` + kind + `' AND r.name = ` + name + ` AND r.category = ` + category + `)`
	}
	record := func(id string) string {
		return `INSERT INTO global_tag_changes (tag_id, name, category)
			SELECT t.id, t.name, c.name FROM tags t JOIN tag_categories c ON c.id = t.category_id
			 WHERE t.id = ` + id + ` AND t.is_global = 1 AND t.is_alias = 0 AND ` + quiet + fresh("t.id")
	}
	asKnown := `INSERT INTO global_tag_changes (tag_id, name, category)
			SELECT OLD.id, OLD.name, c.name FROM tag_categories c WHERE c.id = OLD.category_id AND ` + quiet + fresh("OLD.id")
	dropAlias := `INSERT INTO global_tag_removals (tag_id, kind, name, category)
			SELECT t.id, 'alias', OLD.name, c.name FROM tags t, tag_categories c
			 WHERE t.id = OLD.canonical_tag_id AND t.is_global = 1 AND c.id = OLD.category_id AND ` + quiet + gone("t.id", "alias", "OLD.name", "c.name")
	dropEdge := `INSERT INTO global_tag_removals (tag_id, kind, name, category)
			SELECT p.id, 'implies', v.name, c.name FROM tags p, tags v JOIN tag_categories c ON c.id = v.category_id
			 WHERE p.id = OLD.parent_tag_id AND p.is_global = 1 AND v.id = OLD.implied_tag_id AND ` + quiet + gone("p.id", "implies", "v.name", "c.name")
	return []Trigger{
		{"trg_tags_global_au", "AFTER UPDATE OF name, category_id, is_alias, canonical_tag_id, is_global ON tags WHEN OLD.is_alias = 0 AND (OLD.is_global = 1 OR NEW.is_global = 1)", asKnown},
		{"trg_tags_global_bd", "BEFORE DELETE ON tags WHEN OLD.is_global = 1 AND OLD.is_alias = 0", asKnown},
		{"trg_tags_global_alias_ai", "AFTER INSERT ON tags WHEN NEW.is_alias = 1", record("NEW.canonical_tag_id")},
		{"trg_tags_global_alias_au", "AFTER UPDATE OF name, category_id, is_alias, canonical_tag_id ON tags WHEN OLD.is_alias = 1 OR NEW.is_alias = 1",
			record("OLD.canonical_tag_id") + `;
			` + record("NEW.canonical_tag_id")},
		{"trg_tags_global_alias_gone_au", `AFTER UPDATE OF name, category_id, is_alias, canonical_tag_id ON tags WHEN OLD.is_alias = 1
			AND (NEW.is_alias = 0 OR NEW.canonical_tag_id IS NOT OLD.canonical_tag_id OR NEW.name != OLD.name OR NEW.category_id != OLD.category_id)`, dropAlias},
		{"trg_tags_global_alias_ad", "AFTER DELETE ON tags WHEN OLD.is_alias = 1", record("OLD.canonical_tag_id") + `;
			` + dropAlias},
		{"trg_tag_implications_global_ai", "AFTER INSERT ON tag_implications", record("NEW.parent_tag_id")},
		{"trg_tag_implications_global_au", "AFTER UPDATE OF parent_tag_id, implied_tag_id ON tag_implications",
			record("OLD.parent_tag_id") + `;
			` + record("NEW.parent_tag_id") + `;
			` + dropEdge},
		{"trg_tag_implications_global_ad", "AFTER DELETE ON tag_implications", record("OLD.parent_tag_id") + `;
			` + dropEdge},
		{"trg_tag_notes_global_ai", "AFTER INSERT ON tag_notes", record("NEW.tag_id")},
		{"trg_tag_notes_global_au", "AFTER UPDATE OF body, links ON tag_notes", record("NEW.tag_id")},
		{"trg_tag_notes_global_ad", "AFTER DELETE ON tag_notes", record("OLD.tag_id")},
		{"trg_tag_categories_global_au", "AFTER UPDATE OF name ON tag_categories WHEN NEW.name != OLD.name",
			`INSERT INTO global_tag_changes (tag_id, name, category)
			SELECT t.id, t.name, OLD.name FROM tags t
			 WHERE t.category_id = NEW.id AND t.is_global = 1 AND t.is_alias = 0 AND ` + quiet + fresh("t.id") + `;
			INSERT INTO global_tag_changes (tag_id, name, category)
			SELECT DISTINCT t.id, t.name, c.name FROM tags a JOIN tags t ON t.id = a.canonical_tag_id JOIN tag_categories c ON c.id = t.category_id
			 WHERE a.category_id = NEW.id AND a.is_alias = 1 AND t.category_id != NEW.id AND t.is_global = 1 AND ` + quiet + fresh("t.id") + `;
			INSERT INTO global_tag_removals (tag_id, kind, name, category)
			SELECT t.id, 'alias', a.name, OLD.name FROM tags a JOIN tags t ON t.id = a.canonical_tag_id
			 WHERE a.category_id = NEW.id AND a.is_alias = 1 AND t.category_id != NEW.id AND t.is_global = 1 AND ` + quiet + gone("t.id", "alias", "a.name", "OLD.name")},
	}
}

// BackfillTaggerRuns records, for rows loaded from a document that does
// not carry the runs, each tagger that left a tag on a stamped image.
func BackfillTaggerRuns(x Execer) error {
	_, err := x.Exec(backfillTaggerRunsSQL)
	return err
}

type Bootstrapper struct {
	Db       *DB
	err      error
	Marker   int
	Existing bool
}

// App is what an app adds to every library it opens. Name is the app's,
// as its messages and file names say it. Its steps run at their place
// among the core's, which an upgrade's column order and its backfills
// depend on. RatingLevels are the rating category's tags, low to high;
// RatingRank is the SQL that ranks the rating of the image whose id is in
// imageIDCol, -1 when it has none. Events are its own
// event triggers, made and dropped with the core's. CategoryOrder names the
// categories that lead the default order.
type App struct {
	Name                        string
	AfterSchema, BeforeTagCount func(*Bootstrapper)
	RatingLevels                []string
	RatingRank                  func(imageIDCol string) string
	Events                      []Trigger
	EventTypes                  EventTypes
	CategoryOrder               []string
}

var app *App

// Wire sets what the app adds, once, before any library opens;
// library.Wire calls it.
func Wire(a App) {
	if app != nil {
		panic("db: wired twice")
	}
	app = &a
}

func theApp() *App {
	if app == nil {
		panic("db: not wired: the app calls library.Wire before a library opens")
	}
	return app
}

func AppName() string { return theApp().Name }

// EventType is what the app calls each event the core logs.
func EventType() EventTypes { return theApp().EventTypes }

func RatingLevels() []string { return theApp().RatingLevels }

// RatingRank is level's place in RatingLevels, -1 for none of them.
func RatingRank(level string) int { return slices.Index(theApp().RatingLevels, level) }

func (b *Bootstrapper) run(step func(*Bootstrapper)) {
	if step != nil {
		step(b)
	}
}

// An index of an empty table gets no stat1 row, so a library created
// empty has none for most images indexes, and PRAGMA optimize would fill
// them from a sample.
func (b *Bootstrapper) imagesStatsMissing() bool {
	if b.QueryInt("probe images rows", `SELECT EXISTS (SELECT 1 FROM images)`) == 0 {
		return false
	}
	if b.QueryInt("probe sqlite_stat1", `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_stat1'`) == 0 {
		return true
	}
	return b.QueryInt("probe images stats", `SELECT COUNT(*) FROM pragma_index_list('images') il
		WHERE NOT EXISTS (SELECT 1 FROM sqlite_stat1 s WHERE s.tbl = 'images' AND s.idx = il.name)`) > 0
}

func (b *Bootstrapper) QueryInt(label, query string, args ...any) int {
	if b.err != nil {
		return 0
	}
	var n int
	if err := b.Db.Write.QueryRow(query, args...).Scan(&n); err != nil {
		b.err = fmt.Errorf("%s: %w", label, err)
	}
	return n
}

func (b *Bootstrapper) hasColumn(table, column string) bool {
	return b.QueryInt(fmt.Sprintf("inspect %s.%s", table, column),
		`SELECT COUNT(*) FROM pragma_table_xinfo(?) WHERE name = ?`, table, column) > 0
}

const slowBootstrapStep = 100 * time.Millisecond

func logSlowStep(label string, started time.Time) {
	if took := time.Since(started); took >= slowBootstrapStep {
		logx.Debugf("bootstrap: %s took %s", label, took.Round(time.Millisecond))
	}
}

func (b *Bootstrapper) Exec(label, sql string) {
	if b.err != nil {
		return
	}
	defer logSlowStep(label, time.Now())
	if _, err := b.Db.Write.Exec(sql); err != nil {
		b.err = fmt.Errorf("%s: %w", label, err)
	}
}

// A rebuild that dies between DROP and RENAME would strand its rows: the
// next boot's schema.sql creates an empty table under the old name.
func (b *Bootstrapper) execTx(label, stmts string) {
	if b.err != nil {
		return
	}
	defer logSlowStep(label, time.Now())
	if err := InWriteTx(b.Db.Write, func(tx *sql.Tx) error {
		_, err := tx.Exec(stmts)
		return err
	}); err != nil {
		b.err = fmt.Errorf("%s: %w", label, err)
	}
}

// The member events sit between the rows they name: a trigger of their own
// would run before or after in no set order.
func collectionTriggers() []Trigger {
	const named = `INSERT INTO collections (name) SELECT NEW.name WHERE NOT EXISTS (SELECT 1 FROM collections WHERE name = NEW.name)`
	const emptied = `DELETE FROM collections WHERE name = OLD.name AND NOT EXISTS (SELECT 1 FROM image_collections WHERE name = OLD.name)`
	// Under a rename the row went ahead of its members, so the old name has
	// none; a merge or a split leaves both.
	const apart = ` AND NEW.name != OLD.name AND EXISTS (SELECT 1 FROM collections WHERE name = OLD.name)`
	return []Trigger{
		{"trg_collections_ai", "AFTER INSERT ON image_collections", named + `;
			` + memberEvent("NEW", "")},
		{"trg_collections_ad", "AFTER DELETE ON image_collections", memberEvent("OLD", eventRemoved) + ` AND ` + ImageThere + `;
			` + emptied},
		{"trg_collections_au", "AFTER UPDATE OF name ON image_collections", named + `;
			` + memberEvent("OLD", eventRemoved) + apart + `;
			` + memberEvent("NEW", "") + apart + `;
			UPDATE collections SET name = NEW.name WHERE name = NEW.name AND name != NEW.name COLLATE BINARY;
			` + emptied},
	}
}

const settleCollections = `DELETE FROM collections WHERE NOT EXISTS (SELECT 1 FROM image_collections c WHERE c.name = collections.name);
	INSERT INTO collections (name)
	SELECT (SELECT MIN(c.name) FROM image_collections c WHERE c.name = k.name) FROM collection_counts k
	 WHERE NOT EXISTS (SELECT 1 FROM collections WHERE name = k.name)
	   AND EXISTS (SELECT 1 FROM image_collections c WHERE c.name = k.name)`

const collectionCountsFill = `INSERT INTO collection_counts (name, visible_count)
	SELECT c.name, SUM(EXISTS (SELECT 1 FROM images i WHERE i.id = c.image_id AND i.is_missing = 0))
	FROM image_collections c GROUP BY c.name`

// RederiveTriggerColumns recomputes what the image_tags and
// image_collections insert triggers keep, for rows inserted before the
// images, tags and categories those triggers read.
func RederiveTriggerColumns(e Execer) error {
	for _, stmt := range []string{
		`UPDATE images SET tag_count = (SELECT COUNT(*) FROM image_tags WHERE image_id = images.id),
		                   rating_rank = ` + theApp().RatingRank("images.id"),
		`DELETE FROM collection_counts`,
		collectionCountsFill,
	} {
		if _, err := e.Exec(stmt); err != nil {
			return fmt.Errorf("rederive trigger columns: %w", err)
		}
	}
	return nil
}

func pairsResweepBody(predA, predB string) string {
	return `UPDATE potential_relation_pairs SET collection_hidden = ` + PairHiddenProbe("a_image_id", "b_image_id") + `
			WHERE ` + predA + `;
			UPDATE potential_relation_pairs SET collection_hidden = ` + PairHiddenProbe("a_image_id", "b_image_id") + `
			WHERE ` + predB + `;`
}

func PairHiddenProbe(aCol, bCol string) string {
	return `EXISTS (
		SELECT 1 FROM image_collections ca
		JOIN image_collections cb ON cb.name = ca.name AND cb.image_id = ` + bCol + `
		WHERE ca.image_id = ` + aCol + `
		  AND NOT EXISTS (SELECT 1 FROM collection_find_relations f WHERE f.name = ca.name))`
}

func (b *Bootstrapper) Triggers(stale bool, list []Trigger) {
	if stale {
		for _, t := range list {
			b.Exec("drop "+t.Name, `DROP TRIGGER IF EXISTS `+t.Name)
		}
	}
	for _, t := range list {
		b.Exec("create "+t.Name, `CREATE TRIGGER IF NOT EXISTS `+t.Name+` `+t.Event+`
		BEGIN
			`+t.Body+`;
		END`)
	}
}

func (b *Bootstrapper) EnsureColumn(table, column, alterSQL string) {
	if b.hasColumn(table, column) {
		return
	}
	b.Exec("add column "+table+"."+column, alterSQL)
}

// Older libraries key derivative_edges on the derivative alone. SQLite
// can't widen a primary key in place, and the DROP takes
// idx_derivative_edges_source with it.
func (b *Bootstrapper) widenDerivativeEdgesKey() {
	if b.QueryInt("inspect derivative_edges key",
		`SELECT COUNT(*) FROM pragma_table_info('derivative_edges') WHERE name = 'source_image_id' AND pk > 0`) > 0 {
		return
	}
	b.execTx("widen derivative_edges key", `
		CREATE TABLE derivative_edges_wide (
		    derivative_image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
		    source_image_id     INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
		    created_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
		    PRIMARY KEY (derivative_image_id, source_image_id)
		);
		INSERT INTO derivative_edges_wide (derivative_image_id, source_image_id, created_at)
		    SELECT derivative_image_id, source_image_id, created_at FROM derivative_edges;
		DROP TABLE derivative_edges;
		ALTER TABLE derivative_edges_wide RENAME TO derivative_edges;
		CREATE INDEX IF NOT EXISTS idx_derivative_edges_source ON derivative_edges(source_image_id);`)
}

// The DDL and its backfill commit together: a kill between them would
// leave the column or table in place and the backfill never run.
func (b *Bootstrapper) BackfillIfFreshColumn(table, column, alterSQL, backfillSQL, backfillLabel string) {
	if !b.hasColumn(table, column) {
		b.execTx(backfillLabel, alterSQL+";\n"+backfillSQL)
	}
}

func (b *Bootstrapper) BackfillIfFreshTable(table, createSQL, backfillSQL, backfillLabel string) {
	if b.QueryInt("inspect table "+table,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table) == 0 {
		b.execTx(backfillLabel, createSQL+";\n"+backfillSQL)
	}
}

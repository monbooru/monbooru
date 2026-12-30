-- Runs on every boot, before Bootstrap's migrations: each statement must
-- be idempotent, and none may reference a column a migration adds.

CREATE TABLE IF NOT EXISTS tag_categories (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    color      TEXT    NOT NULL DEFAULT '#888888',
    is_builtin INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS tags (
    id               INTEGER PRIMARY KEY,
    name             TEXT    NOT NULL,
    category_id      INTEGER NOT NULL REFERENCES tag_categories(id),
    usage_count      INTEGER NOT NULL DEFAULT 0,
    is_alias         INTEGER NOT NULL DEFAULT 0,
    canonical_tag_id INTEGER REFERENCES tags(id),
    created_at       TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    -- 'user', a booru site, 'ptr', a tagger or an import; set once at insert.
    origin           TEXT    NOT NULL DEFAULT '',
    -- NULL = never applied to an image.
    last_used_at     TEXT,
    -- 1 = PTR alias the latest refresh dropped; kept until the operator acts.
    stale            INTEGER NOT NULL DEFAULT 0,
    -- 1 = a name mapped to nothing: every add path drops it.
    rejected         INTEGER NOT NULL DEFAULT 0,
    rejected_drops   INTEGER NOT NULL DEFAULT 0,
    is_global        INTEGER NOT NULL DEFAULT 0,
    UNIQUE(name, category_id)
);

CREATE TABLE IF NOT EXISTS images (
    id             INTEGER PRIMARY KEY,
    sha256         TEXT    NOT NULL UNIQUE,
    -- '' until computed. Never a dedup key, never copied from a source's claim.
    md5            TEXT    NOT NULL DEFAULT '',
    canonical_path TEXT    NOT NULL,
    folder_path    TEXT    NOT NULL DEFAULT '',
    file_type      TEXT    NOT NULL,
    width          INTEGER,
    height         INTEGER,
    file_size      INTEGER NOT NULL,
    is_missing     INTEGER NOT NULL DEFAULT 0,
    is_favorited   INTEGER NOT NULL DEFAULT 0,
    -- 1 = in the inbox awaiting triage, 0 = archived.
    is_inbox       INTEGER NOT NULL DEFAULT 1,
    auto_tagged_at TEXT,
    source_type    TEXT    NOT NULL DEFAULT 'none',
    origin         TEXT    NOT NULL DEFAULT 'ingest',
    source         TEXT    NOT NULL DEFAULT '',
    url            TEXT    NOT NULL DEFAULT '',
    note           TEXT    NOT NULL DEFAULT '',
    -- Operator-set URL of the artist's first post (not image_sources.original).
    original_source TEXT   NOT NULL DEFAULT '',
    -- NULL = unknown (not a video, or not probed), never read as zero.
    duration_seconds REAL,
    -- Mirror-canonical DCT pHash; NULL = not yet computed or nothing to hash.
    phash          INTEGER,
    -- Dominant palette bucket from the standard thumbnail; NULL = unknown.
    color_bucket   INTEGER,
    ingested_at    TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    -- UnixNano token shared by one web-UI upload's rows; NULL otherwise.
    upload_batch   INTEGER
);

CREATE TABLE IF NOT EXISTS image_paths (
    id           INTEGER PRIMARY KEY,
    image_id     INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    path         TEXT    NOT NULL UNIQUE,
    is_canonical INTEGER NOT NULL DEFAULT 0,
    -- Unix seconds and full Unix nanoseconds; 0 = not recorded.
    mtime_unix   INTEGER NOT NULL DEFAULT 0,
    mtime_nsec   INTEGER NOT NULL DEFAULT 0,
    -- The file's creation time, when the filesystem reports one; 0 = unknown.
    created_unix INTEGER NOT NULL DEFAULT 0,
    created_nsec INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS image_tags (
    image_id    INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    tag_id      INTEGER NOT NULL REFERENCES tags(id)   ON DELETE CASCADE,
    is_auto     INTEGER NOT NULL DEFAULT 0,
    is_implied  INTEGER NOT NULL DEFAULT 0,
    confidence  REAL,
    tagger_name TEXT,
    created_at  TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    -- 1 = the attributed source's latest fetch no longer carried this tag.
    stale       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (image_id, tag_id)
);

-- images.series / series_order mirror one "home" membership per image.
CREATE TABLE IF NOT EXISTS image_collections (
    image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    name     TEXT    NOT NULL COLLATE NOCASE,
    position INTEGER,
    PRIMARY KEY (image_id, name)
);

-- Opt-ins: other collections' internal pairs stay hidden from find-relations.
CREATE TABLE IF NOT EXISTS collection_find_relations (
    name TEXT PRIMARY KEY COLLATE NOCASE
);

CREATE TABLE IF NOT EXISTS tag_implications (
    parent_tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    implied_tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    created_at     TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    -- Same values as tags.origin, set when the edge is created.
    origin         TEXT    NOT NULL DEFAULT '',
    -- 1 = a PTR edge the latest refresh no longer carries.
    stale          INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (parent_tag_id, implied_tag_id)
);

CREATE TABLE IF NOT EXISTS global_tag_changes (
    tag_id   INTEGER PRIMARY KEY,
    name     TEXT NOT NULL,
    category TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS global_tag_removals (
    tag_id   INTEGER NOT NULL,
    kind     TEXT    NOT NULL,
    name     TEXT    NOT NULL,
    category TEXT    NOT NULL,
    PRIMARY KEY (tag_id, kind, name, category)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS global_tag_applying (
    id INTEGER PRIMARY KEY CHECK (id = 1)
);
CREATE TABLE IF NOT EXISTS global_tag_making (
    tag_id INTEGER PRIMARY KEY,
    merge  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tag_notes (
    tag_id INTEGER PRIMARY KEY REFERENCES tags(id) ON DELETE CASCADE,
    body   TEXT    NOT NULL DEFAULT '',
    -- One link per line; a leading '-' marks a dead one.
    links  TEXT    NOT NULL DEFAULT ''
);

-- No ON DELETE on original_image_id: deleting that image must first pick
-- a new original or dissolve the group.
CREATE TABLE IF NOT EXISTS dup_groups (
    id                INTEGER PRIMARY KEY,
    original_image_id INTEGER NOT NULL REFERENCES images(id),
    created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS dup_group_members (
    image_id   INTEGER PRIMARY KEY REFERENCES images(id)     ON DELETE CASCADE,
    group_id   INTEGER NOT NULL    REFERENCES dup_groups(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS alt_groups (
    id         INTEGER PRIMARY KEY,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE IF NOT EXISTS alt_group_members (
    image_id   INTEGER PRIMARY KEY REFERENCES images(id)     ON DELETE CASCADE,
    group_id   INTEGER NOT NULL    REFERENCES alt_groups(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- A strict chain: one parent and one child per image; a branch is a derivative.
CREATE TABLE IF NOT EXISTS version_edges (
    child_image_id  INTEGER PRIMARY KEY REFERENCES images(id) ON DELETE CASCADE,
    parent_image_id INTEGER NOT NULL UNIQUE REFERENCES images(id) ON DELETE CASCADE,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- Keyed on the pair: a composite derives from several sources.
CREATE TABLE IF NOT EXISTS derivative_edges (
    derivative_image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    source_image_id     INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    created_at          TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (derivative_image_id, source_image_id)
);

-- Canonicalised a < b.
CREATE TABLE IF NOT EXISTS not_related_pairs (
    a_image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    b_image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (a_image_id, b_image_id)
);

CREATE TABLE IF NOT EXISTS relation_session (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    order_mode TEXT NOT NULL DEFAULT 'smallest_distance_first',
    detector   TEXT NOT NULL DEFAULT 'both',
    started_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    paused_at  TEXT
);

-- find-pairs candidates, a < b; skipped_at sends a row to the back.
-- Bootstrap's triggers store collection_hidden (the pair shares a
-- non-opted-in collection) and max_rating_rank (the higher member rank).
CREATE TABLE IF NOT EXISTS potential_relation_pairs (
    a_image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    b_image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    distance   INTEGER NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    skipped_at TEXT,
    source     TEXT NOT NULL DEFAULT 'phash',
    score      REAL,
    collection_hidden INTEGER NOT NULL DEFAULT 0,
    max_rating_rank   INTEGER NOT NULL DEFAULT -1,
    PRIMARY KEY (a_image_id, b_image_id)
);

CREATE TABLE IF NOT EXISTS saved_searches (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    query      TEXT NOT NULL,
    sort       TEXT NOT NULL DEFAULT '',
    sort_order TEXT NOT NULL DEFAULT '',
    seed       TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- Canonicalised a < b. Two same-name tags the operator ruled are
-- different things, so the pair stops counting as a category conflict.
CREATE TABLE IF NOT EXISTS tag_distinct_pairs (
    a_tag_id   INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    b_tag_id   INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (a_tag_id, b_tag_id)
);

-- old_id (a pre-widening fold) -> new_id (the richer spelling that
-- superseded it); ambiguous = 1 when old_id has several candidates.
CREATE TABLE IF NOT EXISTS folded_tag_pairs (
    old_id      INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    new_id      INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    category_id INTEGER NOT NULL,
    ambiguous   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (old_id, new_id)
);

-- What happened to the gallery, read by plugins and API clients with a
-- cursor on seq. Bootstrap's triggers write a type while event_types_on
-- lists it, with event_context's row when the writing transaction set one.
CREATE TABLE IF NOT EXISTS events (
    seq      INTEGER PRIMARY KEY AUTOINCREMENT,
    at       INTEGER NOT NULL, -- unix seconds
    type     TEXT    NOT NULL,
    image_id INTEGER,
    source   TEXT,
    data     TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS event_types_on (
    type  TEXT    PRIMARY KEY,
    since INTEGER NOT NULL DEFAULT 0 -- logged past this seq without a break
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS event_context (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    source   TEXT,
    transfer TEXT,
    quiet    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) WITHOUT ROWID;

-- Another log answers another id, so a kept cursor is not read against it.
INSERT OR IGNORE INTO meta (key, value) VALUES ('event_log_id', lower(hex(randomblob(16))));

-- A value is a number or a text, never both.
CREATE TABLE IF NOT EXISTS image_plugin_data (
    image_id INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    plugin   TEXT    NOT NULL COLLATE NOCASE,
    key      TEXT    NOT NULL,
    num      REAL,
    text     TEXT    COLLATE NOCASE,
    PRIMARY KEY (image_id, plugin, key)
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_tags_name         ON tags(name);
CREATE INDEX IF NOT EXISTS idx_tags_category     ON tags(category_id);
CREATE INDEX IF NOT EXISTS idx_tags_usage        ON tags(usage_count DESC);
CREATE INDEX IF NOT EXISTS idx_tags_active_usage ON tags(usage_count DESC, name) WHERE is_alias = 0;
CREATE INDEX IF NOT EXISTS idx_tags_alias_canonical ON tags(canonical_tag_id, name) WHERE is_alias = 1;
-- Not a duplicate of the alias index: every tag delete's self-FK check seeks it.
CREATE INDEX IF NOT EXISTS idx_tags_canonical ON tags(canonical_tag_id) WHERE canonical_tag_id IS NOT NULL;
-- image_id makes tag seeks covering, and tag_id = ? AND image_id >= ? a range.
CREATE INDEX IF NOT EXISTS idx_image_tags_tag_image ON image_tags(tag_id, image_id);
CREATE INDEX IF NOT EXISTS idx_image_tags_image  ON image_tags(image_id);
CREATE INDEX IF NOT EXISTS idx_image_collections_name ON image_collections(name, image_id, position);
CREATE INDEX IF NOT EXISTS idx_tag_implications_implied ON tag_implications(implied_tag_id);
CREATE INDEX IF NOT EXISTS idx_image_tags_user_tag ON image_tags(tag_id) WHERE is_auto = 0;
CREATE INDEX IF NOT EXISTS idx_image_tags_auto_tagger ON image_tags(tagger_name)
    WHERE is_auto = 1 AND tagger_name IS NOT NULL AND tagger_name != '';
CREATE INDEX IF NOT EXISTS idx_images_ingested   ON images(ingested_at DESC);
CREATE INDEX IF NOT EXISTS idx_images_favorited  ON images(is_favorited);
CREATE INDEX IF NOT EXISTS idx_images_missing    ON images(is_missing);
CREATE INDEX IF NOT EXISTS idx_images_folder     ON images(folder_path);
CREATE INDEX IF NOT EXISTS idx_images_folder_visible ON images(folder_path) WHERE is_missing = 0;
CREATE INDEX IF NOT EXISTS idx_images_filesize_visible ON images(file_size DESC, id DESC) WHERE is_missing = 0;
CREATE INDEX IF NOT EXISTS idx_images_ingested_visible ON images(ingested_at DESC, id DESC) WHERE is_missing = 0;
-- Visible-only, so mime: and type: don't fall back on idx_images_missing.
CREATE INDEX IF NOT EXISTS idx_images_file_type_visible   ON images(file_type)   WHERE is_missing = 0;
CREATE INDEX IF NOT EXISTS idx_image_paths_image ON image_paths(image_id);
-- Aliases are a small slice of image_paths; alias walks seek here, not scan.
CREATE INDEX IF NOT EXISTS idx_image_paths_aliases ON image_paths(image_id) WHERE is_canonical = 0;
-- Every image delete's FK check seeks it, or scans dup_groups per row.
CREATE INDEX IF NOT EXISTS idx_dup_groups_original ON dup_groups(original_image_id);
CREATE INDEX IF NOT EXISTS idx_dup_group_members_group ON dup_group_members(group_id, image_id);
CREATE INDEX IF NOT EXISTS idx_alt_group_members_group ON alt_group_members(group_id, image_id);
CREATE INDEX IF NOT EXISTS idx_derivative_edges_source ON derivative_edges(source_image_id);
CREATE INDEX IF NOT EXISTS idx_not_related_b           ON not_related_pairs(b_image_id, a_image_id);
CREATE INDEX IF NOT EXISTS idx_tag_distinct_pairs_b    ON tag_distinct_pairs(b_tag_id, a_tag_id);
CREATE INDEX IF NOT EXISTS idx_potential_pairs_distance ON potential_relation_pairs(skipped_at, distance, a_image_id);
-- b-side seek for the resweep triggers; the a side rides the primary key.
CREATE INDEX IF NOT EXISTS idx_potential_pairs_b        ON potential_relation_pairs(b_image_id);
CREATE INDEX IF NOT EXISTS idx_image_plugin_data_key    ON image_plugin_data(plugin, key, num, text);

-- monbooru's own tables, indexes and seeds. Runs on every boot right after
-- the core's schema.sql, under the same rules.

INSERT OR IGNORE INTO tag_categories (name, color, is_builtin) VALUES
    ('general',   '#3d90e3', 1),
    ('character', '#00aa00', 1),
    ('artist',    '#cc0000', 1),
    ('copyright', '#aa00aa', 1),
    ('meta',      '#ffaa00', 1),
    ('rating',    '#996666', 1),
    ('medium',    '#7d4fbf', 1),
    ('person',    '#b85c9e', 1),
    ('year',      '#4a8fa8', 1),
    ('species',   '#ed5d1f', 1);

-- A library may hold these as custom categories from before they were built in.
UPDATE tag_categories SET is_builtin = 1 WHERE name IN ('medium', 'person', 'year', 'species');

-- Fixed: rating_rank and the tag service key on these four names.
INSERT OR IGNORE INTO tags (name, category_id) VALUES
    ('general',      (SELECT id FROM tag_categories WHERE name = 'rating')),
    ('sensitive',    (SELECT id FROM tag_categories WHERE name = 'rating')),
    ('questionable', (SELECT id FROM tag_categories WHERE name = 'rating')),
    ('explicit',     (SELECT id FROM tag_categories WHERE name = 'rating'));

-- images.source / url mirror each image's first origin.
CREATE TABLE IF NOT EXISTS image_sources (
    image_id   INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    site       TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    post_id    TEXT    NOT NULL DEFAULT '',
    url        TEXT    NOT NULL DEFAULT '',
    md5        TEXT    NOT NULL DEFAULT '', -- the source's last claimed md5, as sent; never a dedup key
    commentary TEXT    NOT NULL DEFAULT '', -- operator-editable, but a re-pull overwrites it
    commentary_translated TEXT NOT NULL DEFAULT '',
    original   TEXT    NOT NULL DEFAULT '', -- the post's declared upstream source(s), newline-joined
    similarity REAL    NOT NULL DEFAULT 0, -- 0-100 best lookup match score; 0 = exact or manual
    md5_match  TEXT    NOT NULL DEFAULT '', -- claim vs file: '' unknown, 'match' or 'differ'
    parent_url TEXT    NOT NULL DEFAULT '', -- the declared parent post, in url's canonical form
    upgrade_kept INTEGER NOT NULL DEFAULT 0, -- 1 = operator kept the local file; a new claimed md5 clears it
    post_width  INTEGER NOT NULL DEFAULT 0, -- post_*: as the post declares, 0 / '' if unpublished; never measured
    post_height INTEGER NOT NULL DEFAULT 0,
    post_size   INTEGER NOT NULL DEFAULT 0,
    post_ext    TEXT    NOT NULL DEFAULT '',
    fetched_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (image_id, site, post_id)
);

-- Danbooru-style notes: x/y/w/h in original-image pixels.
CREATE TABLE IF NOT EXISTS image_annotations (
    id         INTEGER PRIMARY KEY,
    image_id   INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    site       TEXT    NOT NULL DEFAULT '' COLLATE NOCASE,
    post_id    TEXT    NOT NULL DEFAULT '',
    x          INTEGER NOT NULL,
    y          INTEGER NOT NULL,
    w          INTEGER NOT NULL,
    h          INTEGER NOT NULL,
    body       TEXT    NOT NULL DEFAULT '',
    -- 1 = operator-drawn; source-keyed deletes and replaces must spare it.
    manual     INTEGER NOT NULL DEFAULT 0,
    fetched_at TEXT    NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_image_annotations_image ON image_annotations(image_id);

CREATE TABLE IF NOT EXISTS sd_metadata (
    image_id        INTEGER PRIMARY KEY REFERENCES images(id) ON DELETE CASCADE,
    prompt          TEXT,
    negative_prompt TEXT,
    model           TEXT,
    seed            INTEGER,
    sampler         TEXT,
    steps           INTEGER,
    cfg_scale       REAL,
    raw_params      TEXT,
    generation_hash TEXT
);

CREATE TABLE IF NOT EXISTS comfyui_metadata (
    image_id         INTEGER PRIMARY KEY REFERENCES images(id) ON DELETE CASCADE,
    prompt           TEXT,
    model_checkpoint TEXT,
    seed             INTEGER,
    sampler          TEXT,
    steps            INTEGER,
    cfg_scale        REAL,
    raw_workflow     TEXT,
    generation_hash  TEXT
);

-- Workflow search terms: node classes, titles and scalar inputs as name=value.
-- The FK targets comfyui_metadata so replacing that row clears its terms.
CREATE TABLE IF NOT EXISTS comfyui_terms (
    image_id INTEGER NOT NULL REFERENCES comfyui_metadata(image_id) ON DELETE CASCADE,
    term     TEXT    NOT NULL,
    PRIMARY KEY (image_id, term)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS manga_metadata (
    image_id         INTEGER PRIMARY KEY REFERENCES images(id) ON DELETE CASCADE,
    title            TEXT,
    series           TEXT,
    number           TEXT,
    volume           TEXT,
    count            INTEGER,
    summary          TEXT,
    notes            TEXT,
    year             INTEGER,
    month            INTEGER,
    day              INTEGER,
    writer           TEXT,
    penciller        TEXT,
    inker            TEXT,
    colorist         TEXT,
    letterer         TEXT,
    cover_artist     TEXT,
    editor           TEXT,
    publisher        TEXT,
    imprint          TEXT,
    genre            TEXT,
    web              TEXT,
    language_iso     TEXT,
    format           TEXT,
    manga            TEXT,
    age_rating       TEXT,
    community_rating REAL,
    xml_page_count   INTEGER,
    raw_xml          TEXT
);

-- Created at first enqueue. queued_at set = in flight (job_id:
-- monloader's id); attempts = consecutive misses; next_due_at NULL =
-- nothing scheduled; ptr_cursor = monloader's index position at the miss.
CREATE TABLE IF NOT EXISTS image_lookups (
    image_id    INTEGER NOT NULL REFERENCES images(id) ON DELETE CASCADE,
    backend     TEXT    NOT NULL,
    attempts    INTEGER NOT NULL DEFAULT 0,
    queued_at   TEXT,
    job_id      INTEGER,
    last_at     TEXT,
    last_result TEXT    NOT NULL DEFAULT '',
    next_due_at TEXT,
    ptr_cursor  INTEGER,
    PRIMARY KEY (image_id, backend)
);

CREATE INDEX IF NOT EXISTS idx_image_sources_site ON image_sources(site, image_id);
CREATE INDEX IF NOT EXISTS idx_image_sources_url ON image_sources(url) WHERE url != '';
CREATE INDEX IF NOT EXISTS idx_images_source_type ON images(source_type);
-- Visible-only, so ai: doesn't fall back on idx_images_missing.
CREATE INDEX IF NOT EXISTS idx_images_source_type_visible ON images(source_type) WHERE is_missing = 0;
CREATE INDEX IF NOT EXISTS idx_sd_metadata_genhash      ON sd_metadata(generation_hash)      WHERE generation_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_comfyui_metadata_genhash ON comfyui_metadata(generation_hash) WHERE generation_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_sd_metadata_seed         ON sd_metadata(seed)                 WHERE seed IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_comfyui_metadata_seed    ON comfyui_metadata(seed)            WHERE seed IS NOT NULL;
-- NOCASE so a lowercase comfyui: query seeks the stored CamelCase term.
CREATE INDEX IF NOT EXISTS idx_comfyui_terms_term ON comfyui_terms(term COLLATE NOCASE, image_id);
CREATE INDEX IF NOT EXISTS idx_image_lookups_due        ON image_lookups(backend, next_due_at);
-- Keeps the reconcile sweep proportional to in-flight rows, not the table.
CREATE INDEX IF NOT EXISTS idx_image_lookups_inflight   ON image_lookups(queued_at) WHERE queued_at IS NOT NULL;

-----------------------------------------------
-- THIS FILE IS FOR REFERENCE PURPOSES ONLY. --
-- GENERATED FROM `./base-schema.sql`        --
-- AND RUNNING db.Bootstrap                  --
-----------------------------------------------
   CREATE TABLE alt_group_members (
          image_id INTEGER PRIMARY KEY REFERENCES images (id) ON DELETE CASCADE,
          group_id INTEGER NOT NULL REFERENCES alt_groups (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

   CREATE TABLE alt_groups (
          id INTEGER PRIMARY KEY,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

   CREATE TABLE collection_counts (
          name TEXT PRIMARY KEY COLLATE nocase,
          visible_count INTEGER NOT NULL DEFAULT 0
          );

   CREATE TABLE collection_find_relations (name TEXT PRIMARY KEY COLLATE nocase);

   CREATE TABLE comfyui_metadata (
          image_id INTEGER PRIMARY KEY REFERENCES images (id) ON DELETE CASCADE,
          prompt TEXT,
          model_checkpoint TEXT,
          seed INTEGER,
          sampler TEXT,
          steps INTEGER,
          cfg_scale REAL,
          raw_workflow TEXT,
          generation_hash TEXT,
          terms_version INTEGER NOT NULL DEFAULT 0
          );

   CREATE TABLE comfyui_terms (
          image_id INTEGER NOT NULL REFERENCES comfyui_metadata (image_id) ON DELETE CASCADE,
          term TEXT NOT NULL,
          PRIMARY KEY (image_id, term)
          ) WITHOUT rowid;

   CREATE TABLE derivative_edges (
          derivative_image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          source_image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          PRIMARY KEY (derivative_image_id, source_image_id)
          );

   CREATE TABLE dup_group_members (
          image_id INTEGER PRIMARY KEY REFERENCES images (id) ON DELETE CASCADE,
          group_id INTEGER NOT NULL REFERENCES dup_groups (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

   CREATE TABLE dup_groups (
          id INTEGER PRIMARY KEY,
          original_image_id INTEGER NOT NULL REFERENCES images (id),
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

   CREATE TABLE folded_tag_pairs (
          old_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          new_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          category_id INTEGER NOT NULL,
          ambiguous INTEGER NOT NULL DEFAULT 0,
          PRIMARY KEY (old_id, new_id)
          );

   CREATE TABLE global_tag_applying (id INTEGER PRIMARY KEY CHECK (id = 1));

   CREATE TABLE global_tag_changes (
          tag_id INTEGER PRIMARY KEY,
          name TEXT NOT NULL,
          category TEXT NOT NULL
          );

   CREATE TABLE global_tag_making (
          tag_id INTEGER PRIMARY KEY,
          merge INTEGER NOT NULL
          );

   CREATE TABLE global_tag_removals (
          tag_id INTEGER NOT NULL,
          kind TEXT NOT NULL,
          name TEXT NOT NULL,
          category TEXT NOT NULL,
          PRIMARY KEY (tag_id, kind, name, category)
          ) WITHOUT rowid;

   CREATE TABLE image_annotations (
          id INTEGER PRIMARY KEY,
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          site TEXT NOT NULL DEFAULT '' COLLATE nocase,
          post_id TEXT NOT NULL DEFAULT '',
          x INTEGER NOT NULL,
          y INTEGER NOT NULL,
          w INTEGER NOT NULL,
          h INTEGER NOT NULL,
          body TEXT NOT NULL DEFAULT '',
          -- 1 = operator-drawn; source-keyed deletes and replaces must spare it.
          manual INTEGER NOT NULL DEFAULT 0,
          fetched_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

   CREATE TABLE image_collections (
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          name TEXT NOT NULL COLLATE nocase,
          position INTEGER,
          PRIMARY KEY (image_id, name)
          );

   CREATE TABLE image_lookups (
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          backend TEXT NOT NULL,
          attempts INTEGER NOT NULL DEFAULT 0,
          queued_at TEXT,
          job_id INTEGER,
          last_at TEXT,
          last_result TEXT NOT NULL DEFAULT '',
          next_due_at TEXT,
          ptr_cursor INTEGER,
          PRIMARY KEY (image_id, backend)
          );

   CREATE TABLE image_paths (
          id INTEGER PRIMARY KEY,
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          path TEXT NOT NULL UNIQUE,
          is_canonical INTEGER NOT NULL DEFAULT 0,
          -- Unix seconds and full Unix nanoseconds; 0 = not recorded.
          mtime_unix INTEGER NOT NULL DEFAULT 0,
          mtime_nsec INTEGER NOT NULL DEFAULT 0,
          basename_lower TEXT GENERATED ALWAYS AS (LOWER(basename (path))) VIRTUAL
          );

   CREATE TABLE image_source_urls (
          KEY TEXT NOT NULL COLLATE nocase,
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          PRIMARY KEY (KEY, image_id)
          ) WITHOUT rowid;

   CREATE TABLE image_sources (
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          site TEXT NOT NULL DEFAULT '' COLLATE nocase,
          post_id TEXT NOT NULL DEFAULT '',
          url TEXT NOT NULL DEFAULT '',
          md5 TEXT NOT NULL DEFAULT '', -- the source's last claimed md5, as sent; never a dedup key
          commentary TEXT NOT NULL DEFAULT '', -- operator-editable, but a re-pull overwrites it
          commentary_translated TEXT NOT NULL DEFAULT '',
          original TEXT NOT NULL DEFAULT '', -- the post's declared upstream source(s), newline-joined
          similarity REAL NOT NULL DEFAULT 0, -- 0-100 best lookup match score; 0 = exact or manual
          md5_match TEXT NOT NULL DEFAULT '', -- claim vs file: '' unknown, 'match' or 'differ'
          parent_url TEXT NOT NULL DEFAULT '', -- the declared parent post, in url's canonical form
          upgrade_kept INTEGER NOT NULL DEFAULT 0, -- 1 = operator kept the local file; a new claimed md5 clears it
          post_width INTEGER NOT NULL DEFAULT 0, -- post_*: as the post declares, 0 / '' if unpublished; never measured
          post_height INTEGER NOT NULL DEFAULT 0,
          post_size INTEGER NOT NULL DEFAULT 0,
          post_ext TEXT NOT NULL DEFAULT '',
          fetched_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          PRIMARY KEY (image_id, site, post_id)
          );

   CREATE TABLE image_tag_sources (
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          tag_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          source TEXT NOT NULL,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          PRIMARY KEY (image_id, tag_id, source)
          );

   CREATE TABLE image_tagger_runs (
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          tagger_name TEXT NOT NULL,
          tagged_at TEXT NOT NULL,
          PRIMARY KEY (image_id, tagger_name)
          ) WITHOUT rowid;

   CREATE TABLE image_tags (
          image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          tag_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          is_auto INTEGER NOT NULL DEFAULT 0,
          is_implied INTEGER NOT NULL DEFAULT 0,
          confidence REAL,
          tagger_name TEXT,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          -- 1 = the attributed source's latest fetch no longer carried this tag.
          stale INTEGER NOT NULL DEFAULT 0,
          PRIMARY KEY (image_id, tag_id)
          );

   CREATE TABLE images (
          id INTEGER PRIMARY KEY,
          sha256 TEXT NOT NULL UNIQUE,
          -- '' until computed. Never a dedup key, never copied from a source's claim.
          md5 TEXT NOT NULL DEFAULT '',
          canonical_path TEXT NOT NULL,
          folder_path TEXT NOT NULL DEFAULT '',
          file_type TEXT NOT NULL,
          width INTEGER,
          height INTEGER,
          file_size INTEGER NOT NULL,
          is_missing INTEGER NOT NULL DEFAULT 0,
          is_favorited INTEGER NOT NULL DEFAULT 0,
          -- 1 = in the inbox awaiting triage, 0 = archived.
          is_inbox INTEGER NOT NULL DEFAULT 1,
          auto_tagged_at TEXT,
          source_type TEXT NOT NULL DEFAULT 'none',
          origin TEXT NOT NULL DEFAULT 'ingest',
          source TEXT NOT NULL DEFAULT '',
          url TEXT NOT NULL DEFAULT '',
          note TEXT NOT NULL DEFAULT '',
          -- Operator-set URL of the artist's first post (not image_sources.original).
          original_source TEXT NOT NULL DEFAULT '',
          -- NULL = unknown (not a video, or not probed), never read as zero.
          duration_seconds REAL,
          -- Mirror-canonical DCT pHash; NULL = not yet computed or nothing to hash.
          phash INTEGER,
          ingested_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          -- UnixNano token shared by one web-UI upload's rows; NULL otherwise.
          upload_batch INTEGER,
          page_count INTEGER,
          last_read_page INTEGER,
          basename_lower TEXT GENERATED ALWAYS AS (LOWER(basename (canonical_path))) VIRTUAL,
          series TEXT NOT NULL DEFAULT '',
          series_order INTEGER,
          scheduled_lookup INTEGER NOT NULL DEFAULT 1,
          scheduled_lookup_ptr INTEGER NOT NULL DEFAULT 1,
          tag_count INTEGER NOT NULL DEFAULT 0,
          rating_rank INTEGER NOT NULL DEFAULT -1
          );

   CREATE TABLE manga_metadata (
          image_id INTEGER PRIMARY KEY REFERENCES images (id) ON DELETE CASCADE,
          title TEXT,
          series TEXT,
          number TEXT,
          volume TEXT,
          COUNT INTEGER,
          summary TEXT,
          notes TEXT,
          year INTEGER,
          month INTEGER,
          day INTEGER,
          writer TEXT,
          penciller TEXT,
          inker TEXT,
          colorist TEXT,
          letterer TEXT,
          cover_artist TEXT,
          editor TEXT,
          publisher TEXT,
          imprint TEXT,
          genre TEXT,
          web TEXT,
          language_iso TEXT,
          FORMAT TEXT,
          manga TEXT,
          age_rating TEXT,
          community_rating REAL,
          xml_page_count INTEGER,
          raw_xml TEXT
          );

   CREATE TABLE not_related_pairs (
          a_image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          b_image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          PRIMARY KEY (a_image_id, b_image_id)
          );

   CREATE TABLE potential_relation_pairs (
          a_image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          b_image_id INTEGER NOT NULL REFERENCES images (id) ON DELETE CASCADE,
          distance INTEGER NOT NULL,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          skipped_at TEXT,
          source TEXT NOT NULL DEFAULT 'phash',
          score REAL,
          collection_hidden INTEGER NOT NULL DEFAULT 0,
          max_rating_rank INTEGER NOT NULL DEFAULT -1,
          PRIMARY KEY (a_image_id, b_image_id)
          );

   CREATE TABLE relation_session (
          id INTEGER PRIMARY KEY CHECK (id = 1),
          order_mode TEXT NOT NULL DEFAULT 'smallest_distance_first',
          detector TEXT NOT NULL DEFAULT 'both',
          started_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          paused_at TEXT
          );

   CREATE TABLE saved_searches (
          id INTEGER PRIMARY KEY,
          name TEXT NOT NULL UNIQUE,
          QUERY TEXT NOT NULL,
          sort TEXT NOT NULL DEFAULT '',
          sort_order TEXT NOT NULL DEFAULT '',
          seed TEXT NOT NULL DEFAULT '',
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

   CREATE TABLE sd_metadata (
          image_id INTEGER PRIMARY KEY REFERENCES images (id) ON DELETE CASCADE,
          prompt TEXT,
          negative_prompt TEXT,
          model TEXT,
          seed INTEGER,
          sampler TEXT,
          steps INTEGER,
          cfg_scale REAL,
          raw_params TEXT,
          generation_hash TEXT
          );

   CREATE TABLE tag_categories (
          id INTEGER PRIMARY KEY,
          name TEXT NOT NULL UNIQUE,
          color TEXT NOT NULL DEFAULT '#888888',
          is_builtin INTEGER NOT NULL DEFAULT 0,
          position INTEGER NOT NULL DEFAULT 0
          );

   INSERT INTO tag_categories ("id", "name", "color", "is_builtin", "position")
   VALUES (1, 'general', '#3d90e3', 1, 9),
          (2, 'character', '#00aa00', 1, 7),
          (3, 'artist', '#cc0000', 1, 5),
          (4, 'copyright', '#aa00aa', 1, 6),
          (5, 'meta', '#ffaa00', 1, 2),
          (6, 'rating', '#996666', 1, 0),
          (7, 'medium', '#7d4fbf', 1, 3),
          (8, 'person', '#b85c9e', 1, 4),
          (9, 'year', '#4a8fa8', 1, 1),
          (10, 'species', '#ed5d1f', 1, 8);

   CREATE TABLE tag_distinct_pairs (
          a_tag_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          b_tag_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          PRIMARY KEY (a_tag_id, b_tag_id)
          );

   CREATE TABLE tag_implications (
          parent_tag_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          implied_tag_id INTEGER NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          -- Same values as tags.origin, set when the edge is created.
          origin TEXT NOT NULL DEFAULT '',
          -- 1 = a PTR edge the latest refresh no longer carries.
          stale INTEGER NOT NULL DEFAULT 0,
          PRIMARY KEY (parent_tag_id, implied_tag_id)
          );

   CREATE TABLE tag_notes (
          tag_id INTEGER PRIMARY KEY REFERENCES tags (id) ON DELETE CASCADE,
          body TEXT NOT NULL DEFAULT '',
          -- One link per line; a leading '-' marks a dead one.
          links TEXT NOT NULL DEFAULT ''
          );

   CREATE TABLE tags (
          id INTEGER PRIMARY KEY,
          name TEXT NOT NULL,
          category_id INTEGER NOT NULL REFERENCES tag_categories (id),
          usage_count INTEGER NOT NULL DEFAULT 0,
          is_alias INTEGER NOT NULL DEFAULT 0,
          canonical_tag_id INTEGER REFERENCES tags (id),
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now')),
          -- 'user', a booru site, 'ptr', a tagger or an import; set once at insert.
          origin TEXT NOT NULL DEFAULT '',
          -- NULL = never applied to an image.
          last_used_at TEXT,
          -- 1 = PTR alias the latest refresh dropped; kept until the operator acts.
          stale INTEGER NOT NULL DEFAULT 0,
          -- 1 = a name mapped to nothing: every add path drops it.
          rejected INTEGER NOT NULL DEFAULT 0,
          rejected_drops INTEGER NOT NULL DEFAULT 0,
          is_global INTEGER NOT NULL DEFAULT 0,
          UNIQUE (name, category_id)
          );

   INSERT INTO tags (
          "id",
          "name",
          "category_id",
          "usage_count",
          "is_alias",
          "canonical_tag_id",
          "created_at",
          "origin",
          "last_used_at",
          "stale",
          "rejected",
          "rejected_drops",
          "is_global"
          )
   VALUES (
          1,
          'general',
          6,
          0,
          0,
          NULL,
          '2026-12-07T02:18:22Z',
          '',
          NULL,
          0,
          0,
          0,
          0
          ),
          (
          2,
          'sensitive',
          6,
          0,
          0,
          NULL,
          '2026-12-07T02:18:22Z',
          '',
          NULL,
          0,
          0,
          0,
          0
          ),
          (
          3,
          'questionable',
          6,
          0,
          0,
          NULL,
          '2026-12-07T02:18:22Z',
          '',
          NULL,
          0,
          0,
          0,
          0
          ),
          (
          4,
          'explicit',
          6,
          0,
          0,
          NULL,
          '2026-12-07T02:18:22Z',
          '',
          NULL,
          0,
          0,
          0,
          0
          );

   CREATE TABLE tags_version (
          id INTEGER PRIMARY KEY CHECK (id = 1),
          n INTEGER NOT NULL
          );

   INSERT INTO tags_version ("id", "n")
   VALUES (1, 0);

   CREATE TABLE version_edges (
          child_image_id INTEGER PRIMARY KEY REFERENCES images (id) ON DELETE CASCADE,
          parent_image_id INTEGER NOT NULL UNIQUE REFERENCES images (id) ON DELETE CASCADE,
          created_at TEXT NOT NULL DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%SZ', 'now'))
          );

CREATE TRIGGER trg_collection_find_relations_pairs_ad AFTER DELETE ON collection_find_relations BEGIN
   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE a_image_id IN (
             SELECT image_id
               FROM image_collections
              WHERE name = old.name
          );

   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE b_image_id IN (
             SELECT image_id
               FROM image_collections
              WHERE name = old.name
          );

END;

CREATE TRIGGER trg_collection_find_relations_pairs_ai AFTER INSERT ON collection_find_relations BEGIN
   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE a_image_id IN (
             SELECT image_id
               FROM image_collections
              WHERE name = new.name
          );

   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE b_image_id IN (
             SELECT image_id
               FROM image_collections
              WHERE name = new.name
          );

END;

CREATE TRIGGER trg_image_basename_alias_fts_ad AFTER DELETE ON image_paths BEGIN
   DELETE FROM image_basename_alias_fts
    WHERE rowid = old.id;

END;

CREATE TRIGGER trg_image_basename_alias_fts_ai AFTER INSERT ON image_paths WHEN new.is_canonical = 0
      AND new.basename_lower != '' BEGIN
             INSERT OR REPLACE INTO image_basename_alias_fts (rowid, basename, image_id)
             VALUES (new.id, new.basename_lower, new.image_id);

END;

CREATE TRIGGER trg_image_basename_alias_fts_au AFTER
   UPDATE OF path,
is_canonical ON image_paths BEGIN
   DELETE FROM image_basename_alias_fts
    WHERE rowid = old.id;

   INSERT INTO image_basename_alias_fts (rowid, basename, image_id)
   SELECT new.id,
          new.basename_lower,
          new.image_id
    WHERE new.is_canonical = 0
      AND new.basename_lower != '';

END;

CREATE TRIGGER trg_image_basename_canonical_fts_ad AFTER DELETE ON images BEGIN
   DELETE FROM image_basename_canonical_fts
    WHERE rowid = old.id;

END;

CREATE TRIGGER trg_image_basename_canonical_fts_ai AFTER INSERT ON images WHEN new.basename_lower != '' BEGIN
   INSERT OR REPLACE INTO image_basename_canonical_fts (rowid, basename)
   VALUES (new.id, new.basename_lower);

END;

CREATE TRIGGER trg_image_basename_canonical_fts_au AFTER
   UPDATE OF canonical_path ON images BEGIN
   DELETE FROM image_basename_canonical_fts
    WHERE rowid = old.id;

   INSERT INTO image_basename_canonical_fts (rowid, basename)
   SELECT new.id,
          new.basename_lower
    WHERE new.basename_lower != '';

END;

CREATE TRIGGER trg_image_collections_count_ad AFTER DELETE ON image_collections WHEN EXISTS (
   SELECT 1
     FROM images i
    WHERE i.id = old.image_id
      AND i.is_missing = 0
) BEGIN
   UPDATE collection_counts
      SET visible_count = MAX(0, visible_count - 1)
    WHERE name = old.name;

END;

CREATE TRIGGER trg_image_collections_count_ai AFTER INSERT ON image_collections WHEN EXISTS (
   SELECT 1
     FROM images i
    WHERE i.id = new.image_id
      AND i.is_missing = 0
) BEGIN
   INSERT INTO collection_counts (name, visible_count)
   VALUES (new.name, 1)
       ON CONFLICT (name) DO
   UPDATE
      SET visible_count = visible_count + 1;

END;

CREATE TRIGGER trg_image_collections_count_au AFTER
   UPDATE OF name ON image_collections WHEN EXISTS (
   SELECT 1
     FROM images i
    WHERE i.id = new.image_id
      AND i.is_missing = 0
) BEGIN
   UPDATE collection_counts
      SET visible_count = MAX(0, visible_count - 1)
    WHERE name = old.name;

   INSERT INTO collection_counts (name, visible_count)
   VALUES (new.name, 1)
       ON CONFLICT (name) DO
   UPDATE
      SET visible_count = visible_count + 1;

END;

CREATE TRIGGER trg_image_collections_pairs_ad AFTER DELETE ON image_collections BEGIN
   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE a_image_id = old.image_id;

   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE b_image_id = old.image_id;

END;

CREATE TRIGGER trg_image_collections_pairs_ai AFTER INSERT ON image_collections BEGIN
   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE a_image_id = new.image_id;

   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE b_image_id = new.image_id;

END;

CREATE TRIGGER trg_image_collections_pairs_au AFTER
   UPDATE OF name ON image_collections BEGIN
   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE a_image_id = new.image_id;

   UPDATE potential_relation_pairs
      SET collection_hidden = EXISTS (
             SELECT 1
               FROM image_collections ca
               JOIN image_collections cb ON cb.name = ca.name
                AND cb.image_id = b_image_id
              WHERE ca.image_id = a_image_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM collection_find_relations f
                        WHERE f.name = ca.name
                    )
          )
    WHERE b_image_id = new.image_id;

END;

CREATE TRIGGER trg_image_sources_urls_ad AFTER DELETE ON image_sources BEGIN
   DELETE FROM image_source_urls
    WHERE image_id = old.image_id;

   INSERT OR IGNORE INTO image_source_urls (image_id, KEY)
   SELECT image_id,
          CASE
                    WHEN u LIKE 'https://www.%' THEN SUBSTR(u, 13)
                    WHEN u LIKE 'http://www.%' THEN SUBSTR(u, 12)
                    WHEN u LIKE 'https://%' THEN SUBSTR(u, 9)
                    ELSE SUBSTR(u, 8)
          END AS KEY
     FROM (
             SELECT s.image_id,
                    TRIM(j.value, ' ' || CHAR(9, 13)) AS u
               FROM (
                       SELECT image_id,
                              url,
                              original
                         FROM image_sources
                        WHERE image_id = old.image_id
                    ) s,
                    JSON_EACH(
                    '[' || REPLACE(
                    JSON_QUOTE(
                    REPLACE(
                    s.url || CHAR(10) || s.original,
                    CHAR(10),
                    CHAR(57344)
                    )
                    ),
                    CHAR(57344),
                    '","'
                    ) || ']'
                    ) j
          )
    WHERE (
          u LIKE 'http://%'
       OR u LIKE 'https://%'
          )
      AND KEY != ''
 GROUP BY image_id,
          KEY COLLATE nocase;

END;

CREATE TRIGGER trg_image_sources_urls_ai AFTER INSERT ON image_sources BEGIN
   INSERT OR IGNORE INTO image_source_urls (image_id, KEY)
   SELECT image_id,
          CASE
                    WHEN u LIKE 'https://www.%' THEN SUBSTR(u, 13)
                    WHEN u LIKE 'http://www.%' THEN SUBSTR(u, 12)
                    WHEN u LIKE 'https://%' THEN SUBSTR(u, 9)
                    ELSE SUBSTR(u, 8)
          END AS KEY
     FROM (
             SELECT s.image_id,
                    TRIM(j.value, ' ' || CHAR(9, 13)) AS u
               FROM (
                       SELECT new.image_id AS image_id,
                              new.url AS url,
                              new.original AS original
                    ) s,
                    JSON_EACH(
                    '[' || REPLACE(
                    JSON_QUOTE(
                    REPLACE(
                    s.url || CHAR(10) || s.original,
                    CHAR(10),
                    CHAR(57344)
                    )
                    ),
                    CHAR(57344),
                    '","'
                    ) || ']'
                    ) j
          )
    WHERE (
          u LIKE 'http://%'
       OR u LIKE 'https://%'
          )
      AND KEY != ''
 GROUP BY image_id,
          KEY COLLATE nocase;

END;

CREATE TRIGGER trg_image_sources_urls_au AFTER
   UPDATE OF url,
original ON image_sources WHEN new.url IS NOT old.url
       OR new.original IS NOT old.original BEGIN
             DELETE FROM image_source_urls
              WHERE image_id = old.image_id;

   INSERT OR IGNORE INTO image_source_urls (image_id, KEY)
   SELECT image_id,
          CASE
                    WHEN u LIKE 'https://www.%' THEN SUBSTR(u, 13)
                    WHEN u LIKE 'http://www.%' THEN SUBSTR(u, 12)
                    WHEN u LIKE 'https://%' THEN SUBSTR(u, 9)
                    ELSE SUBSTR(u, 8)
          END AS KEY
     FROM (
             SELECT s.image_id,
                    TRIM(j.value, ' ' || CHAR(9, 13)) AS u
               FROM (
                       SELECT image_id,
                              url,
                              original
                         FROM image_sources
                        WHERE image_id = old.image_id
                    ) s,
                    JSON_EACH(
                    '[' || REPLACE(
                    JSON_QUOTE(
                    REPLACE(
                    s.url || CHAR(10) || s.original,
                    CHAR(10),
                    CHAR(57344)
                    )
                    ),
                    CHAR(57344),
                    '","'
                    ) || ']'
                    ) j
          )
    WHERE (
          u LIKE 'http://%'
       OR u LIKE 'https://%'
          )
      AND KEY != ''
 GROUP BY image_id,
          KEY COLLATE nocase;

END;

CREATE TRIGGER trg_image_sources_verdict_ai AFTER INSERT ON image_sources WHEN new.md5 != ''
      AND (
             SELECT md5
               FROM images
              WHERE id = new.image_id
          ) != '' BEGIN
             UPDATE image_sources
                SET md5_match = CASE
                              WHEN LOWER(new.md5) = (
                                 SELECT md5
                                   FROM images
                                  WHERE id = new.image_id
                              ) THEN 'match'
                              ELSE 'differ'
                    END
              WHERE image_id = new.image_id
                AND site = new.site
                AND post_id = new.post_id;

END;

CREATE TRIGGER trg_image_sources_verdict_au AFTER
   UPDATE OF md5 ON image_sources WHEN new.md5 != '' BEGIN
   UPDATE image_sources
      SET upgrade_kept = 0
    WHERE image_id = new.image_id
      AND site = new.site
      AND post_id = new.post_id
      AND LOWER(new.md5) != LOWER(old.md5);

   UPDATE image_sources
      SET md5_match = CASE
                    WHEN LOWER(new.md5) = (
                       SELECT md5
                         FROM images
                        WHERE id = new.image_id
                    ) THEN 'match'
                    ELSE 'differ'
          END
    WHERE image_id = new.image_id
      AND site = new.site
      AND post_id = new.post_id
      AND (
             SELECT md5
               FROM images
              WHERE id = new.image_id
          ) != '';

END;

CREATE TRIGGER trg_image_tags_count_ad AFTER DELETE ON image_tags BEGIN
   UPDATE images
      SET tag_count = MAX(0, tag_count - 1)
    WHERE id = old.image_id;

END;

CREATE TRIGGER trg_image_tags_count_ai AFTER INSERT ON image_tags BEGIN
   UPDATE images
      SET tag_count = tag_count + 1
    WHERE id = new.image_id;

END;

CREATE TRIGGER trg_image_tags_rating_rank_ad AFTER DELETE ON image_tags WHEN old.tag_id IN (
   SELECT t.id
     FROM tags t
     JOIN tag_categories tc ON tc.id = t.category_id
    WHERE tc.name = 'rating'
) BEGIN
   UPDATE images
      SET rating_rank = COALESCE(
          (
             SELECT MAX(
                    CASE t.name
                              WHEN 'general' THEN 0
                              WHEN 'sensitive' THEN 1
                              WHEN 'questionable' THEN 2
                              WHEN 'explicit' THEN 3
                              ELSE -1
                    END
                    )
               FROM image_tags it
               JOIN tags t ON t.id = it.tag_id
               JOIN tag_categories tc ON tc.id = t.category_id
              WHERE it.image_id = old.image_id
                AND tc.name = 'rating'
          ),
          -1
          )
    WHERE id = old.image_id;

END;

CREATE TRIGGER trg_image_tags_rating_rank_ai AFTER INSERT ON image_tags WHEN new.tag_id IN (
   SELECT t.id
     FROM tags t
     JOIN tag_categories tc ON tc.id = t.category_id
    WHERE tc.name = 'rating'
) BEGIN
   UPDATE images
      SET rating_rank = COALESCE(
          (
             SELECT MAX(
                    CASE t.name
                              WHEN 'general' THEN 0
                              WHEN 'sensitive' THEN 1
                              WHEN 'questionable' THEN 2
                              WHEN 'explicit' THEN 3
                              ELSE -1
                    END
                    )
               FROM image_tags it
               JOIN tags t ON t.id = it.tag_id
               JOIN tag_categories tc ON tc.id = t.category_id
              WHERE it.image_id = new.image_id
                AND tc.name = 'rating'
          ),
          -1
          )
    WHERE id = new.image_id;

END;

CREATE TRIGGER trg_image_tags_sources_ad AFTER DELETE ON image_tags BEGIN
   DELETE FROM image_tag_sources
    WHERE image_id = old.image_id
      AND tag_id = old.tag_id;

END;

CREATE TRIGGER trg_images_collection_count_bd BEFORE DELETE ON images WHEN old.is_missing = 0 BEGIN
   UPDATE collection_counts
      SET visible_count = MAX(0, visible_count - 1)
    WHERE name IN (
             SELECT name
               FROM image_collections
              WHERE image_id = old.id
          );

END;

CREATE TRIGGER trg_images_collection_count_hide AFTER
   UPDATE OF is_missing ON images WHEN old.is_missing = 0
      AND new.is_missing != 0 BEGIN
             UPDATE collection_counts
                SET visible_count = MAX(0, visible_count - 1)
              WHERE name IN (
                       SELECT name
                         FROM image_collections
                        WHERE image_id = new.id
                    );

END;

CREATE TRIGGER trg_images_collection_count_show AFTER
   UPDATE OF is_missing ON images WHEN old.is_missing != 0
      AND new.is_missing = 0 BEGIN
             UPDATE collection_counts
                SET visible_count = visible_count + 1
              WHERE name IN (
                       SELECT name
                         FROM image_collections
                        WHERE image_id = new.id
                    );

END;

CREATE TRIGGER trg_images_pairs_rank_au AFTER
   UPDATE OF rating_rank ON images BEGIN
   UPDATE potential_relation_pairs
      SET max_rating_rank = MAX(
          new.rating_rank,
          (
             SELECT rating_rank
               FROM images
              WHERE id = b_image_id
          )
          )
    WHERE a_image_id = new.id;

   UPDATE potential_relation_pairs
      SET max_rating_rank = MAX(
          new.rating_rank,
          (
             SELECT rating_rank
               FROM images
              WHERE id = a_image_id
          )
          )
    WHERE b_image_id = new.id;

END;

CREATE TRIGGER trg_images_verdict_au AFTER
   UPDATE OF md5 ON images WHEN new.md5 != ''
      AND new.md5 IS NOT old.md5 BEGIN
             UPDATE image_sources
                SET md5_match = CASE
                              WHEN LOWER(md5) = new.md5 THEN 'match'
                              ELSE 'differ'
                    END
              WHERE image_id = new.id
                AND md5 != '';

END;

CREATE TRIGGER trg_potential_pairs_hidden_ai AFTER INSERT ON potential_relation_pairs WHEN EXISTS (
   SELECT 1
     FROM image_collections ca
     JOIN image_collections cb ON cb.name = ca.name
      AND cb.image_id = new.b_image_id
    WHERE ca.image_id = new.a_image_id
      AND NOT EXISTS (
             SELECT 1
               FROM collection_find_relations f
              WHERE f.name = ca.name
          )
) BEGIN
   UPDATE potential_relation_pairs
      SET collection_hidden = 1
    WHERE a_image_id = new.a_image_id
      AND b_image_id = new.b_image_id;

END;

CREATE TRIGGER trg_potential_pairs_rank_ai AFTER INSERT ON potential_relation_pairs BEGIN
   UPDATE potential_relation_pairs
      SET max_rating_rank = MAX(
          (
             SELECT rating_rank
               FROM images
              WHERE id = new.a_image_id
          ),
          (
             SELECT rating_rank
               FROM images
              WHERE id = new.b_image_id
          )
          )
    WHERE a_image_id = new.a_image_id
      AND b_image_id = new.b_image_id;

END;

CREATE TRIGGER trg_tag_categories_global_au AFTER
   UPDATE OF name ON tag_categories WHEN new.name != old.name BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          old.name
     FROM tags t
    WHERE t.category_id = new.id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT DISTINCT t.id,
          t.name,
          c.name
     FROM tags a
     JOIN tags t ON t.id = a.canonical_tag_id
     JOIN tag_categories c ON c.id = t.category_id
    WHERE a.category_id = new.id
      AND a.is_alias = 1
      AND t.category_id != new.id
      AND t.is_global = 1
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

   INSERT INTO global_tag_removals (tag_id, kind, name, category)
   SELECT t.id,
          'alias',
          a.name,
          old.name
     FROM tags a
     JOIN tags t ON t.id = a.canonical_tag_id
    WHERE a.category_id = new.id
      AND a.is_alias = 1
      AND t.category_id != new.id
      AND t.is_global = 1
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_removals r
              WHERE r.tag_id = t.id
                AND r.kind = 'alias'
                AND r.name = a.name
                AND r.category = old.name
          );

END;

CREATE TRIGGER trg_tag_implications_global_ad AFTER DELETE ON tag_implications BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = old.parent_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

   INSERT INTO global_tag_removals (tag_id, kind, name, category)
   SELECT p.id,
          'implies',
          v.name,
          c.name
     FROM tags p,
          tags v
     JOIN tag_categories c ON c.id = v.category_id
    WHERE p.id = old.parent_tag_id
      AND p.is_global = 1
      AND v.id = old.implied_tag_id
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_removals r
              WHERE r.tag_id = p.id
                AND r.kind = 'implies'
                AND r.name = v.name
                AND r.category = c.name
          );

END;

CREATE TRIGGER trg_tag_implications_global_ai AFTER INSERT ON tag_implications BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = new.parent_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

END;

CREATE TRIGGER trg_tag_implications_global_au AFTER
   UPDATE OF parent_tag_id,
implied_tag_id ON tag_implications BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = old.parent_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = new.parent_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

   INSERT INTO global_tag_removals (tag_id, kind, name, category)
   SELECT p.id,
          'implies',
          v.name,
          c.name
     FROM tags p,
          tags v
     JOIN tag_categories c ON c.id = v.category_id
    WHERE p.id = old.parent_tag_id
      AND p.is_global = 1
      AND v.id = old.implied_tag_id
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_removals r
              WHERE r.tag_id = p.id
                AND r.kind = 'implies'
                AND r.name = v.name
                AND r.category = c.name
          );

END;

CREATE TRIGGER trg_tag_notes_global_ad AFTER DELETE ON tag_notes BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = old.tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

END;

CREATE TRIGGER trg_tag_notes_global_ai AFTER INSERT ON tag_notes BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = new.tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

END;

CREATE TRIGGER trg_tag_notes_global_au AFTER
   UPDATE OF body,
links ON tag_notes BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = new.tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

END;

CREATE TRIGGER trg_tags_global_alias_ad AFTER DELETE ON tags WHEN old.is_alias = 1 BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = old.canonical_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

   INSERT INTO global_tag_removals (tag_id, kind, name, category)
   SELECT t.id,
          'alias',
          old.name,
          c.name
     FROM tags t,
          tag_categories c
    WHERE t.id = old.canonical_tag_id
      AND t.is_global = 1
      AND c.id = old.category_id
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_removals r
              WHERE r.tag_id = t.id
                AND r.kind = 'alias'
                AND r.name = old.name
                AND r.category = c.name
          );

END;

CREATE TRIGGER trg_tags_global_alias_ai AFTER INSERT ON tags WHEN new.is_alias = 1 BEGIN
   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = new.canonical_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

END;

CREATE TRIGGER trg_tags_global_alias_au AFTER
   UPDATE OF name,
category_id,
is_alias,
canonical_tag_id ON tags WHEN old.is_alias = 1
       OR new.is_alias = 1 BEGIN
             INSERT INTO global_tag_changes (tag_id, name, category)
             SELECT t.id,
                    t.name,
                    c.name
               FROM tags t
               JOIN tag_categories c ON c.id = t.category_id
              WHERE t.id = old.canonical_tag_id
                AND t.is_global = 1
                AND t.is_alias = 0
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_applying
                    )
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_changes
                        WHERE tag_id = t.id
                    );

   INSERT INTO global_tag_changes (tag_id, name, category)
   SELECT t.id,
          t.name,
          c.name
     FROM tags t
     JOIN tag_categories c ON c.id = t.category_id
    WHERE t.id = new.canonical_tag_id
      AND t.is_global = 1
      AND t.is_alias = 0
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_applying
          )
      AND NOT EXISTS (
             SELECT 1
               FROM global_tag_changes
              WHERE tag_id = t.id
          );

END;

CREATE TRIGGER trg_tags_global_alias_gone_au AFTER
   UPDATE OF name,
category_id,
is_alias,
canonical_tag_id ON tags WHEN old.is_alias = 1
      AND (
          new.is_alias = 0
       OR new.canonical_tag_id IS NOT old.canonical_tag_id
       OR new.name != old.name
       OR new.category_id != old.category_id
          ) BEGIN
             INSERT INTO global_tag_removals (tag_id, kind, name, category)
             SELECT t.id,
                    'alias',
                    old.name,
                    c.name
               FROM tags t,
                    tag_categories c
              WHERE t.id = old.canonical_tag_id
                AND t.is_global = 1
                AND c.id = old.category_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_applying
                    )
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_removals r
                        WHERE r.tag_id = t.id
                          AND r.kind = 'alias'
                          AND r.name = old.name
                          AND r.category = c.name
                    );

END;

CREATE TRIGGER trg_tags_global_au AFTER
   UPDATE OF name,
category_id,
is_alias,
canonical_tag_id,
is_global ON tags WHEN old.is_alias = 0
      AND (
          old.is_global = 1
       OR new.is_global = 1
          ) BEGIN
             INSERT INTO global_tag_changes (tag_id, name, category)
             SELECT old.id,
                    old.name,
                    c.name
               FROM tag_categories c
              WHERE c.id = old.category_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_applying
                    )
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_changes
                        WHERE tag_id = old.id
                    );

END;

CREATE TRIGGER trg_tags_global_bd BEFORE DELETE ON tags WHEN old.is_global = 1
      AND old.is_alias = 0 BEGIN
             INSERT INTO global_tag_changes (tag_id, name, category)
             SELECT old.id,
                    old.name,
                    c.name
               FROM tag_categories c
              WHERE c.id = old.category_id
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_applying
                    )
                AND NOT EXISTS (
                       SELECT 1
                         FROM global_tag_changes
                        WHERE tag_id = old.id
                    );

END;

CREATE TRIGGER trg_tags_version_ad AFTER DELETE ON tags WHEN old.is_alias = 0
      AND old.rejected = 0 BEGIN
             UPDATE tags_version
                SET n = n + 1;

END;

CREATE TRIGGER trg_tags_version_ai AFTER INSERT ON tags WHEN new.is_alias = 0
      AND new.rejected = 0 BEGIN
             UPDATE tags_version
                SET n = n + 1;

END;

CREATE TRIGGER trg_tags_version_au AFTER
   UPDATE OF is_alias,
rejected ON tags WHEN old.is_alias IS NOT new.is_alias
       OR old.rejected IS NOT new.rejected BEGIN
             UPDATE tags_version
                SET n = n + 1;

END;

CREATE INDEX idx_alt_group_members_group ON alt_group_members (group_id, image_id);

CREATE INDEX idx_comfyui_metadata_genhash ON comfyui_metadata (generation_hash)
    WHERE generation_hash IS NOT NULL;

CREATE INDEX idx_comfyui_metadata_seed ON comfyui_metadata (seed)
    WHERE seed IS NOT NULL;

CREATE INDEX idx_comfyui_metadata_terms_version ON comfyui_metadata (terms_version);

CREATE INDEX idx_comfyui_terms_term ON comfyui_terms (term COLLATE nocase, image_id);

CREATE INDEX idx_derivative_edges_source ON derivative_edges (source_image_id);

CREATE INDEX idx_dup_group_members_group ON dup_group_members (group_id, image_id);

CREATE INDEX idx_dup_groups_original ON dup_groups (original_image_id);

CREATE INDEX idx_image_annotations_image ON image_annotations (image_id);

CREATE INDEX idx_image_collections_name ON image_collections (name, image_id, position);

CREATE INDEX idx_image_collections_reading ON image_collections (name, position IS NULL, position, image_id);

CREATE INDEX idx_image_lookups_due ON image_lookups (backend, next_due_at);

CREATE INDEX idx_image_lookups_inflight ON image_lookups (queued_at)
    WHERE queued_at IS NOT NULL;

CREATE INDEX idx_image_paths_aliases ON image_paths (image_id)
    WHERE is_canonical = 0;

CREATE INDEX idx_image_paths_image ON image_paths (image_id);

CREATE INDEX idx_image_source_urls_image ON image_source_urls (image_id);

CREATE INDEX idx_image_sources_parent_url ON image_sources (parent_url)
    WHERE parent_url != '';

CREATE INDEX idx_image_sources_site ON image_sources (site, image_id);

CREATE INDEX idx_image_sources_upgradable ON image_sources (image_id)
    WHERE url <> ''
      AND upgrade_kept = 0
      AND (
          md5_match = 'differ'
       OR (
          similarity > 0
      AND md5_match = ''
          )
          );

CREATE INDEX idx_image_sources_url ON image_sources (url)
    WHERE url != '';

CREATE INDEX idx_image_tag_sources_source ON image_tag_sources (source, tag_id);

CREATE INDEX idx_image_tag_sources_tag ON image_tag_sources (tag_id);

CREATE INDEX idx_image_tags_auto_tagger ON image_tags (tagger_name)
    WHERE is_auto = 1
      AND tagger_name IS NOT NULL
      AND tagger_name != '';

CREATE INDEX idx_image_tags_image ON image_tags (image_id);

CREATE INDEX idx_image_tags_stale_image ON image_tags (image_id)
    WHERE stale = 1;

CREATE INDEX idx_image_tags_stale_tag ON image_tags (tag_id, image_id)
    WHERE stale = 1;

CREATE INDEX idx_image_tags_tag_image ON image_tags (tag_id, image_id);

CREATE INDEX idx_image_tags_user_tag ON image_tags (tag_id)
    WHERE is_auto = 0;

CREATE INDEX idx_images_basename_lower_visible ON images (basename_lower)
    WHERE is_missing = 0
      AND basename_lower != '';

CREATE INDEX idx_images_duration_visible ON images (duration_seconds)
    WHERE is_missing = 0
      AND duration_seconds IS NOT NULL;

CREATE INDEX idx_images_favorited ON images (is_favorited);

CREATE INDEX idx_images_favorited_visible ON images (ingested_at DESC, id DESC)
    WHERE is_missing = 0
      AND is_favorited = 1;

CREATE INDEX idx_images_file_type_visible ON images (file_type)
    WHERE is_missing = 0;

CREATE INDEX idx_images_filesize_rating_visible ON images (file_size DESC, id DESC, rating_rank)
    WHERE is_missing = 0;

CREATE INDEX idx_images_filesize_visible ON images (file_size DESC, id DESC)
    WHERE is_missing = 0;

CREATE INDEX idx_images_folder ON images (folder_path);

CREATE INDEX idx_images_folder_nocase_visible ON images (folder_path COLLATE nocase)
    WHERE is_missing = 0;

CREATE INDEX idx_images_folder_visible ON images (folder_path)
    WHERE is_missing = 0;

CREATE INDEX idx_images_inbox_visible ON images (is_inbox)
    WHERE is_missing = 0;

CREATE INDEX idx_images_ingested ON images (ingested_at DESC);

CREATE INDEX idx_images_ingested_rating_visible ON images (ingested_at DESC, id DESC, rating_rank)
    WHERE is_missing = 0;

CREATE INDEX idx_images_ingested_visible ON images (ingested_at DESC, id DESC)
    WHERE is_missing = 0;

CREATE INDEX idx_images_md5 ON images (md5)
    WHERE md5 != '';

CREATE INDEX idx_images_missing ON images (is_missing);

CREATE INDEX idx_images_phash ON images (phash)
    WHERE phash IS NOT NULL;

CREATE INDEX idx_images_rating_rank_visible ON images (rating_rank)
    WHERE is_missing = 0;

CREATE INDEX idx_images_series ON images (series)
    WHERE series != '';

CREATE INDEX idx_images_series_nocase ON images (series COLLATE nocase);

CREATE INDEX idx_images_source_type ON images (source_type);

CREATE INDEX idx_images_source_type_visible ON images (source_type)
    WHERE is_missing = 0;

CREATE INDEX idx_images_tag_count_visible ON images (tag_count)
    WHERE is_missing = 0;

CREATE INDEX idx_not_related_b ON not_related_pairs (b_image_id, a_image_id);

CREATE INDEX idx_potential_pairs_b ON potential_relation_pairs (b_image_id);

CREATE INDEX idx_potential_pairs_distance ON potential_relation_pairs (skipped_at, distance, a_image_id);

CREATE INDEX idx_sd_metadata_genhash ON sd_metadata (generation_hash)
    WHERE generation_hash IS NOT NULL;

CREATE INDEX idx_sd_metadata_seed ON sd_metadata (seed)
    WHERE seed IS NOT NULL;

CREATE INDEX idx_tag_distinct_pairs_b ON tag_distinct_pairs (b_tag_id, a_tag_id);

CREATE INDEX idx_tag_implications_implied ON tag_implications (implied_tag_id);

CREATE INDEX idx_tags_active_created ON tags (created_at DESC)
    WHERE is_alias = 0;

CREATE INDEX idx_tags_active_name ON tags (name)
    WHERE is_alias = 0;

CREATE INDEX idx_tags_active_usage ON tags (usage_count DESC, name)
    WHERE is_alias = 0;

CREATE INDEX idx_tags_alias_canonical ON tags (canonical_tag_id, name)
    WHERE is_alias = 1;

CREATE INDEX idx_tags_canonical ON tags (canonical_tag_id)
    WHERE canonical_tag_id IS NOT NULL;

CREATE INDEX idx_tags_category ON tags (category_id);

CREATE INDEX idx_tags_global ON tags (id)
    WHERE is_global = 1;

CREATE INDEX idx_tags_name ON tags (name);

CREATE INDEX idx_tags_origin ON tags (origin);

CREATE INDEX idx_tags_usage ON tags (usage_count DESC);

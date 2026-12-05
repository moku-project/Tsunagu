-- A media row is now the title, and the sources it is read from attach to it. A title keeps its
-- progress, folders, trackers, history and downloads when a source is added, switched or lost.
-- Runs with foreign keys off: chapters is rebuilt to key chapters by source instead of by title.

CREATE TABLE media_sources (
    id INTEGER PRIMARY KEY,
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    -- 'local' is the local library, which has no extension.
    kind TEXT NOT NULL DEFAULT 'extension' CHECK (kind IN ('extension', 'local')),
    extension_id INTEGER REFERENCES extensions(id) ON DELETE SET NULL,
    extension_name TEXT NOT NULL DEFAULT '',
    -- Kept after the extension is removed, so a reinstall finds its sources again.
    package_name TEXT NOT NULL DEFAULT '',
    external_id TEXT NOT NULL,
    -- What the source says about the entry, kept per source so a title's sources can be compared.
    title TEXT NOT NULL DEFAULT '',
    cover_url TEXT,
    description TEXT,
    status TEXT,
    author TEXT,
    artist TEXT,
    -- 0 is the active source; the rest are tried in ascending order when it can't serve a chapter.
    priority INTEGER NOT NULL DEFAULT 0,
    added_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    chapters_synced_at TIMESTAMP,
    extension_removed_at TIMESTAMP
);
-- One active source per title (priority 0), and a title's sources in order.
CREATE UNIQUE INDEX idx_media_sources_media ON media_sources(media_id, priority);
CREATE INDEX idx_media_sources_extension ON media_sources(extension_id);
CREATE UNIQUE INDEX idx_media_sources_identity ON media_sources(package_name, external_id)
    WHERE kind = 'extension' AND package_name != '';

-- Every existing title gets its current source. Titles with no extension and no chapters (stubs
-- from tracker imports) have nothing to attach yet.
INSERT INTO media_sources (media_id, kind, extension_id, extension_name, package_name, external_id, title,
    cover_url, description, status, author, artist,
    priority, added_at, chapters_synced_at, extension_removed_at)
SELECT m.id,
    CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local:%' THEN 'local' ELSE 'extension' END,
    m.extension_id, m.extension_name, COALESCE(e.package_name, ''), m.external_id, m.title,
    m.cover_path, m.description, m.status, m.author, m.artist,
    0, COALESCE(m.added_at, m.updated_at), m.chapters_synced_at, m.extension_removed_at
FROM media m LEFT JOIN extensions e ON e.id = m.extension_id
WHERE m.extension_id IS NOT NULL OR m.external_id LIKE 'local:%'
   OR EXISTS (SELECT 1 FROM chapters c WHERE c.media_id = m.id);

-- Moku Sync names a title by the source it was first added from, frozen so switching sources doesn't
-- make it a different title to other devices. Same format as before, so older peers still match it.
ALTER TABLE media ADD COLUMN sync_key TEXT;
UPDATE media SET sync_key = (SELECT e.package_name || char(31) || media.external_id FROM extensions e
    WHERE e.id = media.extension_id);
CREATE UNIQUE INDEX idx_media_sync_key ON media(sync_key);

-- Keys of titles merged into another one, so changes other devices still send under them land.
CREATE TABLE media_sync_aliases (
    key TEXT PRIMARY KEY,
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE
);

-- Chapters belong to a source. Two sources of one title can list the same chapter ID, so chapter
-- identity is per source. A title's chapter list is its active source's chapters; the others' are kept.
DROP VIEW sync_chapter_keys;
DROP VIEW sync_media_keys;

CREATE TABLE chapters_new (
    id INTEGER PRIMARY KEY,
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    source_id INTEGER NOT NULL REFERENCES media_sources(id) ON DELETE CASCADE,
    external_id TEXT NOT NULL,
    title TEXT,
    number REAL,
    uploaded_at INTEGER,
    source_order INTEGER,
    first_seen_at TIMESTAMP,
    scanlator TEXT NOT NULL DEFAULT '',
    bookmarked BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE(source_id, external_id)
);
INSERT INTO chapters_new (id, media_id, source_id, external_id, title, number, uploaded_at, source_order,
    first_seen_at, scanlator, bookmarked)
SELECT c.id, c.media_id, s.id, c.external_id, c.title, c.number, c.uploaded_at, c.source_order,
    c.first_seen_at, c.scanlator, c.bookmarked
FROM chapters c JOIN media_sources s ON s.media_id = c.media_id;
DROP TABLE chapters;
ALTER TABLE chapters_new RENAME TO chapters;

CREATE INDEX idx_chapters_media_id ON chapters(media_id);
CREATE INDEX idx_chapters_first_seen_at ON chapters(first_seen_at);
CREATE INDEX idx_chapters_media_number_order ON chapters(media_id, number DESC, source_order DESC);
CREATE INDEX idx_chapters_media_source_order_number ON chapters(media_id, source_order, number);
CREATE INDEX idx_chapters_source ON chapters(source_id);

-- Each title's active source. A title's chapter list is the chapters whose source is in here.
CREATE VIEW active_sources AS
SELECT media_id, id AS source_id FROM media_sources WHERE priority = 0;

CREATE TRIGGER sync_rows_chapters AFTER INSERT ON chapters
BEGIN
    UPDATE sync_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'rows';
END;

CREATE VIEW sync_media_keys AS
SELECT m.id AS media_id, m.sync_key AS "key" FROM media m WHERE m.sync_key IS NOT NULL;

-- A chapter is named by its own source, which for a title's first source is the key it always had.
CREATE VIEW sync_chapter_keys AS
SELECT c.id AS chapter_id, c.media_id, s.package_name || char(31) || s.external_id || char(31) || c.external_id AS "key"
FROM chapters c JOIN media_sources s ON s.id = c.source_id
WHERE s.kind = 'extension' AND s.package_name != '';

CREATE TRIGGER sync_chapter_bookmark AFTER UPDATE OF bookmarked ON chapters
WHEN OLD.bookmarked IS NOT NEW.bookmarked
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'chapter', key, 'bookmarked', 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM sync_chapter_keys WHERE chapter_id = NEW.id;
END;

-- media.extension_id, extension_name, external_id and extension_removed_at describe the title's
-- active source, for everything that only needs one; these keep them in step with media_sources.
CREATE TRIGGER title_source_mirror_insert AFTER INSERT ON media_sources
BEGIN
    UPDATE media SET
        extension_id = (SELECT s.extension_id FROM media_sources s WHERE s.media_id = NEW.media_id ORDER BY s.priority, s.id LIMIT 1),
        extension_name = (SELECT s.extension_name FROM media_sources s WHERE s.media_id = NEW.media_id ORDER BY s.priority, s.id LIMIT 1),
        external_id = (SELECT s.external_id FROM media_sources s WHERE s.media_id = NEW.media_id ORDER BY s.priority, s.id LIMIT 1),
        extension_removed_at = (SELECT s.extension_removed_at FROM media_sources s WHERE s.media_id = NEW.media_id ORDER BY s.priority, s.id LIMIT 1)
    WHERE id = NEW.media_id;
END;

CREATE TRIGGER title_source_mirror_update AFTER UPDATE ON media_sources
BEGIN
    UPDATE media SET
        extension_id = (SELECT s.extension_id FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1),
        extension_name = (SELECT s.extension_name FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1),
        external_id = (SELECT s.external_id FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1),
        extension_removed_at = (SELECT s.extension_removed_at FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1)
    WHERE id IN (NEW.media_id, OLD.media_id)
        AND EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = media.id);
END;

CREATE TRIGGER title_source_mirror_delete AFTER DELETE ON media_sources
BEGIN
    UPDATE media SET
        extension_id = (SELECT s.extension_id FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1),
        extension_name = (SELECT s.extension_name FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1),
        external_id = (SELECT s.external_id FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1),
        extension_removed_at = (SELECT s.extension_removed_at FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1)
    WHERE id = OLD.media_id AND EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = media.id);
END;

-- An extension that comes back (its repository re-added) picks up the sources it had.
CREATE TRIGGER title_sources_relink AFTER INSERT ON extensions
BEGIN
    UPDATE media_sources SET extension_id = NEW.id, extension_removed_at = NULL
    WHERE kind = 'extension' AND package_name = NEW.package_name AND extension_id IS NULL;
END;

-- Moku Sync shares which sources a title has and their order, so a source added, switched to or
-- removed on one device is on every device.
CREATE TRIGGER sync_title_source_insert AFTER INSERT ON media_sources
WHEN NEW.kind = 'extension' AND NEW.package_name != ''
    -- A title's first source is the one its key names; only a second one is news.
    AND EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = NEW.media_id AND s.id != NEW.id)
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_source', m.sync_key, NEW.package_name || char(31) || NEW.external_id, 'add',
        CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_order', m.sync_key, 'order', 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
END;

-- A source moving to another title (a merge) is added there; it isn't removed from the old title,
-- whose key now leads to the new one.
CREATE TRIGGER sync_title_source_move AFTER UPDATE OF media_id ON media_sources
WHEN NEW.kind = 'extension' AND NEW.package_name != '' AND OLD.media_id != NEW.media_id
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_source', m.sync_key, NEW.package_name || char(31) || NEW.external_id, 'add',
        CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
END;

CREATE TRIGGER sync_title_source_order AFTER UPDATE OF priority ON media_sources
WHEN OLD.priority IS NOT NEW.priority
    AND EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = NEW.media_id AND s.id != NEW.id)
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_order', m.sync_key, 'order', 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
END;

CREATE TRIGGER sync_title_source_delete AFTER DELETE ON media_sources
WHEN OLD.kind = 'extension' AND OLD.package_name != ''
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_source', m.sync_key, OLD.package_name || char(31) || OLD.external_id, 'remove',
        CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = OLD.media_id AND m.sync_key IS NOT NULL;
END;

-- Deleting a title clears its sessions' chapter references on the way to deleting them; like the
-- delete itself, that isn't something to sync.
DROP TRIGGER sync_session_update;
CREATE TRIGGER sync_session_update AFTER UPDATE ON reading_sessions
WHEN EXISTS (SELECT 1 FROM media WHERE id = NEW.media_id)
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    VALUES ('session', NEW.id, 'data', 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER));
END;

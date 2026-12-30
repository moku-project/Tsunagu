-- Moku Sync shares the metadata matches picked by hand and the unlinks, per title and provider.
-- Automatic matches stay local: every device finds its own.
CREATE TRIGGER sync_title_match_link_insert AFTER INSERT ON metadata_links
WHEN NEW.locked = 1
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_match', m.sync_key, NEW.provider, 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
END;

CREATE TRIGGER sync_title_match_link_update AFTER UPDATE OF locked, provider_id ON metadata_links
WHEN NEW.locked = 1 OR OLD.locked = 1
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_match', m.sync_key, NEW.provider, 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
END;

CREATE TRIGGER sync_title_match_link_delete AFTER DELETE ON metadata_links
WHEN OLD.locked = 1
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_match', m.sync_key, OLD.provider, 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = OLD.media_id AND m.sync_key IS NOT NULL;
END;

CREATE TRIGGER sync_title_match_dismiss AFTER INSERT ON metadata_dismissed
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_match', m.sync_key, NEW.provider, 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = NEW.media_id AND m.sync_key IS NOT NULL;
END;

CREATE TRIGGER sync_title_match_undismiss AFTER DELETE ON metadata_dismissed
BEGIN
    INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
    SELECT 'title_match', m.sync_key, OLD.provider, 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    FROM media m WHERE m.id = OLD.media_id AND m.sync_key IS NOT NULL;
END;

INSERT INTO sync_dirty (kind, key, field, op, recorded_at)
SELECT 'title_match', m.sync_key, x.provider, 'set', CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
FROM (SELECT media_id, provider FROM metadata_links WHERE locked = 1
      UNION SELECT media_id, provider FROM metadata_dismissed) x
JOIN media m ON m.id = x.media_id WHERE m.sync_key IS NOT NULL;

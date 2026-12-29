-- The name of the entry a title is matched to, so apps can show which entry it is.
ALTER TABLE metadata_links ADD COLUMN title TEXT NOT NULL DEFAULT '';
UPDATE metadata_links SET title = COALESCE((
    SELECT t.name FROM media_titles t
    WHERE t.media_id = metadata_links.media_id AND t.origin = 'metadata' AND t.provider = metadata_links.provider
    ORDER BY CASE t.kind WHEN 'english' THEN 0 WHEN 'romaji' THEN 1 ELSE 2 END, t.id
    LIMIT 1), '');

-- Providers a title was unlinked from by hand, so nothing matches it to them automatically again.
CREATE TABLE metadata_dismissed (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    PRIMARY KEY (media_id, provider)
) WITHOUT ROWID;

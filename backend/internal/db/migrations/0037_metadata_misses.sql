-- When a source last found no match for a title, so it isn't searched again for a while.
CREATE TABLE metadata_misses (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    missed_at TIMESTAMP NOT NULL,
    PRIMARY KEY (media_id, provider)
) WITHOUT ROWID;
INSERT INTO metadata_misses (media_id, provider, missed_at)
SELECT id, 'anilist', metadata_search_failed_at FROM media WHERE metadata_search_failed_at IS NOT NULL;
ALTER TABLE media DROP COLUMN metadata_search_failed_at;

-- Each source keeps its settings under source.<key>.
UPDATE app_settings SET key = 'source.' || key WHERE key LIKE 'mangabaka.%';

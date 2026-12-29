-- The key is the whole row, so the key is the table and each genre is stored once.
CREATE TABLE media_source_genres_new (
    source_id INTEGER NOT NULL REFERENCES media_sources(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    PRIMARY KEY (source_id, name)
) WITHOUT ROWID;
INSERT INTO media_source_genres_new SELECT source_id, name FROM media_source_genres;
DROP TABLE media_source_genres;
ALTER TABLE media_source_genres_new RENAME TO media_source_genres;

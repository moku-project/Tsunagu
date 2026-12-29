-- Tags are always read by their key, so the key is the table and each row is stored once.
CREATE TABLE metadata_tags_new (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('genre', 'tag')),
    weight INTEGER NOT NULL DEFAULT 0,
    spoiler BOOLEAN NOT NULL DEFAULT 0,
    PRIMARY KEY (media_id, provider, name)
) WITHOUT ROWID;
INSERT INTO metadata_tags_new SELECT media_id, provider, name, role, weight, spoiler FROM metadata_tags;
DROP TABLE metadata_tags;
ALTER TABLE metadata_tags_new RENAME TO metadata_tags;

CREATE TABLE media_tags_new (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    weight INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (media_id, tag_id)
) WITHOUT ROWID;
INSERT INTO media_tags_new SELECT media_id, tag_id, weight FROM media_tags;
DROP TABLE media_tags;
ALTER TABLE media_tags_new RENAME TO media_tags;
CREATE INDEX idx_media_tags_tag_id ON media_tags(tag_id);

CREATE TABLE media_genres_new (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    genre_id INTEGER NOT NULL REFERENCES genres(id) ON DELETE CASCADE,
    PRIMARY KEY (media_id, genre_id)
) WITHOUT ROWID;
INSERT INTO media_genres_new SELECT media_id, genre_id FROM media_genres;
DROP TABLE media_genres;
ALTER TABLE media_genres_new RENAME TO media_genres;
CREATE INDEX idx_media_genres_genre_id ON media_genres(genre_id);

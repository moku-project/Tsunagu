-- What each metadata provider says about a title, parsed. The active source's own details stay on
-- media_sources; a title's description, status, author, genres and tags are resolved from both.
CREATE TABLE metadata_records (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    description TEXT,
    status TEXT,
    authors TEXT,
    cover_url TEXT,
    start_year INTEGER,
    is_adult BOOLEAN NOT NULL DEFAULT 0,
    fetched_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (media_id, provider)
);

-- Every genre and tag a provider lists for a title, named as the provider wrote it. Resolving maps
-- them onto the server's tag vocabulary.
CREATE TABLE metadata_tags (
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('genre', 'tag')),
    weight INTEGER NOT NULL DEFAULT 0,
    spoiler BOOLEAN NOT NULL DEFAULT 0,
    PRIMARY KEY (media_id, provider, name)
);

-- The genres a source lists for its entry, as it wrote them; they go wherever the source goes.
CREATE TABLE media_source_genres (
    source_id INTEGER NOT NULL REFERENCES media_sources(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    PRIMARY KEY (source_id, name)
);

-- Genres came from sources and AniList, tags only from AniList. They're kept under the active source,
-- or AniList for a title without one, so the next resolve rebuilds the same set.
INSERT INTO media_source_genres (source_id, name)
SELECT s.id, g.name
FROM media_genres mg JOIN genres g ON g.id = mg.genre_id
JOIN media_sources s ON s.media_id = mg.media_id AND s.priority = 0;

INSERT INTO metadata_tags (media_id, provider, name, role)
SELECT mg.media_id, 'anilist', g.name, 'genre'
FROM media_genres mg JOIN genres g ON g.id = mg.genre_id
WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = mg.media_id AND s.priority = 0);

INSERT OR IGNORE INTO metadata_tags (media_id, provider, name, role, weight)
SELECT mt.media_id, 'anilist', t.name, 'tag', mt.weight
FROM media_tags mt JOIN tags t ON t.id = mt.tag_id
WHERE EXISTS (SELECT 1 FROM metadata_links l WHERE l.media_id = mt.media_id AND l.provider = 'anilist');

-- AniList only filled fields the source left empty, so a field that differs from the active
-- source's came from AniList.
INSERT INTO metadata_records (media_id, provider, description, status, authors, cover_url)
SELECT m.id, 'anilist',
    CASE WHEN m.description IS NOT COALESCE(s.description, '') THEN m.description END,
    CASE WHEN m.status IS NOT COALESCE(s.status, '') THEN m.status END,
    CASE WHEN m.author IS NOT COALESCE(s.author, '') THEN m.author END,
    NULLIF(l.cover_url, '')
FROM media m
JOIN metadata_links l ON l.media_id = m.id AND l.provider = 'anilist'
LEFT JOIN media_sources s ON s.media_id = m.id AND s.priority = 0;

-- When the background details fetch last tried a title nobody has opened, so failures wait a day.
ALTER TABLE media ADD COLUMN details_attempted_at TIMESTAMP;
CREATE INDEX idx_media_needs_details ON media(id) WHERE details_fetched_at IS NULL AND extension_id IS NOT NULL;

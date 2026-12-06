-- Every name a title goes by: what each of its sources calls it, and the titles its metadata match
-- lists (romaji, English, native, synonyms). Searching, matching metadata and spotting the same work
-- added twice use all of them. normalized is titlematch.Normalize of name, written by the server, so
-- these rows are filled in at startup rather than here.
CREATE TABLE media_titles (
    id INTEGER PRIMARY KEY,
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    normalized TEXT NOT NULL,
    origin TEXT NOT NULL CHECK (origin IN ('source', 'metadata')),
    -- The source that calls it this, for origin source; the name goes with the source.
    source_id INTEGER REFERENCES media_sources(id) ON DELETE CASCADE,
    -- The metadata provider that lists it, for origin metadata, and what sort of name it is there.
    provider TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_media_titles_media ON media_titles(media_id);
CREATE INDEX idx_media_titles_normalized ON media_titles(normalized);
CREATE INDEX idx_media_titles_source ON media_titles(source_id);

-- Pairs of titles the user said aren't the same work, so they aren't suggested as duplicates again.
-- media_a is always the smaller id.
CREATE TABLE media_not_duplicates (
    media_a INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    media_b INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    PRIMARY KEY (media_a, media_b),
    CHECK (media_a < media_b)
);

-- Finding titles linked to the same metadata entry.
CREATE INDEX idx_metadata_links_entry ON metadata_links(provider, provider_id);

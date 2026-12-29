-- The AniList entry a provider ties its match to, so AniList can fetch that entry instead of searching by name.
ALTER TABLE metadata_records ADD COLUMN anilist_id TEXT NOT NULL DEFAULT '';

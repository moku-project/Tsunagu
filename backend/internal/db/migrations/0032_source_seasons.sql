-- Whether an anime source's entry is split into seasons, which have the episodes; NULL until its details are seen.
ALTER TABLE media_sources ADD COLUMN has_seasons BOOLEAN;

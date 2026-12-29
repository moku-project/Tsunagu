-- A title's own description is now only a provider's; the one its active source gives is no longer copied onto it.
UPDATE media SET description = NULL
WHERE description IS NOT NULL
  AND description = (SELECT s.description FROM media_sources s WHERE s.media_id = media.id ORDER BY s.priority, s.id LIMIT 1);

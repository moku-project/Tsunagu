-- Deleting a title or chapter looks up these child rows; without indexes every delete scans the whole table.
CREATE INDEX IF NOT EXISTS idx_reading_sessions_start_chapter ON reading_sessions(start_chapter_id);
CREATE INDEX IF NOT EXISTS idx_reading_sessions_end_chapter ON reading_sessions(end_chapter_id);
CREATE INDEX IF NOT EXISTS idx_local_title_stamps_media ON local_title_stamps(media_id);
CREATE INDEX IF NOT EXISTS idx_media_not_duplicates_b ON media_not_duplicates(media_b);

-- Lets the same-number read lookup use an index instead of scanning the source's chapters.
CREATE INDEX IF NOT EXISTS idx_chapters_source_number ON chapters(source_id, number);

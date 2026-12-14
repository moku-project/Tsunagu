-- The startup number backfill reads only the few chapters with no number instead of the whole table.
CREATE INDEX IF NOT EXISTS idx_chapters_unnumbered ON chapters(id) WHERE number IS NULL OR number <= 0;

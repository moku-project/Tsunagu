ALTER TABLE reading_progress ADD COLUMN position_at TIMESTAMP;
-- Only reading leaves a chapter partway, so those rows are real positions.
UPDATE reading_progress SET position_at = updated_at WHERE progress > 0 AND progress < 1;

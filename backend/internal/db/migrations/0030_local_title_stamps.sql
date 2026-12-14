-- What a local title's folder looked like when it was last scanned, so a scan skips titles that haven't changed.
CREATE TABLE local_title_stamps (
    path TEXT PRIMARY KEY,
    media_id INTEGER NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    stamp TEXT NOT NULL
);

-- An import reads a backup or tracker list, is reviewed, then runs in the background.
CREATE TABLE import_jobs (
    id INTEGER PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('mihon', 'tracker')),
    label TEXT NOT NULL,
    tracker TEXT NOT NULL DEFAULT '',
    content_type TEXT NOT NULL DEFAULT '',
    repos TEXT NOT NULL DEFAULT '[]',
    folders TEXT NOT NULL DEFAULT '[]',
    state TEXT NOT NULL DEFAULT 'review' CHECK (state IN ('review', 'running', 'done', 'cancelled')),
    keep_unmatched BOOLEAN NOT NULL DEFAULT TRUE,
    search_sources TEXT NOT NULL DEFAULT 'null',
    error TEXT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at TIMESTAMP
);

CREATE TABLE import_items (
    job_id INTEGER NOT NULL REFERENCES import_jobs(id) ON DELETE CASCADE,
    idx INTEGER NOT NULL,
    entry TEXT NOT NULL,
    title TEXT NOT NULL,
    content_type TEXT NOT NULL,
    cover TEXT NOT NULL DEFAULT '',
    plan TEXT NOT NULL,
    plan_detail TEXT NOT NULL DEFAULT '',
    media_id INTEGER REFERENCES media(id) ON DELETE SET NULL,
    outcome TEXT,
    error TEXT,
    note TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (job_id, idx)
) WITHOUT ROWID;

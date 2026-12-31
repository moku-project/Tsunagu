-- The sources each repo offers, so a backup's source IDs resolve to extensions not yet installed.
CREATE TABLE repository_sources (
    source_id INTEGER NOT NULL,
    repository_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    package_name TEXT NOT NULL,
    name TEXT NOT NULL,
    lang TEXT NOT NULL,
    PRIMARY KEY (source_id, repository_id)
) WITHOUT ROWID;

-- Refetch every repo soon so the table fills without waiting for its next scheduled sync.
UPDATE repositories SET last_synced_at = NULL;

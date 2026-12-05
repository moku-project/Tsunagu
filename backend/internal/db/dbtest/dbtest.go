// Package dbtest helps tests that fill a database with raw inserts.
package dbtest

import (
	"context"

	"tsunagu/backend/internal/db/sqlcgen"
)

// AttachMissingSources gives every title that has no source the one its own columns describe, numbered
// like the title, and the sync key it would have been created with. It is what migration 0026 does
// for titles that existed before sources, for databases tests fill with raw inserts.
func AttachMissingSources(ctx context.Context, db sqlcgen.DBTX) error {
	if _, err := db.ExecContext(ctx, `INSERT INTO media_sources (id, media_id, kind, extension_id, extension_name, package_name, external_id, title)
		SELECT m.id, m.id, CASE WHEN m.extension_id IS NULL AND m.external_id LIKE 'local%' THEN 'local' ELSE 'extension' END,
			m.extension_id, m.extension_name, COALESCE(e.package_name, ''), m.external_id, m.title
		FROM media m LEFT JOIN extensions e ON e.id = m.extension_id
		WHERE NOT EXISTS (SELECT 1 FROM media_sources s WHERE s.media_id = m.id)`); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `UPDATE media SET sync_key = (SELECT e.package_name || char(31) || media.external_id
		FROM extensions e WHERE e.id = media.extension_id) WHERE sync_key IS NULL AND extension_id IS NOT NULL`)
	return err
}

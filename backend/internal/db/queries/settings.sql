-- name: GetSetting :one
SELECT value FROM app_settings WHERE key = ?;

-- name: SetSetting :exec
INSERT INTO app_settings (key, value, updated_at)
VALUES (?, ?, CURRENT_TIMESTAMP)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP;


-- name: DeleteSettingsUnder :exec
DELETE FROM app_settings WHERE substr(key, 1, length(CAST(sqlc.arg(prefix) AS TEXT))) = sqlc.arg(prefix);

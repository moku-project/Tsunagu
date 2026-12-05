package db

import "strings"

// IsUniqueViolation reports whether err is SQLite refusing a row that breaks a UNIQUE constraint. Both
// drivers (modernc and, on Android, mattn's cgo one) pass SQLite's own message through, so the message
// is what identifies it.
func IsUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

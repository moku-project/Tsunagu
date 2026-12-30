package db

import "strings"

// IsUniqueViolation matches the message, which both drivers pass through.
func IsUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

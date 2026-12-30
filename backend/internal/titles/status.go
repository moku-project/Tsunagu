package titles

import (
	"database/sql"
	"strings"
)

// statusWords maps each way sources and providers spell a status to the one spelling stored.
var statusWords = map[string]string{
	"ongoing": "Ongoing", "releasing": "Ongoing", "publishing": "Ongoing", "airing": "Ongoing", "currently airing": "Ongoing",
	"completed": "Completed", "complete": "Completed", "finished": "Completed", "publishing finished": "Completed", "finished airing": "Completed", "ended": "Completed",
	"hiatus": "Hiatus", "on hiatus": "Hiatus",
	"cancelled": "Cancelled", "canceled": "Cancelled", "abandoned": "Cancelled", "discontinued": "Cancelled", "dropped": "Cancelled",
	"upcoming": "Upcoming", "not yet released": "Upcoming", "not yet aired": "Upcoming",
	"licensed": "Licensed",
	"unknown":  "",
}

// Status gives the stored spelling of a status; one no source has used before is kept as written.
func Status(s string) string {
	key := strings.Join(strings.Fields(strings.ToLower(strings.NewReplacer("_", " ", "-", " ").Replace(s))), " ")
	if v, ok := statusWords[key]; ok {
		return v
	}
	return strings.TrimSpace(s)
}

func nullStatus(s string) sql.NullString { return nullString(Status(s)) }

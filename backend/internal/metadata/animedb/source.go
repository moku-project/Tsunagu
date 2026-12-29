// Package animedb is the anime-offline-database: every anime with its names, tags and the sites that list it, downloaded weekly.
package animedb

import (
	"runtime"

	"tsunagu/backend/internal/metadata"
)

const Key = "animedb"

func Source() metadata.Source {
	return metadata.Source{
		Key:       Key,
		Label:     "Anime Offline Database",
		Site:      repo,
		Credit:    "ODbL 1.0",
		CreditURL: "https://opendatacommons.org/licenses/odbl/1-0/",
		Covers:    []metadata.ContentType{metadata.Anime},
		Download:  download{},
		Optional:  true,
		// About 6 MB a week, still more than a phone should spend unasked.
		OnByDefault: runtime.GOOS != "android",
	}
}

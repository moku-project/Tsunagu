// Package mangabaka is MangaBaka: comics and novels, looked up one at a time and downloaded in bulk every month.
package mangabaka

import (
	"runtime"

	"tsunagu/backend/internal/metadata"
)

// Key is the name MangaBaka matches are stored under.
const Key = "mangabaka"

func Source() metadata.Source {
	return metadata.Source{
		Key:           Key,
		Label:         "MangaBaka",
		Site:          "https://mangabaka.org",
		Credit:        "CC BY-NC-SA 4.0",
		CreditURL:     "https://creativecommons.org/licenses/by-nc-sa/4.0/",
		Covers:        []metadata.ContentType{metadata.Manga, metadata.Novel},
		Lookup:        newAPI(),
		PartialSearch: true,
		Download:      download{},
		Optional:      true,
		// About 200 MB a month is too much for a phone.
		OnByDefault: runtime.GOOS != "android",
	}
}

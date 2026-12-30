package metadata

import (
	"context"
	"io"
	"net/http"
	"slices"
	"time"
)

// Source supplies titles' details, genres and tags; dropping one drops what it stored.
type Source struct {
	Key   string
	Label string
	Site  string
	// Credit is its data license; empty when none is required.
	Credit    string
	CreditURL string
	Covers    []ContentType
	// Lookup finds one title at a time; nil for download-only sources.
	Lookup Provider
	// PartialSearch means results lack details, so a match is fetched whole.
	PartialSearch bool
	// Backfill matches library titles in the background; Browsed adds browsed titles of these kinds, slower.
	Backfill bool
	Browsed  []ContentType
	// Download is the source's bulk database; nil when it has none.
	Download Download
	// Optional sources can be switched off; OnByDefault is their default.
	Optional    bool
	OnByDefault bool
}

func (s Source) covers(ct ContentType) bool { return slices.Contains(s.Covers, ct) }

type Download interface {
	Every() time.Duration
	Latest(ctx context.Context, client *http.Client) (File, error)
	// Unpack reads the file as it downloads, keeps what it needs under dir, and opens it.
	Unpack(ctx context.Context, r io.Reader, dir string) (Dump, error)
	Open(ctx context.Context, dir string) (Dump, error)
}

type File struct {
	URL      string
	SHA256   string
	Size     int64
	Unpacked int64
}

// Dump is a downloaded database read for matching; entries are numbered by the dump.
type Dump interface {
	// Names calls fn with every entry name; main marks primary, official and native names.
	Names(ctx context.Context, fn func(entry int64, name string, main bool)) error
	// AniList calls fn with every AniList-tied entry, following merges.
	AniList(ctx context.Context, fn func(entry, anilist int64)) error
	// Find gives a stored match's entry, following merges; 0 when none.
	Find(ctx context.Context, providerID string) (int64, error)
	Entries(ctx context.Context, ids []int64) (map[int64]Entry, error)
	Candidates(ctx context.Context, ids []int64) (map[int64]Candidate, error)
	Close() error
}

type Entry struct {
	Kind     ContentType
	Creators []string
}

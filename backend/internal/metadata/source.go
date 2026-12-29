package metadata

import (
	"context"
	"io"
	"net/http"
	"slices"
	"time"
)

// Source is somewhere titles' details, genres and tags come from. Dropping one from the server's list drops what it stored.
type Source struct {
	Key   string
	Label string
	Site  string
	// Credit is the license its data is shared under; empty when it asks for none.
	Credit    string
	CreditURL string
	Covers    []ContentType
	// Lookup finds one title at a time; nil when the source can only be downloaded.
	Lookup Provider
	// PartialSearch means search results leave details out, so a match is fetched whole.
	PartialSearch bool
	// Backfill matches library titles in the background; Browsed adds browsed titles of these kinds, more slowly.
	Backfill bool
	Browsed  []ContentType
	// Download is the database the source publishes for matching in bulk; nil when it has none.
	Download Download
	// Optional sources can be switched off; OnByDefault is their setting until someone changes it.
	Optional    bool
	OnByDefault bool
}

func (s Source) covers(ct ContentType) bool { return slices.Contains(s.Covers, ct) }

// Download is a database a source publishes.
type Download interface {
	// Every is how long an import stays fresh.
	Every() time.Duration
	// Latest finds the newest file this server can read.
	Latest(ctx context.Context, client *http.Client) (File, error)
	// Unpack reads the file as it downloads, keeps what it needs under dir, and opens it.
	Unpack(ctx context.Context, r io.Reader, dir string) (Dump, error)
	// Open opens what an earlier Unpack kept under dir.
	Open(ctx context.Context, dir string) (Dump, error)
}

type File struct {
	URL    string
	SHA256 string
	Size   int64
	// Unpacked is about how much disk the file takes once unpacked.
	Unpacked int64
}

// Dump is a downloaded database, read the way matching needs. Its entries are numbered by the dump.
type Dump interface {
	// Names calls fn with every name of every entry; main marks primary, official and native names.
	Names(ctx context.Context, fn func(entry int64, name string, main bool)) error
	// AniList calls fn with every entry tied to an AniList entry, following merges.
	AniList(ctx context.Context, fn func(entry, anilist int64)) error
	// Find gives the entry a stored match points to, following merges; 0 when there is none.
	Find(ctx context.Context, providerID string) (int64, error)
	// Entries describes those of ids that exist.
	Entries(ctx context.Context, ids []int64) (map[int64]Entry, error)
	// Candidates gives the matches to store for ids.
	Candidates(ctx context.Context, ids []int64) (map[int64]Candidate, error)
	Close() error
}

// Entry is what matching compares between a title and a dump's entry.
type Entry struct {
	Kind     ContentType
	Creators []string
}

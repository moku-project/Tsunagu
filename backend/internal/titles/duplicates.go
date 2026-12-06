package titles

import (
	"context"
	"fmt"
	"sort"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titlematch"
)

// Duplicates are library titles that look like the same work as another title. They are only ever
// suggested: the user merges them or dismisses the suggestion.

// SuggestScore is how alike two titles' names must be to suggest them as duplicates.
const SuggestScore = 0.85

// Duplicate is a library title that looks like the same work as the one asked about.
type Duplicate struct {
	MediaID int64
	// Certain is set when both titles are matched to the same metadata entry.
	Certain bool
	// Score is how alike their closest names are, from 0 to 1.
	Score float64
}

// Duplicates lists library titles of the same content type that look like the same work as a title:
// those matched to the same metadata entry, then those with a name alike enough, closest first. Titles
// matched to a different entry, and pairs the user dismissed, are left out.
func Duplicates(ctx context.Context, q *sqlcgen.Queries, mediaID int64, limit int) ([]Duplicate, error) {
	title, err := q.GetMedia(ctx, mediaID)
	if err != nil {
		return nil, fmt.Errorf("title %d: %w", mediaID, ErrNotFound)
	}
	own, err := q.ListTitleNames(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	library, err := q.ListLibraryTitleNames(ctx, title.ContentType)
	if err != nil {
		return nil, err
	}
	certain, err := q.ListTitlesWithTheSameMetadata(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	excluded, err := q.ListTitlesWithOtherMetadata(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	dismissed, err := q.ListDismissedDuplicates(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	skip := map[int64]bool{mediaID: true}
	for _, id := range append(excluded, dismissed...) {
		skip[id] = true
	}

	found := map[int64]*Duplicate{}
	inLibrary := map[int64]bool{}
	for _, n := range library {
		inLibrary[n.MediaID] = true
	}
	for _, id := range certain {
		if inLibrary[id] && !skip[id] {
			found[id] = &Duplicate{MediaID: id, Certain: true}
		}
	}
	names := distinctNormalized(own)
	for _, n := range library {
		if skip[n.MediaID] {
			continue
		}
		for _, mine := range names {
			s := titlematch.Similarity(mine, n.Normalized)
			if s < SuggestScore && found[n.MediaID] == nil {
				continue
			}
			d := found[n.MediaID]
			if d == nil {
				d = &Duplicate{MediaID: n.MediaID}
				found[n.MediaID] = d
			}
			d.Score = max(d.Score, s)
		}
	}

	out := make([]Duplicate, 0, len(found))
	for _, d := range found {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Certain != out[j].Certain {
			return out[i].Certain
		}
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].MediaID < out[j].MediaID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func distinctNormalized(names []sqlcgen.MediaTitle) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if !seen[n.Normalized] {
			seen[n.Normalized] = true
			out = append(out, n.Normalized)
		}
	}
	return out
}

// DuplicatePair is two library titles that look like the same work.
type DuplicatePair struct {
	A, B    int64
	Certain bool
}

// LibraryDuplicates lists pairs of library titles that are matched to the same metadata entry or share
// a name exactly, certain pairs first. Across the whole library only exact names are compared; near
// names are found per title by Duplicates.
func LibraryDuplicates(ctx context.Context, q *sqlcgen.Queries, limit int) ([]DuplicatePair, error) {
	rows, err := q.ListLibraryDuplicatePairs(ctx, int64(limit))
	if err != nil {
		return nil, err
	}
	out := make([]DuplicatePair, len(rows))
	for i, r := range rows {
		out[i] = DuplicatePair{A: r.MediaA, B: r.MediaB, Certain: r.SameMetadata}
	}
	return out, nil
}

// DismissDuplicate records that two titles aren't the same work, so they aren't suggested again.
func DismissDuplicate(ctx context.Context, q *sqlcgen.Queries, a, b int64) error {
	if a == b {
		return ErrSameTitle
	}
	if a > b {
		a, b = b, a
	}
	return q.DismissDuplicate(ctx, sqlcgen.DismissDuplicateParams{MediaA: a, MediaB: b})
}

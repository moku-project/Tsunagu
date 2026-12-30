package titles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/tagvocab"
)

const (
	RoleGenre = "genre"
	RoleTag   = "tag"
)

const keyProviderOrder = "metadata.provider_order"

// providerOrder is the server's metadata sources, in the order their details win; a failed read is an error, not an empty order.
func providerOrder(ctx context.Context, q *sqlcgen.Queries) ([]string, error) {
	v, err := q.GetSetting(ctx, keyProviderOrder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("metadata source order: %w", err)
	}
	var order []string
	if err := json.Unmarshal([]byte(v), &order); err != nil {
		return nil, fmt.Errorf("metadata source order: %w", err)
	}
	return order, nil
}

// SetProviderOrder records the server's metadata sources; a change resolves every title again.
func SetProviderOrder(ctx context.Context, q *sqlcgen.Queries, order []string) error {
	v, err := json.Marshal(order)
	if err != nil {
		return err
	}
	return q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keyProviderOrder, Value: string(v)})
}

// SetSourceGenres replaces what a source lists as its entry's genres.
func SetSourceGenres(ctx context.Context, q *sqlcgen.Queries, sourceID int64, genres []string) error {
	if err := q.ClearSourceGenres(ctx, sourceID); err != nil {
		return fmt.Errorf("clear genres of source %d: %w", sourceID, err)
	}
	for _, g := range genres {
		if err := q.AddSourceGenre(ctx, sqlcgen.AddSourceGenreParams{SourceID: sourceID, Name: g}); err != nil {
			return fmt.Errorf("add genre %q to source %d: %w", g, sourceID, err)
		}
	}
	return nil
}

// Resolve rebuilds a title's details, genres and tags: providers in order first, then its active source.
func Resolve(ctx context.Context, q *sqlcgen.Queries, mediaID int64) error {
	order, err := providerOrder(ctx, q)
	if err != nil {
		return err
	}
	sources, err := q.ListMediaSources(ctx, mediaID)
	if err != nil {
		return fmt.Errorf("sources of title %d: %w", mediaID, err)
	}
	records, err := q.ListMetadataRecords(ctx, mediaID)
	if err != nil {
		return fmt.Errorf("records of title %d: %w", mediaID, err)
	}
	listed, err := q.ListMetadataTags(ctx, mediaID)
	if err != nil {
		return fmt.Errorf("tags of title %d: %w", mediaID, err)
	}

	byProvider := make(map[string]sqlcgen.MetadataRecord, len(records))
	for _, r := range records {
		byProvider[r.Provider] = r
	}
	var src sqlcgen.MediaSource
	if len(sources) > 0 {
		src = sources[0]
	}
	pick := func(get func(sqlcgen.MetadataRecord) sql.NullString, fromSource sql.NullString) sql.NullString {
		for _, p := range order {
			if r, ok := byProvider[p]; ok {
				if v := get(r); v.Valid && v.String != "" {
					return v
				}
			}
		}
		if fromSource.String == "" {
			return sql.NullString{}
		}
		return fromSource
	}
	// The source is checked on every refresh; a provider's status can be weeks old.
	status := nullStatus(firstOf(src.Status, pick(func(r sqlcgen.MetadataRecord) sql.NullString { return r.Status }, sql.NullString{})).String)
	if err := q.SetResolvedDetails(ctx, sqlcgen.SetResolvedDetailsParams{
		Description: pick(func(r sqlcgen.MetadataRecord) sql.NullString { return r.Description }, sql.NullString{}),
		Status:      status,
		Author:      pick(func(r sqlcgen.MetadataRecord) sql.NullString { return r.Authors }, src.Author),
		Artist:      pick(func(r sqlcgen.MetadataRecord) sql.NullString { return r.Artists }, src.Artist),
		StartYear:   firstYear(order, byProvider),
		ID:          mediaID,
	}); err != nil {
		return fmt.Errorf("resolve details of title %d: %w", mediaID, err)
	}

	var fromSource []string
	if len(sources) > 0 {
		if fromSource, err = q.ListSourceGenres(ctx, src.ID); err != nil {
			return fmt.Errorf("genres of source %d: %w", src.ID, err)
		}
	}
	use := make(map[string]bool, len(order))
	for _, p := range order {
		use[p] = true
	}
	genres, tags := resolveTags(fromSource, listed, use)
	return writeTags(ctx, q, mediaID, genres, tags)
}

// firstYear is the start year of the first provider in order that knows it.
func firstYear(order []string, byProvider map[string]sqlcgen.MetadataRecord) sql.NullInt64 {
	for _, p := range order {
		if r, ok := byProvider[p]; ok && r.StartYear.Valid {
			return r.StartYear
		}
	}
	return sql.NullInt64{}
}

type weighted struct {
	name   string
	weight int64
}

// resolveTags maps the source's genres and the providers' names onto the vocabulary. A name anyone calls a genre is a genre.
func resolveTags(fromSource []string, listed []sqlcgen.MetadataTag, use map[string]bool) ([]string, []weighted) {
	var genres []string
	isGenre := map[string]bool{}
	addGenre := func(name string, only tagvocab.Kind) {
		for _, c := range tagvocab.Expand(name) {
			if !isGenre[c.Name] && (only == "" || c.Kind == only) {
				isGenre[c.Name] = true
				genres = append(genres, c.Name)
			}
		}
	}
	for _, g := range fromSource {
		addGenre(g, "")
	}
	for _, t := range listed {
		if use[t.Provider] && t.Role == RoleGenre {
			addGenre(t.Name, "")
		}
	}
	// A title nobody names genres for takes them from its tags.
	if len(genres) == 0 {
		for _, t := range listed {
			if use[t.Provider] && t.Role == RoleTag && !t.Spoiler {
				addGenre(t.Name, tagvocab.Genre)
			}
		}
	}
	tagAt := map[string]int{}
	var tags []weighted
	for _, t := range listed {
		if !use[t.Provider] || t.Role != RoleTag || t.Spoiler {
			continue
		}
		for _, c := range tagvocab.Expand(t.Name) {
			if isGenre[c.Name] {
				continue
			}
			if i, seen := tagAt[c.Name]; seen {
				tags[i].weight = max(tags[i].weight, t.Weight)
				continue
			}
			tagAt[c.Name] = len(tags)
			tags = append(tags, weighted{c.Name, t.Weight})
		}
	}
	return genres, tags
}

func writeTags(ctx context.Context, q *sqlcgen.Queries, mediaID int64, genres []string, tags []weighted) error {
	if err := q.ClearGenresForMedia(ctx, mediaID); err != nil {
		return fmt.Errorf("clear genres of title %d: %w", mediaID, err)
	}
	for _, name := range genres {
		g, err := q.CreateGenre(ctx, name)
		if err != nil {
			return fmt.Errorf("create genre %q: %w", name, err)
		}
		if err := q.AddGenreToMedia(ctx, sqlcgen.AddGenreToMediaParams{MediaID: mediaID, GenreID: g.ID}); err != nil {
			return fmt.Errorf("add genre %q to title %d: %w", name, mediaID, err)
		}
	}
	if err := q.ClearTagsForMedia(ctx, mediaID); err != nil {
		return fmt.Errorf("clear tags of title %d: %w", mediaID, err)
	}
	for _, t := range tags {
		row, err := q.CreateTag(ctx, t.name)
		if err != nil {
			return fmt.Errorf("create tag %q: %w", t.name, err)
		}
		if err := q.AddTagToMedia(ctx, sqlcgen.AddTagToMediaParams{MediaID: mediaID, TagID: row.ID, Weight: t.weight}); err != nil {
			return fmt.Errorf("add tag %q to title %d: %w", t.name, mediaID, err)
		}
	}
	return nil
}

// Bump resolveVersion when the tag vocabulary or Resolve changes, so every title is resolved again once.
const (
	resolveVersion  = 4
	keyResolvedWith = "metadata.resolved_with"
	resolveBatch    = 200
)

// ResolveAll resolves every title again once the vocabulary or provider order changes; it reports whether it ran.
func (s *Store) ResolveAll(ctx context.Context) (bool, error) {
	q := sqlcgen.New(s.db)
	providers, err := providerOrder(ctx, q)
	if err != nil {
		return false, err
	}
	order, _ := json.Marshal(providers)
	stamp := fmt.Sprintf("v%d %s", resolveVersion, order)
	if v, err := q.GetSetting(ctx, keyResolvedWith); err == nil && v == stamp {
		return false, nil
	}
	ids, err := q.ListMediaIDs(ctx)
	if err != nil {
		return false, err
	}
	// In batches, so other writers aren't locked out for the whole pass.
	for start := 0; start < len(ids); start += resolveBatch {
		if start > 0 && !db.LetWritersIn(ctx) {
			return false, ctx.Err()
		}
		batch := ids[start:min(start+resolveBatch, len(ids))]
		if err := s.tx(ctx, func(_ *sql.Tx, q *sqlcgen.Queries) error {
			for _, id := range batch {
				if err := Resolve(ctx, q, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return false, err
		}
	}
	if err := q.DeleteUnusedGenres(ctx); err != nil {
		return false, err
	}
	if err := q.DeleteUnusedTags(ctx); err != nil {
		return false, err
	}
	return true, q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keyResolvedWith, Value: stamp})
}

func firstOf(vals ...sql.NullString) sql.NullString {
	for _, v := range vals {
		if v.Valid && v.String != "" {
			return v
		}
	}
	return sql.NullString{}
}

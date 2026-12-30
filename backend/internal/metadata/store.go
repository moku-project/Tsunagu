package metadata

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/titles"
)

// WriteCandidate stores a provider's match for a title and resolves the title again.
func WriteCandidate(ctx context.Context, qtx *sqlcgen.Queries, mediaID int64, c Candidate, confidence float64, locked bool) error {
	provider := c.Provider
	if old, err := qtx.GetMetadataLink(ctx, sqlcgen.GetMetadataLinkParams{MediaID: mediaID, Provider: provider}); err == nil && old.CoverUrl != c.CoverURL {
		if err := qtx.ClearFilledMediaCover(ctx, sqlcgen.ClearFilledMediaCoverParams{ID: mediaID, CoverPath: old.CoverUrl}); err != nil {
			return err
		}
	}
	if err := qtx.UpsertMetadataRecord(ctx, sqlcgen.UpsertMetadataRecordParams{
		MediaID:     mediaID,
		Provider:    provider,
		Description: nullString(c.Description),
		Status:      nullString(c.Status),
		Authors:     nullString(strings.Join(c.Authors, ", ")),
		Artists:     nullString(strings.Join(c.Artists, ", ")),
		CoverUrl:    nullString(c.CoverURL),
		StartYear:   sql.NullInt64{Int64: int64(c.StartYear), Valid: c.StartYear > 0},
		IsAdult:     c.IsAdult,
		AnilistID:   c.AniListID,
		Digest:      c.Digest(),
	}); err != nil {
		return fmt.Errorf("record %s for media %d: %w", provider, mediaID, err)
	}
	if err := setProviderTags(ctx, qtx, mediaID, provider, c); err != nil {
		return err
	}
	if err := qtx.GapFillMediaCover(ctx, sqlcgen.GapFillMediaCoverParams{CoverPath: c.CoverURL, ID: mediaID}); err != nil {
		return fmt.Errorf("fill cover of media %d: %w", mediaID, err)
	}
	locks := int64(0)
	if locked {
		locks = 1
	}
	if _, err := qtx.UpsertMetadataLink(ctx, sqlcgen.UpsertMetadataLinkParams{
		MediaID:     mediaID,
		Provider:    provider,
		ProviderID:  c.ProviderID,
		ProviderUrl: c.URL,
		CoverUrl:    c.CoverURL,
		Confidence:  confidence,
		Locked:      locks,
		Title:       c.PrimaryTitle,
	}); err != nil {
		return err
	}
	if err := titles.SetMetadataNames(ctx, qtx, mediaID, provider, c.Names); err != nil {
		return err
	}
	return titles.Resolve(ctx, qtx, mediaID)
}

// setProviderTags replaces the genres and tags a provider lists for a title.
func setProviderTags(ctx context.Context, q *sqlcgen.Queries, mediaID int64, provider string, c Candidate) error {
	if err := q.ClearMetadataTags(ctx, sqlcgen.ClearMetadataTagsParams{MediaID: mediaID, Provider: provider}); err != nil {
		return fmt.Errorf("clear %s tags of media %d: %w", provider, mediaID, err)
	}
	add := func(name, role string, weight int, spoiler bool) error {
		if name == "" {
			return nil
		}
		if err := q.AddMetadataTag(ctx, sqlcgen.AddMetadataTagParams{
			MediaID: mediaID, Provider: provider, Name: name, Role: role, Weight: int64(weight), Spoiler: spoiler,
		}); err != nil {
			return fmt.Errorf("add %s %q to media %d: %w", role, name, mediaID, err)
		}
		return nil
	}
	for _, g := range c.Genres {
		if err := add(g, titles.RoleGenre, 0, false); err != nil {
			return err
		}
	}
	for _, t := range c.Tags {
		if err := add(t.Name, titles.RoleTag, t.Weight, t.Spoiler); err != nil {
			return err
		}
	}
	return nil
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func contentTypeOf(media sqlcgen.Medium) ContentType {
	switch media.ContentType {
	case "anime":
		return Anime
	case "novel":
		return Novel
	default:
		return Manga
	}
}

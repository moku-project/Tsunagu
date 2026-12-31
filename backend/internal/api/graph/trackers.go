package graph

import (
	"context"
	"strconv"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/tracker"
)

func toTracker(i tracker.Info) *model.Tracker {
	m := &model.Tracker{
		Key:           i.Key,
		Name:          i.Name,
		Configured:    i.Configured,
		IsLoggedIn:    i.IsLoggedIn,
		ScoreOptions:  i.ScoreOptions,
		StatusOptions: trackStatusOptions(),

		SupportsLibraryImport: i.SupportsLibraryImport,
		ContentTypes:          contentTypes(i.ContentTypes),
	}
	if m.ScoreOptions == nil {
		m.ScoreOptions = []string{}
	}
	if i.AuthURL != "" {
		v := i.AuthURL
		m.AuthURL = &v
	}
	if u := proxyImageURL(i.IconURL); u != "" {
		m.IconURL = &u
	}
	if i.Username != "" {
		v := i.Username
		m.Username = &v
	}
	return m
}

func trackStatusOptions() []*model.TrackStatus {
	out := make([]*model.TrackStatus, 0, len(tracker.AllStatuses))
	for _, s := range tracker.AllStatuses {
		out = append(out, &model.TrackStatus{Value: int32(s), Name: s.String(), AnimeName: s.AnimeString()})
	}
	return out
}

func toTrackSearchResult(r tracker.SearchResult) *model.TrackSearchResult {
	m := &model.TrackSearchResult{
		RemoteID: r.RemoteID,
		Title:    r.Title,
		URL:      r.URL,
	}
	if u := proxyImageURL(r.CoverURL); u != "" {
		m.CoverURL = &u
	}
	if r.Summary != "" {
		v := r.Summary
		m.Summary = &v
	}
	if r.TotalChapters > 0 {
		v := int32(r.TotalChapters)
		m.TotalChapters = &v
	}
	if r.PublishingStatus != "" {
		v := r.PublishingStatus
		m.PublishingStatus = &v
	}
	if r.MediaType != "" {
		v := r.MediaType
		m.MediaType = &v
	}
	return m
}

func (r *Resolver) toTrackLinks(ctx context.Context, links []sqlcgen.TrackerLink) []*model.TrackLink {
	out := make([]*model.TrackLink, 0, len(links))
	for _, l := range links {
		if key := r.Tk.KeyForAccountID(ctx, l.TrackerAccountID); key != "" {
			out = append(out, toTrackLink(l, key))
		}
	}
	return out
}

func toTrackLink(l sqlcgen.TrackerLink, trackerKey string) *model.TrackLink {
	return &model.TrackLink{
		ID:              strconv.FormatInt(l.ID, 10),
		MediaID:         strconv.FormatInt(l.MediaID, 10),
		TrackerKey:      trackerKey,
		RemoteID:        l.ExternalTrackerID,
		Title:           l.TrackerTitle,
		URL:             l.RemoteUrl,
		Status:          int32(l.Status),
		StatusName:      tracker.Status(l.Status).String(),
		LastChapterRead: l.LastChapterRead,
		TotalChapters:   int32(l.TotalChapters),
		Score:           l.Score,
		StartedAt:       nullTimePtr(l.StartedAt),
		FinishedAt:      nullTimePtr(l.FinishedAt),
		Private:         l.Private != 0,
		LastSyncedAt:    nullTimePtr(l.LastSyncedAt),
	}
}

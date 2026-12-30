package graph

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/config"
	"tsunagu/backend/internal/contentfilter"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/flaresolverr"
	"tsunagu/backend/internal/metadata"
	"tsunagu/backend/internal/metadata/dataset"
	"tsunagu/backend/internal/sandbox"
	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
	"tsunagu/backend/internal/titles"
	"tsunagu/backend/internal/webui"
)

func toContentFilterRule(r contentfilter.Rule) *model.ContentFilterRule {
	bl := model.ContentBlockLevelModerate
	if r.BlockLevel == 2 {
		bl = model.ContentBlockLevelStrict
	}
	return &model.ContentFilterRule{
		ID:         strconv.FormatInt(r.ID, 10),
		Category:   r.Category,
		Field:      model.FilterField(strings.ToUpper(r.Field)),
		Keyword:    r.Keyword,
		MinWeight:  int32(r.MinWeight),
		BlockLevel: bl,
		IsDefault:  r.IsDefault,
	}
}

func toServerSetting(s config.EffectiveSetting) *model.ServerSetting {
	return &model.ServerSetting{
		Key:         s.Key,
		Value:       s.Value,
		Default:     s.Default,
		Type:        model.SettingType(s.Type),
		Kind:        model.SettingKind(s.Kind),
		Scope:       model.SettingScope(s.Scope),
		Source:      model.SettingSource(s.Source),
		Editable:    s.Editable,
		Description: s.Description,
	}
}

func toCloudflareSolver(s flaresolverr.Status) *model.CloudflareSolver {
	return &model.CloudflareSolver{
		Mode:                model.SolverMode(strings.ToUpper(s.Mode)),
		State:               model.SolverState(s.State),
		DownloadProgress:    s.Progress,
		Version:             s.Version,
		URL:                 s.URL,
		Reachable:           s.Reachable,
		Error:               s.Error,
		SupportedOnPlatform: s.Supported,
	}
}

func toMetadataMatch(l sqlcgen.MetadataLink) *model.MetadataMatch {
	var coverURL *string
	if l.CoverUrl != "" {
		coverURL = &l.CoverUrl
	}
	return &model.MetadataMatch{
		MediaID:    strconv.FormatInt(l.MediaID, 10),
		Provider:   l.Provider,
		ProviderID: l.ProviderID,
		Title:      l.Title,
		URL:        l.ProviderUrl,
		CoverURL:   coverURL,
		Confidence: l.Confidence,
		Locked:     l.Locked != 0,
		MatchedAt:  l.MatchedAt,
	}
}

func toMetadataCandidate(c metadata.Candidate) *model.MetadataCandidate {
	m := &model.MetadataCandidate{
		Provider:   c.Provider,
		ProviderID: c.ProviderID,
		Title:      c.PrimaryTitle,
		URL:        c.URL,
		Genres:     c.Genres,
	}
	if m.Genres == nil {
		m.Genres = []string{}
	}
	if c.CoverURL != "" {
		v := c.CoverURL
		m.CoverURL = &v
	}
	if c.Description != "" {
		v := c.Description
		m.Description = &v
	}
	if c.Status != "" {
		v := c.Status
		m.Status = &v
	}
	if c.StartYear > 0 {
		v := int32(c.StartYear)
		m.StartYear = &v
	}
	return m
}

func proxyImageURL(absURL string) string {
	if absURL == "" {
		return ""
	}
	return "/proxy/img/" + base64.URLEncoding.EncodeToString([]byte(absURL))
}

func nullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func nullFloat64Ptr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func nullBoolPtr(v sql.NullBool) *bool {
	if !v.Valid {
		return nil
	}
	return &v.Bool
}

func nullTimePtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	return &v.Time
}

func nullInt64Int32Ptr(v sql.NullInt64) *int32 {
	if !v.Valid {
		return nil
	}
	n := int32(v.Int64)
	return &n
}

func nullInt64Float64Ptr(v sql.NullInt64) *float64 {
	if !v.Valid {
		return nil
	}
	f := float64(v.Int64)
	return &f
}

func nullInt64Ptr(v sql.NullInt64) *string {
	if !v.Valid {
		return nil
	}
	s := strconv.FormatInt(v.Int64, 10)
	return &s
}

func epochToTimePtr(v sql.NullInt64) *time.Time {
	if !v.Valid || v.Int64 == 0 {
		return nil
	}
	t := time.Unix(v.Int64, 0).UTC()
	return &t
}

func contentType(s string) model.ContentType {
	if c := model.ContentType(strings.ToUpper(s)); c.IsValid() {
		return c
	}
	return model.ContentTypeManga
}

func contentTypeToString(c *model.ContentType) string {
	if c == nil || !c.IsValid() {
		return ""
	}
	return strings.ToLower(string(*c))
}

func toRepository(r sqlcgen.Repository) *model.Repository {
	return &model.Repository{
		ID:           strconv.FormatInt(r.ID, 10),
		IndexURL:     r.IndexUrl,
		Name:         nullStringPtr(r.Name),
		ContentType:  contentType(r.ContentType),
		AddedAt:      r.AddedAt,
		LastSyncedAt: nullTimePtr(r.LastSyncedAt),
	}
}

func extensionDisplayName(name, lang string) string {
	if lang == "" || lang == "all" {
		return name
	}
	return name + " (" + strings.ToUpper(lang) + ")"
}

func toExtension(e sqlcgen.Extension) *model.Extension {
	var iconURL *string
	if e.IconUrl.Valid && e.IconUrl.String != "" {
		u := fmt.Sprintf("/proxy/icon/%d", e.ID)
		iconURL = &u
	}
	return &model.Extension{
		ID:               strconv.FormatInt(e.ID, 10),
		RepositoryID:     strconv.FormatInt(e.RepositoryID, 10),
		PackageName:      e.PackageName,
		Name:             e.Name,
		Version:          e.Version,
		ContentType:      contentType(e.ContentType),
		Lang:             e.Lang,
		IconURL:          iconURL,
		ApkURL:           &e.ApkUrl,
		JarURL:           nullStringPtr(e.JarUrl),
		JarPath:          nullStringPtr(e.JarPath),
		Installed:        e.Installed,
		Enabled:          e.Enabled,
		DiscoveredAt:     e.DiscoveredAt,
		InstalledAt:      nullTimePtr(e.InstalledAt),
		InstalledVersion: nullStringPtr(e.InstalledVersion),
		NeedsUpdate:      nullBoolPtr(e.NeedsUpdate),
		IsNsfw:           e.IsNsfw,
		DisplayName:      extensionDisplayName(e.Name, e.Lang),
		SupportsLatest:   e.SupportsLatest,
		BaseURL:          nonEmptyPtr(e.BaseUrl),
	}
}

func toMedia(l sqlcgen.Medium) *model.Media {
	var thumbnailURL *string
	if (l.CoverOverride.Valid && l.CoverOverride.String != "") ||
		(l.CoverPath.Valid && l.CoverPath.String != "") ||
		(l.CoverLocalPath.Valid && l.CoverLocalPath.String != "") {

		u := fmt.Sprintf("/proxy/cover/%d", l.ID)
		thumbnailURL = &u
	}
	sourceName := l.ExtensionName
	if sourceName == "" {
		sourceName = "Unknown source"
	}
	return &model.Media{
		ID:                 strconv.FormatInt(l.ID, 10),
		ExtensionID:        nullInt64Ptr(l.ExtensionID),
		ExtensionName:      l.ExtensionName,
		SourceName:         sourceName,
		ExternalID:         l.ExternalID,
		ContentType:        contentType(l.ContentType),
		Title:              l.Title,
		ThumbnailURL:       thumbnailURL,
		HasCoverOverride:   l.CoverOverride.Valid && l.CoverOverride.String != "",
		Status:             nullStringPtr(l.Status),
		Author:             nullStringPtr(l.Author),
		Artist:             nullStringPtr(l.Artist),
		DetailsFetchedAt:   nullTimePtr(l.DetailsFetchedAt),
		ExtensionRemovedAt: nullTimePtr(l.ExtensionRemovedAt),
		AddedAt:            nullTimePtr(l.AddedAt),
		LastViewedAt:       nullTimePtr(l.LastViewedAt),
		InLibrary:          l.AddedAt.Valid,
	}
}

func toChapter(c sqlcgen.Chapter) *model.Chapter {
	var scanlator *string
	if c.Scanlator != "" {
		v := c.Scanlator
		scanlator = &v
	}
	return &model.Chapter{
		ID:          strconv.FormatInt(c.ID, 10),
		MediaID:     strconv.FormatInt(c.MediaID, 10),
		ExternalID:  c.ExternalID,
		Title:       nullStringPtr(c.Title),
		Number:      nullFloat64Ptr(c.Number),
		SourceOrder: nullInt64Int32Ptr(c.SourceOrder),
		Scanlator:   scanlator,
		UploadedAt:  epochToTimePtr(c.UploadedAt),
		Bookmarked:  c.Bookmarked,
		SourceID:    strconv.FormatInt(c.SourceID, 10),
	}
}

func toReadingProgress(p sqlcgen.ReadingProgress) *model.ReadingProgress {
	return &model.ReadingProgress{
		ID:              strconv.FormatInt(p.ID, 10),
		MediaID:         strconv.FormatInt(p.MediaID, 10),
		ChapterID:       strconv.FormatInt(p.ChapterID, 10),
		Progress:        p.Progress,
		Completed:       p.Completed,
		PositionSeconds: nullFloat64Ptr(p.PositionSeconds),
		DurationSeconds: nullFloat64Ptr(p.DurationSeconds),
		UpdatedAt:       p.UpdatedAt,
	}
}

func downloadStatus(s string) model.DownloadStatus {
	switch s {
	case "queued":
		return model.DownloadStatusQueued
	case "downloading":
		return model.DownloadStatusDownloading
	case "done":
		return model.DownloadStatusDone
	case "failed":
		return model.DownloadStatusFailed
	}
	return model.DownloadStatusQueued
}

func toDownloadFields(id, chapterID, mediaID int64, status string, progress float64, downloadedBytes sql.NullInt64, bytesPerSec sql.NullFloat64, errStr sql.NullString, createdAt time.Time, completedAt sql.NullTime) *model.Download {
	var finalSize *float64
	if status == "done" {
		finalSize = nullInt64Float64Ptr(downloadedBytes)
	}
	return &model.Download{
		ID:              strconv.FormatInt(id, 10),
		MediaID:         strconv.FormatInt(mediaID, 10),
		ChapterID:       strconv.FormatInt(chapterID, 10),
		Status:          downloadStatus(status),
		Progress:        progress,
		DownloadedBytes: nullInt64Float64Ptr(downloadedBytes),
		BytesPerSec:     nullFloat64Ptr(bytesPerSec),
		FinalSizeBytes:  finalSize,
		Error:           nullStringPtr(errStr),
		CreatedAt:       createdAt,
		CompletedAt:     nullTimePtr(completedAt),
	}
}

func parseID(id string) (int64, error) {
	return strconv.ParseInt(id, 10, 64)
}

func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (r *Resolver) extensionClient(ctx context.Context, extensionID string) (sqlcgen.Extension, *sandbox.Client, error) {
	ext, err := r.resolveExtension(ctx, extensionID)
	if err != nil {
		return ext, nil, err
	}
	c, err := r.Sc.Ensure(ctx)
	return ext, c, err
}

func firstPageOr(page *int32) int32 {
	if page != nil && *page >= 1 {
		return *page
	}
	return 1
}

func (r *Resolver) resolveExtension(ctx context.Context, extensionID string) (sqlcgen.Extension, error) {
	if id, err := parseID(extensionID); err == nil {
		ext, err := r.Q.GetExtension(ctx, id)
		if err != nil {
			return sqlcgen.Extension{}, fmt.Errorf("lookup extension %d: %w", id, err)
		}
		return ext, nil
	}
	ext, err := r.Q.GetExtensionByPackageName(ctx, extensionID)
	if err != nil {
		return sqlcgen.Extension{}, fmt.Errorf("lookup extension %q: %w", extensionID, err)
	}
	return ext, nil
}

func toFolder(f sqlcgen.Folder) *model.Folder {
	var parentID *string
	if f.ParentFolderID.Valid {
		s := strconv.FormatInt(f.ParentFolderID.Int64, 10)
		parentID = &s
	}
	return &model.Folder{
		ID:                strconv.FormatInt(f.ID, 10),
		Name:              f.Name,
		Kind:              f.Kind,
		SystemKey:         nullStringPtr(f.SystemKey),
		ParentFolderID:    parentID,
		SortOrder:         int32(f.SortOrder),
		IncludeInUpdate:   f.IncludeInUpdate != 0,
		IncludeInDownload: f.IncludeInDownload != 0,
		ContentTypes:      folderContentTypes(f.ContentTypes),
	}
}

func (r *Resolver) toSearchResponse(ctx context.Context, ext sqlcgen.Extension, resp *sandboxv1.SearchResponse) (*model.SearchResponse, error) {
	var kept []*sandboxv1.EntrySummary
	listings := make([]titles.Listing, 0, len(resp.Results))
	for _, res := range resp.Results {
		if !r.Cf.BrowseAllowed(res.Title, res.GetGenres()) {
			continue
		}
		kept = append(kept, res)
		listings = append(listings, titles.Listing{Extension: ext, ExternalID: res.SourceEntryId, Title: res.Title, CoverURL: res.CoverUrl, Genres: res.GetGenres()})
	}
	found, err := r.Sy.RecordListings(ctx, listings)
	if err != nil {
		return nil, fmt.Errorf("record search results: %w", err)
	}
	results := make([]*model.Media, 0, len(found))
	for i, f := range found {
		results = append(results, r.listedMedia(ext, f, kept[i].Title))
	}
	return &model.SearchResponse{Results: results, HasNextPage: resp.HasNextPage}, nil
}

func (r *Resolver) listedMedia(ext sqlcgen.Extension, f titles.Found, listedTitle string) *model.Media {
	m := toMedia(f.Title)
	if f.Source.Priority != 0 {
		extID := strconv.FormatInt(ext.ID, 10)
		m.ExtensionID, m.ExtensionName, m.ExternalID = &extID, ext.Name, f.Source.ExternalID
		if listedTitle != "" {
			m.Title = listedTitle
		}
	}
	return m
}

func contentTypes(kinds []string) []model.ContentType {
	out := []model.ContentType{}
	for _, k := range kinds {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, contentType(k))
		}
	}
	return out
}

func folderContentTypes(s string) []model.ContentType {
	return contentTypes(strings.Split(s, ","))
}

func folderContentTypesToString(cts []model.ContentType) string {
	seen := map[string]bool{}
	parts := []string{}
	for _, c := range cts {
		if s := contentTypeToString(&c); s != "" && !seen[s] {
			seen[s] = true
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, ",")
}

// nonEmptyPtr returns nil for an empty string.
func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func webUIStatus(st webui.Status) *model.WebUIStatus {
	opt := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	out := &model.WebUIStatus{
		Enabled:       st.Enabled,
		Custom:        st.Custom,
		Version:       opt(st.Version),
		LatestVersion: opt(st.Latest),
		Updating:      st.Updating,
		Error:         opt(st.Error),
	}
	if !st.LastChecked.IsZero() {
		t := st.LastChecked
		out.LastCheckedAt = &t
	}
	return out
}

func toMediaSource(row sqlcgen.ListSourcesOfTitlesRow) *model.MediaSource {
	s := row.MediaSource
	var extID *string
	if s.ExtensionID.Valid {
		v := strconv.FormatInt(s.ExtensionID.Int64, 10)
		extID = &v
	}
	return &model.MediaSource{
		ID:                 strconv.FormatInt(s.ID, 10),
		Kind:               s.Kind,
		ExtensionID:        extID,
		ExtensionName:      s.ExtensionName,
		PackageName:        s.PackageName,
		ExternalID:         s.ExternalID,
		Title:              s.Title,
		CoverURL:           nullStringPtr(s.CoverUrl),
		Description:        nullStringPtr(s.Description),
		Status:             nullStringPtr(s.Status),
		Author:             nullStringPtr(s.Author),
		Artist:             nullStringPtr(s.Artist),
		Active:             s.Priority == 0,
		Priority:           int32(s.Priority),
		ChapterCount:       int32(row.ChapterCount),
		Available:          row.Available,
		ExtensionRemovedAt: nullTimePtr(s.ExtensionRemovedAt),
		ChaptersSyncedAt:   nullTimePtr(s.ChaptersSyncedAt),
		AddedAt:            s.AddedAt,
	}
}

// providerOr is the provider asked for, or AniList when none was.
func providerOr(p *string) string {
	if p == nil || *p == "" {
		return metadata.AniList
	}
	return *p
}

func (r *Resolver) toMetadataSource(ctx context.Context, src metadata.Source) *model.MetadataSource {
	out := &model.MetadataSource{
		Key:        src.Key,
		Label:      src.Label,
		Site:       src.Site,
		Searchable: src.Lookup != nil,
		Optional:   src.Optional,
		Enabled:    r.Md.Enabled(ctx, src),
	}
	if src.Credit != "" {
		out.Credit, out.CreditURL = &src.Credit, &src.CreditURL
	}
	for _, ct := range src.Covers {
		out.Covers = append(out.Covers, contentType(string(ct)))
	}
	if im := r.Imports[src.Key]; im != nil {
		st := im.Status(ctx)
		d := &model.MetadataDownload{Running: st.Running, EveryDays: int32(st.Every / (24 * time.Hour)), Matched: int32(st.Matched), NextRunAt: st.NextRunAt, Skipped: st.Skipped,
			Keep: st.Keep, Kept: st.Kept}
		if st.Size > 0 {
			size := float64(st.Size)
			d.Size = &size
		}
		if st.Error != "" {
			d.Error = &st.Error
		}
		if st.Step != "" {
			step := model.MetadataDownloadStep(strings.ToUpper(string(st.Step)))
			d.Step = &step
		}
		if st.Step == dataset.StepDownload {
			d.Progress = &st.Progress
		}
		if !st.ImportedAt.IsZero() {
			d.LastImportedAt = &st.ImportedAt
		}
		out.Download = d
	}
	return out
}

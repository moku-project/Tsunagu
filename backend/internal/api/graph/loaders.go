package graph

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vikstrous/dataloadgen"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/metadata"
)

type Loaders struct {
	ChapterCountByMedia    *dataloadgen.Loader[int64, int32]
	UnreadCountByMedia     *dataloadgen.Loader[int64, int32]
	DownloadedCountByMedia *dataloadgen.Loader[int64, int32]
	BookmarkedCountByMedia *dataloadgen.Loader[int64, int32]
	TagsByMedia            *dataloadgen.Loader[int64, []string]
	GenresByMedia          *dataloadgen.Loader[int64, []string]
	DescriptionByMedia     *dataloadgen.Loader[int64, string]
	ProgressByMedia        *dataloadgen.Loader[int64, []sqlcgen.ReadingProgress]
	FoldersByMedia         *dataloadgen.Loader[int64, []sqlcgen.Folder]
	NextUnreadByMedia      *dataloadgen.Loader[int64, *sqlcgen.Chapter]
	LatestChapterByMedia   *dataloadgen.Loader[int64, *sqlcgen.Chapter]
	LastReadAtByMedia      *dataloadgen.Loader[int64, *time.Time]
	LatestSeenAtByMedia    *dataloadgen.Loader[int64, *time.Time]
	ExtensionByID          *dataloadgen.Loader[int64, *sqlcgen.Extension]
	MediaByID              *dataloadgen.Loader[int64, *sqlcgen.Medium]
	TrackLinksByMedia      *dataloadgen.Loader[int64, []sqlcgen.TrackerLink]
	MetadataLinkByMedia    *dataloadgen.Loader[int64, *sqlcgen.MetadataLink]

	ProgressByChapter        *dataloadgen.Loader[int64, *sqlcgen.ReadingProgress]
	LatestDownloadByChapter  *dataloadgen.Loader[int64, *sqlcgen.Download]
	DownloadedPagesByChapter *dataloadgen.Loader[int64, int32]

	DownloadedByChapter *dataloadgen.Loader[int64, bool]
	ChapterByID         *dataloadgen.Loader[int64, *sqlcgen.Chapter]
	PdfByChapter        *dataloadgen.Loader[int64, bool]

	DownloadFolderPathByMedia *dataloadgen.Loader[int64, *string]
	SourcesByMedia            *dataloadgen.Loader[int64, []sqlcgen.ListSourcesOfTitlesRow]
	NamesByMedia              *dataloadgen.Loader[int64, []sqlcgen.MediaTitle]
}

type loadersCtxKey struct{}

func NewLoaders(q *sqlcgen.Queries) *Loaders {
	return &Loaders{
		ChapterCountByMedia: dataloadgen.NewLoader(one(q.CountChaptersByMediaIDs,
			func(r sqlcgen.CountChaptersByMediaIDsRow) (int64, int32) { return r.MediaID, int32(r.ChapterCount) })),
		UnreadCountByMedia: dataloadgen.NewLoader(one(q.CountUnreadChaptersByMediaIDs,
			func(r sqlcgen.CountUnreadChaptersByMediaIDsRow) (int64, int32) {
				return r.MediaID, int32(r.UnreadCount)
			})),
		DownloadedCountByMedia: dataloadgen.NewLoader(one(q.CountDownloadedChaptersByMediaIDs,
			func(r sqlcgen.CountDownloadedChaptersByMediaIDsRow) (int64, int32) {
				return r.MediaID, int32(r.DownloadCount)
			})),
		BookmarkedCountByMedia: dataloadgen.NewLoader(one(q.CountBookmarkedChaptersByMediaIDs,
			func(r sqlcgen.CountBookmarkedChaptersByMediaIDsRow) (int64, int32) {
				return r.MediaID, int32(r.BookmarkCount)
			})),
		TagsByMedia: dataloadgen.NewLoader(many(q.ListTagsByMediaIDs,
			func(r sqlcgen.ListTagsByMediaIDsRow) (int64, string) { return r.MediaID, r.Name })),
		GenresByMedia: dataloadgen.NewLoader(many(q.ListGenresByMediaIDs,
			func(r sqlcgen.ListGenresByMediaIDsRow) (int64, string) { return r.MediaID, r.Name })),
		DescriptionByMedia: dataloadgen.NewLoader(one(q.ListDescriptionsByMediaIDs,
			func(r sqlcgen.ListDescriptionsByMediaIDsRow) (int64, string) { return r.ID, r.Description })),
		ProgressByMedia: dataloadgen.NewLoader(many(q.ListReadingProgressByMediaIDs,
			func(r sqlcgen.ReadingProgress) (int64, sqlcgen.ReadingProgress) { return r.MediaID, r })),
		SourcesByMedia: dataloadgen.NewLoader(many(q.ListSourcesOfTitles,
			func(r sqlcgen.ListSourcesOfTitlesRow) (int64, sqlcgen.ListSourcesOfTitlesRow) {
				return r.MediaSource.MediaID, r
			})),
		NamesByMedia: dataloadgen.NewLoader(many(q.ListTitleNamesByMediaIDs,
			func(r sqlcgen.MediaTitle) (int64, sqlcgen.MediaTitle) { return r.MediaID, r })),
		FoldersByMedia: dataloadgen.NewLoader(many(q.ListFoldersByMediaIDs, folderOfRow)),
		NextUnreadByMedia: dataloadgen.NewLoader(one(q.NextUnreadChapterByMediaIDs,
			func(r sqlcgen.Chapter) (int64, *sqlcgen.Chapter) { return r.MediaID, &r })),
		LatestChapterByMedia: dataloadgen.NewLoader(one(q.LatestChapterByMediaIDs,
			func(r sqlcgen.Chapter) (int64, *sqlcgen.Chapter) { return r.MediaID, &r })),
		LastReadAtByMedia: dataloadgen.NewLoader(one(q.LatestReadingProgressByMediaIDs,
			func(r sqlcgen.ReadingProgress) (int64, *time.Time) { return r.MediaID, &r.UpdatedAt })),
		LatestSeenAtByMedia: dataloadgen.NewLoader(one(q.LatestSeenChapterByMediaIDs,
			func(r sqlcgen.Chapter) (int64, *time.Time) { return r.MediaID, nullTimePtr(r.FirstSeenAt) })),
		ExtensionByID: dataloadgen.NewLoader(one(q.GetExtensionsByIDs,
			func(r sqlcgen.Extension) (int64, *sqlcgen.Extension) { return r.ID, &r })),
		MediaByID: dataloadgen.NewLoader(one(q.ListMediaByIDs,
			func(r sqlcgen.Medium) (int64, *sqlcgen.Medium) { return r.ID, &r })),
		TrackLinksByMedia: dataloadgen.NewLoader(many(q.ListTrackerLinksByMediaIDs,
			func(r sqlcgen.TrackerLink) (int64, sqlcgen.TrackerLink) { return r.MediaID, r })),
		MetadataLinkByMedia: dataloadgen.NewLoader(one(anilistLinks(q),
			func(r sqlcgen.MetadataLink) (int64, *sqlcgen.MetadataLink) { return r.MediaID, &r })),
		ProgressByChapter: dataloadgen.NewLoader(one(q.ListReadingProgressByChapterIDs,
			func(r sqlcgen.ReadingProgress) (int64, *sqlcgen.ReadingProgress) { return r.ChapterID, &r })),
		LatestDownloadByChapter: dataloadgen.NewLoader(one(q.GetLatestDownloadsByChapterIDs,
			func(r sqlcgen.Download) (int64, *sqlcgen.Download) { return r.ChapterID, &r })),
		DownloadedPagesByChapter: dataloadgen.NewLoader(one(q.CountDownloadedPagesByChapterIDs,
			func(r sqlcgen.CountDownloadedPagesByChapterIDsRow) (int64, int32) {
				return r.ChapterID, int32(r.PageCount)
			})),
		DownloadedByChapter: dataloadgen.NewLoader(downloadedByChapterFn(q)),
		ChapterByID:         dataloadgen.NewLoader(chapterByIDFn(q)),
		PdfByChapter: dataloadgen.NewLoader(one(q.ListFirstMangaPagePathsByChapterIDs,
			func(r sqlcgen.ListFirstMangaPagePathsByChapterIDsRow) (int64, bool) {
				return r.ChapterID, isPdfPage(r.LocalPath)
			})),

		DownloadFolderPathByMedia: dataloadgen.NewLoader(downloadFolderPathByMediaFn(q)),
	}
}

func WithLoaders(ctx context.Context, q *sqlcgen.Queries) context.Context {
	return context.WithValue(ctx, loadersCtxKey{}, NewLoaders(q))
}

func LoadersFromContext(ctx context.Context) *Loaders {
	l, _ := ctx.Value(loadersCtxKey{}).(*Loaders)
	return l
}

func repeatErr(err error, n int) []error {
	errs := make([]error, n)
	for i := range errs {
		errs[i] = err
	}
	return errs
}

type batchQuery[R any] func(context.Context, []int64) ([]R, error)

// one serves each key the value of its row, or the zero value when the key has none.
func one[R, V any](query batchQuery[R], pick func(R) (int64, V)) func(context.Context, []int64) ([]V, []error) {
	return func(ctx context.Context, keys []int64) ([]V, []error) {
		rows, err := query(ctx, keys)
		if err != nil {
			return make([]V, len(keys)), repeatErr(err, len(keys))
		}
		m := make(map[int64]V, len(rows))
		for _, r := range rows {
			k, v := pick(r)
			m[k] = v
		}
		out := make([]V, len(keys))
		for i, k := range keys {
			out[i] = m[k]
		}
		return out, nil
	}
}

// many serves each key the values of all its rows, in query order; never nil.
func many[R, V any](query batchQuery[R], pick func(R) (int64, V)) func(context.Context, []int64) ([][]V, []error) {
	return func(ctx context.Context, keys []int64) ([][]V, []error) {
		rows, err := query(ctx, keys)
		if err != nil {
			return make([][]V, len(keys)), repeatErr(err, len(keys))
		}
		m := make(map[int64][]V, len(keys))
		for _, r := range rows {
			k, v := pick(r)
			m[k] = append(m[k], v)
		}
		out := make([][]V, len(keys))
		for i, k := range keys {
			if out[i] = m[k]; out[i] == nil {
				out[i] = []V{}
			}
		}
		return out, nil
	}
}

func folderOfRow(r sqlcgen.ListFoldersByMediaIDsRow) (int64, sqlcgen.Folder) {
	return r.MediaID, sqlcgen.Folder{
		ID:                r.ID,
		Name:              r.Name,
		Kind:              r.Kind,
		SystemKey:         r.SystemKey,
		ParentFolderID:    r.ParentFolderID,
		SortOrder:         r.SortOrder,
		CreatedAt:         r.CreatedAt,
		IncludeInUpdate:   r.IncludeInUpdate,
		IncludeInDownload: r.IncludeInDownload,
		ContentTypes:      r.ContentTypes,
	}
}

func downloadedByChapterFn(q *sqlcgen.Queries) func(context.Context, []int64) ([]bool, []error) {
	return func(ctx context.Context, keys []int64) ([]bool, []error) {
		has := make(map[int64]bool, len(keys))

		pages, err := q.CountDownloadedPagesByChapterIDs(ctx, keys)
		if err != nil {
			return make([]bool, len(keys)), repeatErr(err, len(keys))
		}
		for _, r := range pages {
			if r.PageCount > 0 {
				has[r.ChapterID] = true
			}
		}

		novels, err := q.ListDownloadedNovelContentByChapterIDs(ctx, keys)
		if err != nil {
			return make([]bool, len(keys)), repeatErr(err, len(keys))
		}
		for _, r := range novels {
			has[r.ChapterID] = true
		}

		streams, err := q.ListDownloadedEpisodeStreamsByChapterIDs(ctx, keys)
		if err != nil {
			return make([]bool, len(keys)), repeatErr(err, len(keys))
		}
		for _, r := range streams {
			has[r.ChapterID] = true
		}

		out := make([]bool, len(keys))
		for i, k := range keys {
			out[i] = has[k]
		}
		return out, nil
	}
}

func downloadFolderPathByMediaFn(q *sqlcgen.Queries) func(context.Context, []int64) ([]*string, []error) {
	return func(ctx context.Context, keys []int64) ([]*string, []error) {
		out := make([]*string, len(keys))

		mangaRows, err := q.ListAnyDownloadedMangaPathsForMediaIDs(ctx, keys)
		if err != nil {
			return out, repeatErr(err, len(keys))
		}
		manga := make(map[int64]string, len(mangaRows))
		for _, r := range mangaRows {
			if r.LocalPath.Valid {
				manga[r.MediaID] = r.LocalPath.String
			}
		}

		novelRows, err := q.ListAnyDownloadedNovelPathsForMediaIDs(ctx, keys)
		if err != nil {
			return out, repeatErr(err, len(keys))
		}
		novel := make(map[int64]string, len(novelRows))
		for _, r := range novelRows {
			if r.LocalPath.Valid {
				novel[r.MediaID] = r.LocalPath.String
			}
		}

		animeRows, err := q.ListAnyDownloadedAnimePathsForMediaIDs(ctx, keys)
		if err != nil {
			return out, repeatErr(err, len(keys))
		}
		anime := make(map[int64]string, len(animeRows))
		for _, r := range animeRows {
			if r.LocalPath.Valid {
				anime[r.MediaID] = r.LocalPath.String
			}
		}

		for i, k := range keys {
			switch {
			case manga[k] != "":
				var folder string
				if archivePath, _, ok := localsource.ParseZipPagePath(manga[k]); ok {
					folder = filepath.Dir(archivePath)
				} else {
					folder = filepath.Dir(filepath.Dir(manga[k]))
				}
				out[i] = &folder
			case novel[k] != "":
				folder := filepath.Dir(novel[k])
				out[i] = &folder
			case anime[k] != "":
				folder := filepath.Dir(anime[k])
				out[i] = &folder
			}
		}
		return out, nil
	}
}

func anilistLinks(q *sqlcgen.Queries) batchQuery[sqlcgen.MetadataLink] {
	return func(ctx context.Context, ids []int64) ([]sqlcgen.MetadataLink, error) {
		rows, err := q.ListMetadataLinksByMediaIDs(ctx, ids)
		return slices.DeleteFunc(rows, func(r sqlcgen.MetadataLink) bool { return r.Provider != metadata.AniList }), err
	}
}

func chapterByIDFn(q *sqlcgen.Queries) func(context.Context, []int64) ([]*sqlcgen.Chapter, []error) {
	return func(ctx context.Context, keys []int64) ([]*sqlcgen.Chapter, []error) {
		rows, err := q.ListChaptersByIDs(ctx, keys)
		if err != nil {
			return make([]*sqlcgen.Chapter, len(keys)), repeatErr(err, len(keys))
		}
		m := make(map[int64]*sqlcgen.Chapter, len(rows))
		for i := range rows {
			m[rows[i].ID] = &rows[i]
		}
		out := make([]*sqlcgen.Chapter, len(keys))
		errs := make([]error, len(keys))
		for i, k := range keys {
			if out[i] = m[k]; out[i] == nil {
				errs[i] = sql.ErrNoRows
			}
		}
		return out, errs
	}
}

// isPdfPage reports whether a chapter is a PDF, by its first page's path.
func isPdfPage(path sql.NullString) bool {
	if !path.Valid {
		return false
	}
	archivePath, _, ok := localsource.ParseZipPagePath(path.String)
	return ok && strings.ToLower(filepath.Ext(archivePath)) == ".pdf"
}

// loadFor loads the value for an object's id.
func loadFor[V any](ctx context.Context, l *dataloadgen.Loader[int64, V], id string) (V, error) {
	n, err := parseID(id)
	if err != nil {
		var zero V
		return zero, err
	}
	return l.Load(ctx, n)
}

func convertOne[T, U any](v *T, err error, f func(T) *U) (*U, error) {
	if err != nil || v == nil {
		return nil, err
	}
	return f(*v), nil
}

func mapAll[T, U any](in []T, f func(T) U) []U {
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

package tracker

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
)

var ErrReauth = errors.New("tracker: re-authentication required")

type Status int

const (
	StatusReading Status = iota + 1
	StatusPlanToRead
	StatusCompleted
	StatusOnHold
	StatusDropped
	StatusRereading
)

func (s Status) String() string {
	switch s {
	case StatusReading:
		return "Reading"
	case StatusPlanToRead:
		return "Plan to read"
	case StatusCompleted:
		return "Completed"
	case StatusOnHold:
		return "On hold"
	case StatusDropped:
		return "Dropped"
	case StatusRereading:
		return "Rereading"
	default:
		return "Unknown"
	}
}

func (s Status) AnimeString() string {
	switch s {
	case StatusReading:
		return "Watching"
	case StatusPlanToRead:
		return "Plan to watch"
	case StatusRereading:
		return "Rewatching"
	default:
		return s.String()
	}
}

var AllStatuses = []Status{
	StatusReading, StatusPlanToRead, StatusCompleted,
	StatusOnHold, StatusDropped, StatusRereading,
}

type Auth struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    *time.Time
	Username     string
	ScoreFormat  string
}

type Track struct {
	RemoteID        string
	LibraryID       string
	Title           string
	URL             string
	Status          Status
	LastChapterRead float64
	TotalChapters   int
	Score           float64
	StartedAt       *time.Time
	FinishedAt      *time.Time
	Private         bool
}

type SearchResult struct {
	RemoteID         string
	Title            string
	URL              string
	CoverURL         string
	Summary          string
	TotalChapters    int
	PublishingStatus string
	MediaType        string
}

type LibraryEntry struct {
	RemoteID      string
	Title         string
	TitleRomaji   string
	TitleEnglish  string
	Status        Status
	RemoteStatus  string
	Progress      float64
	Score         float64
	CoverURL      string
	MediaType     string
	URL           string
	TotalChapters int
}

type Service interface {
	Key() string
	Name() string
	Configured() bool
	IconURL() string

	AuthURL() string

	Exchange(ctx context.Context, pasted string) (Auth, error)

	Search(ctx context.Context, a Auth, query, contentType string) ([]SearchResult, error)

	Bind(ctx context.Context, a Auth, remoteID string) (Track, error)

	Push(ctx context.Context, a Auth, t Track) (Track, error)

	Refresh(ctx context.Context, a Auth, t Track) (Track, error)

	ScoreOptions(a Auth) []string
}

// LibraryLister lists the user's whole library for import; no statuses means all.
type LibraryLister interface {
	ListLibrary(ctx context.Context, a Auth, contentType string, statuses []Status) ([]LibraryEntry, error)
}

// ContentTyper limits a tracker to some content types; trackers without it cover all.
type ContentTyper interface {
	ContentTypes() []string
}

var AllContentTypes = []string{"manga", "anime", "novel"}

func ContentTypes(s Service) []string {
	if c, ok := s.(ContentTyper); ok {
		return c.ContentTypes()
	}
	return AllContentTypes
}

func (s Status) Valid() bool {
	return s >= StatusReading && s <= StatusRereading
}

// LegacyStatus reads the AniList words trackerLibrary took before canonical statuses.
func LegacyStatus(key string) (Status, bool) {
	switch strings.ToUpper(strings.TrimSpace(key)) {
	case "CURRENT":
		return StatusReading, true
	case "PLANNING":
		return StatusPlanToRead, true
	case "COMPLETED":
		return StatusCompleted, true
	case "PAUSED":
		return StatusOnHold, true
	case "DROPPED":
		return StatusDropped, true
	case "REPEATING":
		return StatusRereading, true
	}
	return 0, false
}

type CallbackAuther interface {
	CompleteAuth(ctx context.Context, q url.Values) (Auth, error)
}

type Refresher interface {
	RefreshAuth(ctx context.Context, a Auth) (Auth, error)
}

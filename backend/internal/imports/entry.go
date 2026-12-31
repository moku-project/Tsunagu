package imports

import (
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/backup/mihonpb"
	"tsunagu/backend/internal/chapternum"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/tracker"
)

// Entry is one title to import, whatever it was read from.
type Entry struct {
	Title       string    `json:"title"`
	Names       []string  `json:"names,omitempty"`
	ContentType string    `json:"contentType"`
	Cover       string    `json:"cover,omitempty"`
	Description string    `json:"description,omitempty"`
	Author      string    `json:"author,omitempty"`
	Artist      string    `json:"artist,omitempty"`
	Status      string    `json:"status,omitempty"`
	Genres      []string  `json:"genres,omitempty"`
	Source      *Source   `json:"source,omitempty"`
	Chapters    []Chapter `json:"chapters,omitempty"`
	History     []History `json:"history,omitempty"`
	Folders     []string  `json:"folders,omitempty"`
	Tracks      []Track   `json:"tracks,omitempty"`
}

// Source is where a backup read the title from, by Mihon's source ID.
type Source struct {
	ID   int64  `json:"id"`
	Name string `json:"name,omitempty"`
	URL  string `json:"url"`
}

type Chapter struct {
	URL       string  `json:"url"`
	Name      string  `json:"name,omitempty"`
	Number    float64 `json:"number"`
	Uploaded  int64   `json:"uploaded,omitempty"`
	Order     int64   `json:"order"`
	Scanlator string  `json:"scanlator,omitempty"`
	Read      bool    `json:"read,omitempty"`
	Bookmark  bool    `json:"bookmark,omitempty"`
	// LastPage counts from 1; 0 is unopened.
	LastPage int64 `json:"lastPage,omitempty"`
}

type History struct {
	URL      string `json:"url"`
	LastRead int64  `json:"lastRead"`
	Duration int64  `json:"duration,omitempty"`
}

type Track struct {
	Tracker   string     `json:"tracker"`
	RemoteID  string     `json:"remoteId"`
	LibraryID string     `json:"libraryId,omitempty"`
	Title     string     `json:"title,omitempty"`
	URL       string     `json:"url,omitempty"`
	Status    int        `json:"status"`
	Progress  float64    `json:"progress"`
	Total     int        `json:"total,omitempty"`
	Score     float64    `json:"score,omitempty"`
	Private   bool       `json:"private,omitempty"`
	Started   *time.Time `json:"started,omitempty"`
	Finished  *time.Time `json:"finished,omitempty"`
}

// Mihon's reserved source ID for local manga.
const mihonLocalSource = 0

var mihonStatus = map[int32]string{1: "Ongoing", 2: "Completed", 3: "Licensed", 4: "Completed", 5: "Cancelled", 6: "Hiatus"}

// Folder is a backup category, kept in the backup's order even when empty.
type Folder struct {
	Name  string `json:"name"`
	Order int64  `json:"order"`
}

// fromMihon reads a backup's titles, the repos it was made with and its folders.
func fromMihon(b *mihonpb.Backup) ([]Entry, []string, []Folder) {
	folders := make(map[int64]string, len(b.Categories))
	var order []Folder
	for _, c := range b.Categories {
		folders[c.Order] = c.Name
		order = append(order, Folder{Name: c.Name, Order: c.Order})
	}
	names := make(map[int64]string, len(b.Sources))
	for _, s := range b.Sources {
		names[s.SourceId] = s.Name
	}

	entries := make([]Entry, 0, len(b.Manga))
	for _, bm := range b.Manga {
		e := Entry{
			Title:       strings.TrimSpace(bm.Title),
			ContentType: "manga",
			Cover:       bm.GetThumbnailUrl(),
			Description: bm.GetDescription(),
			Author:      bm.GetAuthor(),
			Artist:      bm.GetArtist(),
			Status:      mihonStatus[bm.Status],
			Genres:      bm.Genre,
			Source:      &Source{ID: bm.Source, Name: names[bm.Source], URL: bm.Url},
		}
		if bm.Source == mihonLocalSource {
			if ct, ok := localsource.ParseLocalExternalID(bm.Url); ok {
				e.ContentType = ct
			}
		}
		for _, idx := range bm.Categories {
			if name, ok := folders[idx]; ok {
				e.Folders = append(e.Folders, name)
			}
		}
		for _, bc := range bm.Chapters {
			ch := Chapter{
				URL:       bc.Url,
				Name:      bc.Name,
				Number:    chapternum.Resolve(float64(bc.ChapterNumber), bc.Name),
				Uploaded:  bc.DateUpload / 1000,
				Order:     bc.SourceOrder,
				Scanlator: bc.GetScanlator(),
				Read:      bc.Read,
				Bookmark:  bc.Bookmark,
			}
			if !bc.Read && bc.LastPageRead > 0 {
				ch.LastPage = bc.LastPageRead + 1 // Mihon counts pages from 0
			}
			e.Chapters = append(e.Chapters, ch)
		}
		for _, bh := range bm.History {
			if bh.LastRead > 0 {
				e.History = append(e.History, History{URL: bh.Url, LastRead: bh.LastRead, Duration: max(0, bh.ReadDuration)})
			}
		}
		for _, bt := range bm.Tracking {
			if t, ok := mihonTrack(bt); ok {
				e.Tracks = append(e.Tracks, t)
			}
		}
		entries = append(entries, e)
	}

	var repos []string
	for _, s := range b.ExtensionStores {
		if u := strings.TrimSpace(s.IndexUrl); u != "" {
			repos = append(repos, u)
		}
	}
	return entries, repos, order
}

func mihonTrack(bt *mihonpb.BackupTracking) (Track, bool) {
	key, ok := backup.TrackerKeyForSyncID(bt.SyncId)
	if !ok {
		return Track{}, false
	}
	id := bt.MediaId
	if id == 0 {
		id = int64(bt.MediaIdInt)
	}
	if id == 0 {
		return Track{}, false
	}
	t := Track{
		Tracker:  key,
		RemoteID: strconv.FormatInt(id, 10),
		Title:    bt.Title,
		URL:      bt.TrackingUrl,
		Status:   int(bt.Status),
		Progress: float64(bt.LastChapterRead),
		Total:    int(bt.TotalChapters),
		Score:    float64(bt.Score),
		Private:  bt.Private,
		Started:  millis(bt.StartedReadingDate),
		Finished: millis(bt.FinishedReadingDate),
	}
	if bt.LibraryId != 0 {
		t.LibraryID = strconv.FormatInt(bt.LibraryId, 10)
	}
	return t, true
}

func millis(ms int64) *time.Time {
	if ms <= 0 {
		return nil
	}
	t := time.UnixMilli(ms)
	return &t
}

// fromTracker turns a tracker's list into entries that keep their tracking.
func fromTracker(key, contentType string, rows []tracker.LibraryEntry) []Entry {
	entries := make([]Entry, 0, len(rows))
	for _, r := range rows {
		title := firstNonEmpty(r.TitleEnglish, r.Title, r.TitleRomaji, r.TitleNative)
		entries = append(entries, Entry{
			Title:       title,
			Names:       uniqueNames(append([]string{r.TitleEnglish, r.TitleRomaji, r.Title, r.TitleNative}, r.Synonyms...), title),
			ContentType: contentType,
			Cover:       r.CoverURL,
			Tracks: []Track{{
				Tracker:  key,
				RemoteID: r.RemoteID,
				Title:    title,
				URL:      r.URL,
				Status:   int(r.Status),
				Progress: r.Progress,
				Total:    r.TotalChapters,
				Score:    r.Score,
			}},
		})
	}
	return entries
}

// AllNames is the title then every other name, for matching.
func (e Entry) AllNames() []string { return append([]string{e.Title}, e.Names...) }

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

func uniqueNames(in []string, skip string) []string {
	seen := map[string]bool{skip: true}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

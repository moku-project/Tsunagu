package tracker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"tsunagu/backend/internal/db/sqlcgen"
)

type Manager struct {
	q        *sqlcgen.Queries
	services map[string]Service
	order    []string

	acctMu   sync.RWMutex
	acctKeys map[int64]string
}

func NewManager(q *sqlcgen.Queries, services []Service) *Manager {
	m := &Manager{q: q, services: map[string]Service{}}
	for _, s := range services {
		m.services[s.Key()] = s
		m.order = append(m.order, s.Key())
	}
	return m
}

type Info struct {
	Key          string
	Name         string
	Configured   bool
	IsLoggedIn   bool
	AuthURL      string
	Username     string
	ScoreOptions []string
	IconURL      string
	ContentTypes []string

	SupportsLibraryImport bool
}

func (m *Manager) List(ctx context.Context) ([]Info, error) {
	accounts, err := m.q.ListTrackerAccounts(ctx)
	if err != nil {
		return nil, err
	}
	byType := map[string]sqlcgen.TrackerAccount{}
	for _, a := range accounts {
		byType[a.TrackerType] = a
	}
	out := make([]Info, 0, len(m.order))
	for _, key := range m.order {
		svc := m.services[key]
		info := Info{
			Key:          key,
			Name:         svc.Name(),
			Configured:   svc.Configured(),
			AuthURL:      svc.AuthURL(),
			IconURL:      svc.IconURL(),
			ContentTypes: svc.ContentTypes(),
		}
		_, info.SupportsLibraryImport = svc.(LibraryLister)
		if acct, ok := byType[key]; ok {
			info.IsLoggedIn = true
			info.Username = acct.Username
			info.ScoreOptions = svc.ScoreOptions(authFromAccount(acct))
		}
		out = append(out, info)
	}
	return out, nil
}

func (m *Manager) Login(ctx context.Context, key, pasted string) (Info, error) {
	svc, ok := m.services[key]
	if !ok {
		return Info{}, fmt.Errorf("unknown tracker %q", key)
	}
	auth, err := svc.Exchange(ctx, pasted)
	if err != nil {
		return Info{}, err
	}
	return m.finishLogin(ctx, key, auth)
}

// Name is an offered tracker's display name, else the key.
func (m *Manager) Name(key string) string {
	if svc, ok := m.services[key]; ok {
		return svc.Name()
	}
	return key
}

const CallbackPattern = "/api/tracker/{key}/callback"

func callbackURL(publicURL, key string) string {
	return strings.TrimRight(publicURL, "/") + strings.Replace(CallbackPattern, "{key}", key, 1)
}

func (m *Manager) ServeCallback(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	info, err := m.oauthCallback(r.Context(), key, r.URL.Query())
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("<h2>" + html.EscapeString(m.Name(key)) + " connection failed</h2><p>" + html.EscapeString(err.Error()) + "</p>"))
		return
	}
	_, _ = w.Write([]byte("<h2>Connected to " + html.EscapeString(info.Name) + " as " + html.EscapeString(info.Username) + "</h2><p>You can close this tab.</p>"))
}

func (m *Manager) oauthCallback(ctx context.Context, key string, q url.Values) (Info, error) {
	svc, ok := m.services[key]
	if !ok {
		return Info{}, fmt.Errorf("unknown tracker %q", key)
	}
	cb, ok := svc.(CallbackAuther)
	if !ok {
		return Info{}, fmt.Errorf("%s does not use OAuth callback", svc.Name())
	}
	auth, err := cb.CompleteAuth(ctx, q)
	if err != nil {
		return Info{}, err
	}
	return m.finishLogin(ctx, key, auth)
}

func (m *Manager) finishLogin(ctx context.Context, key string, auth Auth) (Info, error) {
	if _, err := m.q.UpsertTrackerAccount(ctx, sqlcgen.UpsertTrackerAccountParams{
		TrackerType:  key,
		AccessToken:  auth.AccessToken,
		RefreshToken: ns(auth.RefreshToken),
		ExpiresAt:    nt(auth.ExpiresAt),
		Username:     auth.Username,
		ScoreFormat:  auth.ScoreFormat,
	}); err != nil {
		return Info{}, err
	}
	m.invalidateAccountCache()
	list, err := m.List(ctx)
	if err != nil {
		return Info{}, err
	}
	for _, i := range list {
		if i.Key == key {
			return i, nil
		}
	}
	return Info{}, fmt.Errorf("tracker %q vanished after login", key)
}

func (m *Manager) Logout(ctx context.Context, key string) error {
	if _, ok := m.services[key]; !ok {
		return fmt.Errorf("unknown tracker %q", key)
	}
	m.invalidateAccountCache()
	return m.q.DeleteTrackerAccountByType(ctx, key)
}

func (m *Manager) Search(ctx context.Context, key, query, contentType string) ([]SearchResult, error) {
	acct, svc, auth, err := m.load(ctx, key)
	if err != nil {
		return nil, err
	}
	res, err := svc.Search(ctx, auth, query, contentType)
	return res, m.checkReauth(ctx, acct, err)
}

func (m *Manager) ListLibrary(ctx context.Context, key, contentType string, statuses []Status) ([]LibraryEntry, error) {
	acct, svc, auth, err := m.load(ctx, key)
	if err != nil {
		return nil, err
	}
	lister, ok := svc.(LibraryLister)
	if !ok {
		return nil, fmt.Errorf("%s can't list a library for import", svc.Name())
	}
	res, err := lister.ListLibrary(ctx, auth, contentType, statuses)
	return res, m.checkReauth(ctx, acct, err)
}

func (m *Manager) Bind(ctx context.Context, key string, mediaID int64, remoteID string) (sqlcgen.TrackerLink, error) {
	acct, svc, auth, err := m.load(ctx, key)
	if err != nil {
		return sqlcgen.TrackerLink{}, err
	}
	t, err := svc.Bind(ctx, auth, remoteID)
	if err != nil {
		return sqlcgen.TrackerLink{}, m.checkReauth(ctx, acct, err)
	}
	t = m.reconcileBound(ctx, svc, auth, acct, mediaID, t)
	return m.persist(ctx, mediaID, acct.ID, t)
}

func (m *Manager) Update(ctx context.Context, linkID int64, status *int, score *float64, lastChapterRead *float64) (sqlcgen.TrackerLink, error) {
	link, err := m.q.GetTrackerLink(ctx, linkID)
	if err != nil {
		return sqlcgen.TrackerLink{}, err
	}
	acct, svc, auth, err := m.loadByAccountID(ctx, link.TrackerAccountID)
	if err != nil {
		return sqlcgen.TrackerLink{}, err
	}
	t := trackFromLink(link)
	if status != nil {
		t.Status = Status(*status)
	}
	if score != nil {
		t.Score = *score
	}
	if lastChapterRead != nil {
		t.LastChapterRead = *lastChapterRead
	}
	log.Printf("tracker update: link=%d %s/%s recv{status=%s score=%s prog=%s} -> push{status=%d score=%.1f prog=%.1f}",
		linkID, acct.TrackerType, link.ExternalTrackerID,
		ptrStr(status), ptrFloatStr(score), ptrFloatStr(lastChapterRead),
		int(t.Status), t.Score, t.LastChapterRead)
	pushed, err := svc.Push(ctx, auth, t)
	if err != nil {
		log.Printf("tracker update: link=%d push failed: %v", linkID, err)
		return sqlcgen.TrackerLink{}, m.checkReauth(ctx, acct, err)
	}
	log.Printf("tracker update: link=%d push ok -> {status=%d score=%.1f prog=%.1f libId=%s}",
		linkID, int(pushed.Status), pushed.Score, pushed.LastChapterRead, pushed.LibraryID)
	return m.persist(ctx, link.MediaID, acct.ID, pushed)
}

func ptrStr(p *int) string {
	if p == nil {
		return "nil"
	}
	return fmt.Sprintf("%d", *p)
}

func ptrFloatStr(p *float64) string {
	if p == nil {
		return "nil"
	}
	return fmt.Sprintf("%.1f", *p)
}

func (m *Manager) Unbind(ctx context.Context, linkID int64) error {
	return m.q.DeleteTrackerLink(ctx, linkID)
}

func (m *Manager) GetLink(ctx context.Context, linkID int64) (sqlcgen.TrackerLink, error) {
	return m.q.GetTrackerLink(ctx, linkID)
}

func (m *Manager) LinksByMedia(ctx context.Context, mediaID int64) ([]sqlcgen.TrackerLink, error) {
	return m.q.ListTrackerLinksByMedia(ctx, mediaID)
}

// KeyForAccountID is "" for an account whose tracker is no longer offered.
func (m *Manager) KeyForAccountID(ctx context.Context, accountID int64) string {
	m.acctMu.RLock()
	if m.acctKeys != nil {
		k, ok := m.acctKeys[accountID]
		m.acctMu.RUnlock()
		if ok {
			return k
		}
		return ""
	}
	m.acctMu.RUnlock()

	accounts, err := m.q.ListTrackerAccounts(ctx)
	if err != nil {
		return ""
	}
	fresh := make(map[int64]string, len(accounts))
	for _, a := range accounts {
		if _, ok := m.services[a.TrackerType]; ok {
			fresh[a.ID] = a.TrackerType
		}
	}
	m.acctMu.Lock()
	m.acctKeys = fresh
	m.acctMu.Unlock()
	return fresh[accountID]
}

func (m *Manager) invalidateAccountCache() {
	m.acctMu.Lock()
	m.acctKeys = nil
	m.acctMu.Unlock()
}

func (m *Manager) SyncMediaProgress(ctx context.Context, mediaID int64) {
	m.syncProgress(ctx, mediaID, false)
}

// ResyncMediaProgress also pulls tracker progress that covers chapters marked unread here.
func (m *Manager) ResyncMediaProgress(ctx context.Context, mediaID int64) {
	m.syncProgress(ctx, mediaID, true)
}

// Without force, chapters marked unread here are only re-marked once the tracker moves on.
func (m *Manager) syncProgress(ctx context.Context, mediaID int64, force bool) {
	links, err := m.q.ListTrackerLinksByMedia(ctx, mediaID)
	if err != nil || len(links) == 0 {
		return
	}
	maxRead, _ := m.maxRead(ctx, mediaID)

	for _, link := range links {
		if !link.SyncProgress || m.KeyForAccountID(ctx, link.TrackerAccountID) == "" {
			continue
		}
		acct, svc, auth, err := m.loadByAccountID(ctx, link.TrackerAccountID)
		if err != nil {
			log.Printf("tracker sync: media %d account %d: %v", mediaID, link.TrackerAccountID, err)
			continue
		}
		local := trackFromLink(link)
		t := local
		if remote, err := svc.Refresh(ctx, auth, t); err != nil {
			log.Printf("tracker sync: refresh media %d on %s: %v", mediaID, acct.TrackerType, err)
			_ = m.checkReauth(ctx, acct, err)
			continue
		} else {
			t = remote
		}

		if t.LastChapterRead > maxRead && (force || t.LastChapterRead > local.LastChapterRead || !m.unreadMarked(ctx, mediaID, maxRead, t.LastChapterRead)) {
			if err := m.pull(ctx, mediaID, t.LastChapterRead); err != nil {
				log.Printf("tracker sync: pull media %d: %v", mediaID, err)
			} else {
				log.Printf("tracker sync: media %d <- %s pulled progress %.1f (local was %.1f)",
					mediaID, acct.TrackerType, t.LastChapterRead, maxRead)
			}
			maxRead = t.LastChapterRead
		}

		if maxRead > t.LastChapterRead {
			t.LastChapterRead = maxRead
			advanceStatus(&t)
			pushed, err := svc.Push(ctx, auth, t)
			if err != nil {
				log.Printf("tracker sync: push media %d on %s: %v", mediaID, acct.TrackerType, err)
				_ = m.checkReauth(ctx, acct, err)
				continue
			}
			log.Printf("tracker sync: media %d -> %s pushed progress %.1f (was %.1f)",
				mediaID, acct.TrackerType, maxRead, local.LastChapterRead)
			t = pushed
		}

		if _, err := m.persist(ctx, mediaID, acct.ID, t); err != nil {
			log.Printf("tracker sync: persist media %d: %v", mediaID, err)
		}
	}
}

const keyLastPoll = "tracker_last_poll"

// RunPolls reconciles tracked titles each interval, counting from the last poll across restarts.
func (m *Manager) RunPolls(ctx context.Context, every time.Duration) {
	for {
		var last time.Time
		if v, err := m.q.GetSetting(ctx, keyLastPoll); err == nil {
			last, _ = time.Parse(time.RFC3339, v)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(last.Add(every))):
		}
		m.PollAll(ctx)
		if ctx.Err() == nil {
			_ = m.q.SetSetting(ctx, sqlcgen.SetSettingParams{Key: keyLastPoll, Value: time.Now().Format(time.RFC3339)})
		}
	}
}

func (m *Manager) PollAll(ctx context.Context) {
	ids, err := m.q.ListMediaIDsWithTrackerLinks(ctx)
	if err != nil {
		log.Printf("tracker poll: %v", err)
		return
	}
	for _, id := range ids {
		m.SyncMediaProgress(ctx, id)
	}
	if len(ids) > 0 {
		log.Printf("tracker poll: reconciled %d media", len(ids))
	}
}

func (m *Manager) unreadMarked(ctx context.Context, mediaID int64, above, upTo float64) bool {
	marked, err := m.q.HasUnreadMarksBetween(ctx, sqlcgen.HasUnreadMarksBetweenParams{
		MediaID: mediaID,
		Above:   sql.NullFloat64{Float64: above, Valid: true},
		UpTo:    sql.NullFloat64{Float64: upTo, Valid: true},
	})
	return err == nil && marked
}

func (m *Manager) pull(ctx context.Context, mediaID int64, upTo float64) error {
	return m.q.MarkChaptersReadUpToNumber(ctx, sqlcgen.MarkChaptersReadUpToNumberParams{
		MediaID: mediaID,
		UpTo:    sql.NullFloat64{Float64: upTo, Valid: true},
	})
}

// reconcileBound evens out a newly bound track: whichever side is further ahead wins.
func (m *Manager) reconcileBound(ctx context.Context, svc Service, auth Auth, acct sqlcgen.TrackerAccount, mediaID int64, t Track) Track {
	maxRead, err := m.maxRead(ctx, mediaID)
	if err != nil {
		return t
	}
	if t.LastChapterRead > maxRead {
		if err := m.pull(ctx, mediaID, t.LastChapterRead); err != nil {
			log.Printf("tracker bind: pull media %d: %v", mediaID, err)
		}
		return t
	}
	if maxRead == t.LastChapterRead {
		return t
	}
	t.LastChapterRead = maxRead
	advanceStatus(&t)
	if pushed, err := svc.Push(ctx, auth, t); err != nil {
		log.Printf("tracker bind: push media %d on %s: %v", mediaID, acct.TrackerType, err)
	} else {
		return pushed
	}
	return t
}

func (m *Manager) persist(ctx context.Context, mediaID, accountID int64, t Track) (sqlcgen.TrackerLink, error) {
	return m.q.UpsertTrackerLink(ctx, sqlcgen.UpsertTrackerLinkParams{
		MediaID:           mediaID,
		TrackerAccountID:  accountID,
		ExternalTrackerID: t.RemoteID,
		LibraryID:         ns(t.LibraryID),
		TrackerTitle:      t.Title,
		RemoteUrl:         t.URL,
		Status:            int64(t.Status),
		LastChapterRead:   t.LastChapterRead,
		TotalChapters:     int64(t.TotalChapters),
		Score:             t.Score,
		StartedAt:         nt(t.StartedAt),
		FinishedAt:        nt(t.FinishedAt),
		Private:           b2i(t.Private),
		SyncProgress:      true,
	})
}

func (m *Manager) load(ctx context.Context, key string) (sqlcgen.TrackerAccount, Service, Auth, error) {
	svc, ok := m.services[key]
	if !ok {
		return sqlcgen.TrackerAccount{}, nil, Auth{}, fmt.Errorf("unknown tracker %q", key)
	}
	acct, err := m.q.GetTrackerAccount(ctx, key)
	if err == sql.ErrNoRows {
		return sqlcgen.TrackerAccount{}, nil, Auth{}, fmt.Errorf("not logged in to %s", svc.Name())
	}
	if err != nil {
		return sqlcgen.TrackerAccount{}, nil, Auth{}, err
	}
	auth := authFromAccount(acct)

	if r, ok := svc.(Refresher); ok && auth.RefreshToken != "" &&
		auth.ExpiresAt != nil && time.Until(*auth.ExpiresAt) < 5*time.Minute {
		if fresh, rerr := r.RefreshAuth(ctx, auth); rerr == nil {
			auth = fresh
			if _, perr := m.q.UpsertTrackerAccount(ctx, sqlcgen.UpsertTrackerAccountParams{
				TrackerType: key, AccessToken: auth.AccessToken,
				RefreshToken: ns(auth.RefreshToken), ExpiresAt: nt(auth.ExpiresAt),
				Username: auth.Username, ScoreFormat: auth.ScoreFormat,
			}); perr != nil {
				log.Printf("tracker %s: persist refreshed token: %v", key, perr)
			}
		} else if errors.Is(rerr, ErrReauth) {
			_ = m.q.DeleteTrackerAccountByType(ctx, key)
			return sqlcgen.TrackerAccount{}, nil, Auth{}, fmt.Errorf("%s session expired, log in again", svc.Name())
		} else {
			log.Printf("tracker %s: token refresh failed: %v", key, rerr)
		}
	}
	return acct, svc, auth, nil
}

func (m *Manager) loadByAccountID(ctx context.Context, accountID int64) (sqlcgen.TrackerAccount, Service, Auth, error) {
	key := m.KeyForAccountID(ctx, accountID)
	if key == "" {
		return sqlcgen.TrackerAccount{}, nil, Auth{}, fmt.Errorf("tracker account %d not found", accountID)
	}
	return m.load(ctx, key)
}

func (m *Manager) checkReauth(ctx context.Context, acct sqlcgen.TrackerAccount, err error) error {
	if errors.Is(err, ErrReauth) {
		_ = m.q.DeleteTrackerAccountByType(ctx, acct.TrackerType)
		return fmt.Errorf("%s session expired, log in again", acct.TrackerType)
	}
	return err
}

func authFromAccount(a sqlcgen.TrackerAccount) Auth {
	var exp *time.Time
	if a.ExpiresAt.Valid {
		t := a.ExpiresAt.Time
		exp = &t
	}
	return Auth{
		AccessToken:  a.AccessToken,
		RefreshToken: a.RefreshToken.String,
		ExpiresAt:    exp,
		Username:     a.Username,
		ScoreFormat:  a.ScoreFormat,
	}
}

func trackFromLink(l sqlcgen.TrackerLink) Track {
	t := Track{
		RemoteID:        l.ExternalTrackerID,
		LibraryID:       l.LibraryID.String,
		Title:           l.TrackerTitle,
		URL:             l.RemoteUrl,
		Status:          Status(l.Status),
		LastChapterRead: l.LastChapterRead,
		TotalChapters:   int(l.TotalChapters),
		Score:           l.Score,
		Private:         l.Private != 0,
	}
	if l.StartedAt.Valid {
		s := l.StartedAt.Time
		t.StartedAt = &s
	}
	if l.FinishedAt.Valid {
		f := l.FinishedAt.Time
		t.FinishedAt = &f
	}
	return t
}

func ns(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nt(t *time.Time) sql.NullTime {
	if t == nil || t.IsZero() {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

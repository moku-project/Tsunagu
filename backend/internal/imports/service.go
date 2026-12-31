// Package imports brings titles in from Mihon backups and tracker lists: read, review, then run.
package imports

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"tsunagu/backend/internal/backup"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/repository"
	"tsunagu/backend/internal/sandbox"
	gosync "tsunagu/backend/internal/sync"
	"tsunagu/backend/internal/titles"
	"tsunagu/backend/internal/tracker"
)

const (
	KindMihon   = "mihon"
	KindTracker = "tracker"

	StateReview    = "review"
	StateRunning   = "running"
	StateDone      = "done"
	StateCancelled = "cancelled"

	// Sources searched by default for each kind of title, the library's most used first.
	defaultSearchSources = 3
)

var ErrNotInReview = errors.New("this import has already run")
var ErrNotMihon = errors.New("not a Mihon backup")

type Service struct {
	db     *sql.DB
	q      *sqlcgen.Queries
	titles *titles.Store
	sy     *gosync.Syncer
	ensure func(context.Context) (*sandbox.Client, error)
	tk     *tracker.Manager

	// OnImported runs after a run adds titles; OnExtensions after extensions are installed.
	OnImported   func()
	OnExtensions func()

	mu      sync.Mutex
	life    context.Context
	cancels map[int64]context.CancelFunc
}

// ensure starts the sandbox when a step needs it: searching sources, installing extensions.
func New(db *sql.DB, q *sqlcgen.Queries, sy *gosync.Syncer, ensure func(context.Context) (*sandbox.Client, error), tk *tracker.Manager) *Service {
	return &Service{db: db, q: q, titles: sy.Titles(), sy: sy, ensure: ensure, tk: tk, life: context.Background(), cancels: map[int64]context.CancelFunc{}}
}

// Start resumes imports a restart cut off; runs stop with life and resume on the next start.
func (s *Service) Start(life context.Context) {
	s.mu.Lock()
	s.life = life
	s.mu.Unlock()
	jobs, err := s.q.ListRunningImportJobs(life)
	if err != nil {
		log.Printf("import: resume: %v", err)
		return
	}
	for _, j := range jobs {
		s.launch(j.ID)
	}
}

func (s *Service) inTx(ctx context.Context, fn func(*sqlcgen.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(s.q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) StartMihon(ctx context.Context, path, label string) (sqlcgen.ImportJob, error) {
	b, err := backup.ReadMihonFile(path)
	if err != nil {
		return sqlcgen.ImportJob{}, fmt.Errorf("%w: %v", ErrNotMihon, err)
	}
	entries, repos, folders := fromMihon(b)
	return s.create(ctx, KindMihon, label, "", "", repos, folders, entries)
}

func (s *Service) StartTracker(ctx context.Context, key, contentType string, statuses []tracker.Status) (sqlcgen.ImportJob, error) {
	rows, err := s.tk.ListLibrary(ctx, key, contentType, statuses)
	if err != nil {
		return sqlcgen.ImportJob{}, err
	}
	return s.create(ctx, KindTracker, s.tk.Name(key), key, contentType, nil, nil, fromTracker(key, contentType, rows))
}

func (s *Service) create(ctx context.Context, kind, label, trackerKey, contentType string, repos []string, folders []Folder, entries []Entry) (sqlcgen.ImportJob, error) {
	p, err := newPlanner(ctx, s.q, entries)
	if err != nil {
		return sqlcgen.ImportJob{}, err
	}
	plans := p.planAll(entries)
	reposJSON, _ := json.Marshal(nonNil(repos))
	if folders == nil {
		folders = []Folder{}
	}
	foldersJSON, _ := json.Marshal(folders)
	var job sqlcgen.ImportJob
	err = s.inTx(ctx, func(q *sqlcgen.Queries) error {
		job, err = q.CreateImportJob(ctx, sqlcgen.CreateImportJobParams{
			Kind: kind, Label: label, Tracker: trackerKey, ContentType: contentType, Repos: string(reposJSON), Folders: string(foldersJSON),
		})
		if err != nil {
			return err
		}
		for i, e := range entries {
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if err := q.AddImportItem(ctx, sqlcgen.AddImportItemParams{
				JobID: job.ID, Idx: int64(i), Entry: string(raw), Title: e.Title, ContentType: e.ContentType,
				Cover: e.Cover, Plan: plans[i].kind, PlanDetail: plans[i].detail, MediaID: nullID(plans[i].mediaID),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return job, err
}

func (s *Service) entries(ctx context.Context, items []sqlcgen.ImportItem) ([]Entry, error) {
	out := make([]Entry, len(items))
	for i, it := range items {
		if err := json.Unmarshal([]byte(it.Entry), &out[i]); err != nil {
			return nil, fmt.Errorf("import item %d: %w", it.Idx, err)
		}
	}
	return out, nil
}

// Replan plans a reviewed import again, after repos or extensions were added.
func (s *Service) Replan(ctx context.Context, id int64) error {
	job, err := s.q.GetImportJob(ctx, id)
	if err != nil {
		return err
	}
	if job.State != StateReview {
		return ErrNotInReview
	}
	items, err := s.q.ListImportItems(ctx, id)
	if err != nil {
		return err
	}
	entries, err := s.entries(ctx, items)
	if err != nil {
		return err
	}
	p, err := newPlanner(ctx, s.q, entries)
	if err != nil {
		return err
	}
	plans := p.planAll(entries)
	return s.inTx(ctx, func(q *sqlcgen.Queries) error {
		for i, it := range items {
			if err := q.SetImportItemPlan(ctx, sqlcgen.SetImportItemPlanParams{
				Plan: plans[i].kind, PlanDetail: plans[i].detail, MediaID: nullID(plans[i].mediaID), JobID: id, Idx: it.Idx,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// AddRepos adds the repos a backup was made with that aren't added yet.
func (s *Service) AddRepos(ctx context.Context, id int64) error {
	view, err := s.View(ctx, id)
	if err != nil {
		return err
	}
	var failed []string
	for _, u := range view.MissingRepos {
		if err := s.addRepo(ctx, u); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", u, err))
		}
	}
	if err := s.Replan(ctx, id); err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("couldn't add %s", strings.Join(failed, "; "))
	}
	return nil
}

// Older Mihon saved a repo's folder rather than its index.
func (s *Service) addRepo(ctx context.Context, u string) error {
	candidates := []string{u}
	if !strings.HasSuffix(u, ".json") && !strings.HasSuffix(u, ".pb") {
		base := strings.TrimSuffix(u, "/")
		candidates = []string{base + "/index.json", base + "/index.min.json"}
	}
	var err error
	for _, c := range candidates {
		if _, err = s.sy.AddRepository(ctx, c, ""); err == nil {
			return nil
		}
	}
	return err
}

// InstallExtensions installs every extension the import is waiting on.
func (s *Service) InstallExtensions(ctx context.Context, id int64) error {
	view, err := s.View(ctx, id)
	if err != nil {
		return err
	}
	if len(view.MissingExtensions) == 0 {
		return nil
	}
	c, err := s.ensure(ctx)
	if err != nil {
		return err
	}
	var failed []string
	for _, need := range view.MissingExtensions {
		if _, err := s.sy.InstallAndLoad(ctx, c, need.Package); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", need.Name, err))
		}
	}
	if s.OnExtensions != nil {
		s.OnExtensions()
	}
	if err := s.Replan(ctx, id); err != nil {
		return err
	}
	if len(failed) > 0 {
		return fmt.Errorf("couldn't install %s", strings.Join(failed, "; "))
	}
	return nil
}

// Run starts a reviewed import in the background. Nil sources searches the suggested ones, empty none.
func (s *Service) Run(ctx context.Context, id int64, keepUnmatched bool, sources []string) error {
	job, err := s.q.GetImportJob(ctx, id)
	if err != nil {
		return err
	}
	if job.State != StateReview {
		return ErrNotInReview
	}
	raw, _ := json.Marshal(sources)
	if err := s.q.StartImportJob(ctx, sqlcgen.StartImportJobParams{KeepUnmatched: keepUnmatched, SearchSources: string(raw), ID: id}); err != nil {
		return err
	}
	s.launch(id)
	return nil
}

func (s *Service) launch(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, running := s.cancels[id]; running {
		return
	}
	ctx, cancel := context.WithCancel(s.life)
	s.cancels[id] = cancel
	go s.run(ctx, id)
}

// Cancel stops a running import, keeping what it already brought in, or drops one in review.
func (s *Service) Cancel(ctx context.Context, id int64) error {
	s.mu.Lock()
	cancel, running := s.cancels[id]
	s.mu.Unlock()
	if running {
		cancel()
		return nil
	}
	job, err := s.q.GetImportJob(ctx, id)
	if err != nil {
		return err
	}
	if job.State != StateReview {
		return nil
	}
	return s.q.FinishImportJob(ctx, sqlcgen.FinishImportJobParams{State: StateCancelled, ID: id})
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	s.mu.Lock()
	_, running := s.cancels[id]
	s.mu.Unlock()
	if running {
		return errors.New("stop the import before removing it")
	}
	return s.q.DeleteImportJob(ctx, id)
}

type runner struct {
	s             *Service
	p             *planner
	accounts      map[string]sqlcgen.TrackerAccount
	sources       []sqlcgen.Extension
	keepUnmatched bool
	folders       map[string]int64
	sandbox       *sandbox.Client
	lastSearch    time.Time
}

func (r *runner) client(ctx context.Context) (*sandbox.Client, error) {
	if r.sandbox == nil {
		c, err := r.s.ensure(ctx)
		if err != nil {
			return nil, err
		}
		r.sandbox = c
	}
	return r.sandbox, nil
}

func (s *Service) run(ctx context.Context, id int64) {
	defer func() {
		s.mu.Lock()
		delete(s.cancels, id)
		s.mu.Unlock()
	}()
	imported, err := s.runItems(ctx, id)
	if imported > 0 && s.OnImported != nil {
		s.OnImported()
	}
	s.mu.Lock()
	shuttingDown := s.life.Err() != nil
	s.mu.Unlock()
	if shuttingDown {
		return // still running; Start picks it up again
	}
	state, msg := StateDone, sql.NullString{}
	switch {
	case ctx.Err() != nil:
		state = StateCancelled
	case err != nil:
		msg = sql.NullString{String: err.Error(), Valid: true}
		log.Printf("import %d: %v", id, err)
	}
	if err := s.q.FinishImportJob(context.WithoutCancel(ctx), sqlcgen.FinishImportJobParams{State: state, Error: msg, ID: id}); err != nil {
		log.Printf("import %d: finish: %v", id, err)
	}
}

func (s *Service) runItems(ctx context.Context, id int64) (int, error) {
	job, err := s.q.GetImportJob(ctx, id)
	if err != nil {
		return 0, err
	}
	items, err := s.q.ListPendingImportItems(ctx, id)
	if err != nil {
		return 0, err
	}
	entries, err := s.entries(ctx, items)
	if err != nil {
		return 0, err
	}
	r := &runner{s: s, keepUnmatched: job.KeepUnmatched, folders: map[string]int64{}, accounts: map[string]sqlcgen.TrackerAccount{}}
	if r.p, err = newPlanner(ctx, s.q, entries); err != nil {
		return 0, err
	}
	accounts, err := s.q.ListTrackerAccounts(ctx)
	if err != nil {
		return 0, err
	}
	for _, a := range accounts {
		r.accounts[a.TrackerType] = a
	}
	if r.sources, err = s.searchSources(ctx, job, entries); err != nil {
		return 0, err
	}
	if err := r.makeFolders(ctx, job); err != nil {
		return 0, err
	}

	// Planned again: extensions or titles may have arrived since the review.
	plans := r.p.planAll(entries)
	imported := 0
	for i, it := range items {
		if ctx.Err() != nil {
			return imported, nil
		}
		res, err := r.importItem(ctx, entries[i], plans[i])
		errText := sql.NullString{}
		if err != nil {
			if ctx.Err() != nil {
				return imported, nil
			}
			res = result{outcome: OutcomeFailed}
			errText = sql.NullString{String: err.Error(), Valid: true}
		}
		if res.outcome != OutcomeSkipped && res.outcome != OutcomeFailed {
			imported++
		}
		if err := s.q.SetImportItemOutcome(ctx, sqlcgen.SetImportItemOutcomeParams{
			Outcome: sql.NullString{String: res.outcome, Valid: true}, Error: errText, Note: res.note,
			MediaID: nullID(res.mediaID), JobID: id, Idx: it.Idx,
		}); err != nil {
			return imported, err
		}
	}
	return imported, nil
}

// searchSources is the sources picked for the run, or the suggested ones.
func (s *Service) searchSources(ctx context.Context, job sqlcgen.ImportJob, entries []Entry) ([]sqlcgen.Extension, error) {
	var picked []string
	_ = json.Unmarshal([]byte(job.SearchSources), &picked)
	if picked == nil {
		return s.suggestedSources(ctx, entries)
	}
	out := make([]sqlcgen.Extension, 0, len(picked))
	for _, pkg := range picked {
		ext, err := s.q.GetExtensionByPackageName(ctx, pkg)
		if err == nil && ext.Installed {
			out = append(out, ext)
		}
	}
	return out, nil
}

func (s *Service) suggestedSources(ctx context.Context, entries []Entry) ([]sqlcgen.Extension, error) {
	var kinds []string
	for _, e := range entries {
		if !slices.Contains(kinds, e.ContentType) {
			kinds = append(kinds, e.ContentType)
		}
	}
	var out []sqlcgen.Extension
	for _, kind := range kinds {
		rows, err := s.q.ListImportSearchSources(ctx, kind)
		if err != nil {
			return nil, err
		}
		for i, row := range rows {
			if i == defaultSearchSources {
				break
			}
			out = append(out, row.Extension)
		}
	}
	return out, nil
}

// ExtensionNeed is an extension some titles are waiting on.
type ExtensionNeed struct {
	Package string
	Name    string
	Count   int
}

// TrackerNeed is a tracker some titles' tracking needs a login for.
type TrackerNeed struct {
	Key   string
	Name  string
	Count int
}

type View struct {
	Job               sqlcgen.ImportJob
	Total             int
	Done              int
	Plans             map[string]int
	Outcomes          map[string]int
	MissingRepos      []string
	MissingExtensions []ExtensionNeed
	MissingTrackers   []TrackerNeed
	SearchSources     []sqlcgen.Extension
}

func (s *Service) Jobs(ctx context.Context) ([]sqlcgen.ImportJob, error) {
	return s.q.ListImportJobs(ctx)
}

func (s *Service) View(ctx context.Context, id int64) (View, error) {
	job, err := s.q.GetImportJob(ctx, id)
	if err != nil {
		return View{}, err
	}
	v := View{Job: job, Plans: map[string]int{}, Outcomes: map[string]int{}}
	counts, err := s.q.CountImportItems(ctx, id)
	if err != nil {
		return View{}, err
	}
	for _, c := range counts {
		n := int(c.N)
		v.Total += n
		v.Plans[c.Plan] += n
		if c.Outcome != "" {
			v.Done += n
			v.Outcomes[c.Outcome] += n
		}
	}
	if job.State != StateReview {
		return v, nil
	}

	items, err := s.q.ListImportItems(ctx, id)
	if err != nil {
		return View{}, err
	}
	needs := map[string]int{}
	for _, it := range items {
		if it.Plan == PlanExtension {
			needs[it.PlanDetail]++
		}
	}
	for pkg, n := range needs {
		need := ExtensionNeed{Package: pkg, Name: pkg, Count: n}
		if ext, err := s.q.GetExtensionByPackageName(ctx, pkg); err == nil {
			need.Name = ext.Name
		}
		v.MissingExtensions = append(v.MissingExtensions, need)
	}
	slices.SortFunc(v.MissingExtensions, func(a, b ExtensionNeed) int { return b.Count - a.Count })

	entries, err := s.entries(ctx, items)
	if err != nil {
		return View{}, err
	}
	if v.MissingTrackers, err = s.missingTrackers(ctx, entries); err != nil {
		return View{}, err
	}
	if v.MissingRepos, err = s.missingRepos(ctx, job); err != nil {
		return View{}, err
	}
	if v.SearchSources, err = s.searchSources(ctx, job, entries); err != nil {
		return View{}, err
	}
	return v, nil
}

func (s *Service) missingTrackers(ctx context.Context, entries []Entry) ([]TrackerNeed, error) {
	accounts, err := s.q.ListTrackerAccounts(ctx)
	if err != nil {
		return nil, err
	}
	logged := map[string]bool{}
	for _, a := range accounts {
		logged[a.TrackerType] = true
	}
	counts := map[string]int{}
	for _, e := range entries {
		for _, t := range e.Tracks {
			if !logged[t.Tracker] {
				counts[t.Tracker]++
			}
		}
	}
	var out []TrackerNeed
	for key, n := range counts {
		out = append(out, TrackerNeed{Key: key, Name: s.tk.Name(key), Count: n})
	}
	slices.SortFunc(out, func(a, b TrackerNeed) int { return b.Count - a.Count })
	return out, nil
}

func (s *Service) missingRepos(ctx context.Context, job sqlcgen.ImportJob) ([]string, error) {
	var repos []string
	_ = json.Unmarshal([]byte(job.Repos), &repos)
	if len(repos) == 0 {
		return nil, nil
	}
	have, err := s.q.ListRepositories(ctx)
	if err != nil {
		return nil, err
	}
	added := map[string]bool{}
	for _, r := range have {
		added[repository.RepoFolder(r.IndexUrl)] = true
	}
	var out []string
	for _, u := range repos {
		if !added[repository.RepoFolder(u)] && !added[repository.RepoFolder(strings.TrimSuffix(u, "/")+"/index.json")] {
			out = append(out, u)
		}
	}
	return out, nil
}

// Items lists an import's titles, optionally only those with a plan or outcome.
func (s *Service) Items(ctx context.Context, id int64, plan, outcome string) ([]sqlcgen.ImportItem, error) {
	items, err := s.q.ListImportItems(ctx, id)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(items, func(it sqlcgen.ImportItem) bool {
		return (plan != "" && it.Plan != plan) || (outcome != "" && it.Outcome.String != outcome)
	}), nil
}

func nullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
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

func nonNil(ss []string) []string {
	if ss == nil {
		return []string{}
	}
	return ss
}

func joinNotes(notes ...string) string {
	var kept []string
	for _, n := range notes {
		if n != "" {
			kept = append(kept, n)
		}
	}
	return strings.Join(kept, "; ")
}

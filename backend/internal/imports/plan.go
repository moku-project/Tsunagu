package imports

import (
	"context"
	"strconv"
	"strings"

	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/localsource"
	"tsunagu/backend/internal/titlematch"
)

// What an item will do when the import runs.
const (
	PlanReady     = "ready"     // its source is installed
	PlanLibrary   = "library"   // the library has it already; it merges into that title
	PlanExtension = "extension" // its source's extension isn't installed yet
	PlanSearch    = "search"    // no usable source, so installed sources are searched for it
	PlanSkip      = "skip"      // nothing to import it from
)

// Why a skipped item is skipped, as its plan detail.
const (
	SkipNoTitle   = "no_title"
	SkipLocalFile = "local_file"
)

type plan struct {
	kind    string
	detail  string // the extension package, or why it's skipped
	mediaID int64
}

type planner struct {
	installed map[int64]sqlcgen.Extension // by Mihon source ID
	available map[int64]string            // package of a repo source not installed
	tracked   map[string]int64            // tracker+remote ID → media
	linkedOn  map[string]bool             // media+tracker it's linked on
	byName    map[string]map[int64]bool   // content type+normalized name → media
}

func trackKey(tracker, remoteID string) string { return tracker + "\x1f" + remoteID }

func linkKey(mediaID int64, tracker string) string {
	return strconv.FormatInt(mediaID, 10) + "\x1f" + tracker
}

func newPlanner(ctx context.Context, q *sqlcgen.Queries, entries []Entry) (*planner, error) {
	p := &planner{
		installed: map[int64]sqlcgen.Extension{},
		available: map[int64]string{},
		tracked:   map[string]int64{},
		linkedOn:  map[string]bool{},
		byName:    map[string]map[int64]bool{},
	}
	exts, err := q.ListInstalledExtensionsWithSourceID(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range exts {
		p.installed[e.SourceID] = e
	}

	var missing []int64
	for _, e := range entries {
		if e.Source != nil && e.Source.ID != mihonLocalSource {
			if _, ok := p.installed[e.Source.ID]; !ok {
				missing = append(missing, e.Source.ID)
			}
		}
	}
	if len(missing) > 0 {
		rows, err := q.ListRepositorySourcesByIDs(ctx, missing)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			p.available[r.SourceID] = r.PackageName
		}
	}

	links, err := q.ListTrackedRemoteIDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		p.tracked[trackKey(l.TrackerType, l.ExternalTrackerID)] = l.MediaID
		p.linkedOn[linkKey(l.MediaID, l.TrackerType)] = true
	}
	kinds := map[string]bool{}
	for _, e := range entries {
		kinds[e.ContentType] = true
	}
	for kind := range kinds {
		names, err := q.ListLibraryTitleNames(ctx, kind)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			k := kind + "\x1f" + n.Normalized
			if p.byName[k] == nil {
				p.byName[k] = map[int64]bool{}
			}
			p.byName[k][n.MediaID] = true
		}
	}
	return p, nil
}

// planAll plans every entry; a library title is only claimed by one entry.
func (p *planner) planAll(entries []Entry) []plan {
	plans := make([]plan, len(entries))
	claims := map[int64]int{}
	for i, e := range entries {
		plans[i] = p.plan(e)
		if plans[i].kind == PlanLibrary {
			claims[plans[i].mediaID]++
		}
	}
	for i, pl := range plans {
		if pl.kind == PlanLibrary && claims[pl.mediaID] > 1 && !p.isTracked(entries[i]) {
			plans[i] = p.withoutLibrary(entries[i])
		}
	}
	return plans
}

func (p *planner) plan(e Entry) plan {
	if strings.TrimSpace(e.Title) == "" {
		return plan{kind: PlanSkip, detail: SkipNoTitle}
	}
	for _, t := range e.Tracks {
		if id, ok := p.tracked[trackKey(t.Tracker, t.RemoteID)]; ok {
			return plan{kind: PlanLibrary, mediaID: id}
		}
	}
	if e.Source != nil && e.Source.ID == mihonLocalSource {
		if _, ok := localsource.ParseLocalExternalID(e.Source.URL); !ok {
			return plan{kind: PlanSkip, detail: SkipLocalFile}
		}
		return plan{kind: PlanReady, detail: localsource.ExtensionName}
	}
	if id, ok := p.libraryMatch(e); ok {
		return plan{kind: PlanLibrary, mediaID: id}
	}
	return p.withoutLibrary(e)
}

func (p *planner) withoutLibrary(e Entry) plan {
	if e.Source != nil {
		if ext, ok := p.installed[e.Source.ID]; ok {
			return plan{kind: PlanReady, detail: ext.PackageName}
		}
		if pkg, ok := p.available[e.Source.ID]; ok {
			return plan{kind: PlanExtension, detail: pkg}
		}
	}
	return plan{kind: PlanSearch}
}

func (p *planner) isTracked(e Entry) bool {
	for _, t := range e.Tracks {
		if _, ok := p.tracked[trackKey(t.Tracker, t.RemoteID)]; ok {
			return true
		}
	}
	return false
}

// libraryMatch is the one library title going by exactly one of the entry's names.
// Close names are left alone: they're often another season.
func (p *planner) libraryMatch(e Entry) (int64, bool) {
	hits := map[int64]bool{}
	for _, name := range e.AllNames() {
		for id := range p.byName[e.ContentType+"\x1f"+titlematch.Normalize(name)] {
			hits[id] = true
		}
	}
	if len(hits) != 1 {
		return 0, false
	}
	for id := range hits {
		for _, t := range e.Tracks {
			if p.linkedOn[linkKey(id, t.Tracker)] {
				return 0, false // that title tracks another entry
			}
		}
		return id, true
	}
	return 0, false
}

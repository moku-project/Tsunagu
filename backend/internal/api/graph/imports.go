package graph

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"tsunagu/backend/internal/api/graph/model"
	"tsunagu/backend/internal/db/sqlcgen"
	"tsunagu/backend/internal/imports"
)

func (r *Resolver) importJob(ctx context.Context, id int64) (*model.ImportJob, error) {
	v, err := r.Im.View(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j := v.Job
	m := &model.ImportJob{
		ID:            strconv.FormatInt(j.ID, 10),
		Kind:          model.ImportKind(strings.ToUpper(j.Kind)),
		Label:         j.Label,
		State:         model.ImportState(strings.ToUpper(j.State)),
		Error:         nullStringPtr(j.Error),
		CreatedAt:     j.CreatedAt.UTC().Format(time.RFC3339),
		Total:         int32(v.Total),
		Done:          int32(v.Done),
		KeepUnmatched: j.KeepUnmatched,
		MissingRepos:  v.MissingRepos,
		Plans: &model.ImportPlanCounts{
			Ready: int32(v.Plans[imports.PlanReady]), Library: int32(v.Plans[imports.PlanLibrary]),
			Extension: int32(v.Plans[imports.PlanExtension]), Search: int32(v.Plans[imports.PlanSearch]),
			Skip: int32(v.Plans[imports.PlanSkip]),
		},
		Outcomes: &model.ImportOutcomeCounts{
			Imported: int32(v.Outcomes[imports.OutcomeImported]), Merged: int32(v.Outcomes[imports.OutcomeMerged]),
			TrackerOnly: int32(v.Outcomes[imports.OutcomeTrackerOnly]), Skipped: int32(v.Outcomes[imports.OutcomeSkipped]),
			Failed: int32(v.Outcomes[imports.OutcomeFailed]),
		},
		SearchSources: mapAll(v.SearchSources, toExtension),
	}
	if m.MissingRepos == nil {
		m.MissingRepos = []string{}
	}
	if j.FinishedAt.Valid {
		s := j.FinishedAt.Time.UTC().Format(time.RFC3339)
		m.FinishedAt = &s
	}
	for _, n := range v.MissingExtensions {
		m.MissingExtensions = append(m.MissingExtensions, &model.ImportExtensionNeed{PackageName: n.Package, Name: n.Name, Titles: int32(n.Count)})
	}
	for _, n := range v.MissingTrackers {
		m.MissingTrackers = append(m.MissingTrackers, &model.ImportTrackerNeed{TrackerKey: n.Key, Name: n.Name, Titles: int32(n.Count)})
	}
	return m, nil
}

// importStep runs one step on an import and returns it as it stands after.
func (r *mutationResolver) importStep(ctx context.Context, id string, step func(context.Context, int64) error) (*model.ImportJob, error) {
	jobID, err := parseID(id)
	if err != nil {
		return nil, err
	}
	if err := step(ctx, jobID); err != nil {
		return nil, err
	}
	return r.importJob(ctx, jobID)
}

func toImportItem(it sqlcgen.ImportItem) *model.ImportItem {
	m := &model.ImportItem{
		Index:       int32(it.Idx),
		Title:       it.Title,
		ContentType: model.ContentType(strings.ToUpper(it.ContentType)),
		Plan:        model.ImportPlan(strings.ToUpper(it.Plan)),
		Error:       nullStringPtr(it.Error),
	}
	if u := proxyImageURL(it.Cover); u != "" {
		m.CoverURL = &u
	}
	if it.PlanDetail != "" {
		m.PlanDetail = &it.PlanDetail
	}
	if it.FoundOn != "" {
		m.FoundOn = &it.FoundOn
	}
	if it.Outcome.Valid {
		o := model.ImportOutcome(strings.ToUpper(it.Outcome.String))
		m.Outcome = &o
	}
	if it.MediaID.Valid {
		id := strconv.FormatInt(it.MediaID.Int64, 10)
		m.MediaID = &id
	}
	return m
}

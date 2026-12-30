package metadata

import (
	"context"
	"fmt"
	"log"

	"tsunagu/backend/internal/db"
	"tsunagu/backend/internal/titles"
)

const pruneBatch = 200

// RecordOrder records the order the sources' details win in; titles can't be resolved before it.
func (m *Manager) RecordOrder(ctx context.Context) error {
	order := make([]string, len(m.sources))
	for i, s := range m.sources {
		order[i] = s.Key
	}
	return titles.SetProviderOrder(ctx, m.q, order)
}

// Prune drops what sources no longer on the server's list stored, and reports whether it dropped anything.
func (m *Manager) Prune(ctx context.Context) (bool, error) {
	stored, err := m.q.ListMetadataProviders(ctx)
	if err != nil {
		return false, err
	}
	pruned := false
	for _, p := range stored {
		if _, err := m.Source(p); err == nil {
			continue
		}
		if err := m.drop(ctx, p); err != nil {
			return pruned, fmt.Errorf("drop what %s stored: %w", p, err)
		}
		pruned = true
	}
	return pruned, nil
}

func (m *Manager) drop(ctx context.Context, provider string) error {
	ids, err := m.q.ListMediaWithProvider(ctx, provider)
	if err != nil {
		return err
	}
	for start := 0; start < len(ids); start += pruneBatch {
		if start > 0 && !db.LetWritersIn(ctx) {
			return ctx.Err()
		}
		if err := m.dropFrom(ctx, provider, ids[start:min(start+pruneBatch, len(ids))]); err != nil {
			return err
		}
	}
	if err := m.q.DeleteMetadataDismissals(ctx, provider); err != nil {
		return err
	}
	if err := m.q.DeleteMetadataMisses(ctx, provider); err != nil {
		return err
	}
	if err := m.q.DeleteSettingsUnder(ctx, SettingKey(provider, "")); err != nil {
		return err
	}
	log.Printf("metadata: %s is no longer a source; dropped what it stored for %d titles", provider, len(ids))
	return nil
}

func (m *Manager) dropFrom(ctx context.Context, provider string, ids []int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	qtx := m.q.WithTx(tx)
	for _, id := range ids {
		if err := titles.RemoveMetadata(ctx, qtx, id, provider); err != nil {
			return err
		}
	}
	return tx.Commit()
}

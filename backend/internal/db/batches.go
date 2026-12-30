package db

import (
	"context"
	"time"

	"tsunagu/backend/internal/sleep"
)

// writerTurn outlasts SQLite's longest sleep between busy retries, so a writer waiting on a bulk pass wakes inside the gap.
const writerTurn = 120 * time.Millisecond

// LetWritersIn pauses a bulk pass between two batches, so writers it kept waiting get the lock; false means ctx ended.
func LetWritersIn(ctx context.Context) bool { return sleep.For(ctx, writerTurn) }

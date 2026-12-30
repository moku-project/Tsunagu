package db

import (
	"context"
	"time"

	"tsunagu/backend/internal/sleep"
)

// writerTurn outlasts SQLite's longest busy-retry sleep, so a waiting writer wakes inside the gap.
const writerTurn = 120 * time.Millisecond

// LetWritersIn pauses a bulk pass between batches so waiting writers get the lock; false means ctx ended.
func LetWritersIn(ctx context.Context) bool { return sleep.For(ctx, writerTurn) }

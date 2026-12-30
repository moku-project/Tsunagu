package mokusync

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

// Engine owns this instance's sync state in the Tsunagu database.
type Engine struct {
	db     *sql.DB
	node   string
	nameMu sync.Mutex
	name   string
	hlc    *HLC
	mu     sync.Mutex
	// wall overrides the time local changes are stamped with; tests use it to stage concurrent edits.
	wall      func() int64
	resolve   resolveState
	resolver  Resolver
	recompute Recomputer
	matcher   Matcher
	// regrouped are titles whose sources the last write moved or reordered; guarded by mu.
	regrouped map[int64]bool
	// decided are the matches the last write took from other devices; guarded by mu.
	decided []decided
	notify  notifier
	// newOps is set while a write stores ops this instance hadn't seen; guarded by mu.
	newOps bool
	// remoteChanged tells the runner applied ops may have left titles to fetch.
	remoteChanged atomic.Bool
	// syncPort is the LAN port peers reach this instance on; 0 when it only dials out.
	syncPort atomic.Int32
	// listenProblem says why other devices may not reach this one, like the sync port being taken; "" when fine.
	listenProblem atomic.Pointer[string]
	discover      func(ctx context.Context, self string) ([]Nearby, error)
	// unreachable counts dialed peers whose watcher is failing; discovery then looks for their new address.
	unreachable  atomic.Int32
	pairFailures atomic.Int32
	// watchers are peers holding exchanges open with this instance; failing are peers this one can't reach.
	watchers inbound
	failing  sync.Map
	firewall firewallCache
	wake     notifier
	renamed  notifier
}

// notifier wakes everyone waiting for the next change; each change replaces the channel.
type notifier struct {
	mu sync.Mutex
	ch chan struct{}
}

func (n *notifier) wait() <-chan struct{} {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ch == nil {
		n.ch = make(chan struct{})
	}
	return n.ch
}

func (n *notifier) broadcast() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ch != nil {
		close(n.ch)
		n.ch = nil
	}
}

// SetResolver lets the runner fetch library titles this instance doesn't have yet.
func (e *Engine) SetResolver(r Resolver) { e.resolver = r }

// Recomputer ranks a title for the content filter again; what its sources carry decides that.
type Recomputer interface {
	RecomputeMedia(ctx context.Context, mediaID int64) error
}

// SetRecomputer re-ranks titles another device merged or split once they land here.
func (e *Engine) SetRecomputer(r Recomputer) { e.recompute = r }

// FallbackPort is the port the peer listener took last time its own was in use; 0 when it never had to.
func (e *Engine) FallbackPort(ctx context.Context) int {
	v, _ := e.meta(ctx, e.db, "fallback_port")
	n, _ := strconv.Atoi(v)
	return n
}

func (e *Engine) SetFallbackPort(ctx context.Context, port int) error {
	_, err := e.db.ExecContext(ctx, `INSERT INTO sync_meta (key, value) VALUES ('fallback_port', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.Itoa(port))
	return err
}

// SetSyncPort records the port the peer listener took and starts the firewall check, so the first status has it.
func (e *Engine) SetSyncPort(port int) {
	e.syncPort.Store(int32(port))
	e.Firewall()
}

// SyncPort is the port peers reach this instance on, or 0 when it only dials out.
func (e *Engine) SyncPort() int { return int(e.syncPort.Load()) }

// SetListenProblem records why other devices may fail to reach this one, for the apps to show; "" clears it.
func (e *Engine) SetListenProblem(msg string) { e.listenProblem.Store(&msg) }

// ListenProblem is what SetListenProblem last recorded.
func (e *Engine) ListenProblem() string {
	if p := e.listenProblem.Load(); p != nil {
		return *p
	}
	return ""
}

// SetDiscovery turns on finding instances on the local network; call before Run.
func (e *Engine) SetDiscovery(find func(ctx context.Context, self string) ([]Nearby, error)) {
	e.discover = find
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Open loads or creates this instance's node ID, op counter and clock.
func Open(ctx context.Context, db *sql.DB) (*Engine, error) {
	e := &Engine{db: db, resolve: resolveState{failed: map[string]time.Time{}}}
	node, err := e.meta(ctx, db, "node")
	if err != nil {
		return nil, err
	}
	if node == "" {
		if node, err = initNode(ctx, db); err != nil {
			return nil, err
		}
	}
	e.node = node
	if e.name, err = e.meta(ctx, db, "name"); err != nil {
		return nil, err
	}
	last := Clock{}
	if s, err := e.meta(ctx, db, "clock"); err != nil {
		return nil, err
	} else if s != "" {
		if last, err = ParseClock(s); err != nil {
			return nil, err
		}
	}
	e.hlc = NewHLC(node, last)
	return e, nil
}

func (e *Engine) Node() string { return e.node }

func (e *Engine) Name() string {
	e.nameMu.Lock()
	defer e.nameMu.Unlock()
	return e.name
}

// maxNameLength keeps a name readable in a list on a phone screen.
const maxNameLength = 40

// ErrUnnamed is returned until someone names this device, so no other device sees it under a placeholder.
var ErrUnnamed = errors.New("name this device before pairing it")

// SetName changes the name other instances show for this one; they pick it up on their next sync.
func (e *Engine) SetName(ctx context.Context, name string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return errors.New("device name can't be empty")
	}
	if utf8.RuneCountInString(name) > maxNameLength {
		return fmt.Errorf("device name can't be longer than %d characters", maxNameLength)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("device name can't contain control characters")
	}
	if _, err := e.db.ExecContext(ctx, `INSERT INTO sync_meta (key, value) VALUES ('name', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, name); err != nil {
		return err
	}
	e.nameMu.Lock()
	e.name = name
	e.nameMu.Unlock()
	e.renamed.broadcast()
	return nil
}

func (e *Engine) meta(ctx context.Context, q querier, key string) (string, error) {
	var v string
	err := q.QueryRowContext(ctx, `SELECT value FROM sync_meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read sync meta %s: %w", key, err)
	}
	return v, nil
}

// Holds SQLite's write lock so no writer slips in between projecting and clearing.
func (e *Engine) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	regrouped, matches, err := e.writeLocked(ctx, fn)
	if err != nil {
		return err
	}
	if e.matcher != nil {
		for _, d := range matches {
			e.matcher.MatchDecided(ctx, d.media, d.provider)
		}
	}
	// Ranked after the lock is let go, so other syncs don't wait on the content filter.
	if e.recompute != nil {
		for id := range regrouped {
			if err := e.recompute.RecomputeMedia(ctx, id); err != nil {
				log.Printf("moku sync: rank title %d: %v", id, err)
			}
		}
	}
	return nil
}

func (e *Engine) writeLocked(ctx context.Context, fn func(tx *sql.Tx) error) (map[int64]bool, []decided, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("begin sync tx: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE sync_meta SET value = value WHERE key = 'node'`); err != nil {
		return nil, nil, fmt.Errorf("lock sync tx: %w", err)
	}
	e.newOps = false
	e.regrouped, e.decided = nil, nil
	if err := fn(tx); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO sync_meta (key, value) VALUES ('clock', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, e.hlc.Last().String()); err != nil {
		return nil, nil, fmt.Errorf("save clock: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	if e.newOps {
		e.notify.broadcast()
	}
	return e.regrouped, e.decided, nil
}

// One transaction, so a crash can't leave a node whose old library never syncs.
func initNode(ctx context.Context, db *sql.DB) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	node := hex.EncodeToString(b)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	for _, kv := range [][2]string{{"node", node}, {"seq", "0"}, {"rows", "1"}} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_meta (key, value) VALUES (?, ?)`, kv[0], kv[1]); err != nil {
			return "", fmt.Errorf("init sync meta: %w", err)
		}
	}
	if err := enqueueExisting(ctx, tx); err != nil {
		return "", err
	}
	return node, tx.Commit()
}

func (e *Engine) ProjectAll(ctx context.Context) error {
	return e.write(ctx, func(tx *sql.Tx) error {
		if _, err := e.capture(ctx, tx); err != nil {
			return err
		}
		var baseline int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM sync_dirty`).Scan(&baseline); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT kind, key, field FROM sync_registers
			UNION SELECT DISTINCT kind, key, element FROM sync_set_adds ORDER BY 1, 2, 3`)
		if err != nil {
			return err
		}
		var targets []target
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.kind, &t.key, &t.field); err != nil {
				rows.Close()
				return err
			}
			targets = append(targets, t)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, t := range targets {
			if err := e.project(ctx, tx, t); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM sync_dirty WHERE id > ?`, baseline)
		return err
	})
}

func splitKey(key string, parts int) ([]string, bool) {
	p := strings.Split(key, KeySep)
	return p, len(p) == parts
}

func nowMillis() int64 { return time.Now().UnixMilli() }

// Named reports whether someone has named this device; pairing and announcing wait until then.
func (e *Engine) Named() bool { return e.Name() != "" }

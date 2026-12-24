package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Waiters is the registry of long-pollers: at most ONE per ask, at most N per account, across every hub instance.
//
// The claim ("this waiter holds this ask") lives in Postgres, so the rules are exact however the load balancer spreads requests.
// Waking is two-stage: the instance that holds the connection is woken directly when the change was made on that same instance,
// and by a Postgres NOTIFY (delivered when the changing transaction commits) when it was made on another.
type Waiters interface {
	// Register claims the ask for the waiter. Call it BEFORE reading the ask, so a change that lands in between still wakes the poller.
	// Another live waiter gives 409 waiter_conflict; an account over its limit gives 429 too_many_waiters; the SAME waiter id
	// reconnecting (here or on another instance) takes over, and the older connection ends with "superseded".
	Register(ctx context.Context, req WaitRequest) (Waiter, error)
	// Wake ends the wait of a poller held by THIS instance (why: "changed", "shutdown", …). A no-op when nobody waits here.
	Wake(askID, why string)
	// Has reports whether this instance holds a poller on the ask.
	Has(askID string) bool
	// WakeAll ends every wait held by this instance (shutdown, or a lost LISTEN connection).
	WakeAll(why string)
	// Notify announces, inside the changing transaction, that the ask changed: other instances wake their pollers on commit.
	Notify(ctx context.Context, q Querier, askID string) error
	// Open is the number of polls this instance holds.
	Open() int
	// Ready reports whether the wake-up listener is connected (readiness).
	Ready() bool
	// Start connects the listener. It fails if Postgres cannot be reached, so a broken start-up is loud.
	Start(ctx context.Context) error
	// Close stops the listener and removes this instance's claims.
	Close(ctx context.Context)
}

// WaitRequest is one long-poll asking to be registered.
type WaitRequest struct {
	AskID, UserID, WaiterID string
	MaxWait                 time.Duration // the longest this poll holds its connection
	MaxPerUser              int           // the account's cap on concurrent waiters (0 = none)
}

// Waiter is one registered long-poll.
type Waiter interface {
	// Wait blocks until the ask changes, d passes or ctx ends; it returns why ("changed", "timeout", "aborted", "superseded", …).
	Wait(ctx context.Context, d time.Duration) string
	// Close releases the registration. Always call it.
	Close()
}

// ListenerAppName is the application_name of the wake-up listener's database connection.
const ListenerAppName = "unstick-listener"

// waiterGraceMS is how long past its longest wait a claim stays valid: a claim left behind by a crashed instance stops counting by itself.
const waiterGraceMS = 15_000

// ───────────────────────── local half ─────────────────────────

// localRegistry holds the polls whose connection this process owns.
type localRegistry struct {
	mu sync.Mutex
	m  map[string]*localWaiter
}

type localWaiter struct {
	reg   *localRegistry
	askID string
	id    string
	regID string
	wake  chan string
}

func newLocalRegistry() *localRegistry { return &localRegistry{m: map[string]*localWaiter{}} }

func (r *localRegistry) register(askID, waiterID, regID string) *localWaiter {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur := r.m[askID]; cur != nil {
		cur.signal("superseded")
	}
	w := &localWaiter{reg: r, askID: askID, id: waiterID, regID: regID, wake: make(chan string, 1)}
	r.m[askID] = w
	return w
}

func (w *localWaiter) signal(why string) {
	select {
	case w.wake <- why:
	default:
	}
}

func (r *localRegistry) wakeAsk(askID, why string) {
	r.mu.Lock()
	w := r.m[askID]
	r.mu.Unlock()
	if w != nil {
		w.signal(why)
	}
}

// wakeOthers wakes the poll on askID unless it is the registration regID (a takeover announced by another instance).
func (r *localRegistry) wakeOthers(askID, regID, why string) {
	r.mu.Lock()
	w := r.m[askID]
	r.mu.Unlock()
	if w != nil && w.regID != regID {
		w.signal(why)
	}
}

func (r *localRegistry) has(askID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[askID] != nil
}

func (r *localRegistry) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.m)
}

func (r *localRegistry) wakeAll(why string) {
	r.mu.Lock()
	all := make([]*localWaiter, 0, len(r.m))
	for _, w := range r.m {
		all = append(all, w)
	}
	r.mu.Unlock()
	for _, w := range all {
		w.signal(why)
	}
}

func (w *localWaiter) Wait(ctx context.Context, d time.Duration) string {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case why := <-w.wake:
		return why
	case <-t.C:
		return "timeout"
	case <-ctx.Done():
		return "aborted"
	}
}

func (w *localWaiter) Close() {
	w.reg.mu.Lock()
	defer w.reg.mu.Unlock()
	if w.reg.m[w.askID] == w {
		delete(w.reg.m, w.askID)
	}
}

// ───────────────────────── Postgres-backed registry ─────────────────────────

// PGWaiters is the Waiters implementation over Postgres (claims in ask_waiters, wake-ups by LISTEN/NOTIFY).
type PGWaiters struct {
	pool     *pgxpool.Pool
	clock    clock.Clock
	log      *slog.Logger
	instance string
	local    *localRegistry

	chanMu  sync.Mutex
	channel string

	ready  atomic.Bool
	cancel context.CancelFunc
	done   chan struct{}
	// idle is how long the listener waits for a notification before checking that its connection is still alive.
	idle time.Duration
}

// NewPGWaiters makes the registry of one hub instance. The instance id is random per process: it only tells an instance's own
// notifications from the others' and lets a clean shutdown remove its claims.
func NewPGWaiters(pool *pgxpool.Pool, clk clock.Clock, log *slog.Logger) *PGWaiters {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return &PGWaiters{pool: pool, clock: clk, log: log, instance: hex.EncodeToString(b[:]), local: newLocalRegistry(), idle: 10 * time.Second}
}

func (r *PGWaiters) Wake(askID, why string) { r.local.wakeAsk(askID, why) }
func (r *PGWaiters) Has(askID string) bool  { return r.local.has(askID) }
func (r *PGWaiters) WakeAll(why string)     { r.local.wakeAll(why) }
func (r *PGWaiters) Open() int              { return r.local.count() }
func (r *PGWaiters) Ready() bool            { return r.ready.Load() }

// channelName is the NOTIFY channel. Channels are per database, not per schema, so a schema other than "public" (tests run many
// hubs in one database, one schema each) gets its own channel and cannot hear the others.
func (r *PGWaiters) channelName(ctx context.Context) (string, error) {
	r.chanMu.Lock()
	defer r.chanMu.Unlock()
	if r.channel != "" {
		return r.channel, nil
	}
	var schema string
	if err := r.pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return "", err
	}
	r.channel = "unstick_ask"
	if schema != "public" {
		r.channel += "_" + schema
	}
	return r.channel, nil
}

func (r *PGWaiters) Notify(ctx context.Context, q Querier, askID string) error {
	ch, err := r.channelName(ctx)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `SELECT pg_notify($1, $2)`, ch, "changed:"+r.instance+":"+askID)
	return err
}

func (r *PGWaiters) Register(ctx context.Context, req WaitRequest) (Waiter, error) {
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	regID := hex.EncodeToString(rb[:])
	takeover, err := r.claim(ctx, req, regID)
	if err != nil {
		return nil, err
	}
	lw := r.local.register(req.AskID, req.WaiterID, regID)
	if takeover { // the older connection may be on another instance: tell it (ours, if any, was ended just above)
		if ch, err := r.channelName(ctx); err == nil {
			if _, err := r.pool.Exec(ctx, `SELECT pg_notify($1, $2)`, ch, "superseded:"+req.AskID+":"+regID); err != nil {
				r.log.Warn("takeover notice failed", "error", err.Error())
			}
		}
	}
	return &pgWaiter{r: r, lw: lw, askID: req.AskID, regID: regID}, nil
}

// claim writes the claim row under the account lock (so the per-account count is exact) and reports whether it took over a live one.
func (r *PGWaiters) claim(ctx context.Context, req WaitRequest, regID string) (takeover bool, err error) {
	for attempt := 0; ; attempt++ {
		takeover = false
		err = pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			if err := lockUser(ctx, tx, req.UserID); err != nil {
				return err
			}
			now := r.clock.NowMS()
			var curWaiter string
			var curExp int64
			err := tx.QueryRow(ctx, `SELECT waiter_id, expires_at FROM ask_waiters WHERE ask_id = $1 FOR UPDATE`, req.AskID).Scan(&curWaiter, &curExp)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			live := err == nil && curExp > now
			if live && curWaiter != req.WaiterID {
				return herr.New(409, "waiter_conflict", "another client is already waiting on this ask")
			}
			if live {
				takeover = true
			} else if req.MaxPerUser > 0 {
				var open int
				if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM ask_waiters WHERE user_id = $1 AND expires_at > $2 AND ask_id <> $3`,
					req.UserID, now, req.AskID).Scan(&open); err != nil {
					return err
				}
				if open >= req.MaxPerUser {
					return herr.New(429, "too_many_waiters", "too many open long-polls for this account").WithRetryAfter(5)
				}
			}
			_, err = tx.Exec(ctx, `INSERT INTO ask_waiters(ask_id, user_id, waiter_id, reg_id, instance_id, expires_at) VALUES($1,$2,$3,$4,$5,$6)
				ON CONFLICT (ask_id) DO UPDATE SET user_id = EXCLUDED.user_id, waiter_id = EXCLUDED.waiter_id, reg_id = EXCLUDED.reg_id,
				  instance_id = EXCLUDED.instance_id, expires_at = EXCLUDED.expires_at`,
				req.AskID, req.UserID, req.WaiterID, regID, r.instance, now+req.MaxWait.Milliseconds()+waiterGraceMS)
			return err
		})
		if err == nil || attempt >= 2 || !retryable(err) {
			return takeover, err
		}
	}
}

type pgWaiter struct {
	r     *PGWaiters
	lw    *localWaiter
	askID string
	regID string
}

func (w *pgWaiter) Wait(ctx context.Context, d time.Duration) string { return w.lw.Wait(ctx, d) }

func (w *pgWaiter) Close() {
	w.lw.Close()
	// The request context may be gone already (the client hung up): the claim must still be released.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := w.r.pool.Exec(ctx, `DELETE FROM ask_waiters WHERE ask_id = $1 AND reg_id = $2`, w.askID, w.regID); err != nil {
		w.r.log.Warn("releasing a waiter claim failed (it expires by itself)", "error", err.Error())
	}
}

// ───────────────────────── listener ─────────────────────────

func (r *PGWaiters) connect(ctx context.Context) (*pgx.Conn, error) {
	ch, err := r.channelName(ctx)
	if err != nil {
		return nil, err
	}
	// A dedicated, direct connection (never one from the pool, never through a transaction-pooling proxy): LISTEN is per session.
	cc := r.pool.Config().ConnConfig.Copy()
	cc.RuntimeParams["application_name"] = ListenerAppName // so an operator can tell it apart in pg_stat_activity
	conn, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{ch}.Sanitize()); err != nil {
		_ = conn.Close(context.Background())
		return nil, err
	}
	return conn, nil
}

func (r *PGWaiters) Start(ctx context.Context) error {
	conn, err := r.connect(ctx)
	if err != nil {
		return fmt.Errorf("wake-up listener: %w", err)
	}
	lctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.done = cancel, make(chan struct{})
	go r.run(lctx, conn)
	return nil
}

func (r *PGWaiters) run(ctx context.Context, conn *pgx.Conn) {
	defer close(r.done)
	backoff := time.Second
	for {
		if conn != nil {
			r.ready.Store(true)
			err := r.pump(ctx, conn)
			r.ready.Store(false)
			cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = conn.Close(cctx)
			cancel()
			conn = nil
			if ctx.Err() != nil {
				return
			}
			r.log.Warn("wake-up listener lost; reconnecting", "error", err.Error())
		}
		for conn == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			c, err := r.connect(ctx)
			if err != nil {
				backoff = min(backoff*2, 10*time.Second)
				continue
			}
			conn, backoff = c, time.Second
			// Anything that changed while we were deaf was never announced to us: let every local poller look again.
			r.local.wakeAll("changed")
		}
	}
}

// pump delivers notifications until the connection fails. While idle it checks the connection is alive, so a silently dead one
// (a failover, a dropped NAT entry) is noticed within one idle period and not when the next change goes unannounced.
func (r *PGWaiters) pump(ctx context.Context, conn *pgx.Conn) error {
	for {
		wctx, cancel := context.WithTimeout(ctx, r.idle)
		n, err := conn.WaitForNotification(wctx)
		expired := wctx.Err() != nil
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !expired {
				return err
			}
			pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				return err
			}
			continue
		}
		r.handle(n.Payload)
	}
}

func (r *PGWaiters) handle(payload string) {
	kind, rest, _ := strings.Cut(payload, ":")
	switch kind {
	case "changed": // changed:<instance>:<ask>; our own changes already woke our pollers when they committed
		inst, ask, _ := strings.Cut(rest, ":")
		if inst != r.instance {
			r.local.wakeAsk(ask, "changed")
		}
	case "superseded": // superseded:<ask>:<registration that took over>
		ask, reg, _ := strings.Cut(rest, ":")
		r.local.wakeOthers(ask, reg, "superseded")
	}
}

func (r *PGWaiters) Close(ctx context.Context) {
	if r.cancel != nil {
		r.cancel()
		<-r.done
	}
	r.ready.Store(false)
	if _, err := r.pool.Exec(ctx, `DELETE FROM ask_waiters WHERE instance_id = $1`, r.instance); err != nil {
		r.log.Warn("removing this instance's waiter claims failed (they expire by themselves)", "error", err.Error())
	}
}

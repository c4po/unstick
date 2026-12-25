// Package hub assembles the domain (core), the push channels (notify) and the scheduler into one running hub.
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/metrics"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/notify"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Hub is the whole service minus HTTP.
type Hub struct {
	Cfg      *config.Config
	Clock    clock.Clock
	Pool     *pgxpool.Pool
	Store    *core.Store
	Accounts *core.Accounts
	Notifier *notify.Notifier
	Log      *slog.Logger
	Metrics  *metrics.Registry

	// TickHooks run at the end of every scheduler step (the HTTP layer prunes its rate-limit windows there).
	TickHooks []func()

	cancel context.CancelFunc
	done   chan struct{}
	bg     sync.WaitGroup

	draining atomic.Bool // set when shutdown begins: /readyz turns 503 so the load balancer stops sending traffic
	schemaOK atomic.Bool // the schema was checked once and is new enough (it can only move forward)

	tickSeconds *metrics.HistogramVec
	tickErrors  *metrics.CounterVec
	pushTotal   *metrics.CounterVec

	retentionDeleted *metrics.CounterVec
	retentionRuns    *metrics.CounterVec
	retentionOKAt    atomic.Int64 // unix seconds of the last pass that ended without an error (0 = none yet)
}

// New wires a hub. waiters nil = the Postgres-backed registry (the only production implementation); extra are additional channels
// (tests inject a recorder); the real ones come from the configuration.
func New(cfg *config.Config, pool *pgxpool.Pool, clk clock.Clock, log *slog.Logger, waiters core.Waiters, extra ...notify.Channel) *Hub {
	h := &Hub{Cfg: cfg, Clock: clk, Pool: pool, Log: log, Metrics: metrics.New()}
	if waiters == nil {
		waiters = core.NewPGWaiters(pool, clk, log)
	}
	h.Store = core.NewStore(pool, clk, cfg, waiters, h.onStoreEvent)
	h.Accounts = core.NewAccounts(pool, clk, h.Store, cfg)
	channels := append([]notify.Channel{}, extra...)
	// Real push channels are added by the caller through extra (APNs arrives with the push package).
	if len(channels) == 0 || cfg.LogNotifier {
		channels = append(channels, notify.LogChannel{Log: log, CanReach: cfg.LogNotifier})
	}
	h.Notifier = notify.New(h.Store, log, channels...)
	h.registerMetrics()
	return h
}

func (h *Hub) registerMetrics() {
	m := h.Metrics
	h.tickSeconds = m.Histogram("unstick_scheduler_tick_seconds", "Duration of one scheduler step.", metrics.LatencyBuckets)
	h.tickErrors = m.Counter("unstick_scheduler_errors_total", "Scheduler steps that ended in an error.")
	h.pushTotal = m.Counter("unstick_push_total", "Push notifications handed to a channel, by outcome.", "channel", "kind", "result")
	h.Notifier.Observe = func(channel, kind string, r notify.Result, err error) {
		if err != nil {
			h.pushTotal.Inc(channel, kind, "failed")
			return
		}
		h.pushTotal.Add(float64(r.Sent), channel, kind, "sent")
		h.pushTotal.Add(float64(r.Failed), channel, kind, "failed")
	}
	h.retentionDeleted = m.Counter("unstick_retention_deleted_total", "Rows the retention job deleted, by kind.", "kind")
	h.retentionRuns = m.Counter("unstick_retention_runs_total", "Retention passes, by outcome (ok, busy = another instance was deleting, error).", "result")
	m.Gauge("unstick_retention_last_success_timestamp_seconds", "When a retention pass last finished without an error (absent until the first one).", func(emit func(float64, ...string)) {
		if at := h.retentionOKAt.Load(); at > 0 {
			emit(float64(at))
		}
	})
	m.Gauge("unstick_longpolls_open", "Long-polls held by this instance.", func(emit func(float64, ...string)) {
		emit(float64(h.Store.Waiters().Open()))
	})
	m.Gauge("unstick_listener_up", "1 when this instance's wake-up listener is connected.", func(emit func(float64, ...string)) {
		if h.Store.Waiters().Ready() {
			emit(1)
		} else {
			emit(0)
		}
	})
	m.Gauge("unstick_asks_pending", "Asks waiting for an answer (whole cluster).", func(emit func(float64, ...string)) {
		if n, _, ok := h.pendingStats(); ok {
			emit(float64(n))
		}
	})
	m.Gauge("unstick_oldest_pending_ask_age_seconds", "Age of the oldest ask still waiting for an answer (whole cluster; 0 when none).", func(emit func(float64, ...string)) {
		if n, oldest, ok := h.pendingStats(); ok {
			age := 0.0
			if n > 0 {
				age = float64(h.now()-oldest) / 1000
			}
			emit(age)
		}
	})
	m.Gauge("unstick_db_pool_connections", "Database pool connections by state.", func(emit func(float64, ...string)) {
		st := h.Pool.Stat()
		emit(float64(st.AcquiredConns()), "acquired")
		emit(float64(st.IdleConns()), "idle")
		emit(float64(st.MaxConns()), "max")
	}, "state")
}

// RetentionPolicy is the retention the configuration asks for.
func (h *Hub) RetentionPolicy() core.RetentionPolicy {
	c := h.Cfg
	return core.RetentionPolicy{AskDays: c.RetentionAskDays, AuditDays: c.RetentionAuditDays, RevokedDays: c.RetentionRevokedDays}
}

// RunRetention deletes what the retention policy says is old enough, once. It is separate from Tick on purpose: deleting must never
// delay a push or an expiry, so a failure here is only logged and counted. Several instances may call it; one deletes at a time.
func (h *Hub) RunRetention(ctx context.Context) (core.RetentionResult, error) {
	p := h.RetentionPolicy()
	if !p.Enabled() {
		return core.RetentionResult{}, nil
	}
	res, err := h.Store.Retain(ctx, p)
	h.retentionDeleted.Add(float64(res.Asks), "asks")
	h.retentionDeleted.Add(float64(res.Audit), "audit")
	h.retentionDeleted.Add(float64(res.Keys), "keys")
	h.retentionDeleted.Add(float64(res.Devices), "devices")
	switch {
	case err != nil:
		if ctx.Err() == nil {
			h.retentionRuns.Inc("error")
			h.Log.Warn("retention failed", "error", err.Error(), "deleted", res.Total())
		}
	case res.Busy:
		h.retentionRuns.Inc("busy")
	default:
		h.retentionRuns.Inc("ok")
		h.retentionOKAt.Store(h.Clock.NowMS() / 1000)
		if res.Total() > 0 {
			h.Log.Info("retention deleted old data", "asks", res.Asks, "audit", res.Audit, "keys", res.Keys, "devices", res.Devices)
		}
	}
	return res, err
}

// retentionLoop runs a pass soon after start (a new release catches up at once) and then every RetentionIntervalSec.
func (h *Hub) retentionLoop(ctx context.Context) {
	interval := time.Duration(h.Cfg.RetentionIntervalSec) * time.Second
	wait := min(30*time.Second, interval)
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		_, _ = h.RunRetention(ctx)
		wait = interval
	}
}

// pendingStats counts the asks waiting for an answer and the creation time of the oldest (ok=false when the database does not answer).
func (h *Hub) pendingStats() (n int, oldest int64, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.Pool.QueryRow(ctx, `SELECT COUNT(*), COALESCE(MIN(created_at), 0) FROM asks WHERE status = 'pending'`).Scan(&n, &oldest); err != nil {
		return 0, 0, false
	}
	return n, oldest, true
}

// Drain makes /readyz fail from now on: the first step of a graceful shutdown, so the load balancer takes this instance out of
// rotation before connections are closed.
func (h *Hub) Drain() { h.draining.Store(true) }

// Ready reports whether this instance should receive traffic: not draining, database reachable and its schema new enough, wake-up
// listener connected. The error says which check failed.
func (h *Hub) Ready(ctx context.Context) error {
	if h.draining.Load() {
		return errors.New("shutting down")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := h.Pool.Ping(ctx); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	if !h.schemaOK.Load() {
		if err := core.CheckSchema(ctx, h.Pool); err != nil {
			return err
		}
		h.schemaOK.Store(true)
	}
	if !h.Store.Waiters().Ready() {
		return errors.New("wake-up listener is not connected")
	}
	return nil
}

func (h *Hub) now() int64 { return h.Clock.NowMS() }

// ViewFor renders a pushed ask the way a device sees it (nil if the ask is not visible to devices).
func (h *Hub) ViewFor(ctx context.Context, a *model.Ask) (*core.DeviceView, error) {
	r, err := h.Store.GetForDevice(ctx, a.UserID, a.ID)
	if err != nil || r == nil {
		return nil, err
	}
	v := core.MakeDeviceView(r, h.now())
	return &v, nil
}

// onStoreEvent: an ask that was pushed and is now resolved gets its notification replaced. An ask that never reached the phone
// (still in its grace period, or answered at the computer first) sends nothing.
func (h *Hub) onStoreEvent(kind string, a *model.Ask) {
	if kind != "resolved" || a.PushedAt == nil || (a.StatusReason != nil && *a.StatusReason == "notified") {
		return
	}
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		v, err := h.ViewFor(ctx, a)
		if err != nil || v == nil {
			return
		}
		h.Notifier.Resolved(ctx, v, a.UserID)
	}()
}

// PushNow claims an ask for delivery and pushes it.
func (h *Hub) PushNow(ctx context.Context, a *model.Ask) (notify.Delivery, error) {
	pushed, err := h.Store.MarkPushed(ctx, a.ID)
	if err != nil {
		return notify.Delivery{}, err
	}
	if pushed == nil {
		return notify.Delivery{Note: "not pending"}, nil
	}
	return h.deliver(ctx, pushed)
}

// deliverTimeout bounds one claimed ask's delivery (every channel has its own, shorter limit).
const deliverTimeout = 20 * time.Second

// detach gives a claimed ask's delivery a context that outlives its trigger. Claiming an ask (pushed_at / reminded_at) is permanent and
// nothing selects it again, so a delivery cut short by the agent hanging up, or by the scheduler stopping on SIGTERM during a
// rolling update, would be a push that is silently lost.
func detach(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), deliverTimeout)
}

func (h *Hub) deliver(ctx context.Context, pushed *model.Ask) (notify.Delivery, error) {
	ctx, cancel := detach(ctx)
	defer cancel()
	v, err := h.ViewFor(ctx, pushed)
	if err != nil || v == nil {
		return notify.Delivery{}, err
	}
	d := h.Notifier.Deliver(ctx, v, pushed.UserID)
	if pushed.Type == "notify" && len(pushed.Options) == 0 { // a one-way notice is done once delivered
		if _, err := h.Store.CompleteNotify(ctx, pushed); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (h *Hub) remind(ctx context.Context, row *model.Ask) {
	ctx, cancel := detach(ctx)
	defer cancel()
	if v, err := h.ViewFor(ctx, row); err == nil && v != nil {
		h.Notifier.Remind(ctx, v, row.UserID)
	}
}

// each runs fn for every row at once and waits for all of them.
func each(rows []*model.Ask, fn func(*model.Ask)) {
	var wg sync.WaitGroup
	for _, row := range rows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(row)
		}()
	}
	wg.Wait()
}

// Tick is one scheduler step. Everything in it is derived from the database, so a restart loses nothing: overdue asks expire,
// vanished agents are cancelled, asks whose grace period is over are pushed, loud reminders go out.
func (h *Hub) Tick(ctx context.Context) (err error) {
	t0 := time.Now()
	defer func() {
		h.tickSeconds.Observe(time.Since(t0).Seconds())
		if err != nil && ctx.Err() == nil {
			h.tickErrors.Inc()
		}
	}()
	if _, err := h.Store.ExpireDue(ctx); err != nil {
		return err
	}
	if _, err := h.Store.ExpireLeases(ctx); err != nil {
		return err
	}
	if err := h.Store.PruneWaiters(ctx); err != nil {
		return err
	}
	// The Take* calls return what they claimed even when a later claim failed. Those rows are already marked, so they are delivered
	// before the error is reported: nothing would ever pick them up again.
	due, err := h.Store.TakePushDue(ctx)
	each(due, func(row *model.Ask) {
		if _, err := h.deliver(ctx, row); err != nil {
			h.Log.Warn("push failed", "error", err.Error())
		}
	})
	if err != nil {
		return err
	}
	reminders, err := h.Store.TakeReminders(ctx)
	each(reminders, func(row *model.Ask) { h.remind(ctx, row) })
	if err != nil {
		return err
	}
	for _, f := range h.TickHooks {
		f()
	}
	return nil
}

// Start runs the start-up sweep (a restart must not make live agents look dead, and anything that came due while we were down is
// handled before taking traffic) and then the scheduler loop in the background. SweepMS <= 0 means the caller drives Tick itself.
func (h *Hub) Start(ctx context.Context) error {
	if err := h.Store.Waiters().Start(ctx); err != nil {
		return err
	}
	if err := h.Store.RenewLeases(ctx); err != nil {
		return err
	}
	if err := h.Tick(ctx); err != nil {
		return err
	}
	if h.Cfg.SweepMS <= 0 {
		return nil
	}
	loopCtx, cancel := context.WithCancel(context.Background())
	h.cancel, h.done = cancel, make(chan struct{})
	if h.RetentionPolicy().Enabled() {
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			h.retentionLoop(loopCtx)
		}()
	}
	go func() {
		defer close(h.done)
		t := time.NewTicker(time.Duration(h.Cfg.SweepMS) * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-t.C:
				if err := h.Tick(loopCtx); err != nil && loopCtx.Err() == nil {
					h.Log.Warn("tick error", "error", err.Error())
				}
			}
		}
	}()
	return nil
}

// Stop ends the scheduler, wakes every long-poller (they get "shutdown" and reconnect elsewhere), waits for in-flight deliveries and
// closes the channels. The wake-up listener and this instance's waiter claims go last, so pollers released by the wake-up above
// can still remove their own claims.
func (h *Hub) Stop() {
	if h.cancel != nil {
		h.cancel()
		<-h.done
	}
	h.Store.Waiters().WakeAll("shutdown")
	h.bg.Wait()
	h.Notifier.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.Store.Waiters().Close(ctx)
}

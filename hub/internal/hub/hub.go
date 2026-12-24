// Package hub assembles the domain (core), the push channels (notify) and the scheduler into one running hub.
package hub

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/core"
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

	// TickHooks run at the end of every scheduler step (the HTTP layer prunes its rate-limit windows there).
	TickHooks []func()

	cancel context.CancelFunc
	done   chan struct{}
	bg     sync.WaitGroup
}

// New wires a hub. extra are additional channels (tests inject a recorder); the real ones come from the configuration.
func New(cfg *config.Config, pool *pgxpool.Pool, clk clock.Clock, log *slog.Logger, waiters core.Waiters, extra ...notify.Channel) *Hub {
	h := &Hub{Cfg: cfg, Clock: clk, Pool: pool, Log: log}
	if waiters == nil {
		waiters = core.NewLocalWaiters()
	}
	h.Store = core.NewStore(pool, clk, cfg, waiters, h.onStoreEvent)
	h.Accounts = core.NewAccounts(pool, clk, h.Store, cfg)
	channels := append([]notify.Channel{}, extra...)
	// Real push channels are added by the caller through extra (APNs arrives with the push package).
	if len(channels) == 0 || cfg.LogNotifier {
		channels = append(channels, notify.LogChannel{Log: log, CanReach: cfg.LogNotifier})
	}
	h.Notifier = notify.New(h.Store, log, channels...)
	return h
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

func (h *Hub) deliver(ctx context.Context, pushed *model.Ask) (notify.Delivery, error) {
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

// Tick is one scheduler step. Everything in it is derived from the database, so a restart loses nothing: overdue asks expire,
// vanished agents are cancelled, asks whose grace period is over are pushed, loud reminders go out.
func (h *Hub) Tick(ctx context.Context) error {
	if _, err := h.Store.ExpireDue(ctx); err != nil {
		return err
	}
	if _, err := h.Store.ExpireLeases(ctx); err != nil {
		return err
	}
	due, err := h.Store.TakePushDue(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, row := range due {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.deliver(ctx, row); err != nil {
				h.Log.Warn("push failed", "error", err.Error())
			}
		}()
	}
	wg.Wait()
	reminders, err := h.Store.TakeReminders(ctx)
	if err != nil {
		return err
	}
	for _, row := range reminders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := h.ViewFor(ctx, row); err == nil && v != nil {
				h.Notifier.Remind(ctx, v, row.UserID)
			}
		}()
	}
	wg.Wait()
	for _, f := range h.TickHooks {
		f()
	}
	return nil
}

// Start runs the start-up sweep (a restart must not make live agents look dead, and anything that came due while we were down is
// handled before taking traffic) and then the scheduler loop in the background. SweepMS <= 0 means the caller drives Tick itself.
func (h *Hub) Start(ctx context.Context) error {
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

// Stop ends the scheduler, wakes every long-poller (they get "shutdown" and reconnect elsewhere) and closes the channels.
func (h *Hub) Stop() {
	if h.cancel != nil {
		h.cancel()
		<-h.done
	}
	h.Store.Waiters().WakeAll("shutdown")
	h.bg.Wait()
	h.Notifier.Close()
}

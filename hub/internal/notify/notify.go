// Package notify fans one event about an ask out to every configured push channel.
package notify

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/c4po/unstick/hub/internal/core"
)

// Result is what one channel did.
type Result struct {
	Sent   int    `json:"sent"`
	Failed int    `json:"failed"`
	Note   string `json:"note,omitempty"`
}

// ChannelResult is one channel's entry in a Delivery.
type ChannelResult struct {
	Name string `json:"name"`
	Result
	Error string `json:"error,omitempty"`
}

// Delivery is what the hub tells an agent about the push of its ask.
type Delivery struct {
	Sent     int             `json:"sent"`
	Failed   int             `json:"failed"`
	Note     string          `json:"note,omitempty"`
	Channels []ChannelResult `json:"channels,omitempty"`
}

// Channel is one way to reach a person (APNs; a log line in development; a recorder in tests).
type Channel interface {
	Name() string
	// Reachable reports whether this channel could reach the user right now.
	Reachable(ctx context.Context, userID string) bool
	// Requested: the ask became visible to the user's devices.
	Requested(ctx context.Context, v *core.DeviceView, userID string) (Result, error)
	// Reminded: a louder second notification for a high-risk ask nobody has looked at.
	Reminded(ctx context.Context, v *core.DeviceView, userID string) (Result, error)
	// Resolved: the ask was settled; the notification is replaced ("handled at the computer", "approved ✓", …).
	Resolved(ctx context.Context, v *core.DeviceView, userID string) (Result, error)
	Close()
}

const channelTimeout = 4 * time.Second

// Notifier fans out to every channel for ONE user. A failing channel never blocks another, and nothing here can fail an ask:
// the worst outcome of a push problem is "no push".
type Notifier struct {
	channels []Channel
	store    *core.Store
	log      *slog.Logger
	// Observe, when set, is told how every channel call ended (for metrics).
	Observe func(channel, kind string, r Result, err error)
}

// New builds a notifier over the given channels.
func New(store *core.Store, log *slog.Logger, channels ...Channel) *Notifier {
	return &Notifier{channels: channels, store: store, log: log}
}

// Channels lists the channel names.
func (n *Notifier) Channels() []string {
	out := make([]string, 0, len(n.channels))
	for _, c := range n.channels {
		out = append(out, c.Name())
	}
	return out
}

// Reachable reports whether ANY channel could reach this user right now (require_delivery).
func (n *Notifier) Reachable(ctx context.Context, userID string) bool {
	for _, c := range n.channels {
		if c.Reachable(ctx, userID) {
			return true
		}
	}
	return false
}

// Deliver pushes a newly visible ask.
func (n *Notifier) Deliver(ctx context.Context, v *core.DeviceView, userID string) Delivery {
	return n.run(ctx, "requested", v, userID, func(c Channel, ctx context.Context) (Result, error) { return c.Requested(ctx, v, userID) })
}

// Remind sends the louder reminder.
func (n *Notifier) Remind(ctx context.Context, v *core.DeviceView, userID string) Delivery {
	return n.run(ctx, "reminded", v, userID, func(c Channel, ctx context.Context) (Result, error) { return c.Reminded(ctx, v, userID) })
}

// Resolved replaces the notification of a settled ask.
func (n *Notifier) Resolved(ctx context.Context, v *core.DeviceView, userID string) Delivery {
	return n.run(ctx, "resolved", v, userID, func(c Channel, ctx context.Context) (Result, error) { return c.Resolved(ctx, v, userID) })
}

// Close releases the channels' connections.
func (n *Notifier) Close() {
	for _, c := range n.channels {
		c.Close()
	}
}

func (n *Notifier) run(ctx context.Context, method string, v *core.DeviceView, userID string, call func(Channel, context.Context) (Result, error)) Delivery {
	results := make([]ChannelResult, len(n.channels))
	var wg sync.WaitGroup
	for i, c := range n.channels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, channelTimeout)
			defer cancel()
			res, err := safeCall(c, cctx, call)
			if n.Observe != nil {
				n.Observe(c.Name(), method, res, err)
			}
			r := ChannelResult{Name: c.Name(), Result: res}
			if err != nil {
				n.log.Warn("notify failed", "channel", c.Name(), "method", method, "error", err.Error())
				r = ChannelResult{Name: c.Name(), Result: Result{Failed: 1}, Error: err.Error()}
			}
			results[i] = r
		}()
	}
	wg.Wait()
	d := Delivery{Channels: results}
	audit := make([]map[string]any, 0, len(results))
	for _, r := range results {
		d.Sent += r.Sent
		d.Failed += r.Failed
		e := map[string]any{"name": r.Name, "sent": r.Sent, "failed": r.Failed}
		if r.Error != "" {
			e["error"] = r.Error
		}
		audit = append(audit, e)
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := n.store.Audit(actx, n.store.Pool(), userID, v.ID, "notify_"+method, "system", map[string]any{"sent": d.Sent, "failed": d.Failed, "channels": audit}); err != nil {
		n.log.Warn("audit failed", "error", err.Error())
	}
	return d
}

func safeCall(c Channel, ctx context.Context, call func(Channel, context.Context) (Result, error)) (res Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &panicError{r}
		}
	}()
	return call(c, ctx)
}

type panicError struct{ v any }

func (p *panicError) Error() string { return "channel panicked" }

// LogChannel prints what would have been pushed. It counts as "reachable" only when explicitly enabled (development).
type LogChannel struct {
	Log      *slog.Logger
	CanReach bool
}

func (LogChannel) Name() string                             { return "log" }
func (l LogChannel) Reachable(context.Context, string) bool { return l.CanReach }
func (l LogChannel) Close()                                 {}
func (l LogChannel) Requested(_ context.Context, v *core.DeviceView, _ string) (Result, error) {
	l.Log.Info("notify", "risk", v.Risk, "type", v.Type, "id", v.ID)
	return Result{Note: "log only"}, nil
}
func (l LogChannel) Reminded(_ context.Context, v *core.DeviceView, _ string) (Result, error) {
	l.Log.Info("remind", "id", v.ID)
	return Result{}, nil
}
func (LogChannel) Resolved(context.Context, *core.DeviceView, string) (Result, error) {
	return Result{}, nil
}

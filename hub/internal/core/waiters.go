package core

import (
	"context"
	"sync"
	"time"

	"github.com/c4po/unstick/hub/internal/herr"
)

// Waiters is the registry of long-pollers: at most ONE per ask. The same waiter id reconnecting takes over; a different one gets 409.
type Waiters interface {
	// Register claims the ask for waiterID. Call it BEFORE reading the ask, so a change that lands in between still wakes the poller.
	Register(askID, waiterID string) (Waiter, error)
	// Wake ends the wait on an ask (why: "changed", "deleted", …). Wake of an ask nobody waits on is a no-op.
	Wake(askID, why string)
	// Has reports whether somebody is waiting on the ask.
	Has(askID string) bool
	// WakeAll ends every wait (shutdown).
	WakeAll(why string)
}

// Waiter is one registered long-poll.
type Waiter interface {
	// Wait blocks until the ask changes, d passes or ctx ends; it returns why ("changed", "timeout", "aborted", "superseded", …).
	Wait(ctx context.Context, d time.Duration) string
	// Close releases the registration. Always call it.
	Close()
}

// LocalWaiters is the single-process implementation.
type LocalWaiters struct {
	mu sync.Mutex
	m  map[string]*localWaiter
}

type localWaiter struct {
	reg   *LocalWaiters
	askID string
	id    string
	wake  chan string
}

// NewLocalWaiters returns an empty registry.
func NewLocalWaiters() *LocalWaiters { return &LocalWaiters{m: map[string]*localWaiter{}} }

func (r *LocalWaiters) Register(askID, waiterID string) (Waiter, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur := r.m[askID]; cur != nil {
		if cur.id != waiterID {
			return nil, herr.New(409, "waiter_conflict", "another client is already waiting on this ask")
		}
		cur.signal("superseded")
	}
	w := &localWaiter{reg: r, askID: askID, id: waiterID, wake: make(chan string, 1)}
	r.m[askID] = w
	return w, nil
}

func (w *localWaiter) signal(why string) {
	select {
	case w.wake <- why:
	default:
	}
}

func (r *LocalWaiters) Wake(askID, why string) {
	r.mu.Lock()
	w := r.m[askID]
	r.mu.Unlock()
	if w != nil {
		w.signal(why)
	}
}

func (r *LocalWaiters) Has(askID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[askID] != nil
}

func (r *LocalWaiters) WakeAll(why string) {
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

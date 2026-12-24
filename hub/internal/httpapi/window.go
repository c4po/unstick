package httpapi

import (
	"sync"

	"github.com/c4po/unstick/hub/internal/clock"
)

// window is a tiny fixed-window counter (per process). Keys are pruned lazily.
//
// With several hub instances each keeps its own counts, so an effective limit is up to N times the configured one. That is
// acceptable for abuse throttling (an edge rule in front of the load balancer is the real flood protection); limits that must be
// exact are computed from the database instead.
type window struct {
	mu    sync.Mutex
	clock clock.Clock
	ms    int64
	m     map[string]*windowEntry
	// lastPrune: a flood of distinct keys must not make every hit scan the whole map, so pruning runs at most once a second.
	lastPrune int64
}

type windowEntry struct {
	start int64
	n     int
}

func newWindow(c clock.Clock, ms int64) *window {
	return &window{clock: c, ms: ms, m: map[string]*windowEntry{}}
}

// hit counts one event for k and returns the count in the current window.
func (w *window) hit(k string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := w.clock.NowMS()
	e := w.m[k]
	if e == nil || t-e.start >= w.ms {
		e = &windowEntry{start: t}
		w.m[k] = e
	}
	e.n++
	if len(w.m) > 20_000 && t-w.lastPrune >= 1000 {
		w.pruneLocked(t)
	}
	return e.n
}

// retryAfter is how many whole seconds until k's window ends (at least 1).
func (w *window) retryAfter(k string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	e := w.m[k]
	if e == nil {
		return 1
	}
	left := e.start + w.ms - w.clock.NowMS()
	return int(max(1, (left+999)/1000))
}

func (w *window) prune() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(w.clock.NowMS())
}

func (w *window) pruneLocked(t int64) {
	w.lastPrune = t
	for k, e := range w.m {
		if t-e.start >= w.ms {
			delete(w.m, k)
		}
	}
}

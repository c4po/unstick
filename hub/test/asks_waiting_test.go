package test

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

// async runs fn in the background and hands back its result.
func async(fn func() Resp) <-chan Resp {
	ch := make(chan Resp, 1)
	go func() { ch <- fn() }()
	return ch
}

func recv(t *testing.T, ch <-chan Resp, within time.Duration, what string) Resp {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(within):
		t.Fatalf("%s: no answer within %v", what, within)
		return Resp{}
	}
}

// waiting, leases and expiry (A1, A9, A14), ported from server/test/asks.test.mjs.
func TestWaitingLeasesAndExpiry(t *testing.T) {
	h := Start(t)
	tn := h.Signup()
	// held waits until the hub has the ask's long-poll registered, instead of guessing how long a request takes.
	held := func(t *testing.T, ids ...string) {
		t.Helper()
		for _, id := range ids {
			Until(t, 10*time.Second, func() bool { return h.Hub.Store.Waiters().Has(id) })
		}
	}

	t.Run("a long-poll returns the moment the human answers", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		t0 := time.Now()
		poll := async(func() Resp { return tn.Get(id, "?wait=20&waiter=w1") })
		held(t, id)
		tn.Answer(id, nil)
		r := recv(t, poll, 5*time.Second, "long-poll")
		eq(t, r.Str("status"), "answered", "status")
		if time.Since(t0) > 2*time.Second {
			t.Fatal("should not have waited for the timeout")
		}
	})

	t.Run("a long-poll that times out returns pending (not an error)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		r := tn.Get(a.Str("id"), "?wait=1&waiter=w1")
		eq(t, r.Status, 200, "status")
		eq(t, r.Str("status"), "pending", "ask status")
	})

	t.Run("only one waiter per ask: a different waiter gets 409, the same waiter takes over (A14)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		first := async(func() Resp { return tn.Get(id, "?wait=20&waiter=w1") })
		held(t, id)
		other := tn.Get(id, "?wait=20&waiter=w2")
		eq(t, other.Status, 409, "second waiter")
		eq(t, other.Str("error.code"), "waiter_conflict", "code")
		takeover := async(func() Resp { return tn.Get(id, "?wait=20&waiter=w1") })
		old := recv(t, first, 5*time.Second, "superseded poll") // returns immediately with the current (pending) state
		eq(t, old.Status, 200, "superseded status")             // the takeover registered before the old poll was told so
		tn.Answer(id, nil)
		eq(t, recv(t, takeover, 5*time.Second, "takeover").Str("status"), "answered", "takeover sees the answer")
	})

	t.Run("plain polling must respect `interval`: too fast gets 429 slow_down with a longer interval", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		eq(t, tn.Get(id, "").Status, 200, "first poll")
		fast := tn.Get(id, "")
		eq(t, fast.Status, 429, "too fast")
		eq(t, fast.Str("error.code"), "slow_down", "code")
		ra, _ := strconv.Atoi(fast.Header.Get("Retry-After"))
		if ra < 10 {
			t.Fatalf("Retry-After %q, want >= 10", fast.Header.Get("Retry-After"))
		}
		h.Advance(30 * time.Second)
		eq(t, tn.Get(id, "").Status, 200, "after waiting")
	})

	t.Run("ttl expiry: the ask expires, the human sees it as expired, the agent sees ttl 0", func(t *testing.T) {
		a := tn.Ask(uniq(M{"ttl_sec": 60}))
		id := a.Str("id")
		h.Advance(59 * time.Second)
		h.Tick()
		eq(t, tn.View(id).Str("status"), "pending", "before the ttl")
		h.Advance(2 * time.Second)
		h.Tick()
		g := tn.Get(id, "")
		eq(t, g.Str("status"), "expired", "status")
		eq(t, g.Num("ttl_remaining_sec"), 0.0, "ttl_remaining_sec")
		if g.Has("interval") {
			t.Fatal("a finished ask has no poll interval")
		}
	})

	t.Run("a waiting long-poll is woken by expiry", func(t *testing.T) {
		a := tn.Ask(uniq(M{"ttl_sec": 10}))
		id := a.Str("id")
		poll := async(func() Resp { return tn.Get(id, "?wait=30&waiter=w9") })
		held(t, id)
		h.Advance(11 * time.Second)
		h.Tick()
		eq(t, recv(t, poll, 5*time.Second, "poll woken by expiry").Str("status"), "expired", "status")
	})

	t.Run("a vanished agent (no cancel, no polling) is cancelled as agent_gone once its lease runs out (A1)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		lease := time.Duration(h.Cfg.LeaseSec) * time.Second
		h.Advance(lease - time.Second)
		h.Tick()
		eq(t, tn.View(id).Str("status"), "pending", "lease still valid")
		h.Advance(2 * time.Second)
		h.Tick()
		v := tn.View(id)
		eq(t, v.Str("status"), "cancelled", "status")
		eq(t, v.Str("status_reason"), "agent_gone", "reason")
	})

	t.Run("every agent read renews the lease", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		for range 4 {
			h.Advance(40 * time.Second)
			eq(t, tn.Get(id, "").Status, 200, "read")
			h.Advance(6 * time.Second) // respect the poll interval
			h.Tick()
		}
		eq(t, tn.View(id).Str("status"), "pending", "still pending")
	})

	t.Run("a held connection counts as alive even when the lease clock has run out", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		// A claim lasts as long as the poll can (its wait plus a margin), so the poll is a full-length one; time then jumps past the lease.
		poll := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
		held(t, id)
		h.Advance(time.Duration(h.Cfg.LeaseSec)*time.Second + time.Second)
		h.Tick()
		eq(t, tn.View(id).Str("status"), "pending", "held connection keeps it alive")
		tn.Cancel(id, nil) // ends the poll
		recv(t, poll, 6*time.Second, "poll")
	})

	t.Run("async asks have no lease: they live until their TTL", func(t *testing.T) {
		a := tn.Ask(uniq(M{"mode": "async"}))
		h.Advance(time.Duration(h.Cfg.LeaseSec) * time.Second * 3)
		h.Tick()
		eq(t, tn.View(a.Str("id")).Str("status"), "pending", "async ask")
	})

	t.Run("an agent can find its own pending asks again by thread after a restart (A11)", func(t *testing.T) {
		th := fmt.Sprintf("sess-%d", time.Now().UnixNano())
		a := tn.Ask(uniq(M{"thread": th}))
		tn.Ask(uniq(M{"thread": "other-thread"}))
		r := h.API("GET", "/v1/asks?thread="+th, Req{Agent: &tn.Agent})
		eq(t, len(r.List("asks")), 1, "one ask in the thread")
		eq(t, r.Str("asks.0.id"), a.Str("id"), "the thread's ask")
	})
}

// quotas and fairness (A6, F11), ported from server/test/asks.test.mjs.
func TestQuotasAndFairness(t *testing.T) {
	t.Run("pending cap per key, released by cancelling", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_MAX_PENDING_PER_KEY": "3", "HUB_RATE_PER_MIN": "1000"}})
		tn := h.Signup()
		var ids []string
		for range 3 {
			ids = append(ids, tn.Ask(uniq(nil)).Str("id"))
		}
		over := tn.Ask(uniq(nil))
		eq(t, over.Status, 429, "over the cap")
		eq(t, over.Str("error.code"), "too_many_pending", "code")
		tn.Cancel(ids[0], nil)
		eq(t, tn.Ask(uniq(nil)).Status, 201, "after cancelling one")
	})

	t.Run("pending cap per user across keys", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_MAX_PENDING_PER_USER": "4", "HUB_RATE_PER_MIN": "1000"}})
		tn := h.Signup()
		k := h.API("POST", "/v1/keys", Req{Device: tn.Device, Body: M{"name": "second"}})
		eq(t, k.Status, 201, "second key "+k.Text)
		second := &Agent{HubID: tn.HubID, Key: k.Str("secret")}
		tn.Ask(uniq(nil))
		tn.Ask(uniq(nil))
		tn.AskAs(second, uniq(nil))
		tn.AskAs(second, uniq(nil))
		eq(t, tn.Ask(uniq(nil)).Status, 429, "first key over the user cap")
		eq(t, tn.AskAs(second, uniq(nil)).Status, 429, "second key over the user cap")
	})

	t.Run("daily quota per key", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_DAILY_QUOTA": "3", "HUB_RATE_PER_MIN": "1000"}})
		tn := h.Signup()
		for range 3 {
			tn.Cancel(tn.Ask(uniq(nil)).Str("id"), nil)
		}
		r := tn.Ask(uniq(nil))
		eq(t, r.Status, 429, "over the quota")
		eq(t, r.Str("error.code"), "daily_quota_exceeded", "code")
		h.Advance(86_400_001 * time.Millisecond)
		eq(t, tn.Ask(uniq(nil)).Status, 201, "a day later")
	})

	t.Run("one tenant hitting its limits does not affect another", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_MAX_PENDING_PER_KEY": "2", "HUB_RATE_PER_MIN": "1000"}})
		noisy := h.Signup()
		calm := h.Signup()
		noisy.Ask(uniq(nil))
		noisy.Ask(uniq(nil))
		eq(t, noisy.Ask(uniq(nil)).Status, 429, "noisy tenant capped")
		eq(t, calm.Ask(uniq(nil)).Status, 201, "calm tenant unaffected")
	})

	t.Run("open long-polls are capped per account", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_MAX_WAITERS": "2"}})
		tn := h.Signup()
		var ids []string
		for range 3 {
			ids = append(ids, tn.Ask(uniq(nil)).Str("id"))
		}
		a := async(func() Resp { return tn.Get(ids[0], "?wait=2&waiter=a") })
		b := async(func() Resp { return tn.Get(ids[1], "?wait=2&waiter=b") })
		Until(t, 10*time.Second, func() bool {
			return h.Hub.Store.Waiters().Has(ids[0]) && h.Hub.Store.Waiters().Has(ids[1])
		})
		c := tn.Get(ids[2], "?wait=2&waiter=c")
		eq(t, c.Status, 429, "third long-poll")
		recv(t, a, 6*time.Second, "poll a")
		recv(t, b, 6*time.Second, "poll b")
	})
}

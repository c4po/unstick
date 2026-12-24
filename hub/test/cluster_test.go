package test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/core"
	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Several hub instances over one database: what a rolling update, a second replica or a crashed pod must not break
// (design section 8, "multi-instance tests").

// pair starts two instances over one database and one clock.
func pair(t *testing.T, env map[string]string) (a, b *Env) {
	t.Helper()
	e := map[string]string{"HUB_REGISTER_PER_HOUR": "1000"}
	for k, v := range env {
		e[k] = v
	}
	a = Start(t, Options{Env: e})
	return a, a.Peer()
}

// heldOn waits until instance e holds the long-poll of the ask.
func heldOn(t *testing.T, e *Env, id string) {
	t.Helper()
	Until(t, 10*time.Second, func() bool { return e.Hub.Store.Waiters().Has(id) })
}

func claims(t *testing.T, e *Env) int {
	t.Helper()
	return dbInt(t, e, `SELECT COUNT(*) FROM ask_waiters`)
}

func TestClusterWakeUps(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()
	tb := tn.On(b)

	t.Run("an answer given on one instance ends a poll held on the other at once", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		poll := async(func() Resp { return tb.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, b, id)
		must(t, !a.Hub.Store.Waiters().Has(id), "the poll must be held by B only")
		start := time.Now()
		eq(t, tn.Answer(id, nil).Status, 200, "answer on A")
		r := recv(t, poll, 5*time.Second, "poll on B")
		eq(t, r.Str("status"), "answered", "status")
		must(t, time.Since(start) < 3*time.Second, "woke after %v, it should be immediate", time.Since(start))
	})

	t.Run("a cancel on one instance ends a poll held on the other", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		poll := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, a, id)
		eq(t, tb.Cancel(id, nil).Status, 200, "cancel on B")
		eq(t, recv(t, poll, 5*time.Second, "poll on A").Str("status"), "cancelled", "status")
	})

	t.Run("an expiry decided by one instance's scheduler ends a poll held on the other", func(t *testing.T) {
		id := tn.Ask(uniq(M{"ttl_sec": 20})).Str("id")
		poll := async(func() Resp { return tb.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, b, id)
		a.Advance(21 * time.Second)
		a.Tick()
		eq(t, recv(t, poll, 5*time.Second, "poll on B").Str("status"), "expired", "status")
	})

	t.Run("changes made on the same instance still wake it directly", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		poll := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, a, id)
		eq(t, tn.Answer(id, nil).Status, 200, "answer on A")
		eq(t, recv(t, poll, 5*time.Second, "poll on A").Str("status"), "answered", "status")
	})

	t.Run("a change that is rolled back wakes nobody", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		poll := async(func() Resp { return tb.Get(id, "?wait=2&waiter=w1") })
		heldOn(t, b, id)
		// An answer that fails (wrong nonce) must not wake the poll: it ends by its own timeout.
		eq(t, tn.AnswerRaw(id, M{"action": "accept", "option_id": "allow", "nonce": "wrong"}).Status, 403, "bad nonce")
		start := time.Now()
		r := recv(t, poll, 8*time.Second, "poll on B")
		eq(t, r.Str("status"), "pending", "status")
		must(t, time.Since(start) > time.Second, "the poll ended after %v although nothing changed", time.Since(start))
		tn.Cancel(id, nil)
	})
}

func TestClusterWaiterRules(t *testing.T) {
	a, b := pair(t, map[string]string{"HUB_MAX_WAITERS": "3"})
	tn := a.Signup()
	tb := tn.On(b)

	t.Run("one waiter per ask, whichever instance it lands on", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		poll := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, a, id)
		r := tb.Get(id, "?wait=1&waiter=w2")
		eq(t, r.Status, 409, "second waiter on the other instance")
		eq(t, r.Str("error.code"), "waiter_conflict", "code")
		eq(t, tn.Get(id, "?wait=1&waiter=w3").Status, 409, "second waiter on the same instance")
		tn.Cancel(id, nil)
		recv(t, poll, 5*time.Second, "first poll")
	})

	t.Run("the same waiter reconnecting on another instance takes over and ends the old poll", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		old := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, a, id)
		fresh := async(func() Resp { return tb.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, b, id)
		eq(t, recv(t, old, 5*time.Second, "old poll on A").Str("status"), "pending", "the superseded poll just returns")
		// Its late cleanup must not have removed the NEW claim: a stranger still gets 409.
		Until(t, 5*time.Second, func() bool { return !a.Hub.Store.Waiters().Has(id) })
		eq(t, claims(t, a), 1, "claims after the takeover")
		eq(t, tn.Get(id, "?wait=1&waiter=w9").Status, 409, "stranger after the takeover")
		tn.Cancel(id, nil)
		eq(t, recv(t, fresh, 5*time.Second, "new poll on B").Str("status"), "cancelled", "status")
		Until(t, 5*time.Second, func() bool { return claims(t, a) == 0 })
	})

	t.Run("the per-account waiter cap counts every instance", func(t *testing.T) {
		var polls []<-chan Resp
		var open []string
		for i, env := range []*Env{a, b, a} {
			id := tn.Ask(uniq(nil)).Str("id")
			open = append(open, id)
			who := tn.On(env)
			polls = append(polls, async(func() Resp { return who.Get(id, "?wait=50&waiter=w1") }))
			heldOn(t, env, id)
			_ = i
		}
		extra := tn.Ask(uniq(nil)).Str("id")
		for _, who := range []*Tenant{tn, tb} {
			r := who.Get(extra, "?wait=1&waiter=w1")
			eq(t, r.Status, 429, "fourth waiter")
			eq(t, r.Str("error.code"), "too_many_waiters", "code")
		}
		tn.Cancel(open[0], nil) // frees one
		recv(t, polls[0], 5*time.Second, "freed poll")
		Until(t, 5*time.Second, func() bool { return claims(t, a) == 2 })
		eq(t, tb.Get(extra, "?wait=1&waiter=w1").Status, 200, "waiter after one was freed")
		for _, id := range append(open[1:], extra) {
			tn.Cancel(id, nil)
		}
		for _, p := range polls[1:] {
			recv(t, p, 5*time.Second, "poll")
		}
	})
}

func TestClusterSchedulers(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()

	t.Run("two schedulers running at once push every ask exactly once", func(t *testing.T) {
		var ids []string
		for range 8 {
			ids = append(ids, tn.Ask(uniq(M{"push_after_sec": 5})).Str("id"))
		}
		a.Advance(6 * time.Second)
		var wg sync.WaitGroup
		for _, e := range []*Env{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := e.Hub.Tick(bgCtx()); err != nil {
					t.Errorf("tick: %v", err)
				}
			}()
		}
		wg.Wait()
		for _, id := range ids {
			eq(t, len(a.Chan.Of("requested", id))+len(b.Chan.Of("requested", id)), 1, "pushes of "+id)
		}
	})

	t.Run("an ask is expired once, not once per instance", func(t *testing.T) {
		id := tn.Ask(uniq(M{"ttl_sec": 20})).Str("id")
		a.Advance(21 * time.Second)
		var wg sync.WaitGroup
		for _, e := range []*Env{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = e.Hub.Tick(bgCtx())
			}()
		}
		wg.Wait()
		eq(t, dbInt(t, a, `SELECT COUNT(*) FROM audit WHERE ask_id = $1 AND event = 'expired'`, id), 1, "expiry audit rows")
	})
}

func TestClusterCrashedInstance(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()
	tb := tn.On(b)
	lease := time.Duration(a.Cfg.LeaseSec) * time.Second

	held := tn.Ask(uniq(nil)).Str("id")
	other := tn.Ask(uniq(nil)).Str("id")
	for _, id := range []string{held, other} {
		// These polls die with their instance: a connection error is the expected end, so no Env.API (it treats one as fatal).
		go func() {
			req, _ := http.NewRequest(http.MethodGet, a.Base+"/v1/asks/"+id+"?wait=50&waiter=w1", nil)
			req.SetBasicAuth(tn.Agent.HubID, tn.Agent.Key)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}()
		heldOn(t, a, id)
	}
	// kill -9 on instance A: it never gets to release anything.
	a.Pool.Close()

	t.Run("its claims keep strangers out and keep the agent's asks alive until they run out", func(t *testing.T) {
		r := tb.Get(held, "?wait=1&waiter=w2")
		eq(t, r.Status, 409, "stranger while the claim is live")
		a.Advance(lease + time.Second)
		b.Tick()
		eq(t, tb.View(held).Str("status"), "pending", "ask of a live claim")
	})

	t.Run("then the claim lapses by itself: the ask of a vanished agent is cancelled, a new waiter gets in", func(t *testing.T) {
		a.Advance(10 * time.Second) // past the longest wait plus the margin
		r := tb.Get(other, "?wait=1&waiter=w2")
		eq(t, r.Status, 200, "new waiter after the claim lapsed")
		b.Tick()
		v := tb.View(held)
		eq(t, v.Str("status"), "cancelled", "ask of the vanished agent")
		eq(t, v.Str("status_reason"), "agent_gone", "reason")
		eq(t, tb.View(other).Str("status"), "pending", "ask of the agent that came back")
	})

	t.Run("the surviving instance runs the scheduler for everything", func(t *testing.T) {
		id := tb.Ask(uniq(M{"push_after_sec": 5})).Str("id")
		a.Advance(6 * time.Second)
		b.Tick()
		eq(t, len(b.Chan.Of("requested", id)), 1, "push by the survivor")
	})
}

func TestClusterListener(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()
	tb := tn.On(b)

	t.Run("a lost wake-up connection is rebuilt, pollers re-read, and wake-ups work again", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		poll := async(func() Resp { return tb.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, b, id)
		var killed int
		must(t, a.Pool.QueryRow(bgCtx(), `SELECT COUNT(pg_terminate_backend(pid)) FROM pg_stat_activity
			WHERE application_name = $1 AND datname = current_database()`, core.ListenerAppName).Scan(&killed) == nil, "terminate")
		must(t, killed >= 2, "expected both instances' listeners to be terminated, got %d", killed)
		// Reconnecting wakes every poller (a change may have gone unannounced while deaf): the poll returns, still pending.
		eq(t, recv(t, poll, 10*time.Second, "poll woken by the reconnect").Str("status"), "pending", "status")
		Until(t, 10*time.Second, func() bool { return a.Hub.Store.Waiters().Ready() && b.Hub.Store.Waiters().Ready() })

		poll = async(func() Resp { return tb.Get(id, "?wait=50&waiter=w1") })
		heldOn(t, b, id)
		eq(t, tn.Answer(id, nil).Status, 200, "answer on A")
		eq(t, recv(t, poll, 5*time.Second, "poll on B after the reconnect").Str("status"), "answered", "status")
	})
}

func TestClusterGracefulStop(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()
	tb := tn.On(b)
	id := tn.Ask(uniq(nil)).Str("id")
	poll := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
	heldOn(t, a, id)

	a.Hub.Drain()
	eq(t, a.API("GET", "/readyz").Status, 503, "readyz while draining")
	eq(t, b.API("GET", "/readyz").Status, 200, "readyz of the other instance")
	eq(t, a.API("GET", "/healthz").Status, 200, "liveness is unaffected")

	a.Hub.Stop() // what SIGTERM does after the drain
	r := recv(t, poll, 5*time.Second, "poll on the stopped instance")
	eq(t, r.Status, 200, "the poll ends normally")
	eq(t, r.Str("status"), "pending", "the agent just re-polls")
	Until(t, 5*time.Second, func() bool { return claims(t, b) == 0 })
	eq(t, tb.Get(id, "?wait=1&waiter=w1").Status, 200, "the agent reconnects to the other instance")
}

func TestReadyz(t *testing.T) {
	a, b := pair(t, nil)
	r := a.API("GET", "/readyz")
	eq(t, r.Status, 200, "ready")
	eq(t, r.Bool("ok"), true, "ok")

	b.Pool.Close()
	r = b.API("GET", "/readyz")
	eq(t, r.Status, 503, "database gone")
	must(t, strings.HasPrefix(r.Str("error"), "database"), "error: %q", r.Str("error"))
}

func scrape(t *testing.T, e *Env) string {
	t.Helper()
	rec := httptest.NewRecorder()
	e.Hub.Metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	eq(t, rec.Code, 200, "metrics status")
	return rec.Body.String()
}

func TestMetrics(t *testing.T) {
	e := Start(t)
	tn := e.Signup()
	e.API("GET", "/healthz")
	id := tn.Ask(uniq(nil)).Str("id") // an approval from the API is pushed at once
	poll := async(func() Resp { return tn.Get(id, "?wait=50&waiter=w1") })
	Until(t, 10*time.Second, func() bool { return e.Hub.Store.Waiters().Has(id) })
	out := scrape(t, e)
	for _, want := range []string{
		`unstick_http_requests_total{route="GET /healthz",code="200"} 1`,
		`unstick_push_total{channel="rec",kind="requested",result="sent"} 1`,
		"unstick_longpolls_open 1\n",
		"unstick_listener_up 1\n",
		"unstick_asks_pending 1\n",
		"unstick_oldest_pending_ask_age_seconds ",
		`unstick_db_pool_connections{state="max"} 8`,
		`unstick_http_request_seconds_bucket{route="GET /healthz",le="+Inf"} 1`,
		"# TYPE unstick_scheduler_tick_seconds histogram",
	} {
		must(t, strings.Contains(out, want), "metrics output lacks %q:\n%s", want, out)
	}
	// Route labels are patterns, never raw ids: the label set stays small however many asks exist.
	must(t, !strings.Contains(out, id), "an ask id leaked into a label")
	tn.Cancel(id, nil)
	recv(t, poll, 5*time.Second, "poll")
	must(t, strings.Contains(scrape(t, e), "unstick_longpolls_open 0\n"), "the poll should be gone")
}

func TestClusterAccountDeletionWakesPollsOnOtherInstances(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()
	tb := tn.On(b)
	id := tn.Ask(uniq(nil)).Str("id")
	poll := async(func() Resp { return tb.Get(id, "?wait=50&waiter=w1") })
	heldOn(t, b, id)
	eq(t, a.API("DELETE", "/v1/me", Req{Device: tn.Device}).Status, 200, "delete the account on A")
	// The poll on B ends at once (not after its 50 s); what it then reports is the account's end.
	start := time.Now()
	r := recv(t, poll, 5*time.Second, "poll on B")
	must(t, time.Since(start) < 3*time.Second, "woke after %v", time.Since(start))
	must(t, r.Status == 401 || r.Status == 404, "the agent sees the account gone, got %d", r.Status)
}

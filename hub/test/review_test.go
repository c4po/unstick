package test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/model"
	. "github.com/c4po/unstick/hub/internal/testhub"
	"github.com/c4po/unstick/hub/internal/validate"
)

// Regression tests for what an independent review of the first Go cut found: check-then-act races around keys, pauses and devices,
// pushes lost between "claimed" and "delivered", and a lease expiry decided on stale evidence.

// authOf is what the HTTP layer holds after authenticating an agent: a snapshot that goes stale the moment anything changes.
func authOf(t *testing.T, e *Env, tn *Tenant) *core.Auth {
	t.Helper()
	hdr := "Basic " + base64.StdEncoding.EncodeToString([]byte(tn.Agent.HubID+":"+tn.Agent.Key))
	a, err := e.Hub.Accounts.AuthAgent(bgCtx(), hdr, "")
	if err != nil || !a.OK {
		t.Fatalf("authenticating the test agent: %v %+v", err, a)
	}
	return a
}

func askInput(t *testing.T, e *Env) *model.AskInput {
	t.Helper()
	in, err := validate.Ask(Merge(DefaultAsk(), uniq(nil)), validate.Config{DefaultTTLSec: e.Cfg.DefaultTTLSec, MaxTTLSec: e.Cfg.MaxTTLSec}, "")
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func herrStatus(t *testing.T, err error) int {
	t.Helper()
	var he *herr.Error
	if !errors.As(err, &he) {
		t.Fatalf("want an HTTP-shaped error, got %v", err)
	}
	return he.Status
}

func TestCreateRacesWithRevokeAndPause(t *testing.T) {
	e := Start(t, Options{Env: map[string]string{"HUB_REGISTER_PER_HOUR": "1000"}})
	ctx := bgCtx()

	t.Run("a create that authenticated before the key was revoked cannot add an ask afterwards", func(t *testing.T) {
		tn := e.Signup()
		stale := authOf(t, e, tn)
		must(t, e.Hub.Accounts.RevokeKey(ctx, tn.User, tn.KeyID) == nil, "revoke")
		_, err := e.Hub.Store.CreateAsk(ctx, stale.User, stale.Key, askInput(t, e))
		eq(t, herrStatus(t, err), 401, "status")
		eq(t, dbInt(t, e, `SELECT COUNT(*) FROM asks WHERE user_id = $1`, tn.User.ID), 0, "asks created")
	})

	t.Run("... or after it was paused", func(t *testing.T) {
		tn := e.Signup()
		stale := authOf(t, e, tn)
		_, err := e.Hub.Accounts.PauseKey(ctx, tn.User, tn.KeyID, true)
		must(t, err == nil, "pause: %v", err)
		_, err = e.Hub.Store.CreateAsk(ctx, stale.User, stale.Key, askInput(t, e))
		eq(t, herrStatus(t, err), 403, "status")
		eq(t, dbInt(t, e, `SELECT COUNT(*) FROM asks WHERE user_id = $1`, tn.User.ID), 0, "asks created")
	})

	t.Run("... or after the account was paused", func(t *testing.T) {
		tn := e.Signup()
		stale := authOf(t, e, tn)
		must(t, e.Hub.Accounts.SetPaused(ctx, tn.User, true) == nil, "pause account")
		_, err := e.Hub.Store.CreateAsk(ctx, stale.User, stale.Key, askInput(t, e))
		eq(t, herrStatus(t, err), 409, "status")
		eq(t, dbInt(t, e, `SELECT COUNT(*) FROM asks WHERE user_id = $1`, tn.User.ID), 0, "asks created")
	})

	t.Run("the hidden test sender is born revoked and still works", func(t *testing.T) {
		tn := e.Signup()
		r := e.API("POST", "/v1/test-request", Req{Device: tn.Device, Body: M{}})
		eq(t, r.Status, 201, "test request: "+r.Text)
	})

	// The invariant, under load: once a revoke/pause has returned, nothing on that key is pending, however the in-flight creates
	// interleaved with it.
	for _, name := range []string{"revoke", "pause key", "pause account"} {
		t.Run("racing creates never outlive a "+name, func(t *testing.T) {
			for round := 0; round < 25; round++ {
				tn := e.Signup()
				stale := authOf(t, e, tn)
				var wg sync.WaitGroup
				start := make(chan struct{})
				for i := 0; i < 8; i++ {
					in := askInput(t, e) // uniq is not goroutine-safe: build the inputs here
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						_, _ = e.Hub.Store.CreateAsk(ctx, stale.User, stale.Key, in)
					}()
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					time.Sleep(time.Duration(round%5) * time.Millisecond)
					var err error
					switch name {
					case "revoke":
						err = e.Hub.Accounts.RevokeKey(ctx, tn.User, tn.KeyID)
					case "pause key":
						_, err = e.Hub.Accounts.PauseKey(ctx, tn.User, tn.KeyID, true)
					default:
						err = e.Hub.Accounts.SetPaused(ctx, tn.User, true)
					}
					if err != nil {
						t.Errorf("%s: %v", name, err)
					}
				}()
				close(start)
				wg.Wait()
				if n := dbInt(t, e, `SELECT COUNT(*) FROM asks WHERE user_id = $1 AND status = 'pending'`, tn.User.ID); n != 0 {
					t.Fatalf("round %d: %d ask(s) still pending after the %s returned", round, n, name)
				}
			}
		})
	}
}

func TestAccountChangesDoNotInterleave(t *testing.T) {
	e := Start(t, Options{Env: map[string]string{"HUB_REGISTER_PER_HOUR": "1000"}})
	ctx := bgCtx()

	t.Run("parallel key creations respect the cap exactly", func(t *testing.T) {
		tn := e.Signup() // starts with one key
		var wg sync.WaitGroup
		var mu sync.Mutex
		made := 0
		for i := 0; i < e.Cfg.MaxKeysPerUser+8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := e.Hub.Accounts.CreateKey(ctx, tn.User, M{"name": fmt.Sprintf("k%d", i)}); err == nil {
					mu.Lock()
					made++
					mu.Unlock()
				} else if s := herrStatus(t, err); s != 429 {
					t.Errorf("create %d: status %d", i, s)
				}
			}()
		}
		wg.Wait()
		eq(t, made, e.Cfg.MaxKeysPerUser-1, "created")
		eq(t, dbInt(t, e, `SELECT COUNT(*) FROM keys WHERE user_id = $1 AND revoked_at IS NULL`, tn.User.ID), e.Cfg.MaxKeysPerUser, "live keys")
	})

	t.Run("parallel creations of the same key name make one key", func(t *testing.T) {
		tn := e.Signup()
		var wg sync.WaitGroup
		var mu sync.Mutex
		made := 0
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := e.Hub.Accounts.CreateKey(ctx, tn.User, M{"name": "same"}); err == nil {
					mu.Lock()
					made++
					mu.Unlock()
				} else if s := herrStatus(t, err); s != 409 {
					t.Errorf("status %d", s)
				}
			}()
		}
		wg.Wait()
		eq(t, made, 1, "created")
	})

	t.Run("two rotations at once: both returned secrets work", func(t *testing.T) {
		tn := e.Signup()
		var wg sync.WaitGroup
		secrets := make([]string, 2)
		for i := range secrets {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := e.Hub.Accounts.RotateKey(ctx, tn.User, tn.KeyID)
				if err != nil {
					t.Errorf("rotate: %v", err)
					return
				}
				secrets[i] = r.Secret
			}()
		}
		wg.Wait()
		for i, s := range secrets {
			hdr := "Basic " + base64.StdEncoding.EncodeToString([]byte(tn.HubID+":"+s))
			a, err := e.Hub.Accounts.AuthAgent(ctx, hdr, "")
			must(t, err == nil && a.OK, "secret %d (%s) must authenticate: %v", i, s[:8], err)
		}
	})

	t.Run("two devices revoking each other leave one", func(t *testing.T) {
		for round := 0; round < 15; round++ {
			tn := e.Signup()
			ipad := ids.NewDeviceCredential()
			_, err := e.Pool.Exec(ctx, `INSERT INTO devices(id, user_id, name, cred_hash, created_at, last_seen_at) VALUES($1,$2,$3,$4,$5,$5)`,
				ids.NewID("dev"), tn.User.ID, "iPad", ids.SHA256Hex(ipad), int64(1_900_000_000_000))
			must(t, err == nil, "second device: %v", err)
			var other string
			must(t, e.Pool.QueryRow(ctx, `SELECT id FROM devices WHERE user_id = $1 AND id <> $2`, tn.User.ID, tn.DeviceID).Scan(&other) == nil, "find it")
			var wg sync.WaitGroup
			for _, id := range []string{tn.DeviceID, other} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if err := e.Hub.Accounts.RevokeDevice(ctx, tn.User, id); err != nil && herrStatus(t, err) != 409 {
						t.Errorf("revoke: %v", err)
					}
				}()
			}
			wg.Wait()
			eq(t, dbInt(t, e, `SELECT COUNT(*) FROM devices WHERE user_id = $1 AND revoked_at IS NULL`, tn.User.ID), 1, fmt.Sprintf("devices left (round %d)", round))
		}
	})

	t.Run("two first test requests at once share the hidden sender", func(t *testing.T) {
		for round := 0; round < 10; round++ {
			tn := e.Signup()
			var wg sync.WaitGroup
			got := make([]string, 6)
			for i := range got {
				wg.Add(1)
				go func() {
					defer wg.Done()
					k, err := e.Hub.Accounts.TestSender(ctx, tn.User)
					if err != nil {
						t.Errorf("test sender: %v", err)
						return
					}
					got[i] = k.ID
				}()
			}
			wg.Wait()
			for _, id := range got {
				eq(t, id, got[0], "key id")
			}
		}
	})
}

func TestScheduledPushesAreNotLost(t *testing.T) {
	t.Run("a delivery in flight survives the scheduler being stopped", func(t *testing.T) {
		e := Start(t)
		tn := e.Signup()
		id := tn.Ask(uniq(M{"push_after_sec": 5})).Str("id")
		e.Advance(6 * time.Second)

		gate := make(chan struct{})
		e.Chan.SetGate(gate)
		tickCtx, stop := context.WithCancel(bgCtx())
		done := make(chan error, 1)
		go func() { done <- e.Hub.Tick(tickCtx) }()
		Until(t, 5*time.Second, func() bool { return e.Chan.Blocked() >= 1 })
		stop() // SIGTERM during a rolling update: the scheduler's context ends while the push is being handed to the channel
		close(gate)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("tick did not return")
		}
		calls := e.Chan.Of("requested", id)
		eq(t, len(calls), 1, "pushes delivered")
		must(t, calls[0].CtxErr == nil, "the channel was called with a cancelled context: %v", calls[0].CtxErr)
	})

	t.Run("asks claimed before a later claim fails are still delivered", func(t *testing.T) {
		e := Start(t)
		tn := e.Signup()
		var ids3 []string
		for _, title := range []string{"first", "boom", "third"} {
			ids3 = append(ids3, tn.Ask(uniq(M{"title": title, "push_after_sec": 5})).Str("id"))
			e.Advance(time.Millisecond) // a stable claim order
		}
		_, err := e.Pool.Exec(bgCtx(), `
			CREATE FUNCTION boom() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$ LANGUAGE plpgsql;
			CREATE TRIGGER boom BEFORE UPDATE ON asks FOR EACH ROW
			  WHEN (NEW.title = 'boom' AND OLD.pushed_at IS NULL AND NEW.pushed_at IS NOT NULL) EXECUTE FUNCTION boom()`)
		must(t, err == nil, "trigger: %v", err)
		e.Advance(6 * time.Second)

		must(t, e.Hub.Tick(bgCtx()) != nil, "the failing claim must be reported")
		eq(t, len(e.Chan.Of("requested", ids3[0])), 1, "the ask claimed before the failure")
		eq(t, len(e.Chan.Of("requested", ids3[1])), 0, "the ask whose claim failed")

		_, err = e.Pool.Exec(bgCtx(), `DROP TRIGGER boom ON asks`)
		must(t, err == nil, "drop trigger: %v", err)
		e.Tick()
		for i, id := range ids3 {
			eq(t, len(e.Chan.Of("requested", id)), 1, fmt.Sprintf("ask %d pushed exactly once in the end", i))
		}
	})
}

// touchingWaiters renews the ask's lease from inside Has, which ExpireLeases calls between reading the overdue asks and cancelling
// them: an agent that reconnects in exactly that gap.
type touchingWaiters struct {
	core.Waiters
	touch func(id string)
}

func (w *touchingWaiters) Has(id string) bool {
	if w.touch != nil {
		w.touch(id)
	}
	return w.Waiters.Has(id)
}

func TestLeaseExpiryUsesCurrentEvidence(t *testing.T) {
	tw := &touchingWaiters{Waiters: core.NewLocalWaiters()}
	e := Start(t, Options{Waiters: tw})
	tn := e.Signup()
	lease := time.Duration(e.Cfg.LeaseSec) * time.Second

	t.Run("an agent that renewed its lease after the scheduler looked is not cancelled", func(t *testing.T) {
		id := tn.Ask(uniq(nil)).Str("id")
		e.Advance(lease + time.Second)
		tw.touch = func(string) {
			_, err := e.Pool.Exec(bgCtx(), `UPDATE asks SET lease_until = $1 WHERE id = $2`, e.Clock.NowMS()+int64(e.Cfg.LeaseSec)*1000, id)
			must(t, err == nil, "touch: %v", err)
		}
		e.Tick()
		eq(t, tn.View(id).Str("status"), "pending", "status")
	})

	t.Run("control: with no renewal the same ask is cancelled", func(t *testing.T) {
		tw.touch = nil
		e.Advance(lease + time.Second)
		e.Tick()
		eq(t, dbInt(t, e, `SELECT COUNT(*) FROM asks WHERE user_id = $1 AND status = 'cancelled' AND status_reason = 'agent_gone'`, tn.User.ID), 1, "cancelled as agent_gone")
	})
}

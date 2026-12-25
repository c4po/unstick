package test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/ids"
	. "github.com/c4po/unstick/hub/internal/testhub"
)

const day = 24 * time.Hour

// answered creates an approval and answers it, so it is resolved "now" on the test clock.
func answered(t *testing.T, tn *Tenant, title string) string {
	t.Helper()
	id := tn.Ask(M{"title": title}).Str("id")
	eq(t, tn.Answer(id, nil).Status, 200, "answering "+title)
	return id
}

func retain(t *testing.T, h *Env) core.RetentionResult {
	t.Helper()
	res, err := h.Hub.RunRetention(context.Background())
	if err != nil {
		t.Fatalf("retention: %v", err)
	}
	return res
}

// What the hosted service promises: finished requests go 30 days after they were resolved, the activity log after 90, revoked
// credentials after 30; anything still pending, and anything live, is never touched.
func TestRetentionDeletesOnlyWhatIsOldAndFinished(t *testing.T) {
	h := Start(t)
	tn := h.Signup()

	old := answered(t, tn, "old secret title")
	h.Advance(20 * day)
	recent := answered(t, tn, "recent")
	h.Advance(11 * day) // old was resolved 31 days ago, recent 11
	pending := tn.Ask(M{"title": "still waiting"}).Str("id")

	if dbInt(t, h, `SELECT COUNT(*) FROM audit WHERE ask_id = $1`, old) == 0 {
		t.Fatal("the test needs audit rows for the old ask")
	}
	res := retain(t, h)
	eq(t, res.Asks, int64(1), "asks deleted")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id = $1`, old), 0, "old ask")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM audit WHERE ask_id = $1`, old), 0, "old ask's audit rows go with it")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id = $1`, recent), 1, "recent ask")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id = $1`, pending), 1, "pending ask")
	if dbInt(t, h, `SELECT COUNT(*) FROM audit WHERE ask_id = $1`, recent) == 0 {
		t.Error("a kept ask must keep its audit rows")
	}
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM audit WHERE event = 'registered'`), 1, "the activity log keeps 90 days (registered is 31 days old)")
	eq(t, tn.Get(old, "").Status, 404, "the agent no longer finds the old ask")
	eq(t, tn.Get(recent, "").Status, 200, "the agent still finds the recent ask")

	// A second pass finds nothing more.
	eq(t, retain(t, h).Total(), int64(0), "second pass")

	// 91 days after sign-up the log of that day goes, the 71-day-old "recent" ask is long gone, and the pending ask survives: only
	// the scheduler may end a pending ask, never the cleanup.
	h.Advance(60 * day)
	res = retain(t, h)
	eq(t, res.Asks, int64(1), "second ask deleted")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM audit WHERE event = 'registered'`), 0, "registered audit row after 91 days")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id = $1`, pending), 1, "pending ask, 60 days on")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM users WHERE id = $1`, tn.User.ID), 1, "the account itself stays")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM devices WHERE user_id = $1 AND revoked_at IS NULL`, tn.User.ID), 1, "the live device stays")
}

func TestRetentionOfRevokedKeysAndDevices(t *testing.T) {
	// Asks are kept longer than revoked credentials here, so a key outlives the sweep that removes its siblings.
	h := Start(t, Options{Env: map[string]string{"HUB_RETENTION_ASK_DAYS": "60", "HUB_RETENTION_REVOKED_DAYS": "30"}})
	tn := h.Signup()

	// Revoking a key cancels its pending asks. A revoked key that still has an ask is kept until the ask goes; one without goes at once.
	usedID, used := newKey(t, h, tn, "used", nil)
	askID := tn.AskAs(used, M{"title": "from the used key"}).Str("id")
	unusedID, _ := newKey(t, h, tn, "unused", nil)
	for _, id := range []string{usedID, unusedID} {
		eq(t, h.API("DELETE", "/v1/keys/"+id, Req{Device: tn.Device}).Status, 200, "revoking "+id)
	}
	eq(t, strings.TrimSpace(dbText(t, h, `SELECT status FROM asks WHERE id = $1`, askID)), "cancelled", "revoking cancels the key's asks")
	// The hidden key the test requests are sent with is created already revoked; deleting it would only be undone by the next press.
	// Its ask is answered, so by the last pass nothing but the marker protects the key.
	tr := h.API("POST", "/v1/test-request", Req{Device: tn.Device, Body: M{"type": "approval"}})
	eq(t, tr.Status, 201, "test request")
	eq(t, tn.Answer(tr.Str("id"), nil).Status, 200, "answering the test request")

	// A second device, revoked through the API (the only device cannot be).
	oldDev := ids.NewID("dev")
	if _, err := h.Pool.Exec(context.Background(), `INSERT INTO devices(id, user_id, name, cred_hash, created_at) VALUES ($1, $2, 'old', 'hash-old', $3)`, oldDev, tn.User.ID, h.Clock.NowMS()); err != nil {
		t.Fatal(err)
	}
	eq(t, h.API("DELETE", "/v1/devices/"+oldDev, Req{Device: tn.Device}).Status, 200, "revoking the second device")

	h.Advance(29 * day)
	eq(t, retain(t, h).Total(), int64(0), "nothing is 30 days old yet")
	h.Advance(2 * day) // 31 days after the revocations

	res := retain(t, h)
	eq(t, res.Keys, int64(1), "keys deleted (the unused one)")
	eq(t, res.Devices, int64(1), "devices deleted")
	eq(t, res.Asks, int64(0), "no ask is 60 days old yet")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE id = $1`, unusedID), 0, "unused revoked key")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE id = $1`, usedID), 1, "revoked key that still has an ask")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE user_id = $1 AND starts_with(hash, 'internal:test-sender:')`, tn.User.ID), 1, "hidden test-sender key")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM devices WHERE id = $1`, oldDev), 0, "revoked device")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM devices WHERE id = $1`, tn.DeviceID), 1, "live device")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE id = $1`, tn.KeyID), 1, "live key")

	// Once the ask is old enough it goes first, and the key follows in the same pass.
	h.Advance(30 * day)
	res = retain(t, h)
	if res.Asks < 1 || res.Keys != 1 {
		t.Fatalf("the ask and then the used key should go in one pass: %+v", res)
	}
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE id = $1`, usedID), 0, "used revoked key after its ask went")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE user_id = $1 AND starts_with(hash, 'internal:test-sender:')`, tn.User.ID), 1, "hidden test-sender key, still")
	eq(t, h.API("POST", "/v1/test-request", Req{Device: tn.Device, Body: M{"type": "choice"}}).Status, 201, "a test request still works afterwards")
}

func TestRetentionZeroKeepsForever(t *testing.T) {
	h := Start(t, Options{Env: map[string]string{"HUB_RETENTION_ASK_DAYS": "0", "HUB_RETENTION_AUDIT_DAYS": "0", "HUB_RETENTION_REVOKED_DAYS": "0"}})
	tn := h.Signup()
	id := answered(t, tn, "kept")
	h.Advance(3000 * day)
	eq(t, retain(t, h).Total(), int64(0), "nothing may be deleted")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id = $1`, id), 1, "ask")

	// Switching one kind on deletes only that kind.
	h2 := Start(t, Options{Env: map[string]string{"HUB_RETENTION_ASK_DAYS": "30", "HUB_RETENTION_AUDIT_DAYS": "0", "HUB_RETENTION_REVOKED_DAYS": "0"}})
	tn2 := h2.Signup()
	id2 := answered(t, tn2, "only asks")
	h2.Advance(40 * day)
	eq(t, retain(t, h2).Asks, int64(1), "asks")
	eq(t, dbInt(t, h2, `SELECT COUNT(*) FROM asks WHERE id = $1`, id2), 0, "ask")
	if dbInt(t, h2, `SELECT COUNT(*) FROM audit WHERE user_id = $1`, tn2.User.ID) == 0 {
		t.Error("the activity log was switched off from deleting and must stay")
	}
}

// A backlog is worked off in bounded batches over several passes.
func TestRetentionBatches(t *testing.T) {
	h := Start(t)
	tn := h.Signup()
	for i := 0; i < 5; i++ {
		answered(t, tn, "n")
	}
	h.Advance(31 * day)
	p := core.RetentionPolicy{AskDays: 30, Batch: 2, MaxBatches: 2}
	for _, want := range []int64{4, 1, 0} {
		res, err := h.Hub.Store.Retain(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		eq(t, res.Asks, want, "asks deleted in this pass")
	}
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks`), 0, "asks left")
}

// Only one instance deletes at a time: while somebody holds the lock a pass does nothing and says so.
func TestRetentionOneAtATime(t *testing.T) {
	a, b := pair(t, nil)
	tn := a.Signup()
	id := answered(t, tn, "x")
	a.Advance(31 * day)

	ctx := context.Background()
	hold, err := a.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Rollback(ctx)                                                                         //nolint:errcheck
	if _, err := hold.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(0x554e5254)); err != nil { // core.retentionLockKey
		t.Fatal(err)
	}
	res := retain(t, b)
	if !res.Busy || res.Total() != 0 {
		t.Fatalf("a pass while another instance deletes must stop: %+v", res)
	}
	eq(t, dbInt(t, a, `SELECT COUNT(*) FROM asks WHERE id = $1`, id), 1, "ask while locked")
	if m := scrape(t, b); !strings.Contains(m, `unstick_retention_runs_total{result="busy"} 1`) {
		t.Errorf("busy pass is not counted:\n%s", m)
	}

	if err := hold.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	res = retain(t, b)
	eq(t, res.Asks, int64(1), "asks deleted once the lock is free")
	m := scrape(t, b)
	for _, want := range []string{`unstick_retention_deleted_total{kind="asks"} 1`, `unstick_retention_runs_total{result="ok"} 1`, "unstick_retention_last_success_timestamp_seconds "} {
		if !strings.Contains(m, want) {
			t.Errorf("metrics lack %q:\n%s", want, m)
		}
	}
}

// Deleting an account still removes everything at once (what the app's "Delete account" promises), retention or not.
func TestRetentionLeavesOtherAccountsAlone(t *testing.T) {
	h := Start(t)
	a, b := h.Signup(), h.Signup()
	ida := answered(t, a, "a")
	idb := answered(t, b, "b")
	h.Advance(10 * day)
	idb2 := answered(t, b, "b2") // b's newer ask
	h.Advance(25 * day)          // a: 35 days, b: 35 and 25 days
	eq(t, retain(t, h).Asks, int64(2), "a's ask and b's first ask")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id IN ($1, $2)`, ida, idb), 0, "old asks")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE id = $1`, idb2), 1, "b's newer ask")
	eq(t, h.API("DELETE", "/v1/me", Req{Device: b.Device}).Status, 200, "deleting b")
	eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks WHERE user_id = $1`, b.User.ID), 0, "b's asks after account deletion")
}

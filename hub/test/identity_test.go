package test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/ids"
	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Sign-up, credentials, keys, devices and the account (3.7, F1, F2, F3, F6, F9, F10, F14, P11, A7),
// ported from server/test/identity.test.mjs.

func retryAfter(r Resp) int {
	n, _ := strconv.Atoi(r.Header.Get("Retry-After"))
	return n
}

func TestSignUpAndCredentials(t *testing.T) {
	h := Start(t)

	t.Run("register returns a hub id, a send key and a device credential — once", func(t *testing.T) {
		r := h.API("POST", "/v1/register", Req{Body: M{"device_name": "iPhone"}})
		eq(t, r.Status, 201, "status")
		mustMatch(t, `^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{3}$`, r.Str("hub_id"))
		mustMatch(t, `^ahk_[A-Za-z0-9_-]{43}$`, r.Str("agent_key.secret"))
		mustMatch(t, `^dvc_[A-Za-z0-9_-]{43}$`, r.Str("device.credential"))
		// The database holds hashes only.
		dump := dbText(t, h, `SELECT row_to_json(k)::text FROM keys k`) + dbText(t, h, `SELECT row_to_json(d)::text FROM devices d`)
		if strings.Contains(dump, r.Str("agent_key.secret")) || strings.Contains(dump, r.Str("device.credential")) {
			t.Fatal("a secret is stored in the clear")
		}
	})

	t.Run("two sign-ups get different ids and keys", func(t *testing.T) {
		a, b := h.Signup(), h.Signup()
		if a.HubID == b.HubID {
			t.Fatal("same hub id")
		}
		if a.Agent.Key == b.Agent.Key {
			t.Fatal("same key")
		}
	})

	t.Run("hub id is accepted however a human types it", func(t *testing.T) {
		tn := h.Signup()
		typed := strings.ReplaceAll(strings.ToLower(tn.HubID), "-", " ")
		r := h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: typed, Key: tn.Agent.Key}})
		eq(t, r.Status, 200, "status")
		eq(t, r.Str("hub_id"), tn.HubID, "hub id")
	})

	t.Run("every authentication failure is the same 401 (F2)", func(t *testing.T) {
		tn, other := h.Signup(), h.Signup()
		attempts := []Agent{
			{HubID: "ZZZZ-ZZZZ-ZZZ", Key: tn.Agent.Key},                             // unknown id (and bad check char)
			{HubID: tn.HubID, Key: "ahk_wrongwrongwrongwrongwrongwrongwrongwrong1"}, // right id, wrong key
			{HubID: tn.HubID, Key: other.Agent.Key},                                 // a real key, but another tenant's
			{HubID: tn.HubID, Key: "not-even-a-key"},
			{HubID: "garbage", Key: ""},
		}
		type seen struct {
			status int
			body   string
			www    string
		}
		var all []seen
		for i := range attempts {
			r := h.API("GET", "/v1/me", Req{Agent: &attempts[i]})
			all = append(all, seen{r.Status, r.Text, r.Header.Get("WWW-Authenticate")})
		}
		none := h.API("GET", "/v1/me")
		all = append(all, seen{none.Status, none.Text, none.Header.Get("WWW-Authenticate")})
		bearer := h.API("GET", "/v1/me", Req{Device: "dvc_nopenopenopenopenopenopenopenope"})
		all = append(all, seen{bearer.Status, bearer.Text, bearer.Header.Get("WWW-Authenticate")})
		for i, s := range all {
			if s != all[0] {
				t.Fatalf("failure %d differs from failure 0:\n%+v\n%+v", i, s, all[0])
			}
		}
		eq(t, all[0].status, 401, "status")
	})

	t.Run("credentials never travel in the URL: unknown query keys do nothing", func(t *testing.T) {
		tn := h.Signup()
		r := h.API("GET", fmt.Sprintf("/v1/me?key=%s&hub_id=%s", tn.Agent.Key, tn.HubID))
		eq(t, r.Status, 401, "status")
	})
}

func TestWhoMayDoWhat(t *testing.T) {
	h := Start(t)
	tn := h.Signup()

	t.Run("a send key cannot answer, manage keys, manage devices, delete the account or pause", func(t *testing.T) {
		created := tn.Ask(uniq(nil))
		eq(t, created.Status, 201, "create")
		id := created.Str("id")
		doomed := []struct {
			method, path string
			body         any
		}{
			{"POST", "/v1/asks/" + id + "/answer", M{"action": "accept", "option_id": "allow", "nonce": "x"}},
			{"POST", "/v1/asks/" + id + "/receipts", M{"kind": "seen"}},
			{"GET", "/v1/keys", nil},
			{"POST", "/v1/keys", M{"name": "x"}},
			{"POST", "/v1/keys/" + tn.KeyID + "/rotate", nil},
			{"DELETE", "/v1/keys/" + tn.KeyID, nil},
			{"GET", "/v1/devices", nil},
			{"PUT", "/v1/devices", M{"apns_token": strings.Repeat("ab", 32), "apns_env": "sandbox"}},
			{"DELETE", "/v1/devices/" + tn.DeviceID, nil},
			{"DELETE", "/v1/me", nil},
			{"POST", "/v1/pause", M{"paused": true}},
		}
		for _, d := range doomed {
			r := h.API(d.method, d.path, Req{Agent: &tn.Agent, Body: d.body})
			if r.Status != 403 {
				t.Errorf("%s %s -> %d", d.method, d.path, r.Status)
			}
		}
		// …and the ask is untouched.
		eq(t, tn.Get(id, "").Str("status"), "pending", "ask status")
	})

	t.Run("a device credential cannot create asks or poll on behalf of an agent", func(t *testing.T) {
		r := h.API("POST", "/v1/asks", Req{Device: tn.Device, Body: M{"title": "x", "action": M{"kind": "bash", "command": "ls"}}})
		eq(t, r.Status, 403, "create")
		c := tn.Ask(uniq(nil))
		cancel := h.API("POST", "/v1/asks/"+c.Str("id")+"/cancel", Req{Device: tn.Device})
		eq(t, cancel.Status, 403, "cancel")
	})

	t.Run("a notify-only key can send notices but not questions", func(t *testing.T) {
		k := h.API("POST", "/v1/keys", Req{Device: tn.Device, Body: M{"name": "ci-notices", "scope": "notify_only"}})
		eq(t, k.Status, 201, "create key")
		who := &Agent{HubID: tn.HubID, Key: k.Str("secret")}
		eq(t, tn.AskAs(who, nil).Status, 403, "approval")
		choice := tn.AskAs(who, M{"type": "choice", "action": Absent, "options": []any{M{"id": "a", "label": "A"}, M{"id": "b", "label": "B"}}})
		eq(t, choice.Status, 403, "choice")
		n := h.API("POST", "/v1/notify", Req{Agent: who, Body: M{"title": "build finished"}})
		eq(t, n.Status, 201, "notify")
		eq(t, h.API("PUT", "/v1/presence", Req{Agent: who, Body: M{"away": true}}).Status, 403, "presence")
	})
}

func TestKeyLifecycle(t *testing.T) {
	h := Start(t)

	t.Run("create → list shows metadata but never the secret", func(t *testing.T) {
		tn := h.Signup()
		newKey(t, h, tn, "laptop", nil)
		list := h.API("GET", "/v1/keys", Req{Device: tn.Device})
		eq(t, len(list.List("keys")), 2, "keys")
		if strings.Contains(list.Text, "ahk_") {
			t.Fatal("the list shows a secret")
		}
		for _, k := range list.List("keys") {
			m := k.(map[string]any)
			if _, ok := m["last_used_at"]; !ok {
				t.Fatalf("no last_used_at in %v", m)
			}
			if _, ok := m["scope"]; !ok {
				t.Fatalf("no scope in %v", m)
			}
		}
	})

	t.Run("names are unique per user and bounded in number", func(t *testing.T) {
		tn := h.Signup()
		newKey(t, h, tn, "dup", nil)
		post := func(body M) int { return h.API("POST", "/v1/keys", Req{Device: tn.Device, Body: body}).Status }
		eq(t, post(M{"name": "dup"}), 409, "duplicate name")
		eq(t, post(M{"name": ""}), 400, "empty name")
		eq(t, post(M{"name": "q", "scope": "root"}), 400, "bad scope")
		for i := 0; i < h.Cfg.MaxKeysPerUser-2; i++ {
			newKey(t, h, tn, fmt.Sprintf("k%d", i), nil)
		}
		eq(t, post(M{"name": "one-too-many"}), 429, "one too many")
	})

	t.Run("rotation: new key works at once, old key keeps working for 24 h, then stops", func(t *testing.T) {
		tn := h.Signup()
		rot := h.API("POST", "/v1/keys/"+tn.KeyID+"/rotate", Req{Device: tn.Device})
		eq(t, rot.Status, 200, "rotate")
		fresh := &Agent{HubID: tn.HubID, Key: rot.Str("secret")}
		eq(t, h.API("GET", "/v1/me", Req{Agent: fresh}).Status, 200, "new key")
		eq(t, h.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 200, "old key during the overlap")
		h.Advance(24*time.Hour + time.Second)
		eq(t, h.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 401, "old key after the overlap")
		eq(t, h.API("GET", "/v1/me", Req{Agent: fresh}).Status, 200, "new key after the overlap")
	})

	t.Run("revoking a key cancels its queued asks and kills the key (A7)", func(t *testing.T) {
		tn := h.Signup()
		kid, who := newKey(t, h, tn, "compromised", nil)
		a := tn.AskAs(who, M{"title": "one"})
		b := tn.AskAs(who, M{"title": "two", "action": M{"kind": "bash", "command": "ls"}})
		mine := tn.Ask(M{"title": "mine"})
		eq(t, h.API("DELETE", "/v1/keys/"+kid, Req{Device: tn.Device}).Status, 200, "revoke")
		// the primary key cannot even see another key's asks (F6)…
		eq(t, tn.Get(a.Str("id"), "").Status, 404, "primary key reads revoked key's ask")
		// …so look through the device instead
		for _, id := range []string{a.Str("id"), b.Str("id")} {
			v := tn.View(id)
			eq(t, v.Str("status"), "cancelled", "status")
			eq(t, v.Str("status_reason"), "key_revoked", "reason")
		}
		eq(t, statusOf(tn, mine.Str("id")), "pending", "the other key's ask")
		eq(t, h.API("GET", "/v1/me", Req{Agent: who}).Status, 401, "revoked key")
	})

	t.Run("pausing a key cancels its queue and refuses new asks until resumed", func(t *testing.T) {
		tn := h.Signup()
		kid, who := newKey(t, h, tn, "noisy", nil)
		a := tn.AskAs(who, nil)
		pause := func(paused bool) Resp {
			return h.API("POST", "/v1/keys/"+kid+"/pause", Req{Device: tn.Device, Body: M{"paused": paused}})
		}
		eq(t, pause(true).Status, 200, "pause")
		eq(t, tn.View(a.Str("id")).Str("status_reason"), "key_paused", "reason")
		denied := tn.AskAs(who, M{"title": "again"})
		eq(t, denied.Status, 403, "ask while paused")
		eq(t, denied.Str("error.code"), "key_paused", "code")
		pause(false)
		eq(t, tn.AskAs(who, M{"title": "again"}).Status, 201, "ask after resume")
	})

	t.Run("per-key quota overrides apply", func(t *testing.T) {
		tn := h.Signup()
		_, who := newKey(t, h, tn, "tiny", M{"rate_per_min": 2})
		ask := func(x string) Resp {
			return tn.AskAs(who, M{"title": x, "action": M{"kind": "bash", "command": x}})
		}
		eq(t, ask("a").Status, 201, "first")
		eq(t, ask("b").Status, 201, "second")
		third := ask("c")
		eq(t, third.Status, 429, "third")
		if retryAfter(third) <= 0 {
			t.Fatalf("Retry-After %q", third.Header.Get("Retry-After"))
		}
		h.Advance(61 * time.Second)
		eq(t, ask("c").Status, 201, "after the window")
	})
}

func TestDevicesAndAccount(t *testing.T) {
	h := Start(t)

	t.Run("apns token registration validates, and a token belongs to one device only", func(t *testing.T) {
		tn := h.Signup()
		tok := strings.Repeat("ab", 32)
		put := func(tn *Tenant, body M) int {
			return h.API("PUT", "/v1/devices", Req{Device: tn.Device, Body: body}).Status
		}
		eq(t, put(tn, M{"apns_token": "zz", "apns_env": "sandbox"}), 400, "bad token")
		eq(t, put(tn, M{"apns_token": tok, "apns_env": "prod"}), 400, "bad env")
		eq(t, put(tn, M{"apns_token": tok, "apns_env": "sandbox"}), 200, "good token")
		me := h.API("GET", "/v1/me", Req{Device: tn.Device})
		eq(t, me.Get("devices.0.reachable"), any(true), "reachable")
		// The same token claimed by another account's device moves there (reinstall / new login).
		u := h.Signup()
		put(u, M{"apns_token": tok, "apns_env": "sandbox"})
		old, err := h.Hub.Accounts.PushTargets(context.Background(), tn.User.ID)
		must(t, err == nil, "push targets: %v", err)
		eq(t, len(old), 0, "old owner's targets")
		now, err := h.Hub.Accounts.PushTargets(context.Background(), u.User.ID)
		must(t, err == nil, "push targets: %v", err)
		eq(t, len(now), 1, "new owner's targets")
	})

	t.Run("the device list says which device is asking (so the app never removes itself by accident)", func(t *testing.T) {
		tn := h.Signup()
		ipad := ids.NewDeviceCredential()
		_, err := h.Pool.Exec(context.Background(),
			`INSERT INTO devices(id, user_id, name, cred_hash, created_at, last_seen_at) VALUES($1,$2,$3,$4,$5,$6)`,
			"dev_SECOND00000000000000", tn.User.ID, "iPad", ids.SHA256Hex(ipad), int64(1_900_000_000_000), int64(1_900_000_000_000))
		must(t, err == nil, "insert second device: %v", err)
		pairs := func(r Resp) string {
			var out []string
			for _, d := range r.List("devices") {
				m := d.(map[string]any)
				out = append(out, fmt.Sprintf("%v:%v", m["name"], m["current"]))
			}
			return strings.Join(out, ",")
		}
		for _, path := range []string{"/v1/me", "/v1/devices"} {
			eq(t, pairs(h.API("GET", path, Req{Device: tn.Device})), "test phone:true,iPad:false", path+" as the phone")
			eq(t, pairs(h.API("GET", path, Req{Device: ipad})), "test phone:false,iPad:true", path+" as the iPad")
		}
		// an agent key never sees the device list at all
		eq(t, h.API("GET", "/v1/devices", Req{Agent: &tn.Agent}).Status, 403, "agent")
	})

	t.Run("you cannot revoke your only device", func(t *testing.T) {
		tn := h.Signup()
		eq(t, h.API("DELETE", "/v1/devices/"+tn.DeviceID, Req{Device: tn.Device}).Status, 409, "status")
	})

	t.Run("deleting the account removes everything, and agents then get 401", func(t *testing.T) {
		tn := h.Signup()
		a := tn.Ask(uniq(nil))
		eq(t, a.Status, 201, "create")
		eq(t, h.API("DELETE", "/v1/me", Req{Device: tn.Device}).Status, 200, "delete")
		eq(t, dbInt(t, h, `SELECT COUNT(*) FROM users WHERE id = $1`, tn.User.ID), 0, "users")
		for _, table := range []string{"keys", "devices", "asks", "audit"} {
			eq(t, dbInt(t, h, `SELECT COUNT(*) FROM `+table+` WHERE user_id = $1`, tn.User.ID), 0, table+" rows left")
		}
		eq(t, h.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 401, "agent after delete")
		eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Status, 401, "device after delete")
	})

	t.Run("deleting the account wakes agents that are waiting on it", func(t *testing.T) {
		tn := h.Signup()
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		poll := inBackground(func() Resp { return tn.Get(id, "?wait=20&waiter=w1") })
		Until(t, 3*time.Second, func() bool { return h.Hub.Store.Waiters().Has(id) })
		h.API("DELETE", "/v1/me", Req{Device: tn.Device})
		r := awaitResp(t, poll, 5*time.Second, "the long-poll of a deleted account")
		eq(t, r.Status, 404, "status") // the CLI maps this to "fall back to the local prompt"
	})
}

func TestSignUpControls(t *testing.T) {
	t.Run("can be closed entirely", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_REGISTRATION": "closed"}})
		r := h.API("POST", "/v1/register", Req{Body: M{}})
		eq(t, r.Status, 403, "status")
		eq(t, r.Str("error.code"), "registration_closed", "code")
	})

	t.Run("an invitation token can be required", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_REGISTER_TOKEN": "let-me-in-please"}})
		reg := func(headers map[string]string) int {
			return h.API("POST", "/v1/register", Req{Body: M{}, Headers: headers}).Status
		}
		eq(t, reg(nil), 403, "no token")
		eq(t, reg(map[string]string{"X-Register-Token": "wrong"}), 403, "wrong token")
		eq(t, reg(map[string]string{"X-Register-Token": "let-me-in-please"}), 201, "right token")
	})

	t.Run("sign-ups are rate limited per address", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_REGISTER_PER_HOUR": "3"}})
		reg := func() Resp { return h.API("POST", "/v1/register", Req{Body: M{}}) }
		for i := 0; i < 3; i++ {
			eq(t, reg().Status, 201, fmt.Sprintf("sign-up %d", i+1))
		}
		r := reg()
		eq(t, r.Status, 429, "fourth")
		if retryAfter(r) <= 0 {
			t.Fatalf("Retry-After %q", r.Header.Get("Retry-After"))
		}
		h.Advance(3_600_001 * time.Millisecond)
		eq(t, reg().Status, 201, "after the hour")
	})

	t.Run("repeated failed logins from one address get throttled, valid ones from elsewhere are unaffected", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_AUTH_FAIL_PER_MIN": "5"}})
		tn := h.Signup()
		for i := 0; i < 5; i++ {
			r := h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: fmt.Sprintf("ahk_bad%d", i)}})
			eq(t, r.Status, 401, fmt.Sprintf("failure %d", i))
		}
		blocked := h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: "ahk_bad6"}})
		eq(t, blocked.Status, 429, "sixth failure")
		h.Advance(61 * time.Second)
		eq(t, h.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 200, "real key after the window")
	})

	t.Run("guessing at someone’s hub id cannot lock them out", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_AUTH_FAIL_PER_MIN": "1000", "HUB_AUTH_FAIL_PER_HUB": "3"}})
		tn := h.Signup()
		var statuses []int
		for i := 0; i < 6; i++ {
			statuses = append(statuses, h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: fmt.Sprintf("ahk_nope%d", i)}}).Status)
		}
		eq(t, sprint(statuses), "[401 401 401 429 429 429]", "failures get throttled…")
		eq(t, h.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 200, "…but the real key still gets in")
	})
}

func TestCapabilities(t *testing.T) {
	h := Start(t)
	t.Run("is public and describes limits", func(t *testing.T) {
		r := h.API("GET", "/v1/capabilities")
		eq(t, r.Status, 200, "status")
		eq(t, r.Str("api"), "v1", "api")
		eq(t, sprint(r.List("types")), "[approval choice text notify]", "types")
		eq(t, r.Num("limits.option_label"), 12.0, "option_label")
		eq(t, h.API("GET", "/healthz").Bool("ok"), true, "healthz")
	})
}

package test

import (
	"fmt"
	"strings"
	"testing"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Cross-tenant contract (P10, F6, F7): tenant A holds every kind of credential and tries every verb against tenant B's every
// kind of object. Anything that exists answers 404 — not 403, so nothing can be probed — and nothing of B's changes.
// Ported from server/test/isolation.test.mjs.
func TestTenantIsolation(t *testing.T) {
	h := Start(t)
	A, B := h.Signup(), h.Signup()

	bAsk := B.Ask(M{"title": "B secret deploy", "action": M{"kind": "bash", "command": "echo b-only"}})
	bChoice := B.Ask(M{"type": "choice", "action": Absent, "title": "B secret choice", "options": []any{M{"id": "x", "label": "X"}, M{"id": "y", "label": "Y"}}})
	bKeyID, bSecond := newKey(t, h, B, "b-second", nil)
	b := struct{ ask, choice, nonce string }{bAsk.Str("id"), bChoice.Str("id"), B.View(bAsk.Str("id")).Str("nonce")}
	A.Ask(M{"title": "A own", "action": M{"kind": "bash", "command": "echo a-only"}})

	stillIntact := func(t *testing.T) {
		t.Helper()
		for _, id := range []string{b.ask, b.choice} {
			eq(t, B.View(id).Str("status"), "pending", id+" status (was it touched?)")
		}
		eq(t, len(h.API("GET", "/v1/keys", Req{Device: B.Device}).List("keys")), 2, "B's keys")
		eq(t, len(h.API("GET", "/v1/devices", Req{Device: B.Device}).List("devices")), 1, "B's devices")
	}

	t.Run("A’s send key cannot see, cancel or ack B’s asks", func(t *testing.T) {
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/v1/asks/" + b.ask, nil},
			{"GET", "/v1/asks/" + b.ask + "?wait=1", nil},
			{"POST", "/v1/asks/" + b.ask + "/cancel", M{}},
			{"POST", "/v1/asks/" + b.choice + "/cancel", M{"reason": "session_ended"}},
			{"POST", "/v1/asks/" + b.ask + "/ack", M{}},
		} {
			r := h.API(c.method, c.path, Req{Agent: &A.Agent, Body: c.body})
			if r.Status != 404 {
				t.Errorf("%s %s -> %d", c.method, c.path, r.Status)
			}
			eq(t, r.Str("error.code"), "not_found", c.method+" "+c.path+" code")
		}
		stillIntact(t)
	})

	t.Run("A’s device cannot read, answer or receipt B’s asks — even holding B’s nonce", func(t *testing.T) {
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{"GET", "/v1/asks/" + b.ask, nil},
			{"POST", "/v1/asks/" + b.ask + "/answer", M{"action": "accept", "option_id": "allow", "nonce": b.nonce}},
			{"POST", "/v1/asks/" + b.choice + "/answer", M{"action": "accept", "option_ids": []any{"x"}, "nonce": "whatever"}},
			{"POST", "/v1/asks/" + b.ask + "/receipts", M{"kind": "seen"}},
		} {
			r := h.API(c.method, c.path, Req{Device: A.Device, Body: c.body})
			if r.Status != 404 {
				t.Errorf("%s %s -> %d", c.method, c.path, r.Status)
			}
		}
		stillIntact(t)
	})

	t.Run("A’s device cannot manage B’s keys or devices", func(t *testing.T) {
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{"POST", "/v1/keys/" + bKeyID + "/rotate", nil},
			{"POST", "/v1/keys/" + bKeyID + "/pause", M{"paused": true}},
			{"DELETE", "/v1/keys/" + bKeyID, nil},
			{"DELETE", "/v1/devices/" + B.DeviceID, nil},
		} {
			r := h.API(c.method, c.path, Req{Device: A.Device, Body: c.body})
			if r.Status != 404 {
				t.Errorf("%s %s -> %d", c.method, c.path, r.Status)
			}
		}
		// B's key still works afterwards
		eq(t, h.API("GET", "/v1/me", Req{Agent: bSecond}).Status, 200, "B's second key")
		stillIntact(t)
	})

	t.Run("listings only ever contain the caller’s own asks", func(t *testing.T) {
		notB := func(what string, list []any) {
			t.Helper()
			for _, id := range idsOf(list) {
				if id == b.ask || id == b.choice {
					t.Errorf("%s lists B's ask %s", what, id)
				}
			}
		}
		agentList := h.API("GET", "/v1/asks?status=all", Req{Agent: &A.Agent}).List("asks")
		must(t, len(agentList) >= 1, "A's own listing is empty")
		notB("agent list", agentList)
		notB("device list", h.API("GET", "/v1/asks?status=all", Req{Device: A.Device}).List("asks"))
		notB("device sync", h.API("GET", "/v1/asks?after_seq=0", Req{Device: A.Device}).List("asks"))
	})

	t.Run("nothing about B appears anywhere in A’s responses", func(t *testing.T) {
		var seen []string
		for _, c := range []struct {
			path string
			req  Req
		}{
			{"/v1/me", Req{Device: A.Device}},
			{"/v1/me", Req{Agent: &A.Agent}},
			{"/v1/keys", Req{Device: A.Device}},
			{"/v1/devices", Req{Device: A.Device}},
			{"/v1/asks?status=all", Req{Agent: &A.Agent}},
			{"/v1/asks?status=all", Req{Device: A.Device}},
			{"/v1/asks/" + b.ask, Req{Device: A.Device}},
		} {
			seen = append(seen, h.API("GET", c.path, c.req).Text)
		}
		blob := strings.Join(seen, "\n")
		for _, secret := range []string{B.HubID, B.Agent.Key, B.Device, bSecond.Key, b.ask, b.choice, "B secret", "b-second", "b-only", B.DeviceID, b.nonce} {
			if strings.Contains(blob, secret) {
				t.Errorf("leaked %s", secret)
			}
		}
	})

	t.Run("B’s hub id with A’s key (and vice versa) is just a 401", func(t *testing.T) {
		eq(t, h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: B.HubID, Key: A.Agent.Key}}).Status, 401, "B id, A key")
		eq(t, h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: A.HubID, Key: B.Agent.Key}}).Status, 401, "A id, B key")
		r := h.API("POST", "/v1/asks", Req{Agent: &Agent{HubID: B.HubID, Key: A.Agent.Key}, Body: M{"title": "x", "action": M{"kind": "bash", "command": "ls"}}})
		eq(t, r.Status, 401, "create")
	})

	t.Run("within one tenant, a second key sees nothing of the first key’s asks", func(t *testing.T) {
		eq(t, h.API("GET", "/v1/asks/"+b.ask, Req{Agent: bSecond}).Status, 404, "read")
		eq(t, h.API("POST", "/v1/asks/"+b.ask+"/cancel", Req{Agent: bSecond, Body: M{}}).Status, 404, "cancel")
		list := h.API("GET", "/v1/asks?status=all", Req{Agent: bSecond})
		if !list.Has("asks") || len(list.List("asks")) != 0 {
			t.Fatalf("second key's listing: %s", list.Text)
		}
		// while the device (the human) sees both keys' asks
		mine := B.AskAs(bSecond, M{"title": "from second key", "action": M{"kind": "bash", "command": "echo second"}})
		devIDs := idsOf(h.API("GET", "/v1/asks?status=all", Req{Device: B.Device}).List("asks"))
		must(t, contains(devIDs, b.ask) && contains(devIDs, mine.Str("id")), "the device does not see both keys' asks: %v", devIDs)
		eq(t, B.View(mine.Str("id")).Str("origin.key_name"), "b-second", "origin")
	})

	t.Run("push targets come from the database, never from the request", func(t *testing.T) {
		sneaky := A.Ask(M{
			"title": "please deliver to B", "action": M{"kind": "bash", "command": "echo sneaky"},
			"user_id": B.User.ID, "hub_id": B.HubID, "device": B.DeviceID, "apns_token": strings.Repeat("ab", 32), "meta": M{"target": B.HubID},
		})
		eq(t, sneaky.Status, 201, "create")
		calls := h.Chan.Of("requested", sneaky.Str("id"))
		must(t, len(calls) >= 1, "nothing was pushed")
		for _, c := range calls {
			eq(t, c.UserID, A.User.ID, "push went to")
		}
		eq(t, B.View(sneaky.Str("id")).Status, 404, "B's view")
	})

	t.Run("seq counters are independent per tenant", func(t *testing.T) {
		x, y := h.Signup(), h.Signup()
		for i := 0; i < 4; i++ {
			x.Ask(M{"title": fmt.Sprintf("x%d", i), "action": M{"kind": "bash", "command": fmt.Sprintf("echo x%d", i)}})
		}
		y.Ask(M{"title": "y", "action": M{"kind": "bash", "command": "echo y"}})
		sx := h.API("GET", "/v1/asks", Req{Device: x.Device}).Num("user_seq")
		sy := h.API("GET", "/v1/asks", Req{Device: y.Device}).Num("user_seq")
		must(t, sx > sy, "x's counter (%v) should be ahead of y's (%v)", sx, sy)
		must(t, sy <= 3, "y's counter is %v", sy)
	})

	t.Run("deleting A leaves B exactly as it was", func(t *testing.T) {
		C := h.Signup()
		C.Ask(M{"title": "C ask", "action": M{"kind": "bash", "command": "echo c"}})
		before := h.API("GET", "/v1/asks?status=all", Req{Device: B.Device}).Text
		h.API("DELETE", "/v1/me", Req{Device: C.Device})
		eq(t, h.API("GET", "/v1/asks?status=all", Req{Device: B.Device}).Text, before, "B's listing")
		stillIntact(t)
	})

	// The Node hub also had "a signed link for one ask cannot answer another ask" (ntfy /d/… links). Those links are gone from the Go
	// hub; the property that mattered — an answer credential is bound to ONE ask — is the per-ask nonce, tested here instead.
	t.Run("a nonce for one ask cannot answer another ask (replaces the signed-link test: /d/ links are gone)", func(t *testing.T) {
		tn := h.Signup()
		one := tn.Ask(M{"title": "one", "action": M{"kind": "bash", "command": "echo 1"}})
		two := tn.Ask(M{"title": "two", "action": M{"kind": "bash", "command": "echo 2"}})
		nonceOne := tn.View(one.Str("id")).Str("nonce")
		wrong := h.API("POST", "/v1/asks/"+two.Str("id")+"/answer", Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": nonceOne}})
		eq(t, wrong.Status, 403, "wrong ask's nonce")
		eq(t, tn.Get(two.Str("id"), "").Str("status"), "pending", "the other ask")
		right := h.API("POST", "/v1/asks/"+one.Str("id")+"/answer", Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": nonceOne}})
		eq(t, right.Status, 200, "right nonce")
		eq(t, tn.Get(one.Str("id"), "").Str("answer.via"), "app", "answered via")
	})
}

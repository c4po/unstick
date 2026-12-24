package test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

// The app's "send a test request", ported from server/test/testrequest.test.mjs.

// sendTest calls POST /v1/test-request as the tenant's device; a nil body sends no body at all.
func sendTest(h *Env, tn *Tenant, body M) Resp {
	r := Req{Device: tn.Device}
	if body != nil {
		r.Body = body
	}
	return h.API("POST", "/v1/test-request", r)
}

func TestSendATestRequest(t *testing.T) {
	h := Start(t, Options{Env: map[string]string{"HUB_LANG": "en"}})

	t.Run("a device gets a sample approval that arrives like a real one and can be answered", func(t *testing.T) {
		tn := h.Signup()
		r := sendTest(h, tn, nil)
		eq(t, r.Status, 201, "status")
		eq(t, r.Str("type"), "approval", "type")
		eq(t, r.Str("status"), "pending", "status field")
		eq(t, r.Str("risk"), "low", "risk")
		eq(t, r.Str("title"), "Test request from Unstick", "title")
		id := r.Str("id")

		// pushed through the normal path
		eq(t, len(h.Chan.Of("requested", id)), 1, "pushes")

		// the phone sees it, attributed to "Unstick test", and answers it like any other ask
		pending := h.API("GET", "/v1/asks", Req{Device: tn.Device})
		var mine map[string]any
		for _, x := range pending.List("asks") {
			if m := x.(map[string]any); m["id"] == id {
				mine = m
			}
		}
		must(t, mine != nil, "not visible in the device's pending list")
		eq(t, mine["origin"].(map[string]any)["key_name"], any("Unstick test"), "key name")
		var effects []string
		for _, o := range mine["options"].([]any) {
			effects = append(effects, o.(map[string]any)["effect"].(string))
		}
		eq(t, strings.Join(effects, ","), "allow,deny", "option effects")
		eq(t, tn.Answer(id, nil).Status, 200, "answer")
		eq(t, statusOf(tn, id), "answered", "final status")
	})

	t.Run("choice and text samples have the shape the Watch and the notification expect", func(t *testing.T) {
		tn := h.Signup()
		c := sendTest(h, tn, M{"type": "choice"})
		eq(t, c.Status, 201, "choice")
		cv := tn.View(c.Str("id"))
		eq(t, cv.Str("type"), "choice", "type")
		var labels []string
		for _, o := range cv.List("options") {
			labels = append(labels, o.(map[string]any)["label"].(string))
		}
		eq(t, strings.Join(labels, "|"), "Option A|Option B|Option C", "labels")
		x := sendTest(h, tn, M{"type": "text"})
		eq(t, x.Status, 201, "text")
		xv := tn.View(x.Str("id"))
		eq(t, xv.Str("type"), "text", "type")
		eq(t, xv.Num("spec.text.max_len"), 80.0, "max_len")
		eq(t, tn.Answer(x.Str("id"), M{"action": "accept", "text": "hello"}).Status, 200, "answer")
	})

	t.Run("an unknown type is refused", func(t *testing.T) {
		tn := h.Signup()
		r := sendTest(h, tn, M{"type": "notify"})
		eq(t, r.Status, 400, "status")
		eq(t, r.Str("error.code"), "invalid_request", "code")
	})

	t.Run("only a device may call it: agent keys and strangers cannot", func(t *testing.T) {
		tn := h.Signup()
		eq(t, h.API("POST", "/v1/test-request", Req{Agent: &tn.Agent}).Status, 403, "agent")
		eq(t, h.API("POST", "/v1/test-request").Status, 401, "stranger")
		eq(t, callsFor(h.Chan, tn.User.ID), 0, "nothing was pushed to this account")
	})

	t.Run("the sender is internal: not in the key list, and nothing can authenticate as it", func(t *testing.T) {
		tn := h.Signup()
		sendTest(h, tn, nil)
		sendTest(h, tn, M{"type": "choice"})
		me := h.API("GET", "/v1/me", Req{Device: tn.Device})
		var names []string
		for _, k := range me.List("keys") {
			names = append(names, k.(map[string]any)["name"].(string))
		}
		eq(t, strings.Join(names, ","), "default", "the list shows only the real key")

		rows, err := h.Pool.Query(bgCtx(), `SELECT hash, revoked_at IS NOT NULL FROM keys WHERE user_id = $1 AND name = 'Unstick test'`, tn.User.ID)
		must(t, err == nil, "query: %v", err)
		type row struct {
			hash    string
			revoked bool
		}
		var got []row
		for rows.Next() {
			var r row
			must(t, rows.Scan(&r.hash, &r.revoked) == nil, "scan")
			got = append(got, r)
		}
		rows.Close()
		eq(t, len(got), 1, "one hidden sender per account, reused")
		must(t, got[0].revoked, "the sender must be born revoked")
		must(t, !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got[0].hash), "its hash %q could be the digest of a secret", got[0].hash)
		// the same account's key list is unchanged, and another account has its own sender
		u := h.Signup()
		sendTest(h, u, nil)
		eq(t, dbInt(t, h, `SELECT COUNT(DISTINCT user_id) FROM keys WHERE name = 'Unstick test'`), dbInt(t, h, `SELECT COUNT(*) FROM keys WHERE name = 'Unstick test'`), "senders are per account")
	})

	t.Run("another account never sees my test request", func(t *testing.T) {
		a, b := h.Signup(), h.Signup()
		r := sendTest(h, a, nil)
		eq(t, b.View(r.Str("id")).Status, 404, "b's view")
		pending := h.API("GET", "/v1/asks", Req{Device: b.Device})
		must(t, !contains(idsOf(pending.List("asks")), r.Str("id")), "b's pending list shows it")
	})

	t.Run("one waiting sample per type: choice and text do not pile up either", func(t *testing.T) {
		tn := h.Signup()
		for _, typ := range []string{"choice", "text"} {
			first := sendTest(h, tn, M{"type": typ})
			second := sendTest(h, tn, M{"type": typ})
			eq(t, first.Status, 201, typ+" first")
			eq(t, second.Status, 200, typ+" second")
			eq(t, second.Bool("deduplicated"), true, typ+" deduplicated")
			eq(t, second.Str("id"), first.Str("id"), typ+" same ask")
		}
		// a different type is a different sample
		eq(t, sendTest(h, tn, nil).Status, 201, "approval")
		// a sample that has expired does not count as waiting
		h.Advance(11 * time.Minute)
		h.Tick()
		eq(t, sendTest(h, tn, M{"type": "choice"}).Status, 201, "fresh choice after expiry")
	})

	t.Run("sending again while one is waiting does not pile up requests", func(t *testing.T) {
		tn := h.Signup()
		first := sendTest(h, tn, nil)
		second := sendTest(h, tn, nil)
		eq(t, second.Status, 200, "second")
		eq(t, second.Bool("deduplicated"), true, "deduplicated")
		eq(t, second.Str("id"), first.Str("id"), "same ask")
		n := 0
		for _, c := range h.Chan.Of("requested", "") {
			if c.UserID == tn.User.ID {
				n++
			}
		}
		eq(t, n, 1, "pushes to this account")
		// once answered, the next one is new
		tn.Answer(first.Str("id"), nil)
		third := sendTest(h, tn, nil)
		eq(t, third.Status, 201, "third")
		if third.Str("id") == first.Str("id") {
			t.Fatal("the third request reused the answered ask")
		}
	})

	t.Run("a paused account does not receive test requests", func(t *testing.T) {
		tn := h.Signup()
		p := h.API("POST", "/v1/pause", Req{Device: tn.Device, Body: M{"paused": true}})
		must(t, p.Status == 200 || p.Status == 204, "pause: %d", p.Status)
		r := sendTest(h, tn, nil)
		eq(t, r.Status, 409, "status")
		eq(t, r.Str("error.code"), "paused", "code")
	})

	t.Run("a test ask has no agent lease, so it is not cancelled as \"agent gone\"", func(t *testing.T) {
		tn := h.Signup()
		r := sendTest(h, tn, nil)
		h.Advance(10*time.Minute - 5*time.Second) // just under its 10-minute lifetime, far past the 60 s agent lease
		h.Tick()
		eq(t, statusOf(tn, r.Str("id")), "pending", "status")
	})

	t.Run("it is rate limited per account", func(t *testing.T) {
		limited := Start(t, Options{Env: map[string]string{"HUB_LANG": "en", "HUB_TEST_REQUESTS_PER_HOUR": "2"}})
		tn := limited.Signup()
		eq(t, sendTest(limited, tn, nil).Status, 201, "first")
		first := limited.API("GET", "/v1/asks", Req{Device: tn.Device}).List("asks")[0].(map[string]any)["id"].(string)
		tn.Answer(first, nil)
		eq(t, sendTest(limited, tn, M{"type": "choice"}).Status, 201, "second")
		third := sendTest(limited, tn, M{"type": "text"})
		eq(t, third.Status, 429, "third")
		eq(t, third.Str("error.code"), "rate_limited", "code")
		other := limited.Signup()
		eq(t, sendTest(limited, other, nil).Status, 201, "another account has its own budget")
		limited.Advance(3_600_001 * time.Millisecond)
		eq(t, sendTest(limited, tn, M{"type": "text"}).Status, 201, "and the budget comes back")
	})
}

func TestLanguageOfTheSample(t *testing.T) {
	en := Start(t, Options{Env: map[string]string{"HUB_LANG": "en"}})

	t.Run("follows the hub language", func(t *testing.T) {
		zh := Start(t, Options{Env: map[string]string{"HUB_LANG": "zh"}})
		r := sendTest(zh, zh.Signup(), nil)
		eq(t, r.Str("title"), "Unstick 测试请求", "title")
	})

	t.Run("the app can ask for its own language, whatever the hub speaks", func(t *testing.T) {
		zh := Start(t, Options{Env: map[string]string{"HUB_LANG": "zh"}})
		tn := zh.Signup()
		e := sendTest(zh, tn, M{"type": "choice", "lang": "en"})
		eq(t, e.Status, 201, "status")
		eq(t, e.Str("title"), "Test question: which one would you pick?", "title")
		var labels []string
		for _, o := range tn.View(e.Str("id")).List("options") {
			labels = append(labels, o.(map[string]any)["label"].(string))
		}
		eq(t, fmt.Sprint(labels), "[Option A Option B Option C]", "labels")
		// a language tag is fine, and so is the other language on an English hub
		tagged := sendTest(zh, tn, M{"type": "text", "lang": "en-US"})
		eq(t, tagged.Str("title"), "Test question: type a short reply", "en-US")
		hans := sendTest(zh, tn, M{"type": "approval", "lang": "zh-Hans"})
		eq(t, hans.Str("title"), "Unstick 测试请求", "zh-Hans")
		onEnglishHub := sendTest(en, en.Signup(), M{"lang": "zh-Hans-CN"})
		eq(t, onEnglishHub.Str("title"), "Unstick 测试请求", "zh-Hans-CN on an English hub")
	})

	t.Run("another language, or none, means the hub language; a wrong type is refused", func(t *testing.T) {
		ja := sendTest(en, en.Signup(), M{"type": "approval", "lang": "ja-JP"})
		eq(t, ja.Str("title"), "Test request from Unstick", "ja-JP")
		bad := sendTest(en, en.Signup(), M{"lang": 7})
		eq(t, bad.Status, 400, "status")
		eq(t, bad.Str("error.code"), "invalid_request", "code")
	})
}

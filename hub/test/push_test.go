package test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/notify/apns/apnstest"
	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Everything about how an ask reaches the phone, ported from server/test/push.test.mjs: the timing (grace period, away mode,
// reminders, replacement of settled asks) with a recording channel, and the real Apple channel against a local stand-in for Apple.
// SKIPPED on purpose: the ntfy / one-time-link block (the Go hub dropped ntfy and the /d/ pages) and the "old (v1) database gains
// the column" migration test (the Go schema has its own migrations).

var hookN int

// hookAsk is a mirrored terminal prompt (source=hook): it waits out the grace period before anything is pushed.
func hookAsk(extra M) M {
	hookN++
	return Merge(M{"source": "hook", "title": fmt.Sprintf("Bash: job %d", hookN), "action": M{"kind": "bash", "command": fmt.Sprintf("echo %d", hookN)}, "thread": "sess-A"}, extra)
}

// with is base plus extra, keeping Absent markers: Ask merges its argument into the default ask, so a key that is to be removed
// from the default (the action of a question) must still be in the patch when it gets there.
func with(base, extra M) M {
	out := M{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func options(pairs ...string) []any {
	var out []any
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, M{"id": pairs[i], "label": pairs[i+1]})
	}
	return out
}

func TestWhenAnAskReachesThePhone(t *testing.T) {
	h := Start(t)

	pushed := func(id string) int { return len(h.Chan.Of("requested", id)) }
	// A settled ask's replacement is sent from a background goroutine of the hub: wait for it.
	resolved := func(id string, n int) []Call {
		t.Helper()
		Until(t, 5*time.Second, func() bool { return len(h.Chan.Of("resolved", id)) >= n })
		return h.Chan.Of("resolved", id)
	}

	t.Run("a mirrored prompt waits out the grace period before anything is pushed", func(t *testing.T) {
		tn := h.Signup()
		a := tn.Ask(hookAsk(nil))
		eq(t, a.Status, 201, "status")
		id := a.Str("id")
		must(t, a.Str("delivery.deferred_until") != "", "tells the caller when the push will happen")
		eq(t, pushed(id), 0, "pushes before the grace period")
		eq(t, tn.View(id).Status, 404, "the phone does not know about it yet")
		eq(t, len(h.API("GET", "/v1/asks", Req{Device: tn.Device}).List("asks")), 0, "the phone's list")

		h.Advance(29 * time.Second)
		h.Tick()
		eq(t, pushed(id), 0, "pushes after 29 s")

		h.Advance(2 * time.Second)
		h.Tick()
		eq(t, pushed(id), 1, "pushes after 31 s")
		v := tn.View(id)
		eq(t, v.Str("status"), "pending", "status")
		eq(t, v.Str("origin.source_claimed"), "hook", "source")
		// and it is only pushed once
		h.Advance(5 * time.Second)
		h.Tick()
		eq(t, pushed(id), 1, "pushes after another tick")
	})

	t.Run("answered at the computer inside the grace period: the phone is never bothered (B18)", func(t *testing.T) {
		tn := h.Signup()
		id := tn.Ask(hookAsk(nil)).Str("id")
		h.Advance(10 * time.Second)
		c := tn.Cancel(id, M{"reason": "answered_locally"})
		eq(t, c.Str("status"), "cancelled", "status")
		h.Advance(60 * time.Second)
		h.Tick()
		eq(t, pushed(id), 0, "pushes")
		eq(t, len(h.Chan.Of("resolved", id)), 0, `no "already handled" notification for something never shown`)
		eq(t, tn.View(id).Status, 404, "the phone cannot see it")
		eq(t, len(h.API("GET", "/v1/asks?after_seq=0", Req{Device: tn.Device}).List("asks")), 0, "the phone's list")
	})

	t.Run("answered at the computer AFTER the push: the notification is replaced, not left behind", func(t *testing.T) {
		tn := h.Signup()
		id := tn.Ask(hookAsk(nil)).Str("id")
		h.Advance(31 * time.Second)
		h.Tick()
		eq(t, pushed(id), 1, "pushes")
		tn.Cancel(id, M{"reason": "answered_locally"})
		rec := resolved(id, 1)
		eq(t, len(rec), 1, "replacements")
		eq(t, rec[0].View.Status, "cancelled", "status")
		eq(t, deref(rec[0].View.StatusReason), "answered_locally", "reason")
		eq(t, rec[0].UserID, tn.User.ID, "user")
	})

	t.Run("answering on the phone also replaces the notification (that IS the delivery confirmation, B7)", func(t *testing.T) {
		tn := h.Signup()
		a := tn.Ask(M{"title": "phone answers", "action": M{"kind": "bash", "command": "echo phone"}})
		tn.Answer(a.Str("id"), nil)
		rec := resolved(a.Str("id"), 1)
		eq(t, len(rec), 1, "replacements")
		eq(t, rec[0].View.Status, "answered", "status")
		eq(t, rec[0].View.Answer.Action, "accept", "action")
	})

	t.Run("expiry and replacement also replace the notification", func(t *testing.T) {
		tn := h.Signup()
		a := tn.Ask(M{"title": "will expire", "ttl_sec": 20, "action": M{"kind": "bash", "command": "echo exp"}})
		b := tn.Ask(M{"title": "replaced", "action": M{"kind": "bash", "command": "echo r1"}})
		c := tn.Ask(M{"title": "replacement", "replaces": b.Str("id"), "action": M{"kind": "bash", "command": "echo r2"}})
		h.Advance(21 * time.Second)
		h.Tick()
		eq(t, resolved(a.Str("id"), 1)[0].View.Status, "expired", "the expired ask")
		eq(t, resolved(b.Str("id"), 1)[0].View.Status, "superseded", "the replaced ask")
		eq(t, len(h.Chan.Of("resolved", c.Str("id"))), 0, "the replacement itself is still pending")
	})

	t.Run("away mode pushes at once, even for mirrored prompts", func(t *testing.T) {
		tn := h.Signup()
		eq(t, h.API("PUT", "/v1/presence", Req{Agent: &tn.Agent, Body: M{"away": true}}).Status, 200, "away on")
		a := tn.Ask(hookAsk(nil))
		must(t, a.Num("delivery.sent") >= 1, "delivery.sent %v", a.Get("delivery"))
		eq(t, pushed(a.Str("id")), 1, "pushes while away")
		eq(t, tn.View(a.Str("id")).Str("status"), "pending", "status")
		h.API("PUT", "/v1/presence", Req{Device: tn.Device, Body: M{"away": false}})
		b := tn.Ask(hookAsk(nil))
		eq(t, pushed(b.Str("id")), 0, "pushes once back")
	})

	t.Run("away can be timed and lapses by itself", func(t *testing.T) {
		tn := h.Signup()
		h.API("PUT", "/v1/presence", Req{Device: tn.Device, Body: M{"away": true, "for_sec": 3600}})
		eq(t, pushed(tn.Ask(hookAsk(nil)).Str("id")), 1, "pushes while away")
		h.Advance(3601 * time.Second)
		later := tn.Ask(hookAsk(nil))
		eq(t, pushed(later.Str("id")), 0, "pushes after it lapsed")
		eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Bool("away"), false, "away")
		eq(t, h.API("PUT", "/v1/presence", Req{Device: tn.Device, Body: M{"away": true, "for_sec": 5}}).Status, 400, "for_sec too short")
		eq(t, h.API("PUT", "/v1/presence", Req{Device: tn.Device, Body: M{"away": "yes"}}).Status, 400, "away not a boolean")
	})

	t.Run("things that are not mirrored locally (questions, notices, API approvals) push immediately", func(t *testing.T) {
		tn := h.Signup()
		choice := tn.Ask(M{"type": "choice", "action": Absent, "title": "where?", "options": options("a", "A", "b", "B")})
		api := tn.Ask(M{"title": "ci deploy", "action": M{"kind": "bash", "command": "echo ci"}})
		eq(t, pushed(choice.Str("id")), 1, "choice")
		eq(t, pushed(api.Str("id")), 1, "api approval")
	})

	t.Run("an explicit push_after_sec is honoured", func(t *testing.T) {
		tn := h.Signup()
		a := tn.Ask(M{"title": "later", "push_after_sec": 10, "action": M{"kind": "bash", "command": "echo later"}})
		eq(t, pushed(a.Str("id")), 0, "pushes at once")
		h.Advance(11 * time.Second)
		h.Tick()
		eq(t, pushed(a.Str("id")), 1, "pushes after 11 s")
	})

	t.Run("a broken channel never breaks the ask", func(t *testing.T) {
		tn := h.Signup()
		h.Chan.SetFail(true)
		a := tn.Ask(M{"title": "channel down", "action": M{"kind": "bash", "command": "echo down"}})
		h.Chan.SetFail(false)
		eq(t, a.Status, 201, "status")
		eq(t, a.Str("status"), "pending", "ask status")
		must(t, a.Num("delivery.failed") >= 1, "delivery.failed %v", a.Get("delivery"))
		eq(t, tn.View(a.Str("id")).Str("status"), "pending", "still answerable from the app")
	})

	t.Run("high-risk asks that nobody has looked at get one reminder; reading stops it (5.5, B9)", func(t *testing.T) {
		tn := h.Signup()
		scary := tn.Ask(M{"title": "prod", "action": M{"kind": "bash", "command": "terraform apply"}})
		read := tn.Ask(M{"title": "prod2", "action": M{"kind": "bash", "command": "kubectl delete pod x"}})
		meh := tn.Ask(M{"title": "meh", "action": M{"kind": "bash", "command": "echo low"}})
		h.API("POST", "/v1/asks/"+read.Str("id")+"/receipts", Req{Device: tn.Device, Body: M{"kind": "seen"}})
		h.Advance(46 * time.Second)
		h.Tick()
		reminded := func(r Resp) int { return len(h.Chan.Of("reminded", r.Str("id"))) }
		eq(t, reminded(scary), 1, "the unread high-risk ask")
		eq(t, reminded(read), 0, "the one that was read")
		eq(t, reminded(meh), 0, "the low-risk one")
		h.Advance(46 * time.Second)
		h.Tick()
		eq(t, reminded(scary), 1, "only one reminder")
	})

	t.Run("one-way notices do not trigger a \"resolved\" replacement", func(t *testing.T) {
		tn := h.Signup()
		r := h.API("POST", "/v1/notify", Req{Agent: &tn.Agent, Body: M{"title": "FYI"}})
		eq(t, len(h.Chan.Of("requested", r.Str("id"))), 1, "requested")
		eq(t, len(h.Chan.Of("resolved", r.Str("id"))), 0, "resolved")
	})
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// ───────────────────────── APNs against a local HTTP/2 stand-in ─────────────────────────

const (
	tokenA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokenB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// startApple boots a hub whose only counting channel is the real Apple one, pointed at a fake Apple.
func startApple(t *testing.T, env M) (*Env, *apnstest.Fake) {
	t.Helper()
	fake := apnstest.New(t)
	rec := NewRecording()
	rec.Silent = true // records, but reports nothing sent: the delivery counts are the Apple channel's alone
	vars := map[string]string{}
	for k, v := range env {
		vars[k] = v.(string)
	}
	return Start(t, Options{Channel: rec, APNs: fake, Env: vars}), fake
}

func setToken(h *Env, tn *Tenant, token string) {
	h.T.Helper()
	r := h.API("PUT", "/v1/devices", Req{Device: tn.Device, Body: M{"apns_token": token, "apns_env": "sandbox", "name": "iPhone"}})
	if r.Status != 200 {
		h.T.Fatalf("registering the push token: %d %s", r.Status, r.Text)
	}
}

// payloadOf is the decoded JSON body of a notification.
func payloadOf(m apnstest.Request) map[string]any { return m.Payload }

func aps(m apnstest.Request) map[string]any { return m.Payload["aps"].(map[string]any) }

func alert(m apnstest.Request) map[string]any { return aps(m)["alert"].(map[string]any) }

func hubOf(m apnstest.Request) map[string]any { return m.Payload["hub"].(map[string]any) }

func TestAPNsChannelFullContent(t *testing.T) {
	h, apple := startApple(t, M{"HUB_PUSH_CONTENT": "full"})

	t.Run("without a registered device nothing is pushed, the ask still works, and require_delivery refuses", func(t *testing.T) {
		tn := h.Signup(false)
		r := tn.Ask(M{"title": "no phone", "action": M{"kind": "bash", "command": "echo nophone"}})
		eq(t, r.Status, 201, "status")
		eq(t, r.Num("delivery.sent"), 0.0, "delivery.sent")
		strict := tn.Ask(M{"title": "strict", "require_delivery": true, "action": M{"kind": "bash", "command": "echo strict"}})
		eq(t, strict.Status, 424, "require_delivery")
		eq(t, apple.Count(), 0, "nothing reached Apple")
	})

	t.Run("an ask is delivered to its owner's device only, with the right headers and payload", func(t *testing.T) {
		a, b := h.Signup(false), h.Signup(false)
		setToken(h, a, tokenA)
		setToken(h, b, tokenB)
		apple.Reset()
		r := a.Ask(M{"title": "deploy", "action": M{"kind": "bash", "command": "terraform apply"}})
		eq(t, r.Num("delivery.sent"), 1.0, "delivery.sent")
		got := apple.Wait(t, 1)
		eq(t, len(got), 1, "notifications")
		m := got[0]
		eq(t, m.Token, tokenA, "token")
		eq(t, m.Proto, "HTTP/2.0", "protocol")
		eq(t, m.Header.Get("apns-topic"), "com.bonesoul.unstick", "topic")
		eq(t, m.Header.Get("apns-push-type"), "alert", "push type")
		eq(t, m.Header.Get("apns-collapse-id"), r.Str("id"), "collapse id")
		mustMatch(t, `^bearer [\w-]+\.[\w-]+\.[\w-]+$`, m.Header.Get("authorization"))
		must(t, m.Header.Get("apns-expiration") != "" && m.Header.Get("apns-expiration") != "0", "apns-expiration %q", m.Header.Get("apns-expiration"))
		eq(t, aps(m)["category"], any("APPROVAL_HIGH"), "category")
		eq(t, aps(m)["interruption-level"], any("time-sensitive"), "high risk only")
		mustMatch(t, `^高风险：deploy`, alert(m)["title"].(string)) // a warning is the first thing heard
		mustMatch(t, `default · 高风险 {2}#[2-9A-Z]{2}`, alert(m)["subtitle"].(string))
		eq(t, hubOf(m)["id"], any(r.Str("id")), "hub.id")
		must(t, hubOf(m)["nonce"] != nil && hubOf(m)["nonce"] != "", "hub.nonce")
	})

	t.Run("ordinary asks are normal alerts, not time-sensitive", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenA)
		apple.Reset()
		tn.Ask(M{"title": "tests", "action": M{"kind": "bash", "command": "npm test"}})
		m := apple.Wait(t, 1)[0]
		eq(t, aps(m)["interruption-level"], any("active"), "level")
		eq(t, aps(m)["category"], any("APPROVAL"), "category")
	})

	t.Run("the category follows the risk: low one-tap, medium needs unlock, high can only be denied from the notification", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenA)
		categoryFor := func(risk string) any {
			apple.Reset()
			tn.Ask(M{"title": "risk " + risk, "risk": risk, "action": M{"kind": "bash", "command": "echo " + risk}})
			return aps(apple.Wait(t, 1)[0])["category"]
		}
		eq(t, categoryFor("low"), any("APPROVAL"), "low")
		eq(t, categoryFor("medium"), any("APPROVAL_UNLOCK"), "medium")
		eq(t, categoryFor("high"), any("APPROVAL_HIGH"), "high")
	})

	t.Run("a high-risk alert says where to approve it, since the notification can only deny", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenA)
		bodyFor := func(risk string) string {
			apple.Reset()
			tn.Ask(M{"title": "hint " + risk, "risk": risk, "action": M{"kind": "bash", "command": "echo " + risk}})
			return alert(apple.Wait(t, 1)[0])["body"].(string)
		}
		mustMatch(t, `Face ID`, bodyFor("high"))
		must(t, !strings.Contains(bodyFor("low"), "Face ID"), "low risk mentions Face ID")
		must(t, !strings.Contains(bodyFor("medium"), "Face ID"), "medium risk mentions Face ID")
	})

	t.Run("resolving replaces the alert in place: same collapse id, passive, no sound", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenB)
		apple.Reset()
		r := tn.Ask(M{"title": "tests", "action": M{"kind": "bash", "command": "npm run lint"}})
		apple.Wait(t, 1)
		tn.Answer(r.Str("id"), nil)
		second := apple.Wait(t, 2)[1]
		eq(t, second.Header.Get("apns-collapse-id"), r.Str("id"), "collapse id")
		eq(t, aps(second)["interruption-level"], any("passive"), "level")
		_, hasSound := aps(second)["sound"]
		must(t, !hasSound, "a replacement must not make a sound")
		mustMatch(t, `已批准`, alert(second)["title"].(string))
	})

	t.Run("a choice question uses the open-to-answer category", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenA)
		apple.Reset()
		tn.Ask(M{"type": "choice", "action": Absent, "title": "where?", "options": options("a", "Staging", "b", "Prod")})
		m := apple.Wait(t, 1)[0]
		eq(t, aps(m)["category"], any("ASK_OPEN"), "category")
		mustMatch(t, `Staging / Prod`, alert(m)["body"].(string))
	})

	t.Run("a free-text question can be answered on the notification itself, unless it is high risk", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenA)
		apple.Reset()
		tn.Ask(M{"type": "text", "action": Absent, "title": "commit message?"})
		eq(t, aps(apple.Wait(t, 1)[0])["category"], any("ASK_TEXT"), "text")
		apple.Reset()
		tn.Ask(M{"type": "text", "action": Absent, "title": "the root password?", "risk": "high"})
		eq(t, aps(apple.Wait(t, 1)[0])["category"], any("ASK_OPEN"), "high-risk text")
	})

	t.Run("APNs 410 / BadDeviceToken marks the device unreachable so we stop pushing (F9)", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenB)
		apple.Always(apnstest.Response{Status: 410, Reason: "Unregistered"})
		r := tn.Ask(M{"title": "dead token", "action": M{"kind": "bash", "command": "echo dead"}})
		apple.Respond(nil)
		eq(t, r.Num("delivery.failed"), 1.0, "delivery.failed")
		me := h.API("GET", "/v1/me", Req{Device: tn.Device})
		eq(t, me.Get("devices.0.reachable"), any(false), "the device is no longer reachable")
		strict := tn.Ask(M{"title": "strict", "require_delivery": true, "action": M{"kind": "bash", "command": "echo strict2"}})
		eq(t, strict.Status, 424, "require_delivery")
	})

	t.Run("an APNs rejection is reported but never fails the ask", func(t *testing.T) {
		tn := h.Signup(false)
		setToken(h, tn, tokenA)
		apple.Always(apnstest.Response{Status: 400, Reason: "PayloadTooLarge"})
		r := tn.Ask(M{"title": "rejected", "action": M{"kind": "bash", "command": "echo rejected"}})
		apple.Respond(nil)
		eq(t, r.Status, 201, "status")
		eq(t, r.Str("status"), "pending", "ask status")
		must(t, r.Num("delivery.failed") >= 1, "delivery.failed %v", r.Get("delivery"))
		eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Get("devices.0.reachable"), any(true), "a rejection that may pass does not drop the device")
	})

	t.Run("an unreachable Apple does not fail the ask either", func(t *testing.T) {
		h2, down := startApple(t, nil)
		tn := h2.Signup(false)
		setToken(h2, tn, tokenA)
		down.Close()
		r := tn.Ask(M{"title": "apple is down", "action": M{"kind": "bash", "command": "echo down"}})
		eq(t, r.Status, 201, "status")
		eq(t, r.Str("status"), "pending", "ask status")
		must(t, r.Num("delivery.failed") >= 1, "delivery.failed %v", r.Get("delivery"))
		must(t, !strings.Contains(r.Text, tokenA), "the device token must not appear in the answer to the agent: %s", r.Text)
		must(t, !strings.Contains(h2.Logs(), tokenA), "the device token must not appear in the log")
	})
}

func TestAPNsChannelMinimalContent(t *testing.T) {
	h, apple := startApple(t, nil)

	// pushFor registers the account's device, creates an ask and returns it with the push it caused.
	pushFor := func(tn *Tenant, body M, who *Agent) (Resp, apnstest.Request) {
		t.Helper()
		setToken(h, tn, tokenA)
		apple.Reset()
		if who == nil {
			who = &tn.Agent
		}
		r := tn.AskAs(who, body)
		return r, apple.Wait(t, 1)[0]
	}
	rnd := 0
	next := func() int { rnd++; return rnd }

	t.Run("minimal is the default", func(t *testing.T) {
		eq(t, h.Cfg.PushContent, "minimal", "HUB_PUSH_CONTENT")
	})

	t.Run("what goes through Apple has no title, no command, no path, no key name", func(t *testing.T) {
		tn := h.Signup(false)
		k := h.API("POST", "/v1/keys", Req{Device: tn.Device, Body: M{"name": "acme-deploy-bot"}})
		who := &Agent{HubID: tn.HubID, Key: k.Str("secret")}
		_, push := pushFor(tn, M{"title": "drop the production table", "thread": "session-42",
			"action": M{"kind": "bash", "command": `psql -c "DROP TABLE users"`, "cwd": "/srv/secret-project"}}, who)
		for _, secret := range []string{"DROP TABLE", "production", "secret-project", "psql", "acme", "session-42"} {
			must(t, !strings.Contains(push.Raw, secret), "leaked %s: %s", secret, push.Raw)
		}
		eq(t, alert(push)["title"], any("Unstick"), "title")
		mustMatch(t, `点开查看`, alert(push)["body"].(string))
		_, hasThread := aps(push)["thread-id"]
		must(t, !hasThread, "the thread id would be the key name or session")
	})

	t.Run("it asks the phone to fetch the text, and only OPEN is offered until it has", func(t *testing.T) {
		tn := h.Signup(false)
		ask, push := pushFor(tn, M{"title": "tests", "action": M{"kind": "bash", "command": "npm test"}}, nil)
		eq(t, aps(push)["mutable-content"], any(1.0), "mutable-content")
		eq(t, aps(push)["category"], any("ASK_OPEN"), "no Approve button on something the human cannot see")
		eq(t, hubOf(push)["min"], any(true), "hub.min")
		eq(t, hubOf(push)["category"], any("APPROVAL"), "what the extension upgrades to after fetching")
		eq(t, hubOf(push)["id"], any(ask.Str("id")), "hub.id")
		must(t, hubOf(push)["nonce"] != nil && hubOf(push)["nonce"] != "", "the nonce is routing metadata, not content")
	})

	t.Run("the intended category still follows risk and type", func(t *testing.T) {
		tn := h.Signup(false)
		cat := func(extra M) any {
			n := next()
			_, push := pushFor(tn, with(M{"title": fmt.Sprintf("c %d", n), "action": M{"kind": "bash", "command": fmt.Sprintf("echo %d", n)}}, extra), nil)
			return hubOf(push)["category"]
		}
		eq(t, cat(M{"risk": "low"}), any("APPROVAL"), "low")
		eq(t, cat(M{"risk": "medium"}), any("APPROVAL_UNLOCK"), "medium")
		eq(t, cat(M{"risk": "high"}), any("APPROVAL_HIGH"), "high")
		eq(t, cat(M{"type": "choice", "action": Absent, "options": options("a", "A", "b", "B")}), any("ASK_OPEN"), "choice")
		eq(t, cat(M{"type": "text", "action": Absent}), any("ASK_TEXT"), "text")
	})

	t.Run("high risk can still break through Focus (that is risk metadata, not content)", func(t *testing.T) {
		tn := h.Signup(false)
		_, push := pushFor(tn, M{"title": "urgent thing", "risk": "high", "action": M{"kind": "bash", "command": "echo hi"}}, nil)
		eq(t, aps(push)["interruption-level"], any("time-sensitive"), "level")
	})

	t.Run(`the "already handled" replacement says only the outcome`, func(t *testing.T) {
		tn := h.Signup(false)
		ask, _ := pushFor(tn, M{"title": "private title", "action": M{"kind": "bash", "command": "echo private-cmd"}}, nil)
		tn.Answer(ask.Str("id"), nil)
		second := apple.Wait(t, 2)[1]
		mustMatch(t, `已批准`, alert(second)["title"].(string))
		_, hasBody := alert(second)["body"]
		must(t, !hasBody, "the replacement has no body: %s", second.Raw)
		must(t, !strings.Contains(second.Raw, "private"), "leaked: %s", second.Raw)
		eq(t, second.Header.Get("apns-collapse-id"), ask.Str("id"), "still replaces the first alert in place")
	})

	t.Run("a reminder is generic too and says so", func(t *testing.T) {
		tn := h.Signup(false)
		pushFor(tn, M{"title": "wait for me", "action": M{"kind": "bash", "command": "terraform apply"}}, nil) // high risk: unread ones get one reminder
		apple.Reset()
		h.Advance(46 * time.Second)
		h.Tick()
		p := apple.Wait(t, 1)[0]
		eq(t, hubOf(p)["reminder"], any(true), "hub.reminder")
		_, hasSound := aps(p)["sound"]
		must(t, !hasSound, "a reminder makes no sound of its own")
		mustMatch(t, `仍在等待`, alert(p)["body"].(string))
	})
}

func TestAnnouncePreference(t *testing.T) {
	for _, mode := range []string{"minimal", "full"} {
		t.Run(mode+" content", func(t *testing.T) {
			h, apple := startApple(t, M{"HUB_PUSH_CONTENT": mode})

			n := 0
			level := func(tn *Tenant, body M) any {
				t.Helper()
				setToken(h, tn, tokenA)
				apple.Reset()
				n++
				tn.Ask(with(M{"title": fmt.Sprintf("q %d", n), "action": M{"kind": "bash", "command": fmt.Sprintf("echo %d", n)}}, body))
				return aps(apple.Wait(t, 1)[0])["interruption-level"]
			}
			text := M{"type": "text", "action": Absent}
			choice := M{"type": "choice", "action": Absent, "options": options("a", "A", "b", "B")}
			announce := func(tn *Tenant, on bool) Resp {
				return h.API("PUT", "/v1/prefs", Req{Device: tn.Device, Body: M{"announce": on}})
			}

			t.Run("off by default: ordinary questions stay normal alerts", func(t *testing.T) {
				tn := h.Signup(false)
				eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Bool("announce"), false, "announce")
				eq(t, level(tn, nil), any("active"), "level")
			})

			t.Run("on: approvals, choices and text are time-sensitive; reminders too", func(t *testing.T) {
				tn := h.Signup(false)
				r := announce(tn, true)
				eq(t, r.Status, 200, "status")
				eq(t, r.Bool("announce"), true, "answer")
				eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Bool("announce"), true, "announce in /v1/me")
				eq(t, level(tn, nil), any("time-sensitive"), "approval")
				eq(t, level(tn, text), any("time-sensitive"), "text")
				eq(t, level(tn, choice), any("time-sensitive"), "choice")
				eq(t, level(tn, M{"risk": "medium"}), any("time-sensitive"), "medium risk")
			})

			t.Run("it is per account, and can be turned off again", func(t *testing.T) {
				on, off := h.Signup(false), h.Signup(false)
				announce(on, true)
				eq(t, level(off, nil), any("active"), "another account is not affected")
				eq(t, level(on, nil), any("time-sensitive"), "the account that opted in")
				announce(on, false)
				eq(t, level(on, nil), any("active"), "after turning it off")
			})

			t.Run("announce changes how urgent the push is, never what it says", func(t *testing.T) {
				quiet, loud := h.Signup(false), h.Signup(false)
				announce(loud, true)
				wire := func(tn *Tenant) apnstest.Request {
					setToken(h, tn, tokenA)
					apple.Reset()
					tn.Ask(M{"title": "same question", "action": M{"kind": "bash", "command": "echo same"}}) // identical asks to one account are deduplicated
					return apple.Wait(t, 1)[0]
				}
				before, after := wire(quiet), wire(loud)
				eq(t, aps(before)["interruption-level"], any("active"), "quiet")
				eq(t, aps(after)["interruption-level"], any("time-sensitive"), "loud")
				// everything except the urgency, the ids and the per-ask binding code (which the full text shows as #XX)
				strip := func(m apnstest.Request) string {
					p := payloadOf(m)
					delete(p["aps"].(map[string]any), "interruption-level")
					for _, k := range []string{"id", "nonce", "code", "expires_at"} {
						delete(p["hub"].(map[string]any), k)
					}
					b, _ := json.Marshal(p)
					return regexp.MustCompile(`#[2-9A-Z]{2}`).ReplaceAllString(string(b), "#CODE")
				}
				eq(t, strip(after), strip(before), "text, category and routing data are identical")
				must(t, !strings.Contains(after.Raw, "Siri"), "no instructions about Siri in the notification")
			})

			t.Run("an agent key cannot make itself louder, and the value must be a boolean", func(t *testing.T) {
				tn := h.Signup(false)
				eq(t, h.API("PUT", "/v1/prefs", Req{Agent: &tn.Agent, Body: M{"announce": true}}).Status, 403, "agent key")
				eq(t, h.API("PUT", "/v1/prefs", Req{Device: tn.Device, Body: M{"announce": "yes"}}).Status, 400, "string")
				eq(t, h.API("PUT", "/v1/prefs", Req{Device: tn.Device, Body: M{}}).Status, 400, "missing")
				eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Bool("announce"), false, "announce")
			})
		})
	}
}

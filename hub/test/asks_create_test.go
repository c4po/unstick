package test

import (
	"net/http"
	"strings"
	"testing"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

func TestCreatingAsks(t *testing.T) {
	h := Start(t)
	tn := h.Signup()

	t.Run("an approval gets defaults, a 128-bit id, a binding code and a pending status", func(t *testing.T) {
		r := tn.Ask(uniq(nil))
		eq(t, r.Status, 201, "status")
		mustMatch(t, `^ask_[0-9A-HJKMNP-TV-Z]{26}$`, r.Str("id"))
		eq(t, r.Str("status"), "pending", "status field")
		eq(t, r.Num("version"), 1.0, "version")
		mustMatch(t, `^[2-9A-HJKMNP-Z]{2}$`, r.Str("binding_code"))
		eq(t, r.Num("ttl_remaining_sec"), 300.0, "ttl")
		if r.Get("answer") != nil || !r.Has("answer") {
			t.Fatalf("answer must be null, got %v", r.Get("answer"))
		}
		mustMatch(t, `^sha256:[0-9a-f]{64}$`, r.Str("payload_hash"))
		eq(t, r.Num("interval"), 5.0, "interval")
		if r.Has("nonce") {
			t.Fatal("the nonce goes to devices, never to the agent")
		}
	})

	t.Run("an agent only ever reads its own view: no nonce", func(t *testing.T) {
		r := tn.Ask(uniq(nil))
		g := tn.Get(r.Str("id"), "")
		if strings.Contains(g.Text, "nonce") {
			t.Fatal("agent view leaked the nonce")
		}
	})

	bad := []struct {
		name  string
		patch M
	}{
		{"missing title", M{"title": Absent}},
		{"unknown type", M{"type": "poll"}},
		{"approval without action", M{"action": Absent}},
		{"action on a choice", M{"type": "choice", "options": []any{M{"id": "a", "label": "A"}, M{"id": "b", "label": "B"}}}},
		{"bad risk", M{"risk": "extreme"}},
		{"ttl too short", M{"ttl_sec": 5}},
		{"ttl too long", M{"ttl_sec": 10 * 86_400}},
		{"ttl not an integer", M{"ttl_sec": 12.5}},
		{"unknown action kind", M{"action": M{"kind": "rm", "command": "x"}}},
		{"empty action", M{"action": M{"kind": "bash"}}},
		{"option label over 12 characters", M{"options": []any{M{"id": "a", "label": "this label is way too long", "effect": "allow"}, M{"id": "d", "label": "no", "effect": "deny"}}}},
		{"duplicate option ids", M{"options": []any{M{"id": "a", "label": "A", "effect": "allow"}, M{"id": "a", "label": "B", "effect": "deny"}}}},
		{"approval option without effect", M{"options": []any{M{"id": "a", "label": "A"}, M{"id": "b", "label": "B", "effect": "deny"}}}},
		{"approval without a deny option", M{"options": []any{M{"id": "a", "label": "A", "effect": "allow"}}}},
		{"unknown effect (must never read as allow)", M{"options": []any{M{"id": "a", "label": "A", "effect": "maybe"}, M{"id": "b", "label": "B", "effect": "deny"}}}},
		{"payload hash mismatch", M{"payload_hash": "sha256:deadbeef"}},
		{"meta too large", M{"meta": M{"blob": strings.Repeat("x", 3000)}}},
		{"bad mode", M{"mode": "stream"}},
		{"bad replaces", M{"replaces": "nope"}},
		{"push_after_sec out of range", M{"push_after_sec": 100000}},
	}
	for _, c := range bad {
		t.Run("rejects: "+c.name, func(t *testing.T) {
			r := tn.Ask(c.patch)
			eq(t, r.Status, 400, "status "+r.Text)
			if code := r.Str("error.code"); code != "invalid_request" && code != "payload_hash_mismatch" {
				t.Fatalf("code %q", code)
			}
		})
	}

	t.Run("rejects a body that is not an object / not JSON", func(t *testing.T) {
		r := h.API("POST", "/v1/asks", Req{Agent: &tn.Agent, Body: []any{1, 2}})
		eq(t, r.Status, http.StatusBadRequest, "array body")
		r = h.API("POST", "/v1/asks", Req{Agent: &tn.Agent, RawBody: "{nope"})
		eq(t, r.Status, 400, "bad json status")
		eq(t, r.Str("error.code"), "invalid_json", "code")
	})

	t.Run("oversize bodies are refused", func(t *testing.T) {
		r := h.API("POST", "/v1/asks", Req{Agent: &tn.Agent, Body: M{"title": strings.Repeat("x", 70_000)}})
		eq(t, r.Status, 413, "status")
	})

	t.Run("risk can only go up: server rules raise it, an agent cannot talk it down", func(t *testing.T) {
		up := tn.Ask(M{"title": "apply", "risk": "low", "action": M{"kind": "bash", "command": "terraform apply -auto-approve"}})
		eq(t, up.Str("risk"), "high", "raised")
		stay := tn.Ask(M{"title": "ls", "risk": "high", "action": M{"kind": "bash", "command": "ls -la"}})
		eq(t, stay.Str("risk"), "high", "kept")
		plain := tn.Ask(M{"title": "plain", "action": M{"kind": "bash", "command": "git status"}})
		eq(t, plain.Str("risk"), "low", "plain")
	})

	t.Run(`how hard the phone makes "yes" follows risk; agents may raise it, never lower it`, func(t *testing.T) {
		hi := tn.Ask(M{"title": "scary", "action": M{"kind": "bash", "command": "kubectl delete ns prod"}, "options": []any{
			M{"id": "go", "label": "执行", "effect": "allow", "auth": "none"}, M{"id": "no", "label": "不", "effect": "deny"}}})
		opts := tn.View(hi.Str("id")).List("options")
		authOf := func(opts []any, id string) string {
			for _, o := range opts {
				if m := o.(map[string]any); m["id"] == id {
					return m["auth"].(string)
				}
			}
			return ""
		}
		eq(t, authOf(opts, "go"), "app_only", "asked for none, got the floor")
		eq(t, authOf(opts, "no"), "none", "deny")
		lo := tn.Ask(M{"title": "safe", "action": M{"kind": "bash", "command": "echo hi"}, "options": []any{
			M{"id": "go", "label": "执行", "effect": "allow", "auth": "biometric"}, M{"id": "no", "label": "不", "effect": "deny"}}})
		eq(t, authOf(tn.View(lo.Str("id")).List("options"), "go"), "biometric", "raised stays")
	})

	t.Run("what the human reads is redacted and cleaned; the hash still binds the original", func(t *testing.T) {
		cmd := "deploy --token ghp_abcdefghijklmnopqrstuvwxyz0123456789 \u202Erm -rf /"
		r := tn.Ask(M{"title": "deploy ghp_abcdefghijklmnopqrstuvwxyz0123456789", "action": M{"kind": "bash", "command": cmd}})
		v := tn.View(r.Str("id"))
		if strings.Contains(v.Text, "ghp_abcdefghijklmnopqrstuvwxyz0123456789") {
			t.Fatal("the token leaked into the device view")
		}
		if strings.Contains(v.Str("action.command"), "\u202E") {
			t.Fatal("the bidi override survived")
		}
		found := false
		for _, f := range v.List("flags") {
			found = found || f == "command:hidden_characters_removed"
		}
		if !found {
			t.Fatalf("flags %v", v.Get("flags"))
		}
		same := tn.Ask(M{"title": "again", "action": M{"kind": "bash", "command": cmd}})
		eq(t, same.Str("payload_hash"), r.Str("payload_hash"), "hash binds the original")
	})

	t.Run("origin is always labelled as self-reported by the key", func(t *testing.T) {
		r := tn.Ask(uniq(M{"source": "hook"}))
		pushed, err := h.Hub.Store.MarkPushed(t.Context(), r.Str("id"))
		if err != nil || pushed == nil || pushed.PushedAt == nil {
			t.Fatalf("mark pushed: %v %v", pushed, err)
		}
		dv := tn.View(r.Str("id"))
		eq(t, dv.Str("origin.key_name"), "default", "key name")
		eq(t, dv.Str("origin.label"), "由「default」自述", "label")
		eq(t, dv.Str("origin.source_claimed"), "hook", "claimed")
	})

	t.Run("idempotency key: the same logical request is one ask, even after it is answered", func(t *testing.T) {
		body := uniq(M{"idempotency_key": "tool-use-123"})
		a := tn.Ask(body)
		b := tn.Ask(body)
		eq(t, b.Status, 200, "second status")
		eq(t, b.Str("id"), a.Str("id"), "same id")
		tn.Answer(a.Str("id"), nil)
		c := tn.Ask(body)
		eq(t, c.Str("id"), a.Str("id"), "still the same")
		eq(t, c.Str("status"), "answered", "answered")
		d := tn.Ask(Merge(body, M{"idempotency_key": "tool-use-124"}))
		if d.Str("id") == a.Str("id") {
			t.Fatal("a different key must be a different ask")
		}
	})

	t.Run("without a key, an identical PENDING request is reused; an answered one never is", func(t *testing.T) {
		body := uniq(M{"thread": "sess-1"})
		a := tn.Ask(body)
		b := tn.Ask(body)
		eq(t, b.Str("id"), a.Str("id"), "reused")
		eq(t, b.Bool("deduplicated"), true, "deduplicated")
		c := tn.Ask(Merge(body, M{"thread": "sess-2"}))
		if c.Str("id") == a.Str("id") {
			t.Fatal("a different thread is a different ask")
		}
		tn.Answer(a.Str("id"), nil)
		d := tn.Ask(body)
		if d.Str("id") == a.Str("id") {
			t.Fatal("an answered ask is never reused")
		}
		eq(t, d.Status, 201, "new ask")
	})

	t.Run("replaces: the old ask becomes superseded", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		b := tn.Ask(uniq(M{"replaces": a.Str("id")}))
		eq(t, b.Status, 201, "status")
		eq(t, tn.Get(a.Str("id"), "").Str("status"), "superseded", "old")
		eq(t, tn.Get(b.Str("id"), "").Str("status"), "pending", "new")
	})

	t.Run("binding codes are unique among one user's pending asks", func(t *testing.T) {
		fresh := h.Signup()
		codes := map[string]bool{}
		for range 25 {
			codes[fresh.Ask(uniq(nil)).Str("binding_code")] = true
		}
		eq(t, len(codes), 25, "distinct codes")
	})

	t.Run("a paused account refuses new asks so hooks fall back to the local prompt", func(t *testing.T) {
		p := h.Signup()
		eq(t, h.API("POST", "/v1/pause", Req{Device: p.Device, Body: M{"paused": true}}).Status, 200, "pause")
		r := p.Ask(uniq(nil))
		eq(t, r.Status, 409, "status")
		eq(t, r.Str("error.code"), "paused", "code")
		h.API("POST", "/v1/pause", Req{Device: p.Device, Body: M{"paused": false}})
		eq(t, p.Ask(uniq(nil)).Status, 201, "after resume")
	})

	t.Run("require_delivery with nowhere to deliver: 424, recorded as undeliverable", func(t *testing.T) {
		lonely := h.Signup(false)
		r := lonely.Ask(uniq(M{"require_delivery": true}))
		eq(t, r.Status, 424, "status")
		eq(t, r.Str("error.code"), "undeliverable", "code")
		eq(t, r.Str("state.status"), "undeliverable", "state")
		eq(t, lonely.Ask(uniq(nil)).Status, 201, "without require_delivery it is simply created")
	})
}

package test

import (
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

// state machine and concurrency (D6, B3, C5), ported from server/test/asks.test.mjs.
func TestStateMachineAndConcurrency(t *testing.T) {
	h := Start(t)
	tn := h.Signup()

	answerPath := func(id string) string { return "/v1/asks/" + id + "/answer" }

	t.Run("wrong or missing nonce: 403 and the ask stays pending (E4)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		wrong := tn.Answer(id, M{"action": "accept", "option_id": "allow", "nonce": "guess"})
		eq(t, wrong.Status, 403, "wrong nonce")
		eq(t, wrong.Str("error.code"), "bad_nonce", "code")
		none := h.API("POST", answerPath(id), Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow"}})
		eq(t, none.Status, 403, "missing nonce")
		eq(t, tn.Get(id, "").Str("status"), "pending", "still pending")
	})

	t.Run("expected_version: a stale view is told so and gets the latest state (C5)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		v := tn.View(id)
		r := h.API("POST", answerPath(id), Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": v.Str("nonce"), "expected_version": v.Num("version") + 7}})
		eq(t, r.Status, 409, "stale")
		eq(t, r.Str("error.code"), "version_conflict", "code")
		eq(t, r.Num("state.version"), v.Num("version"), "state.version")
		ok := h.API("POST", answerPath(id), Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": v.Str("nonce"), "expected_version": v.Num("version")}})
		eq(t, ok.Status, 200, "current version "+ok.Text)
	})

	t.Run("two devices answering at once: exactly one wins, the other sees who (B3)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		v := tn.View(id)
		call := func(action, by string, extra M) M {
			return Merge(M{"action": action, "nonce": v.Str("nonce"), "by": by}, extra)
		}
		bodies := []M{
			call("accept", "iphone", M{"option_id": "allow"}),
			call("decline", "watch", nil),
			call("accept", "ipad", M{"option_id": "allow"}),
			call("defer", "mac", nil),
			call("decline", "watch2", nil),
		}
		results := make([]Resp, len(bodies))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, b := range bodies {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i] = h.API("POST", answerPath(id), Req{Device: tn.Device, Body: b})
			}()
		}
		close(start)
		wg.Wait()
		var statuses []int
		for _, r := range results {
			statuses = append(statuses, r.Status)
		}
		sort.Ints(statuses)
		eq(t, fmt.Sprint(statuses), "[200 409 409 409 409]", "statuses")
		var winner Resp
		for _, r := range results {
			if r.Status == 409 {
				eq(t, r.Str("error.code"), "already_answered", "loser code")
				eq(t, r.Str("state.status"), "answered", "loser state")
			} else {
				winner = r
			}
		}
		eq(t, tn.Get(id, "").Str("answer.by"), winner.Str("answer.by"), "the stored answer is the winner's")
	})

	t.Run("replaying the same answer with its idempotency key is a 200, a different one is a 409", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		v := tn.View(id)
		body := M{"action": "accept", "option_id": "allow", "nonce": v.Str("nonce"), "idempotency_key": "tap-1"}
		eq(t, h.API("POST", answerPath(id), Req{Device: tn.Device, Body: body}).Status, 200, "first")
		eq(t, h.API("POST", answerPath(id), Req{Device: tn.Device, Body: body}).Status, 200, "replay")
		other := h.API("POST", answerPath(id), Req{Device: tn.Device, Body: Merge(body, M{"idempotency_key": "tap-2"})})
		eq(t, other.Status, 409, "different key")
		eq(t, tn.Get(id, "").Num("version"), 2.0, "the replay did not bump anything")
	})

	t.Run("an answer after expiry never takes effect; it is kept for the audit (B6)", func(t *testing.T) {
		a := tn.Ask(uniq(M{"ttl_sec": 30}))
		id := a.Str("id")
		v := tn.View(id)
		h.Advance(31 * time.Second) // no tick: the answer path notices by itself
		late := h.API("POST", answerPath(id), Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": v.Str("nonce")}})
		eq(t, late.Status, 409, "late answer")
		eq(t, late.Str("error.code"), "already_expired", "code")
		g := tn.Get(id, "")
		eq(t, g.Str("status"), "expired", "status")
		if !g.Has("answer") || g.Get("answer") != nil {
			t.Fatalf("answer must be null, got %v", g.Get("answer"))
		}
		eq(t, len(tn.View(id).List("late_answers")), 1, "one late answer")
		// and a second late tap after the tick is recorded too, still without effect
		h.Tick()
		again := h.API("POST", answerPath(id), Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": v.Str("nonce")}})
		eq(t, again.Status, 409, "second late answer")
		eq(t, len(tn.View(id).List("late_answers")), 2, "two late answers")
	})

	t.Run("terminal states never change again", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		tn.Cancel(id, M{"reason": "answered_locally"})
		r := tn.Answer(id, M{"action": "accept", "option_id": "allow"})
		eq(t, r.Status, 409, "answer after cancel")
		eq(t, r.Str("error.code"), "already_cancelled", "code")
		again := tn.Cancel(id, M{"reason": "session_ended"})
		eq(t, again.Status, 200, "second cancel")
		eq(t, again.Str("status_reason"), "answered_locally", "first reason wins")
	})

	t.Run("a late cancel (PostToolUse after the phone already answered) is ignored (A19)", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		tn.Answer(a.Str("id"), nil)
		c := tn.Cancel(a.Str("id"), M{"reason": "answered_locally"})
		eq(t, c.Status, 200, "cancel status")
		eq(t, c.Str("status"), "answered", "stays answered")
	})

	t.Run("cancel reasons are a closed set", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		eq(t, tn.Cancel(id, M{"reason": "because I felt like it"}).Status, 400, "free text")
		eq(t, tn.Cancel(id, M{"reason": "session_ended"}).Str("status_reason"), "session_ended", "known reason")
	})

	t.Run("version and seq only ever go up; device sync returns changes in order, with paging (D13)", func(t *testing.T) {
		s := h.Signup()
		var ids []string
		for range 5 {
			ids = append(ids, s.Ask(uniq(nil)).Str("id"))
		}
		s.Answer(ids[1], nil)
		s.Cancel(ids[2], M{"reason": "agent"})
		all := h.API("GET", "/v1/asks?after_seq=0&limit=3", Req{Device: s.Device})
		eq(t, len(all.List("asks")), 3, "first page")
		eq(t, all.Bool("has_more"), true, "has_more")
		var seqs []float64
		for _, a := range all.List("asks") {
			seqs = append(seqs, a.(map[string]any)["seq"].(float64))
		}
		if !sort.Float64sAreSorted(seqs) {
			t.Fatalf("seqs out of order: %v", seqs)
		}
		rest := h.API("GET", fmt.Sprintf("/v1/asks?after_seq=%v&limit=10", all.Num("next_seq")), Req{Device: s.Device})
		eq(t, rest.Bool("has_more"), false, "last page")
		seen := map[string]string{}
		for _, list := range [][]any{all.List("asks"), rest.List("asks")} {
			for _, a := range list {
				m := a.(map[string]any)
				seen[m["id"].(string)] = m["status"].(string)
			}
		}
		eq(t, len(seen), 5, "five distinct asks")
		eq(t, seen[ids[1]], "answered", "answered ask in the sync")
		// nothing new after the cursor
		quiet := h.API("GET", fmt.Sprintf("/v1/asks?after_seq=%v", rest.Num("next_seq")), Req{Device: s.Device})
		eq(t, len(quiet.List("asks")), 0, "nothing after the cursor")
		// a change after the cursor shows up exactly once
		s.Answer(ids[3], nil)
		delta := h.API("GET", fmt.Sprintf("/v1/asks?after_seq=%v", rest.Num("next_seq")), Req{Device: s.Device})
		eq(t, len(delta.List("asks")), 1, "one change")
		eq(t, delta.Str("asks.0.id"), ids[3], "the changed ask")
		if delta.Num("user_seq") < delta.Num("next_seq") {
			t.Fatalf("user_seq %v < next_seq %v", delta.Num("user_seq"), delta.Num("next_seq"))
		}
	})

	t.Run("device list: pending only by default; nonce only on pending ones", func(t *testing.T) {
		s := h.Signup()
		a := s.Ask(uniq(nil))
		b := s.Ask(uniq(nil))
		s.Answer(b.Str("id"), nil)
		list := h.API("GET", "/v1/asks", Req{Device: s.Device})
		eq(t, len(list.List("asks")), 1, "pending only")
		eq(t, list.Str("asks.0.id"), a.Str("id"), "the pending one")
		if list.Str("asks.0.nonce") == "" {
			t.Fatal("pending asks carry a nonce")
		}
		all := h.API("GET", "/v1/asks?status=all", Req{Device: s.Device})
		eq(t, len(all.List("asks")), 2, "all")
		for _, x := range all.List("asks") {
			m := x.(map[string]any)
			if m["id"] == b.Str("id") && m["nonce"] != nil && m["nonce"] != "" {
				t.Fatal("a resolved ask must not carry a nonce")
			}
		}
	})

	t.Run("receipts: delivered/seen are recorded and seen implies delivered", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		r := h.API("POST", "/v1/asks/"+id+"/receipts", Req{Device: tn.Device, Body: M{"kind": "seen"}})
		eq(t, r.Status, 200, "receipt "+r.Text)
		if r.Get("seen_at") == nil || r.Get("delivered_at") == nil {
			t.Fatalf("seen implies delivered: %s", r.Text)
		}
		eq(t, h.API("POST", "/v1/asks/"+id+"/receipts", Req{Device: tn.Device, Body: M{"kind": "telepathy"}}).Status, 400, "unknown kind")
	})

	t.Run("ack is recorded and idempotent", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		tn.Answer(id, nil)
		eq(t, h.API("POST", "/v1/asks/"+id+"/ack", Req{Agent: &tn.Agent}).Status, 200, "ack")
		eq(t, h.API("POST", "/v1/asks/"+id+"/ack", Req{Agent: &tn.Agent}).Status, 200, "ack again")
	})
}

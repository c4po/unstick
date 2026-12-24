package test

import (
	"fmt"
	"strings"
	"testing"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

// ask types and their answers (ported from server/test/asks.test.mjs).
func TestAskTypesAndAnswers(t *testing.T) {
	h := Start(t)
	tn := h.Signup()

	n := 0
	choice := func(extra M) M {
		n++
		return Merge(M{"type": "choice", "action": Absent, "title": fmt.Sprintf("where? %d", n), "options": []any{
			M{"id": "staging", "label": "Staging"}, M{"id": "canary", "label": "Canary 5%"}, M{"id": "hold", "label": "先别部署", "style": "destructive"}}}, extra)
	}
	text := func(spec M) M {
		n++
		return M{"type": "text", "action": Absent, "title": fmt.Sprintf("version? %d", n), "text": spec}
	}

	t.Run("approval accept → agent sees answer.action=accept with the allow option", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		r := tn.Answer(a.Str("id"), M{"action": "accept", "option_id": "allow", "comment": "看起来没问题", "via": "notification", "by": "watch"})
		eq(t, r.Status, 200, "answer status "+r.Text)
		g := tn.Get(a.Str("id"), "")
		eq(t, g.Str("status"), "answered", "status")
		eq(t, g.Num("version"), 2.0, "version")
		eq(t, g.Str("answer.action"), "accept", "action")
		eq(t, fmt.Sprint(g.Get("answer.option_ids")), "[allow]", "option_ids")
		eq(t, g.Str("answer.comment"), "看起来没问题", "comment")
		eq(t, g.Str("answer.by"), "watch", "by")
		eq(t, g.Str("answer.via"), "notification", "via")
		eq(t, g.Bool("answer.human"), true, "human")
		eq(t, g.Bool("answer.late"), false, "late")
	})

	t.Run("approval decline carries reason preset and stop", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		r := tn.Answer(a.Str("id"), M{"action": "decline", "reason": "args", "stop": true, "comment": "参数不对"})
		eq(t, r.Status, 200, "status "+r.Text)
		g := tn.Get(a.Str("id"), "")
		eq(t, g.Str("answer.action"), "decline", "action")
		eq(t, g.Str("answer.reason"), "args", "reason")
		eq(t, g.Bool("answer.stop"), true, "stop")
		eq(t, fmt.Sprint(g.Get("answer.option_ids")), "[deny]", "option_ids")
	})

	t.Run("defer is an answer that is not a decision", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		tn.Answer(a.Str("id"), M{"action": "defer"})
		g := tn.Get(a.Str("id"), "")
		eq(t, g.Str("status"), "answered", "status")
		eq(t, g.Str("answer.action"), "defer", "action")
		eq(t, len(g.List("answer.option_ids")), 0, "option_ids")
		if g.Get("answer.option_ids") == nil {
			t.Fatal("option_ids must be [] (not null)")
		}
	})

	t.Run("approval answer must name an allow option; bad answers leave the ask pending", func(t *testing.T) {
		a := tn.Ask(uniq(nil))
		id := a.Str("id")
		eq(t, tn.Answer(id, M{"action": "accept"}).Status, 400, "no option")
		eq(t, tn.Answer(id, M{"action": "accept", "option_id": "deny"}).Status, 400, "deny option")
		eq(t, tn.Answer(id, M{"action": "accept", "option_id": "nope"}).Status, 400, "unknown option")
		eq(t, tn.Answer(id, M{"action": "maybe"}).Status, 400, "unknown action")
		eq(t, tn.Answer(id, M{"action": "decline", "reason": "because"}).Status, 400, "unknown reason")
		eq(t, tn.Get(id, "").Str("status"), "pending", "still pending")
	})

	t.Run("single choice: exactly one valid option", func(t *testing.T) {
		a := tn.Ask(choice(M{"allow_comment": true}))
		strict := tn.Ask(choice(nil))
		// no comment unless the ask allows it
		eq(t, tn.Answer(strict.Str("id"), M{"action": "accept", "option_ids": []any{"canary"}, "comment": "nobody asked"}).Status, 400, "comment not allowed")
		id := a.Str("id")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{"staging", "canary"}}).Status, 400, "two options")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{}}).Status, 400, "none")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{"prod"}}).Status, 400, "unknown")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{"canary"}, "comment": "先观察 30 分钟"}).Status, 200, "valid")
		g := tn.Get(id, "")
		eq(t, fmt.Sprint(g.Get("answer.option_ids")), "[canary]", "option_ids")
		eq(t, g.Str("answer.comment"), "先观察 30 分钟", "comment")
	})

	t.Run("multi choice honours min/max", func(t *testing.T) {
		a := tn.Ask(choice(M{"multi": true, "min": 1, "max": 2}))
		id := a.Str("id")
		eq(t, a.Status, 201, "create "+a.Text)
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{}}).Status, 400, "below min")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{"staging", "canary", "hold"}}).Status, 400, "above max")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{"staging", "staging"}}).Status, 400, "duplicates")
		eq(t, tn.Answer(id, M{"action": "accept", "option_ids": []any{"staging", "hold"}}).Status, 200, "valid")
	})

	t.Run(`a choice cannot be "declined", only postponed`, func(t *testing.T) {
		a := tn.Ask(choice(nil))
		eq(t, tn.Answer(a.Str("id"), M{"action": "decline"}).Status, 400, "decline")
		eq(t, tn.Answer(a.Str("id"), M{"action": "defer"}).Status, 200, "defer")
	})

	t.Run("choice option bounds: 2..10 options", func(t *testing.T) {
		eq(t, tn.Ask(choice(M{"options": []any{M{"id": "a", "label": "A"}}})).Status, 400, "one option")
		var eleven []any
		for i := range 11 {
			eleven = append(eleven, M{"id": fmt.Sprintf("o%d", i), "label": fmt.Sprintf("O%d", i)})
		}
		eq(t, tn.Ask(choice(M{"options": eleven})).Status, 400, "eleven options")
	})

	t.Run("text answers are validated before they are accepted (C7)", func(t *testing.T) {
		a := tn.Ask(text(M{"max_len": 8, "pattern": `^v\d+\.\d+\.\d+$`}))
		eq(t, a.Status, 201, "create "+a.Text)
		id := a.Str("id")
		eq(t, tn.Answer(id, M{"action": "accept"}).Status, 400, "no text")
		eq(t, tn.Answer(id, M{"action": "accept", "text": "banana"}).Status, 400, "pattern")
		eq(t, tn.Answer(id, M{"action": "accept", "text": "v10.20.300"}).Status, 400, "too long")
		eq(t, tn.Answer(id, M{"action": "accept", "text": "v1.2.3"}).Status, 200, "valid")
		g := tn.Get(id, "")
		eq(t, g.Str("answer.text"), "v1.2.3", "text")
		eq(t, g.Bool("answer.human"), true, "human")
	})

	t.Run("text specs: bad patterns and pathological ones are refused up front", func(t *testing.T) {
		eq(t, tn.Ask(text(M{"pattern": "("})).Status, 400, "unbalanced")
		eq(t, tn.Ask(text(M{"pattern": "(a+)+$"})).Status, 400, "nested quantifier")
		eq(t, tn.Ask(text(M{"min_len": 5, "max_len": 2})).Status, 400, "min > max")
		// RE2 has no look-ahead and no back-references: they are not valid patterns here.
		r := tn.Ask(text(M{"pattern": "^(?=a)a$"}))
		eq(t, r.Status, 400, "look-ahead")
		if !strings.Contains(r.Str("error.message"), "regular expression") {
			t.Fatalf("message should name the pattern problem: %q", r.Str("error.message"))
		}
		// …but alternation that backtracks badly in JS is linear here and therefore fine.
		eq(t, tn.Ask(text(M{"pattern": "^(a|aa)+$"})).Status, 201, "RE2-safe alternation")
	})

	t.Run(`notify with require_ack waits for "知道了"; a plain notify completes by itself`, func(t *testing.T) {
		plain := h.API("POST", "/v1/notify", Req{Agent: &tn.Agent, Body: M{"title": "deploy finished"}})
		eq(t, plain.Status, 201, "plain notify "+plain.Text)
		eq(t, plain.Str("type"), "notify", "type")
		done := tn.Get(plain.Str("id"), "")
		eq(t, done.Str("status"), "answered", "plain notify status")
		eq(t, done.Bool("answer.human"), false, "plain notify human")

		ack := h.API("POST", "/v1/notify", Req{Agent: &tn.Agent, Body: M{"title": "need to know", "require_ack": true, "level": "urgent"}})
		eq(t, ack.Str("risk"), "high", "urgent notices may break through Focus")
		eq(t, tn.Get(ack.Str("id"), "").Str("status"), "pending", "waits for the ack")
		eq(t, tn.Answer(ack.Str("id"), M{"action": "accept"}).Status, 200, "ack")
	})
}

package validate

import (
	"strings"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/racecheck"
)

var cfg = Config{DefaultTTLSec: 300, MaxTTLSec: 86_400}

func ask(t *testing.T, body map[string]any) *model.AskInput {
	t.Helper()
	in, err := Ask(body, cfg, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return in
}

func askErr(t *testing.T, body map[string]any) *herr.Error {
	t.Helper()
	_, err := Ask(body, cfg, "")
	he, ok := err.(*herr.Error)
	if !ok {
		t.Fatalf("want *herr.Error, got %v", err)
	}
	return he
}

func approval(extra map[string]any) map[string]any {
	b := map[string]any{"title": "deploy", "action": map[string]any{"kind": "bash", "command": "echo hi"}}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

func TestLimitsMatchTheWireFormat(t *testing.T) {
	if Limits.Title != 200 || Limits.Body != 4000 || Limits.Label != 12 || Limits.Options != 10 || Limits.Meta != 2000 ||
		Limits.Command != 8000 || Limits.OptionID != 40 || Limits.TextMax != 1000 || Limits.Pattern != 200 {
		t.Errorf("%+v", Limits)
	}
}

func TestApprovalDefaultsAndTheWireErrors(t *testing.T) {
	in := ask(t, approval(nil))
	if in.Type != "approval" || in.Mode != "wait" || in.Source != "api" || in.TTLSec != 300 || in.MaxTotalSec != 330 || in.Risk != "low" {
		t.Errorf("%+v", in)
	}
	if !in.AllowComment || in.PushAfterSec != nil || in.Flags == nil || !strings.HasPrefix(in.PayloadHash, "sha256:") {
		t.Errorf("%+v", in)
	}
	if len(in.Options) != 2 || in.Options[0].ID != "allow" || in.Options[0].Auth != "none" || in.Options[1].Effect != "deny" {
		t.Errorf("default options: %+v", in.Options)
	}
	if he := askErr(t, approval(map[string]any{"payload_hash": "sha256:deadbeef"})); he.Status != 400 || he.Code != "payload_hash_mismatch" {
		t.Errorf("%+v", he)
	}
	if he := askErr(t, approval(map[string]any{"ttl_sec": 5.0})); he.Code != "invalid_request" || he.Message != "ttl_sec must be an integer in 10..86400" {
		t.Errorf("%+v", he)
	}
}

func TestNilBodyIsRefused(t *testing.T) {
	_, err := Ask(nil, cfg, "")
	if he, ok := err.(*herr.Error); !ok || he.Message != "JSON object body required" {
		t.Errorf("%v", err)
	}
	_, err = Answer(&model.Ask{Type: "approval"}, nil)
	if he, ok := err.(*herr.Error); !ok || he.Message != "JSON object body required" {
		t.Errorf("%v", err)
	}
}

func TestTTLDefaultNeverExceedsTheMaximum(t *testing.T) {
	in, err := Ask(approval(nil), Config{DefaultTTLSec: 300, MaxTTLSec: 60}, "")
	if err != nil || in.TTLSec != 60 {
		t.Errorf("%+v %v", in, err)
	}
}

func TestNumbersFromEncodingJSONAndGoCallers(t *testing.T) {
	// the HTTP layer may also inject plain Go ints (e.g. /v1/notify defaults)
	in := ask(t, map[string]any{"title": "x", "type": "notify", "ttl_sec": 3600, "mode": "async"})
	if in.TTLSec != 3600 {
		t.Errorf("%d", in.TTLSec)
	}
	for _, bad := range []any{12.5, "30", true, []any{}, 1e300} {
		if he := askErr(t, approval(map[string]any{"ttl_sec": bad})); he.Code != "invalid_request" {
			t.Errorf("ttl_sec %v: %+v", bad, he)
		}
	}
}

func TestAskDoesNotModifyItsInput(t *testing.T) {
	b := approval(map[string]any{"options": []any{
		map[string]any{"id": "go", "label": "Go", "effect": "allow"}, map[string]any{"id": "no", "label": "No", "effect": "deny"}}})
	_ = ask(t, b)
	if _, has := b["options"].([]any)[0].(map[string]any)["auth"]; has {
		t.Error("the caller's body must not gain fields")
	}
}

func TestRiskFloorsAndAuth(t *testing.T) {
	for _, c := range []struct{ risk, effect, want string }{
		{"low", "allow", "none"}, {"medium", "allow", "unlock"}, {"high", "allow", "app_only"},
		{"high", "deny", "none"}, {"low", "", "none"}, {"high", "", "app_only"},
	} {
		if got := AuthFloor(c.risk, c.effect); got != c.want {
			t.Errorf("AuthFloor(%s,%s) = %s, want %s", c.risk, c.effect, got, c.want)
		}
	}
	in := ask(t, map[string]any{"title": "x", "action": map[string]any{"kind": "bash", "command": "kubectl delete ns prod"}, "options": []any{
		map[string]any{"id": "go", "label": "执行", "effect": "allow", "auth": "none"}, map[string]any{"id": "no", "label": "不", "effect": "deny"}}})
	if in.Risk != "high" || in.Options[0].Auth != "app_only" || in.Options[1].Auth != "none" {
		t.Errorf("%+v", in)
	}
}

func TestRedactionAndTheHashOnTheOriginal(t *testing.T) {
	cmd := "deploy --token ghp_abcdefghijklmnopqrstuvwxyz0123456789 \u202Erm -rf /"
	a := ask(t, map[string]any{"title": "deploy ghp_abcdefghijklmnopqrstuvwxyz0123456789", "action": map[string]any{"kind": "bash", "command": cmd}})
	if strings.Contains(a.Title, "ghp_") || strings.Contains(a.Action.Command, "ghp_") || strings.Contains(a.Action.Command, "\u202E") {
		t.Errorf("%+v", a)
	}
	found := false
	for _, f := range a.Flags {
		found = found || f == "command:hidden_characters_removed"
	}
	if !found {
		t.Errorf("flags %v", a.Flags)
	}
	b := ask(t, map[string]any{"title": "again", "action": map[string]any{"kind": "bash", "command": cmd}})
	if a.PayloadHash != b.PayloadHash {
		t.Error("same original, same hash")
	}
}

func TestChoiceTextAndNotifyShapes(t *testing.T) {
	two := []any{map[string]any{"id": "a", "label": "A"}, map[string]any{"id": "b", "label": "B"}}
	c := ask(t, map[string]any{"title": "x", "type": "choice", "options": two, "multi": true})
	if c.Spec == nil || c.Spec.Multi == nil || !*c.Spec.Multi || *c.Spec.Min != 1 || *c.Spec.Max != 2 || c.Action != nil || c.PayloadHash != "" {
		t.Errorf("%+v %+v", c, c.Spec)
	}
	single := ask(t, map[string]any{"title": "x", "type": "choice", "options": two})
	if single.Spec.Multi == nil || *single.Spec.Multi || single.Spec.Min != nil {
		t.Errorf("%+v", single.Spec)
	}
	txt := ask(t, map[string]any{"title": "x", "type": "text"})
	if txt.Spec.Text == nil || txt.Spec.Text.MaxLen != 200 || txt.Spec.Text.MinLen != 0 || txt.Options != nil {
		t.Errorf("%+v", txt.Spec)
	}
	n, err := Ask(map[string]any{"title": "x", "type": "approval", "require_ack": true}, cfg, "notify")
	if err != nil || n.Type != "notify" || len(n.Options) != 1 || n.Options[0].ID != "ack" || n.Options[0].Label != "知道了" {
		t.Errorf("%+v %v", n, err)
	}
	plain, _ := Ask(map[string]any{"title": "x"}, cfg, "notify")
	if plain.Options != nil {
		t.Error("a plain notify has no options (nil, not empty)")
	}
	empty, _ := Ask(map[string]any{"title": "x", "options": []any{}, "require_ack": true}, cfg, "notify")
	if empty.Options == nil || len(empty.Options) != 0 {
		t.Error("explicit empty options stay empty and non-nil, and suppress the ack button")
	}
}

// ───────── patterns ─────────

func TestPatternMatch(t *testing.T) {
	if !PatternMatch(`^[A-Z]+-\d+$`, "ENG-1234") || PatternMatch(`^[A-Z]+-\d+$`, "nope") {
		t.Error("ticket pattern")
	}
	if PatternMatch("(", "x") {
		t.Error("an invalid pattern is simply no match")
	}
	if !PatternMatch(`^a\sb$`, "a\u00a0b") {
		t.Error(`JS \s semantics`)
	}
	if !PatternMatch("abc", "xxabcxx") {
		t.Error("unanchored, like RegExp.test")
	}
}

func TestPatternsAreRefusedWhenTooComplexOrInvalid(t *testing.T) {
	for _, p := range []string{"(a+)+$", "^(a*)*$", "^(a+){2,}$", "^([ab]+)*$"} {
		he := askErr(t, map[string]any{"title": "x", "type": "text", "text": map[string]any{"pattern": p, "max_len": 100.0}})
		if he.Message != "text.pattern is too complex" {
			t.Errorf("%s: %+v", p, he)
		}
	}
	// lookahead, lookbehind and backreferences exist in JavaScript but not in RE2: refused as invalid
	for _, p := range []string{"(", "(?=a)b", "(?!a)b", "(?<=a)b", `(a)\1`, "[a-"} {
		he := askErr(t, map[string]any{"title": "x", "type": "text", "text": map[string]any{"pattern": p}})
		if he.Message != "text.pattern is not a valid regular expression" {
			t.Errorf("%s: %+v", p, he)
		}
	}
	ok := ask(t, map[string]any{"title": "x", "type": "text", "text": map[string]any{"pattern": `^[A-Z]+-\d+$`, "max_len": 100.0}})
	if ok.Spec.Text.Pattern != `^[A-Z]+-\d+$` {
		t.Errorf("%+v", ok.Spec.Text)
	}
}

// Deliberate deviation: the Node hub refused (a|aa)+ and friends because its probes timed out. RE2 cannot backtrack
// catastrophically, so such patterns are accepted and evaluated in linear time.
func TestBacktrackingShapedPatternsAreHarmlessUnderRE2(t *testing.T) {
	for _, p := range []string{"^(a|aa)+$", `^(\d|\d\d)+$`, "^(a|a)*$"} {
		in := ask(t, map[string]any{"title": "x", "type": "text", "text": map[string]any{"pattern": p, "max_len": 1000.0}})
		a := &model.Ask{Type: "text", Spec: in.Spec}
		start := time.Now()
		_, err := Answer(a, map[string]any{"action": "accept", "text": strings.Repeat("a", 900) + "!"})
		if he, ok := err.(*herr.Error); !ok || he.Message != "text does not match the required format" {
			t.Errorf("%s: %v", p, err)
		}
		if d := time.Since(start); d > racecheck.Ceiling(time.Second) {
			t.Errorf("%s took %v", p, d)
		}
	}
}

// ───────── answers ─────────

func TestAnswerShapes(t *testing.T) {
	appr := &model.Ask{Type: "approval", AllowComment: true, Options: []model.Option{
		{ID: "allow", Effect: "allow"}, {ID: "deny", Effect: "deny", Stop: true}}}
	a, err := Answer(appr, map[string]any{"action": "accept", "option_id": "allow", "comment": "ok"})
	if err != nil || a.Action != "accept" || len(a.OptionIDs) != 1 || a.OptionIDs[0] != "allow" || a.Comment == nil || *a.Comment != "ok" || a.Stop {
		t.Errorf("%+v %v", a, err)
	}
	d, _ := Answer(appr, map[string]any{"action": "decline", "reason": "scope"})
	if d.OptionIDs[0] != "deny" || !d.Stop || d.Reason == nil || *d.Reason != "scope" || d.Comment != nil || d.Text != nil {
		t.Errorf("%+v", d)
	}
	def, _ := Answer(appr, map[string]any{"action": "defer"})
	if def.OptionIDs == nil || len(def.OptionIDs) != 0 {
		t.Errorf("defer must carry an empty, non-nil option_ids: %+v", def)
	}
	if _, err := Answer(&model.Ask{Type: "choice"}, map[string]any{"action": "accept", "comment": "x", "option_id": "a"}); err == nil {
		t.Error("a choice that does not allow comments refuses one")
	}
}

func TestTextAnswersAreNFCNormalisedAndCountedInCodePoints(t *testing.T) {
	a := &model.Ask{Type: "text", Spec: &model.Spec{Text: &model.TextSpec{MinLen: 3, MaxLen: 3}}}
	// "é" typed as e + combining acute: three of them are 6 code points before NFC, 3 after
	got, err := Answer(a, map[string]any{"action": "accept", "text": "e\u0301e\u0301e\u0301"})
	if err != nil || got.Text == nil || *got.Text != "ééé" {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := Answer(a, map[string]any{"action": "accept", "text": "😀😀"}); err == nil {
		t.Error("2 code points are shorter than 3")
	}
	if _, err := Answer(a, map[string]any{"action": "accept", "text": "😀😀😀"}); err != nil {
		t.Errorf("3 emoji are 3 code points: %v", err)
	}
}

func TestHostileTextPatternAnswerIsBounded(t *testing.T) {
	a := &model.Ask{Type: "text", Spec: &model.Spec{Text: &model.TextSpec{MaxLen: 100, Pattern: "^(a|aa)+$"}}}
	start := time.Now()
	_, err := Answer(a, map[string]any{"action": "accept", "text": strings.Repeat("a", 60) + "!"})
	if he, ok := err.(*herr.Error); !ok || he.Status != 400 {
		t.Errorf("%v", err)
	}
	if d := time.Since(start); d > racecheck.Ceiling(time.Second) {
		t.Errorf("%v", d)
	}
}

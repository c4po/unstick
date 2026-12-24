// Package validate turns a wire body into what the store persists (Ask) and checks a human's answer against the ask
// it belongs to (Answer). It is a port of the Node hub's validate.mjs and mirrors its dynamic typing: bodies arrive
// as map[string]any straight from encoding/json (numbers are float64) and every error message is the one the Node hub
// produced, because clients show them.
//
// Everything a human will read goes through text.SafeText (redact + strip hidden characters + truncate); the payload
// hash is computed on the original action.
//
// Tenant-supplied text patterns are evaluated with Go's RE2 (see package jsre): linear time, so none of the Node
// hub's vm/timeout/adversarial-probe machinery is needed, but lookahead, lookbehind and backreferences are not
// available and such patterns are refused as invalid.
package validate

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/c4po/unstick/hub/internal/classify"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/jsre"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/text"
)

var (
	types   = []string{"approval", "choice", "text", "notify"}
	sources = []string{"hook", "mcp", "api"}
	kinds   = []string{"bash", "patch", "tool", "other"}
	effects = []string{"allow", "deny"}
	styles  = []string{"primary", "neutral", "destructive"}
	auths   = []string{"none", "unlock", "biometric", "app_only"}
)

// Limits are the length limits of the wire format (in Unicode code points unless noted).
var Limits = struct {
	Title, Body, Command, Detail, Cwd, Tool, Label, Description int
	Idem, Thread, Challenge, Corr, OptionID, Comment, Meta      int
	Options, TextMax, Pattern                                   int
}{
	Title: 200, Body: 4000, Command: 8000, Detail: 8000, Cwd: 500, Tool: 200, Label: 12, Description: 120,
	Idem: 128, Thread: 128, Challenge: 128, Corr: 128, OptionID: 40, Comment: 500, Meta: 2000,
	Options: 10, TextMax: 1000, Pattern: 200,
}

// Config is the part of the hub configuration validation needs.
type Config struct {
	DefaultTTLSec int
	MaxTTLSec     int
}

// ───────────────────────── helpers ─────────────────────────

func bad(msg string) *herr.Error { return herr.BadRequest(msg) }

func oneOf(list []string, v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isObj(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok && m != nil
}

func present(m map[string]any, k string) bool { _, ok := m[k]; return ok }

func cps(s string) int { return utf8.RuneCountInString(s) }

func cutRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	i := 0
	for n := 0; n < max; n++ {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i]
}

// plain reads an optional (or required) string field and truncates it to max code points. "" stands for "absent".
func plain(v any, name string, max int, required bool) (string, error) {
	if v == nil || v == "" {
		if required {
			return "", bad(name + " is required")
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", bad(name + " must be a string")
	}
	return cutRunes(s, max), nil
}

// asInteger is Number.isInteger for decoded JSON numbers.
func asInteger(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
			return 0, false
		}
		return int64(x), true
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	}
	return 0, false
}

// intField reads an optional integer in min..max; present is false when the field is absent or null.
func intField(v any, name string, min, max int) (val int, present bool, err error) {
	if v == nil {
		return 0, false, nil
	}
	n, ok := asInteger(v)
	if !ok || n < int64(min) || n > int64(max) {
		return 0, false, bad(fmt.Sprintf("%s must be an integer in %d..%d", name, min, max))
	}
	return int(n), true, nil
}

func intDefault(v any, name string, min, max, dflt int) (int, error) {
	n, ok, err := intField(v, name, min, max)
	if err != nil {
		return 0, err
	}
	if !ok {
		return dflt, nil
	}
	return n, nil
}

// jsString is String(v) for the values that can appear in an error message.
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return ids.JSONStringify(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e == nil {
				continue
			}
			parts[i] = jsString(e)
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0 && !math.IsNaN(x)
	}
	return true
}

// flagSet keeps flags in insertion order without duplicates.
type flagSet struct {
	list []string
	seen map[string]bool
}

func (f *flagSet) add(prefix string, flags []string) {
	for _, x := range flags {
		k := prefix + x
		if f.seen == nil {
			f.seen = map[string]bool{}
		}
		if !f.seen[k] {
			f.seen[k] = true
			f.list = append(f.list, k)
		}
	}
}

// AuthFloor is the floor for how hard the phone makes it to say "yes". Agents can only raise it.
func AuthFloor(risk, effect string) string {
	if effect == "deny" {
		return "none"
	}
	switch risk {
	case "high":
		return "app_only"
	case "medium":
		return "unlock"
	}
	return "none"
}

func authRank(a string) int {
	for i, x := range auths {
		if x == a {
			return i
		}
	}
	return -1
}

// ───────────────────────── options and actions ─────────────────────────

func defaultApprovalOptions() []any {
	return []any{
		map[string]any{"id": "allow", "label": "批准", "effect": "allow", "scope": "once", "style": "primary"},
		map[string]any{"id": "deny", "label": "拒绝", "effect": "deny", "style": "destructive"},
	}
}

var optionIDShape = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func normalizeOptions(raw any, typ, risk string) ([]model.Option, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, bad("options must be an array")
	}
	if len(arr) > Limits.Options {
		return nil, bad(fmt.Sprintf("at most %d options", Limits.Options))
	}
	seen := map[string]bool{}
	out := make([]model.Option, 0, len(arr))
	for i, item := range arr {
		o, ok := isObj(item)
		if !ok {
			return nil, bad(fmt.Sprintf("options[%d] must be an object", i))
		}
		id, err := plain(o["id"], fmt.Sprintf("options[%d].id", i), Limits.OptionID, true)
		if err != nil {
			return nil, err
		}
		if !optionIDShape.MatchString(id) {
			return nil, bad(fmt.Sprintf("options[%d].id may only contain letters, digits, _ . -", i))
		}
		if seen[id] {
			return nil, bad(fmt.Sprintf(`duplicate option id "%s"`, id))
		}
		seen[id] = true
		labelRaw, err := plain(o["label"], fmt.Sprintf("options[%d].label", i), 200, true)
		if err != nil {
			return nil, err
		}
		label := text.SafeText(labelRaw, 200).Text
		if cps(label) > Limits.Label {
			return nil, bad(fmt.Sprintf("options[%d].label is longer than %d characters (Watch-friendly labels)", i, Limits.Label))
		}
		opt := model.Option{ID: id, Label: label}
		desc, err := plain(o["description"], fmt.Sprintf("options[%d].description", i), 500, false)
		if err != nil {
			return nil, err
		}
		if desc != "" {
			opt.Description = text.SafeText(desc, Limits.Description).Text
		}
		if typ == "approval" {
			// Unknown effect must never read as "allow".
			if !oneOf(effects, o["effect"]) {
				return nil, bad(fmt.Sprintf("options[%d].effect must be allow|deny", i))
			}
			opt.Effect = o["effect"].(string)
			if opt.Effect == "allow" {
				opt.Scope = "once" // v1: allow-once only
			}
			if opt.Effect == "deny" && o["stop"] == true {
				opt.Stop = true
			}
		}
		if present(o, "style") {
			if !oneOf(styles, o["style"]) {
				return nil, bad(fmt.Sprintf("options[%d].style must be one of %s", i, strings.Join(styles, ",")))
			}
			opt.Style = o["style"].(string)
		}
		floor := AuthFloor(risk, opt.Effect)
		opt.Auth = floor
		if present(o, "auth") {
			if !oneOf(auths, o["auth"]) {
				return nil, bad(fmt.Sprintf("options[%d].auth must be one of %s", i, strings.Join(auths, ",")))
			}
			if a := o["auth"].(string); authRank(a) > authRank(floor) {
				opt.Auth = a // raise only, never lower
			}
		}
		out = append(out, opt)
	}
	return out, nil
}

type normalizedAction struct {
	raw     model.RawAction
	display *model.Action
	flags   []string
}

func normalizeAction(v any) (*normalizedAction, error) {
	a, ok := isObj(v)
	if !ok {
		return nil, bad("action is required for approval")
	}
	kind := "other"
	if a["kind"] != nil {
		if !oneOf(kinds, a["kind"]) {
			return nil, bad(fmt.Sprintf("action.kind must be one of %s", strings.Join(kinds, ",")))
		}
		kind = a["kind"].(string)
	}
	raw := model.RawAction{Kind: kind}
	var err error
	if raw.Tool, err = plain(a["tool"], "action.tool", 10_000, false); err != nil {
		return nil, err
	}
	if raw.Command, err = plain(a["command"], "action.command", 1_000_000, false); err != nil {
		return nil, err
	}
	if raw.Cwd, err = plain(a["cwd"], "action.cwd", 10_000, false); err != nil {
		return nil, err
	}
	if raw.Detail, err = plain(a["detail"], "action.detail", 1_000_000, false); err != nil {
		return nil, err
	}
	if raw.Command == "" && raw.Detail == "" && raw.Tool == "" {
		return nil, bad("action needs at least one of command|detail|tool")
	}
	display := &model.Action{Kind: kind}
	var fs flagSet
	for _, f := range []struct {
		name string
		src  string
		max  int
		dst  *string
	}{
		{"tool", raw.Tool, Limits.Tool, &display.Tool},
		{"command", raw.Command, Limits.Command, &display.Command},
		{"cwd", raw.Cwd, Limits.Cwd, &display.Cwd},
		{"detail", raw.Detail, Limits.Detail, &display.Detail},
	} {
		t := text.SafeText(f.src, f.max)
		*f.dst = t.Text
		fs.add(f.name+":", t.Flags)
	}
	return &normalizedAction{raw: raw, display: display, flags: fs.list}, nil
}

// ───────────────────────── text specs and patterns ─────────────────────────

// PatternMatch reports whether text matches the tenant-supplied pattern (unanchored, like RegExp.test). An invalid
// pattern simply does not match.
func PatternMatch(pattern, s string) bool {
	re, err := jsre.Compile(pattern, false)
	if err != nil {
		return false
	}
	return re.MatchString(s)
}

// nestedQuantifier is the cheap textual guard from the Node hub: a group containing a quantifier that is itself
// quantified, like (a+)+. RE2 cannot backtrack catastrophically, but such patterns are still refused so the API
// contract stays the same.
var nestedQuantifier = regexp.MustCompile(`\([^)]*[+*][^)]*\)[+*{]`)

func normalizeTextSpec(v any) (*model.TextSpec, error) {
	spec, ok := isObj(v)
	if !ok {
		spec = map[string]any{}
	}
	maxLen, err := intDefault(spec["max_len"], "text.max_len", 1, Limits.TextMax, 200)
	if err != nil {
		return nil, err
	}
	minLen, err := intDefault(spec["min_len"], "text.min_len", 0, Limits.TextMax, 0)
	if err != nil {
		return nil, err
	}
	if minLen > maxLen {
		return nil, bad("text.min_len must be <= text.max_len")
	}
	out := &model.TextSpec{MaxLen: maxLen, MinLen: minLen}
	if present(spec, "pattern") {
		p, err := plain(spec["pattern"], "text.pattern", Limits.Pattern, false)
		if err != nil {
			return nil, err
		}
		if p != "" {
			if nestedQuantifier.MatchString(p) {
				return nil, bad("text.pattern is too complex")
			}
			if _, err := jsre.Compile(p, false); err != nil {
				return nil, bad("text.pattern is not a valid regular expression")
			}
			out.Pattern = p
		}
	}
	return out, nil
}

// ───────────────────────── asks ─────────────────────────

// Ask validates a create-ask body. forceType ("" for none) pins the type, as /v1/notify does. A body that is not a
// JSON object (nil map) is refused.
func Ask(body map[string]any, cfg Config, forceType string) (*model.AskInput, error) {
	if body == nil {
		return nil, bad("JSON object body required")
	}
	var typ string
	switch {
	case forceType != "":
		typ = forceType
	case body["type"] == nil:
		typ = "approval"
	default:
		typ, _ = body["type"].(string) // a non-string never matches the list below
	}
	if !oneOf(types, typ) {
		return nil, bad(fmt.Sprintf("type must be one of %s", strings.Join(types, ",")))
	}

	var flags flagSet
	titleRaw, err := plain(body["title"], "title", 50_000, true)
	if err != nil {
		return nil, err
	}
	title := text.SafeText(titleRaw, Limits.Title)
	flags.add("title:", title.Flags)
	bodyRaw, err := plain(body["body"], "body", 100_000, false)
	if err != nil {
		return nil, err
	}
	bodyText := text.SafeText(bodyRaw, Limits.Body)
	flags.add("body:", bodyText.Flags)

	source := "api"
	if body["source"] != nil {
		if !oneOf(sources, body["source"]) {
			return nil, bad(fmt.Sprintf("source must be one of %s", strings.Join(sources, ",")))
		}
		source = body["source"].(string)
	}

	risk := "low"
	if body["risk"] != nil {
		if !oneOf(ids.Risks, body["risk"]) {
			return nil, bad(fmt.Sprintf("risk must be one of %s", strings.Join(ids.Risks, ",")))
		}
		risk = body["risk"].(string)
	}

	in := &model.AskInput{Type: typ, Source: source, Title: title.Text, Body: bodyText.Text}

	switch {
	case typ == "approval":
		a, err := normalizeAction(body["action"])
		if err != nil {
			return nil, err
		}
		in.Action = a.display
		flags.add("", a.flags)
		in.PayloadHash = ids.PayloadHash(a.raw)
		if present(body, "payload_hash") {
			if got, ok := body["payload_hash"].(string); !ok || got != in.PayloadHash {
				return nil, herr.New(400, "payload_hash_mismatch", fmt.Sprintf("payload_hash does not match action (expected %s)", in.PayloadHash))
			}
		}
		risk = ids.MaxRisk(risk, classify.Classify(a.raw))
	case present(body, "action"):
		return nil, bad(fmt.Sprintf("action is only valid for approval (got type=%s)", typ))
	}
	in.Risk = risk

	switch typ {
	case "approval":
		raw := body["options"]
		if raw == nil {
			raw = defaultApprovalOptions()
		}
		if in.Options, err = normalizeOptions(raw, typ, risk); err != nil {
			return nil, err
		}
		hasAllow, hasDeny := false, false
		for _, o := range in.Options {
			hasAllow = hasAllow || o.Effect == "allow"
			hasDeny = hasDeny || o.Effect == "deny"
		}
		if !hasAllow || !hasDeny {
			return nil, bad("approval needs at least one allow and one deny option")
		}
	case "choice":
		arr, ok := body["options"].([]any)
		if !ok || len(arr) < 2 {
			return nil, bad("choice needs 2..10 options")
		}
		if in.Options, err = normalizeOptions(body["options"], typ, risk); err != nil {
			return nil, err
		}
		multi := body["multi"] == true
		in.Spec = &model.Spec{Multi: &multi}
		if multi {
			lo, err := intDefault(body["min"], "min", 0, len(in.Options), 1)
			if err != nil {
				return nil, err
			}
			hi, err := intDefault(body["max"], "max", 1, len(in.Options), len(in.Options))
			if err != nil {
				return nil, err
			}
			if lo > hi {
				return nil, bad("min must be <= max")
			}
			in.Spec.Min, in.Spec.Max = &lo, &hi
		}
	case "text":
		ts, err := normalizeTextSpec(body["text"])
		if err != nil {
			return nil, err
		}
		in.Spec = &model.Spec{Text: ts}
	default: // notify: optionally an "ack" button
		if present(body, "options") {
			if in.Options, err = normalizeOptions(body["options"], typ, risk); err != nil {
				return nil, err
			}
		}
		if body["require_ack"] == true && in.Options == nil {
			in.Options = []model.Option{{ID: "ack", Label: "知道了", Style: "primary", Auth: "none"}}
		}
	}

	ttl, err := intDefault(body["ttl_sec"], "ttl_sec", 10, cfg.MaxTTLSec, min(cfg.DefaultTTLSec, cfg.MaxTTLSec))
	if err != nil {
		return nil, err
	}
	maxTotal, err := intDefault(body["max_total_sec"], "max_total_sec", 10, cfg.MaxTTLSec+3600, ttl+30)
	if err != nil {
		return nil, err
	}

	if present(body, "meta") {
		m, ok := isObj(body["meta"])
		if !ok {
			return nil, bad("meta must be an object")
		}
		if cps(ids.JSONStringify(m)) > Limits.Meta {
			return nil, bad(fmt.Sprintf("meta is larger than %d bytes", Limits.Meta))
		}
		in.Meta = m
	}

	in.Mode = "wait"
	if body["mode"] != nil {
		if !oneOf([]string{"wait", "async"}, body["mode"]) {
			return nil, bad("mode must be wait|async")
		}
		in.Mode = body["mode"].(string)
	}

	if in.Replaces, err = plain(body["replaces"], "replaces", 64, false); err != nil {
		return nil, err
	}
	if in.Replaces != "" && !askIDShape.MatchString(in.Replaces) {
		return nil, bad("replaces must be an ask id")
	}

	in.AllowComment = body["allow_comment"] == true || typ == "approval"
	if in.Thread, err = plain(body["thread"], "thread", Limits.Thread, false); err != nil {
		return nil, err
	}
	if in.IdemKey, err = plain(body["idempotency_key"], "idempotency_key", Limits.Idem, false); err != nil {
		return nil, err
	}
	if in.Corr, err = plain(body["corr"], "corr", Limits.Corr, false); err != nil {
		return nil, err
	}
	if in.Challenge, err = plain(body["challenge"], "challenge", Limits.Challenge, false); err != nil {
		return nil, err
	}
	in.Flags = flags.list
	if in.Flags == nil {
		in.Flags = []string{}
	}
	in.RequireDelivery = body["require_delivery"] == true
	in.TTLSec = ttl
	in.MaxTotalSec = max(maxTotal, ttl)
	if v, ok, err := intField(body["push_after_sec"], "push_after_sec", 0, 600); err != nil {
		return nil, err
	} else if ok {
		in.PushAfterSec = &v
	}
	return in, nil
}

var askIDShape = regexp.MustCompile(`^ask_[0-9A-Z]{26}$`)

// ───────────────────────── answers ─────────────────────────

func findOption(options []model.Option, pred func(model.Option) bool) *model.Option {
	for i := range options {
		if pred(options[i]) {
			return &options[i]
		}
	}
	return nil
}

// Answer validates a human's answer against the ask it belongs to and returns the stored answer shape (without the
// fields the store adds: by, via, at, human, late, device_id, idem). Errors are 400s: the phone shows the message and
// lets the user retry.
func Answer(ask *model.Ask, body map[string]any) (*model.Answer, error) {
	if body == nil {
		return nil, bad("JSON object body required")
	}
	action, _ := body["action"].(string)
	if !oneOf([]string{"accept", "decline", "defer"}, body["action"]) {
		return nil, bad("action must be accept|decline|defer")
	}
	var comment *string
	if body["comment"] != nil {
		c, err := plain(body["comment"], "comment", 10_000, false)
		if err != nil {
			return nil, err
		}
		if t := text.SafeText(c, Limits.Comment).Text; t != "" {
			comment = &t
		}
	}
	if comment != nil && !ask.AllowComment && ask.Type != "approval" {
		return nil, bad("this question does not take a comment")
	}
	base := &model.Answer{Action: action, Comment: comment, OptionIDs: []string{}}

	if action == "defer" {
		return base, nil
	}
	options := ask.Options

	if action == "decline" {
		if ask.Type != "approval" {
			return nil, bad("only approvals can be declined; use defer to postpone")
		}
		if present(body, "reason") && !oneOf([]string{"scope", "args", "env"}, body["reason"]) {
			return nil, bad("reason must be scope|args|env")
		}
		wanted, _ := body["option_id"].(string)
		deny := findOption(options, func(o model.Option) bool { return wanted != "" && o.ID == wanted && o.Effect == "deny" })
		if deny == nil {
			deny = findOption(options, func(o model.Option) bool { return o.Effect == "deny" })
		}
		if deny != nil {
			base.OptionIDs = []string{deny.ID}
		}
		if r, ok := body["reason"].(string); ok {
			base.Reason = &r
		}
		base.Stop = body["stop"] == true || (deny != nil && deny.Stop)
		return base, nil
	}

	// accept
	switch ask.Type {
	case "approval":
		id := body["option_id"]
		if id == nil {
			if arr, ok := body["option_ids"].([]any); ok && len(arr) > 0 {
				id = arr[0]
			}
		}
		want, _ := id.(string)
		opt := findOption(options, func(o model.Option) bool { return want != "" && o.ID == want && o.Effect == "allow" })
		if opt == nil {
			return nil, bad("accept needs option_id of an option with effect=allow")
		}
		base.OptionIDs = []string{opt.ID}
	case "choice":
		var raw []any
		if arr, ok := body["option_ids"].([]any); ok {
			raw = arr
		} else if truthy(body["option_id"]) {
			raw = []any{body["option_id"]}
		}
		seen := map[string]bool{}
		for _, e := range raw {
			seen[fmt.Sprintf("%T|%v", e, e)] = true
		}
		if len(seen) != len(raw) {
			return nil, bad("option_ids has duplicates")
		}
		chosen := make([]string, 0, len(raw))
		for _, e := range raw {
			s, _ := e.(string)
			if findOption(options, func(o model.Option) bool { return s != "" && o.ID == s }) == nil {
				return nil, bad(fmt.Sprintf(`unknown option "%s"`, jsString(e)))
			}
			chosen = append(chosen, s)
		}
		multi := ask.Spec != nil && ask.Spec.Multi != nil && *ask.Spec.Multi
		if !multi && len(chosen) != 1 {
			return nil, bad("choose exactly one option")
		}
		if multi {
			lo, hi := ask.Spec.Min, ask.Spec.Max
			if (lo != nil && len(chosen) < *lo) || (hi != nil && len(chosen) > *hi) {
				return nil, bad(fmt.Sprintf("choose between %s and %s options", intPtrString(lo), intPtrString(hi)))
			}
		}
		base.OptionIDs = chosen
	case "text":
		spec := model.TextSpec{MaxLen: 200}
		if ask.Spec != nil && ask.Spec.Text != nil {
			spec = *ask.Spec.Text
		}
		raw, ok := body["text"].(string)
		if !ok {
			return nil, bad("text is required")
		}
		t := norm.NFC.String(raw)
		n := cps(t)
		if n < spec.MinLen {
			return nil, bad(fmt.Sprintf("text is shorter than %d", spec.MinLen))
		}
		if n > spec.MaxLen {
			return nil, bad(fmt.Sprintf("text is longer than %d", spec.MaxLen))
		}
		if spec.Pattern != "" && !PatternMatch(spec.Pattern, t) {
			return nil, bad("text does not match the required format")
		}
		base.Text = &t
	default: // notify: ack
		if len(options) > 0 {
			base.OptionIDs = []string{options[0].ID}
		}
	}
	return base, nil
}

func intPtrString(p *int) string {
	if p == nil {
		return "undefined"
	}
	return strconv.Itoa(*p)
}

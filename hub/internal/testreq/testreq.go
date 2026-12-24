// Package testreq holds the sample asks for the app's "send a test request" (POST /v1/test-request). They go through the same
// validation, storage and push path as a real agent's ask, so what a person tries (notification buttons, Watch, AirPods read-out,
// the in-app list) is the real thing. Nothing is ever run: an approval here only records the answer.
package testreq

import "strings"

// Types are the test request types.
var Types = []string{"approval", "choice", "text"}

type sample struct {
	title, body, detail string
	options             []string
}

var texts = map[string]map[string]sample{
	"en": {
		"approval": {title: "Test request from Unstick", body: "This is a sample request. Approve or deny it; nothing will run.", detail: "Sample request sent from the Unstick app. Nothing will run."},
		"choice":   {title: "Test question: which one would you pick?", body: "This is a sample question. Pick any option; nothing will happen.", options: []string{"Option A", "Option B", "Option C"}},
		"text":     {title: "Test question: type a short reply", body: "This is a sample question. Type anything; nothing will happen."},
	},
	"zh": {
		"approval": {title: "Unstick 测试请求", body: "这是一条示例请求。批准或拒绝都可以，不会执行任何操作。", detail: "由 Unstick App 发出的示例请求，不会执行任何操作。"},
		"choice":   {title: "测试问题：你会选哪一个？", body: "这是一条示例问题。随便选一个，不会发生任何事。", options: []string{"选项 A", "选项 B", "选项 C"}},
		"text":     {title: "测试问题：随便回复几个字", body: "这是一条示例问题。随便输入什么，不会发生任何事。"},
	},
}

// Language maps "en", "en-US", "zh-Hans"… to "en" | "zh"; anything else gives "" so the caller falls back to the hub's language.
func Language(tag string) string {
	base := strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(base, "-_"); i >= 0 {
		base = base[:i]
	}
	if base == "en" || base == "zh" {
		return base
	}
	return ""
}

// Body returns the request body for validate.Ask, or nil for a type that is not a test type.
func Body(typ, lang string) map[string]any {
	ok := false
	for _, t := range Types {
		ok = ok || t == typ
	}
	if !ok {
		return nil
	}
	set := texts[lang]
	if set == nil {
		set = texts["zh"]
	}
	t := set[typ]
	b := map[string]any{"type": typ, "title": t.title, "body": t.body, "source": "api", "risk": "low", "mode": "async", "ttl_sec": float64(600)}
	switch typ {
	case "approval":
		b["action"] = map[string]any{"kind": "other", "detail": t.detail}
	case "choice":
		opts := make([]any, len(t.options))
		for i, label := range t.options {
			opts[i] = map[string]any{"id": "opt" + string(rune('1'+i)), "label": label}
		}
		b["options"] = opts
	default:
		b["text"] = map[string]any{"max_len": float64(80)}
	}
	return b
}

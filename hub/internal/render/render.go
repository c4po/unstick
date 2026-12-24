// Package render builds the text of a notification: the request alert the phone and Watch show, and the quiet line that replaces
// it once the ask is settled. It is a port of server/src/render.mjs and must stay BYTE-identical to it: the iOS app has its own
// port (ios/Shared/NotificationRenderer.swift) and the notification extension builds the same text from the ask it fetched,
// so the hub's `HUB_PUSH_CONTENT=full` push and the phone's own rendering have to agree word for word.
//
// The text is written to be HEARD first and seen second: Siri reads it out on AirPods. What is being asked comes first (a warning
// word first when it is not low risk), who/how risky/the code second, details last and short. No emoji (Siri says "green circle"),
// no full paths (only the last folder), and the command is left out when the title already says it.
package render

import (
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/model"
)

// Strings are the words the hub puts in a notification in one language.
type Strings struct {
	Risk         map[string]string
	Type         map[string]string
	Reminder     string
	PendingTitle string
	PendingBody  string
	HighHint     string
	Colon        string
	// Resolved is keyed by the same names as the Node table: accept, decline, defer, answeredChoice, expired, answered_locally,
	// session_ended, agent_gone, replaced, generic.
	Resolved map[string]string
	InDir    func(dir string) string
	More     func(n int) string
}

var zh = &Strings{
	Risk:         map[string]string{"low": "低风险", "medium": "中风险", "high": "高风险"},
	Type:         map[string]string{"choice": "请选择", "text": "请输入", "notify": "通知", "approval": ""},
	Reminder:     "仍在等待你的决定",
	PendingTitle: "Unstick",
	PendingBody:  "有新的请求，点开查看",
	HighHint:     "批准要在 iPhone 上用 Face ID；这里可直接拒绝",
	Colon:        "：",
	InDir:        func(d string) string { return "在 " + d + " 目录" },
	More:         func(n int) string { return "…还有 " + strconv.Itoa(n) + " 项" },
	Resolved: map[string]string{
		"accept":           "已批准 ✓",
		"decline":          "已拒绝 ✗",
		"defer":            "已稍后处理",
		"answeredChoice":   "已回答 ✓",
		"expired":          "已过期，agent 已回到本地提示",
		"answered_locally": "已在电脑上处理",
		"session_ended":    "会话已结束",
		"agent_gone":       "agent 已断开",
		"replaced":         "已被新请求替换",
		"generic":          "已撤回",
	},
}

var en = &Strings{
	Risk:         map[string]string{"low": "Low risk", "medium": "Medium risk", "high": "High risk"},
	Type:         map[string]string{"choice": "Choose", "text": "Reply", "notify": "Notice", "approval": ""},
	Reminder:     "Still waiting for you",
	PendingTitle: "Unstick",
	PendingBody:  "New request — open to view",
	HighHint:     "Approve on the iPhone with Face ID; you can deny here",
	Colon:        ": ",
	InDir:        func(d string) string { return "in " + d },
	More:         func(n int) string { return "…and " + strconv.Itoa(n) + " more" },
	Resolved: map[string]string{
		"accept":           "Approved ✓",
		"decline":          "Denied ✗",
		"defer":            "Postponed",
		"answeredChoice":   "Answered ✓",
		"expired":          "Expired — the agent fell back to its local prompt",
		"answered_locally": "Handled on the computer",
		"session_ended":    "Session ended",
		"agent_gone":       "Agent disconnected",
		"replaced":         "Replaced by a newer request",
		"generic":          "Withdrawn",
	},
}

// StringsFor returns the words of a language: "en" is English, anything else is Chinese (the hub's own default).
func StringsFor(lang string) *Strings {
	if lang == "en" {
		return en
	}
	return zh
}

// AlertText is the text of a request notification.
type AlertText struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Body     string `json:"body"`
}

// ResolvedText is the text of the quiet replacement of a notification that no longer needs attention.
type ResolvedText struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// isSpace is JavaScript's \s (and the set String.prototype.trim removes): not unicode.IsSpace, which has U+0085 and lacks U+FEFF.
func isSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// clip shortens s to n UTF-16 code units, the last of them an ellipsis (the Node hub measures in UTF-16 units, like the Swift port).
// A surrogate pair is never cut in half: Node would leave a lone surrogate, which has no UTF-8 form.
func clip(s string, n int) string {
	if s == "" {
		return ""
	}
	units := 0
	for _, r := range s {
		units += utf16.RuneLen(r)
		if units > n {
			break
		}
	}
	if units <= n {
		return s
	}
	keep, used := 0, 0
	for i, r := range s {
		w := utf16.RuneLen(r)
		if used+w > n-1 {
			keep = i
			break
		}
		used += w
	}
	return s[:keep] + "…"
}

// one collapses every run of whitespace to a single space, trims, and clips to n UTF-16 units (the Node `one`).
func one(s string, n int) string {
	return clip(strings.Join(strings.FieldsFunc(s, isSpace), " "), n)
}

// lastDir is the last folder of a path, with / or \ as separators.
func lastDir(p string) string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

func keyName(v *core.DeviceView) string {
	if v.Origin.KeyName != nil {
		return *v.Origin.KeyName
	}
	return "agent"
}

// Alert is the text of a request notification (renderAlert in the Node hub): what `HUB_PUSH_CONTENT=full` puts in the push and
// what the app's notification extension builds after fetching the ask. reminder is the louder second push.
func Alert(v *core.DeviceView, lang string, reminder bool) AlertText {
	t := StringsFor(lang)
	who := keyName(v)
	shownTitle := one(v.Title, 60)
	title := shownTitle
	if v.Type == "approval" && v.Risk != "low" {
		title = t.Risk[v.Risk] + t.Colon + title
	}
	if reminder {
		title = t.Reminder + t.Colon + title
	}
	var kind string
	if v.Type == "approval" {
		kind = t.Risk[v.Risk]
	} else {
		kind = t.Type[v.Type]
	}
	var lines []string
	switch {
	case v.Type == "approval":
		a := model.Action{}
		if v.Action != nil {
			a = *v.Action
		}
		raw := firstNonEmpty(a.Command, a.Detail, a.Tool)
		what := one(raw, 140)
		if what != "" && !strings.Contains(shownTitle, one(raw, 100000)) {
			lines = append(lines, what)
		}
		if dir := lastDir(a.Cwd); dir != "" {
			lines = append(lines, t.InDir(one(dir, 40)))
		}
		if v.Risk == "high" {
			lines = append(lines, t.HighHint)
		}
	case v.Type == "choice":
		labels := make([]string, 0, len(v.Options))
		for _, o := range v.Options {
			labels = append(labels, o.Label)
		}
		if v.Body != nil && *v.Body != "" {
			lines = append(lines, one(*v.Body, 120))
		}
		shown := labels
		if len(shown) > 4 {
			shown = shown[:4]
		}
		line := strings.Join(shown, " / ")
		if len(labels) > 4 {
			line += " " + t.More(len(labels)-4)
		}
		lines = append(lines, line)
	case v.Body != nil && *v.Body != "":
		lines = append(lines, one(*v.Body, 160))
	}
	kept := lines[:0]
	for _, l := range lines {
		if l != "" {
			kept = append(kept, l)
		}
	}
	return AlertText{Title: title, Subtitle: who + " · " + kind + "  #" + v.BindingCode, Body: strings.Join(kept, "\n")}
}

// Resolved is the quiet replacement for a notification that no longer needs attention (renderResolved in the Node hub).
func Resolved(v *core.DeviceView, lang string) ResolvedText {
	t := StringsFor(lang).Resolved
	lookup := func(k string) string {
		if s, ok := t[k]; ok {
			return s
		}
		return t["generic"]
	}
	var line string
	switch v.Status {
	case "answered":
		act := ""
		if v.Answer != nil {
			act = v.Answer.Action
		}
		if v.Type == "approval" || act == "defer" {
			line = lookup(act)
		} else {
			line = t["answeredChoice"]
		}
	case "expired":
		line = t["expired"]
	case "superseded":
		line = t["replaced"]
	default:
		reason := ""
		if v.StatusReason != nil {
			reason = *v.StatusReason
		}
		line = lookup(reason)
	}
	return ResolvedText{Title: line, Body: keyName(v) + " · " + one(v.Title, 100)}
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

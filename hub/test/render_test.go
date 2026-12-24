package test

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/render"
)

// The notification text, ported from server/test/render.test.mjs. The Go renderer must say EXACTLY what the Node hub (and the
// iOS app's Swift port) say, so it is also checked against the golden file the iOS tests use and against a second golden file
// made by the Node renderer for the cases that one does not cover.

// Both paths are relative to this file: go test runs a package in its own directory.
const (
	iosGolden  = "../../ios/Tests/Fixtures/render-golden.json"
	edgeGolden = "../internal/render/testdata/render_edge_golden.json"
)

func readGolden(t *testing.T, path string, into any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("golden file %s is missing (%v): the Go renderer cannot be checked against the Node one without it", path, err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("golden file %s: %v", path, err)
	}
}

func TestRendererMatchesTheIOSGolden(t *testing.T) {
	var cases []struct {
		Name     string           `json:"name"`
		Lang     string           `json:"lang"`
		Reminder bool             `json:"reminder"`
		Ask      core.DeviceView  `json:"ask"`
		Expected render.AlertText `json:"expected"`
	}
	readGolden(t, iosGolden, &cases)
	must(t, len(cases) > 20, "the golden file looks empty (%d cases)", len(cases))
	for _, c := range cases {
		got := render.Alert(&c.Ask, c.Lang, c.Reminder)
		if got != c.Expected {
			t.Errorf("%s:\n got  %q\n want %q", c.Name, got, c.Expected)
		}
	}
}

func TestRendererMatchesTheNodeEdgeCases(t *testing.T) {
	var g struct {
		Alerts []struct {
			Name     string           `json:"name"`
			Lang     string           `json:"lang"`
			Reminder bool             `json:"reminder"`
			Ask      core.DeviceView  `json:"ask"`
			Expected render.AlertText `json:"expected"`
		} `json:"alerts"`
		Resolved []struct {
			Name     string              `json:"name"`
			Lang     string              `json:"lang"`
			Ask      core.DeviceView     `json:"ask"`
			Expected render.ResolvedText `json:"expected"`
		} `json:"resolved"`
	}
	readGolden(t, edgeGolden, &g)
	must(t, len(g.Alerts) > 20 && len(g.Resolved) > 20, "the golden file looks empty (%d, %d)", len(g.Alerts), len(g.Resolved))
	for _, c := range g.Alerts {
		got := render.Alert(&c.Ask, c.Lang, c.Reminder)
		if got != c.Expected {
			t.Errorf("alert %s (%s):\n got  %q\n want %q", c.Name, c.Lang, got, c.Expected)
		}
	}
	for _, c := range g.Resolved {
		got := render.Resolved(&c.Ask, c.Lang)
		if got != c.Expected {
			t.Errorf("resolved %s (%s):\n got  %q\n want %q", c.Name, c.Lang, got, c.Expected)
		}
	}
}

// renderApproval is the approval the Node tests start from.
func renderApproval(patch func(v *core.DeviceView)) *core.DeviceView {
	key := "default"
	v := &core.DeviceView{
		Type: "approval", Risk: "low", Title: "Bash: npm test", BindingCode: "KB", Origin: core.Origin{KeyName: &key},
	}
	v.Action = &model.Action{Kind: "bash", Command: "npm test", Cwd: "/home/dev/workspaces/project/ios"}
	if patch != nil {
		patch(v)
	}
	return v
}

func spoken(a render.AlertText) string {
	return strings.Join([]string{a.Title, a.Subtitle, a.Body}, "\n")
}

// emoji is the subset of Extended_Pictographic that matters here (the Node test used \p{Extended_Pictographic}).
var emoji = regexp.MustCompile(`[\x{1F300}-\x{1FAFF}\x{2600}-\x{27BF}\x{2B00}-\x{2BFF}\x{1F000}-\x{1F2FF}]`)

func TestNotificationTextIsHeardFirstSeenSecond(t *testing.T) {
	t.Run("the question comes first; who, how risky and the code come second", func(t *testing.T) {
		a := render.Alert(renderApproval(nil), "zh", false)
		eq(t, a.Title, "Bash: npm test", "title")
		eq(t, a.Subtitle, "default · 低风险  #KB", "subtitle")
	})

	t.Run("nothing is read twice: the command is dropped when the title already says it, kept when it does not", func(t *testing.T) {
		eq(t, render.Alert(renderApproval(nil), "zh", false).Body, "在 ios 目录", "command in the title")
		other := render.Alert(renderApproval(func(v *core.DeviceView) {
			v.Title = "Run the tests"
			v.Action = &model.Action{Kind: "bash", Command: "npm test --coverage"}
		}), "zh", false)
		eq(t, other.Body, "npm test --coverage", "command not in the title")
		long := strings.Repeat("a", 80)
		clipped := render.Alert(renderApproval(func(v *core.DeviceView) {
			v.Title = "Bash: " + long
			v.Action = &model.Action{Kind: "bash", Command: long}
		}), "zh", false)
		eq(t, clipped.Body, long, "a clipped title must not hide the end of the command")
	})

	t.Run("no emoji anywhere (Siri says their names) and no full path (only the last folder)", func(t *testing.T) {
		for _, risk := range []string{"low", "medium", "high"} {
			for _, lang := range []string{"zh", "en"} {
				a := render.Alert(renderApproval(func(v *core.DeviceView) { v.Risk = risk }), lang, false)
				must(t, !emoji.MatchString(spoken(a)), "%s/%s: %s", risk, lang, spoken(a))
				must(t, !strings.Contains(spoken(a), "/home"), "%s", spoken(a))
			}
		}
		withCwd := func(cmd, cwd string) func(v *core.DeviceView) {
			return func(v *core.DeviceView) { v.Action = &model.Action{Kind: "bash", Command: cmd, Cwd: cwd} }
		}
		eq(t, render.Alert(renderApproval(withCwd("ls", "/srv/app/")), "zh", false).Body, "ls\n在 app 目录", "trailing slash")
		eq(t, render.Alert(renderApproval(withCwd("ls", "/")), "zh", false).Body, "ls", "the root has no folder name")
		eq(t, render.Alert(renderApproval(withCwd("ls", `C:\work\proj`)), "en", false).Body, "ls\nin proj", "windows path")
	})

	t.Run("anything above low risk starts with the warning word, and a reminder says so before the title", func(t *testing.T) {
		mustMatch(t, `^中风险：`, render.Alert(renderApproval(func(v *core.DeviceView) { v.Risk = "medium" }), "zh", false).Title)
		mustMatch(t, `^High risk: `, render.Alert(renderApproval(func(v *core.DeviceView) { v.Risk = "high" }), "en", false).Title)
		mustMatch(t, `^仍在等待你的决定：Bash`, render.Alert(renderApproval(nil), "zh", true).Title)
	})

	t.Run("the body stays short", func(t *testing.T) {
		a := render.Alert(renderApproval(func(v *core.DeviceView) {
			v.Title = "x"
			v.Action = &model.Action{Kind: "bash", Command: strings.Repeat("y", 500), Cwd: "/a/b"}
		}), "zh", false)
		must(t, len(utf16.Encode([]rune(a.Body))) < 140+60, "%d: %s", len(a.Body), a.Body)
	})
}

func TestNotificationTextClipsLikeTheOtherPorts(t *testing.T) {
	titled := func(title string) render.AlertText {
		return render.Alert(renderApproval(func(v *core.DeviceView) { v.Title = title; v.Action = nil }), "en", false)
	}
	units := func(s string) int { return len(utf16.Encode([]rune(s))) }

	t.Run("a surrogate pair is never cut in half: the Node hub would leave half of it, which no UTF-8 string can hold", func(t *testing.T) {
		got := titled(strings.Repeat("a", 58) + "😀y").Title // 61 units: the 59-unit cut falls inside the emoji
		eq(t, got, strings.Repeat("a", 58)+"…", "cut before the pair")
		got = titled(strings.Repeat("a", 57) + "😀😀").Title // the cut falls between the two emoji
		eq(t, got, strings.Repeat("a", 57)+"😀…", "cut after a whole pair")
		must(t, !strings.ContainsRune(got, '\uFFFD'), "no replacement character: %q", got)
		for n := 50; n < 70; n++ {
			title := titled(strings.Repeat("a", n-1) + "😀😀😀").Title
			must(t, units(title) <= 60, "%d: %d units: %q", n, units(title), title)
			must(t, !strings.ContainsRune(title, '\uFFFD'), "%d: %q", n, title)
		}
	})

	t.Run("lengths are UTF-16 units, as in Node: 29 emoji fit in a title, 31 do not", func(t *testing.T) {
		eq(t, titled(strings.Repeat("😀", 30)).Title, strings.Repeat("😀", 30), "30 emoji are exactly 60 units")
		eq(t, titled(strings.Repeat("😀", 31)).Title, strings.Repeat("😀", 29)+"…", "31 emoji")
		eq(t, titled(strings.Repeat("删", 60)).Title, strings.Repeat("删", 60), "60 CJK characters")
		eq(t, titled(strings.Repeat("删", 61)).Title, strings.Repeat("删", 59)+"…", "61 CJK characters")
	})

	t.Run("whitespace is JavaScript's: no-break and ideographic spaces collapse, NEL and zero-width space do not", func(t *testing.T) {
		eq(t, titled("a\u00a0\u3000 \ufeffb").Title, "a b", "collapsed")
		eq(t, titled("a\u0085b").Title, "a\u0085b", "NEL stays")
		eq(t, titled("a\u200bb").Title, "a\u200bb", "zero-width space stays")
	})
}

func TestResolvedTextIsTheOutcomeOnly(t *testing.T) {
	v := renderApproval(func(v *core.DeviceView) { v.Status = "answered"; v.Answer = &model.Answer{Action: "accept"} })
	eq(t, render.Resolved(v, "zh"), render.ResolvedText{Title: "已批准 ✓", Body: "default · Bash: npm test"}, "approved")
	v.Answer.Action = "decline"
	eq(t, render.Resolved(v, "en").Title, "Denied ✗", "denied")
	// the body names only the key and the title the human already saw: no command, no path
	must(t, !strings.Contains(render.Resolved(v, "en").Body, "npm test --"), "body: %s", render.Resolved(v, "en").Body)
}

func TestRendererLanguages(t *testing.T) {
	zh, en := render.StringsFor("zh"), render.StringsFor("en")
	eq(t, render.StringsFor("fr"), zh, "an unknown language is Chinese")
	eq(t, render.StringsFor(""), zh, "no language is Chinese")
	eq(t, en.PendingTitle, "Unstick", "title")
	eq(t, en.PendingBody, "New request — open to view", "english pending line")
	eq(t, zh.PendingBody, "有新的请求，点开查看", "chinese pending line")
	eq(t, zh.Reminder, "仍在等待你的决定", "chinese reminder")
	eq(t, en.More(3), "…and 3 more", "english more")
	eq(t, zh.More(3), "…还有 3 项", "chinese more")
}

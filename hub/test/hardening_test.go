package test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/c4po/unstick/hub/internal/classify"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/model"
	. "github.com/c4po/unstick/hub/internal/testhub"
	"github.com/c4po/unstick/hub/internal/text"
	"github.com/c4po/unstick/hub/internal/validate"
)

// Regression tests for the findings of the independent M1 review, ported from server/test/hardening.test.mjs.
// The pure-function parts (sanitiser, classifier, patterns) are also covered next to the code in internal/{text,classify,validate};
// they are repeated here so this file mirrors the Node file one to one.

func fillStr(unit string, n int) string { return strings.Repeat(unit, n/len(unit)+1)[:n] }

// The Node hub had ONE event loop shared by every tenant, so text handling had to be linear in the size of the input. Go has no such
// loop, but a goroutine burning seconds of CPU on one tenant's text is still a denial of service, and RE2 is linear only as long as
// nobody adds a pattern that is not. The ceiling is ~20x the measured worst case (scaled for -race, see race_on_test.go), so it stays green on slow CI.
func TestTextHandlingIsLinear(t *testing.T) {
	hostile := []struct{ name, text string }{
		{"password. repeated", fillStr("password.", 60_000)},
		{"a. repeated", fillStr("a.", 60_000)},
		{"aws repeated", fillStr("aws ", 60_000)},
		{"curl repeated", fillStr("curl ", 60_000)},
		{"git push repeated", fillStr("git push ", 60_000)},
		{"gcloud repeated", fillStr("gcloud ", 60_000)},
		{"rm -rrrr…", "rm -" + strings.Repeat("r", 60_000)},
		{"git clean -…", fillStr("git clean -", 60_000)},
		{"://a: repeated", fillStr("://a:", 60_000)},
		{"BEGIN repeated", fillStr("-----BEGIN A ", 60_000)},
		{"mysql repeated", fillStr("mysql -a ", 60_000)},
		{"secret: + spaces", "secret:" + strings.Repeat(" ", 60_000)},
		{`token=" repeated`, fillStr(`token="a`, 60_000)},
		{"-u repeated", fillStr(" -u a", 60_000)},
	}
	for _, c := range hostile {
		t.Run("redact + classify + safeText: "+c.name, func(t *testing.T) {
			start := time.Now()
			text.Redact(c.text)
			classify.Classify(model.RawAction{Kind: "bash", Command: c.text})
			text.SafeText(c.text, 8000)
			if d := time.Since(start); d > 2*time.Second*slowdown {
				t.Fatalf("%s: %v", c.name, d)
			}
		})
	}

	t.Run("through the real HTTP API: a hostile 7 KB command does not stall other tenants", func(t *testing.T) {
		h := Start(t)
		attacker, victim := h.Signup(), h.Signup()
		start := time.Now()
		r := attacker.Ask(M{"title": "x", "action": M{"kind": "bash", "command": strings.Repeat("password.", 800)}})
		ok := victim.Ask(M{"title": "ok", "action": M{"kind": "bash", "command": "echo ok"}})
		eq(t, r.Status, 201, "attacker")
		eq(t, ok.Status, 201, "victim")
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("both requests took %v", d)
		}
	})

	t.Run("the input is capped before redaction, and the cut is reported", func(t *testing.T) {
		r := text.SafeText(strings.Repeat("x", 1_000_000), 100)
		must(t, len([]rune(r.Text)) <= 102, "text is %d characters", len([]rune(r.Text)))
		must(t, r.Truncated > 900_000, "truncated %d", r.Truncated)
		must(t, contains(r.Flags, "truncated"), "flags %v", r.Flags)
	})
}

func TestSanitiserGapsFromTheReview(t *testing.T) {
	t.Run("a secret split by an invisible character is still redacted (strip happens BEFORE redact)", func(t *testing.T) {
		const zw = "\u200B"
		eq(t, text.SafeText("ghp_"+strings.Repeat("A", 12)+zw+strings.Repeat("A", 30), 200).Text, "gh_[redacted]", "github token")
		eq(t, text.SafeText("PASS"+zw+"WORD=hunter22", 200).Text, "PASSWORD=[redacted]", "password")
		mustMatch(t, `redacted private key`, text.SafeText("-----BEG"+zw+"IN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----", 200).Text)
	})

	t.Run("more invisible characters are stripped (and flagged); emoji keep their presentation selector", func(t *testing.T) {
		for _, ch := range []string{"\u00AD", "\u034F", "\u115F", "\u3164", "\uFFA0", "\u2800", "\uFE01", "\U000E0041", "\U000E0100"} {
			c := text.Clean("a"+ch+"b", 50)
			eq(t, c.Text, "ab", fmt.Sprintf("U+%X", []rune(ch)[0]))
			eq(t, c.Hidden, len(utf16.Encode([]rune(ch))), fmt.Sprintf("U+%X hidden count (UTF-16 units, as in the Node hub)", []rune(ch)[0]))
		}
		must(t, contains(text.SafeText("ok\U000E0041\U000E0042", 50).Flags, "hidden_characters_removed"), "tag characters are not flagged")
		eq(t, text.Clean("❤\uFE0F ok", 50).Text, "❤\uFE0F ok", "emoji presentation selector")
	})

	t.Run("command-line credentials and more token shapes are redacted", func(t *testing.T) {
		for _, c := range [][2]string{
			{"curl -u admin:hunter2 https://x", "hunter2"},
			{"curl --user admin:hunter2 https://x", "hunter2"},
			{"mysql -uroot -phunter2 db", "hunter2"},
			{"mysqldump -h x -phunter2 db", "hunter2"},
			{"sshpass -p hunter2 ssh x", "hunter2"},
			{"stripe " + "sk_live_" + strings.Repeat("a", 24), strings.Repeat("a", 24)},
			{"npm_" + strings.Repeat("a", 36), strings.Repeat("a", 36)},
			{"glpat-" + strings.Repeat("a", 20), strings.Repeat("a", 20)},
			{"postgres://bob:pw123@db/x", "pw123"},
			{"AWS_SECRET_ACCESS_KEY=abcd1234efgh", "abcd1234efgh"},
			{"X-Api-Key: abcdefgh123", "abcdefgh123"},
			{`{"api_key": "abcdefgh"}`, "abcdefgh"},
		} {
			if strings.Contains(text.SafeText(c[0], 500).Text, c[1]) {
				t.Errorf("leaked from: %s", c[0])
			}
		}
		// ...without eating ordinary text
		eq(t, text.SafeText("curl -s https://example.com/a?b=c", 100).Text, "curl -s https://example.com/a?b=c", "ordinary curl")
		eq(t, text.SafeText("mysql -u root -p", 100).Text, "mysql -u root -p", "ordinary mysql")
	})

	t.Run("classifier still sees dangerous commands (bounded patterns did not weaken it)", func(t *testing.T) {
		for _, c := range []string{"rm -rf /tmp/x", "rm -fr build", "rm --recursive x", "git push origin main --force", "git clean -fdx", "gcloud compute instances delete a", "aws ec2 terminate-instances --x"} {
			eq(t, classify.Classify(model.RawAction{Kind: "bash", Command: c}), "high", c)
		}
		eq(t, classify.Classify(model.RawAction{Kind: "bash", Command: "curl -X POST https://x"}), "medium", "curl -X POST")
		eq(t, classify.Classify(model.RawAction{Kind: "bash", Command: "ls -la"}), "low", "ls -la")
	})
}

func TestCallerSuppliedRegularExpressions(t *testing.T) {
	t.Run("patternMatch cuts off catastrophic backtracking instead of blocking", func(t *testing.T) {
		start := time.Now()
		// Node needed a timeout here and returned null; RE2 simply has no catastrophic case, and an unmatched input is "no match".
		eq(t, validate.PatternMatch("^(a|aa)+$", strings.Repeat("a", 60)+"!"), false, "(a|aa)+ against aaaa…!")
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Fatalf("%v", d)
		}
		eq(t, validate.PatternMatch(`^[A-Z]+-\d+$`, "ENG-1234"), true, "match")
		eq(t, validate.PatternMatch(`^[A-Z]+-\d+$`, "nope"), false, "no match")
		eq(t, validate.PatternMatch("(", "x"), false, "an invalid pattern is simply no match")
	})

	// Node refused all four of these at creation because a backtracking engine could hang on them. The Go hub keeps only the textual
	// guard for NESTED quantifiers ((a+)+): the other three are linear under RE2, so they are accepted — and answered in no time.
	t.Run("a nested quantifier is refused at creation; patterns that only backtrack badly in other engines are harmless here", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		refused := tn.Ask(M{"type": "text", "action": Absent, "text": M{"pattern": "^(a+)+$", "max_len": 100}})
		eq(t, refused.Status, 400, "(a+)+")
		mustMatch(t, `pattern`, refused.Str("error.message"))
		for _, pattern := range []string{`^(a|aa)+$`, `^(\d|\d\d)+$`, `^(a|a)*$`} {
			r := tn.Ask(M{"type": "text", "action": Absent, "title": "pattern " + pattern, "text": M{"pattern": pattern, "max_len": 100}})
			eq(t, r.Status, 201, pattern)
			start := time.Now()
			a := tn.Answer(r.Str("id"), M{"action": "accept", "text": strings.Repeat("a", 60) + "!"})
			eq(t, a.Status, 400, pattern+": answering with a hostile string")
			if d := time.Since(start); d > time.Second {
				t.Fatalf("%s: answering took %v", pattern, d)
			}
		}
		ok := tn.Ask(M{"type": "text", "action": Absent, "text": M{"pattern": `^[A-Z]+-\d+$`, "max_len": 100}})
		eq(t, ok.Status, 201, "a good pattern")
	})

	t.Run("even if a bad pattern got stored, answering it is bounded and counts as \"no match\"", func(t *testing.T) {
		ask := &model.Ask{Type: "text", Spec: &model.Spec{Text: &model.TextSpec{MaxLen: 100, MinLen: 0, Pattern: "^(a|aa)+$"}}}
		start := time.Now()
		_, err := validate.Answer(ask, map[string]any{"action": "accept", "text": strings.Repeat("a", 60) + "!"})
		var he *herr.Error
		must(t, errors.As(err, &he) && he.Status == 400, "got %v, want a 400", err)
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Fatalf("%v", d)
		}
	})

	t.Run("a good pattern still accepts and rejects normally, end to end", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		id := tn.Ask(M{"type": "text", "action": Absent, "text": M{"pattern": `^[A-Z]+-\d+$`, "max_len": 30}}).Str("id")
		eq(t, tn.Answer(id, M{"action": "accept", "text": "nope"}).Status, 400, "wrong format")
		eq(t, tn.Answer(id, M{"action": "accept", "text": "ENG-1234"}).Status, 200, "right format")
	})
}

func TestRestartMustNotMakeLiveAgentsLookDead(t *testing.T) {
	t.Run("an ask whose lease ran out DURING downtime survives the boot sweep and is cancelled one lease later if nobody returns", func(t *testing.T) {
		h1 := Start(t)
		tn := h1.Signup()
		id := tn.Ask(M{"title": "waiting", "action": M{"kind": "bash", "command": "echo w"}, "ttl_sec": 600}).Str("id")
		h1.Shutdown()

		h1.Advance(90 * time.Second) // down for 90 s: longer than the 60 s lease, shorter than the 600 s ttl
		h2 := h1.Restart()
		row := func() (string, string) {
			var st string
			var reason *string
			must(t, h2.Pool.QueryRow(context.Background(), `SELECT status, status_reason FROM asks WHERE id = $1`, id).Scan(&st, &reason) == nil, "row")
			if reason == nil {
				return st, ""
			}
			return st, *reason
		}
		st, _ := row()
		eq(t, st, "pending", "the agent gets a full lease to reconnect")
		// the agent reconnects and holds the ask: it must stay alive well past one lease
		h2.API("GET", "/v1/asks/"+id+"?wait=1&waiter=w1", Req{Agent: &tn.Agent})
		h2.Advance(30 * time.Second)
		h2.Tick()
		st, _ = row()
		eq(t, st, "pending", "30 s after the agent returned")
		// …but if nobody ever comes back, the lease still does its job
		h2.Advance(61 * time.Second)
		h2.Tick()
		st, reason := row()
		eq(t, st+"/"+reason, "cancelled/agent_gone", "after one more lease")
	})
}

func TestNetworkEdge(t *testing.T) {
	t.Run("valid credentials are never refused because of failed attempts from the same address", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_AUTH_FAIL_PER_MIN": "3"}})
		tn, other := h.Signup(), h.Signup()
		for i := 0; i < 6; i++ {
			h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: other.HubID, Key: fmt.Sprintf("ahk_bad%d", i)}})
		}
		eq(t, h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: other.HubID, Key: "ahk_bad-again"}}).Status, 429, "guessing is throttled")
		eq(t, h.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 200, "a real key from the same address is not")
		eq(t, h.API("GET", "/v1/me", Req{Device: tn.Device}).Status, 200, "nor a real device")
	})

	// Node trusted `fly-client-ip` (HUB_TRUST_PROXY=1) or the LAST X-Forwarded-For entry. The Go hub trusts exactly HUB_TRUSTED_PROXY_HOPS
	// proxies: the client is the X-Forwarded-For entry that many places from the right, everything to its left may be forged.
	t.Run("behind a trusted proxy each client gets its own budget; spoofed X-Forwarded-For entries are ignored", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_TRUSTED_PROXY_HOPS": "1", "HUB_AUTH_FAIL_PER_MIN": "3"}})
		tn := h.Signup()
		bad := func(xff string) int {
			return h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: "ahk_bad"}, Headers: map[string]string{"X-Forwarded-For": xff}}).Status
		}
		for i := 0; i < 5; i++ {
			bad("203.0.113.7")
		}
		eq(t, bad("203.0.113.7"), 429, "that client is throttled")
		eq(t, bad("203.0.113.8"), 401, "another client is not")
		// the client prepends whatever it likes, our proxy appends the real address last
		for i := 0; i < 5; i++ {
			bad(fmt.Sprintf("10.0.0.%d, 198.51.100.9", i))
		}
		eq(t, bad("10.9.9.9, 198.51.100.9"), 429, "rotating the spoofed first entry does not help")
	})

	t.Run("with two trusted proxies the client is the second entry from the right", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_TRUSTED_PROXY_HOPS": "2", "HUB_AUTH_FAIL_PER_MIN": "3"}})
		tn := h.Signup()
		bad := func(xff string) int {
			return h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: "ahk_bad"}, Headers: map[string]string{"X-Forwarded-For": xff}}).Status
		}
		for i := 0; i < 5; i++ {
			bad(fmt.Sprintf("1.1.1.%d, 203.0.113.7, 10.0.0.%d", i, i)) // forged left entry, our load balancer's address changes on the right
		}
		eq(t, bad("9.9.9.9, 203.0.113.7, 10.0.0.99"), 429, "that client is throttled")
		eq(t, bad("9.9.9.9, 203.0.113.8, 10.0.0.99"), 401, "another client is not")
	})

	t.Run("without a trusted proxy X-Forwarded-For is ignored altogether", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_AUTH_FAIL_PER_MIN": "3"}})
		tn := h.Signup()
		bad := func(xff string) int {
			return h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: "ahk_bad"}, Headers: map[string]string{"X-Forwarded-For": xff}}).Status
		}
		for i := 0; i < 5; i++ {
			bad(fmt.Sprintf("10.0.0.%d", i))
		}
		eq(t, bad("10.9.9.9"), 429, "a forged address does not buy a fresh budget")
	})

	// Node answered 400 (URL parsing failed). Here the target is simply a path no route matches: 404, with no internal error logged.
	t.Run("a malformed request target is a 4xx, not a 500 with an error log", func(t *testing.T) {
		h := Start(t)
		conn, err := net.Dial("tcp", strings.TrimPrefix(h.Base, "http://"))
		must(t, err == nil, "dial: %v", err)
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, err = fmt.Fprint(conn, "GET //[ HTTP/1.1\r\nHost: hub.test\r\nConnection: close\r\n\r\n")
		must(t, err == nil, "write: %v", err)
		line, err := bufio.NewReader(conn).ReadString('\n')
		must(t, err == nil, "read: %v", err)
		f := strings.Fields(line)
		must(t, len(f) >= 2 && (f[1] == "400" || f[1] == "404"), "status line %q", line)
		must(t, !strings.Contains(h.Logs(), "unhandled error"), "the hub logged an internal error:\n%s", h.Logs())
	})

	// Node also asserted `server.requestTimeout === 30000`. The Go server's timeouts (ReadHeaderTimeout 15 s, ReadTimeout 30 s) are set
	// where the binary builds its http.Server (cmd/unstick-hub/main.go), which the harness does not use: the half of this test that is
	// reachable from here — a long-poll is held for its full time — is kept.
	t.Run("long-polls are held for their full time", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		id := tn.Ask(M{"title": "lp", "action": M{"kind": "bash", "command": "echo lp"}}).Str("id")
		start := time.Now()
		r := tn.Get(id, "?wait=1&waiter=w")
		eq(t, r.Status, 200, "status")
		must(t, time.Since(start) >= 900*time.Millisecond, "the long-poll returned after %v", time.Since(start))
	})
}

// Not ported from hardening.test.mjs: "ntfy topic is a password" (2 tests). The ntfy channel and PUT /v1/channels/ntfy are gone from
// the Go hub, so there is no topic to protect.

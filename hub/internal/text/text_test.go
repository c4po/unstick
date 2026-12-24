package text

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/c4po/unstick/hub/internal/racecheck"
)

func has(flags []string, f string) bool {
	for _, x := range flags {
		if x == f {
			return true
		}
	}
	return false
}

// ───────── ported from sanitize.test.mjs ─────────

func TestRedactsKnownSecretShapes(t *testing.T) {
	cases := []struct{ name, input, secret string }{
		{"AWS key", "aws s3 ls --access AKIAABCDEFGHIJKLMNOP", "AKIAABCDEFGHIJKLMNOP"},
		{"GitHub token", "git clone https://x:ghp_abcdefghijklmnopqrstuvwxyz0123456789@github.com/o/r", "ghp_abcdefghijklmnopqrstuvwxyz0123456789"},
		{"OpenAI-style key", "export KEY=sk-abcdefghijklmnopqrstuvwxyz", "sk-abcdefghijklmnopqrstuvwxyz"},
		{"Slack token", `curl -H "x: xoxb-1234567890-abcdefghij"`, "xoxb-1234567890-abcdefghij"},
		{"bearer header", `curl -H "Authorization: Bearer abcdefghijklmnop1234567890"`, "abcdefghijklmnop1234567890"},
		{"password flag", `mysql --password hunter2hunter2 -e "select 1"`, "hunter2hunter2"},
		{"PASSWORD=", "DB_PASSWORD=correcthorsebattery npm start", "correcthorsebattery"},
		{"api_key json", `{"api_key": "supersecretvalue123"}`, "supersecretvalue123"},
		{"url credentials", "psql postgres://admin:s3cr3tpass@db.internal/app", "s3cr3tpass"},
		{"JWT", "token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop", "eyJhbGciOiJIUzI1NiJ9"},
		{"our own keys", "APPROVAL_HUB_KEY=ahk_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG", "ahk_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"},
		{"private key block", "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg\n-----END PRIVATE KEY-----", "MIIEvQIBADANBg"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := Redact(c.input)
			if strings.Contains(out, c.secret) {
				t.Fatalf("still contains the secret: %s", out)
			}
			if !strings.Contains(out, "redacted") {
				t.Fatalf("no marker: %s", out)
			}
		})
	}
}

func TestLeavesOrdinaryCommandsAlone(t *testing.T) {
	for _, c := range []string{"npm test", "git status --short", "ls -la /tmp", `echo "token count: 5"`, "grep -r password docs/"} {
		if got := Redact(c); got != c {
			t.Errorf("Redact(%q) = %q", c, got)
		}
	}
}

func TestStripsBidiZeroWidthAndControlCharactersAndSaysSo(t *testing.T) {
	r := SafeText("rm\u202E -rf /\u200B tmp\u0007\uFEFF", 200)
	for _, bad := range []string{"\u202E", "\u200B", "\u0007", "\uFEFF"} {
		if strings.Contains(r.Text, bad) {
			t.Errorf("still contains U+%04X", []rune(bad)[0])
		}
	}
	if !has(r.Flags, "hidden_characters_removed") {
		t.Errorf("flags: %v", r.Flags)
	}
}

func TestTruncatesByCodePointsAndReportsHowMuchWasCut(t *testing.T) {
	r := SafeText(strings.Repeat("😀", 50), 10)
	if n := utf8.RuneCountInString(r.Text); n != 11 { // 10 + ellipsis
		t.Errorf("code points = %d", n)
	}
	if r.Truncated != 40 || !has(r.Flags, "truncated") {
		t.Errorf("truncated=%d flags=%v", r.Truncated, r.Flags)
	}
}

func TestFlagsLatinMixedWithLookAlikeScripts(t *testing.T) {
	if !has(SafeText("git \u0440ush origin main", 100).Flags, "mixed_script") { // Cyrillic р
		t.Error("Cyrillic look-alike not flagged")
	}
	if has(SafeText("git push origin main", 100).Flags, "mixed_script") {
		t.Error("plain Latin flagged")
	}
	if has(SafeText("部署到生产环境", 100).Flags, "mixed_script") {
		t.Error("CJK flagged")
	}
}

func TestKeepsNewlinesAndTabsAndNormalisesCRLF(t *testing.T) {
	if got := SafeText("a\r\nb\tc", 100).Text; got != "a\nb\tc" {
		t.Errorf("%q", got)
	}
	if got := SafeText("a\rb", 100).Text; got != "a\nb" {
		t.Errorf("lone CR: %q", got)
	}
}

// ───────── ported from hardening.test.mjs ─────────

func TestInputIsCappedBeforeRedactionAndTheCutIsReported(t *testing.T) {
	r := SafeText(strings.Repeat("x", 1_000_000), 100)
	if utf8.RuneCountInString(r.Text) > 102 {
		t.Errorf("text is %d code points", utf8.RuneCountInString(r.Text))
	}
	if r.Truncated <= 900_000 || !has(r.Flags, "truncated") {
		t.Errorf("truncated=%d flags=%v", r.Truncated, r.Flags)
	}
}

func TestASecretSplitByAnInvisibleCharacterIsStillRedacted(t *testing.T) {
	zw := "\u200B"
	if got := SafeText("ghp_"+strings.Repeat("A", 12)+zw+strings.Repeat("A", 30), 200).Text; got != "gh_[redacted]" {
		t.Errorf("ghp: %q", got)
	}
	if got := SafeText("PASS"+zw+"WORD=hunter22", 200).Text; got != "PASSWORD=[redacted]" {
		t.Errorf("PASSWORD: %q", got)
	}
	if got := SafeText("-----BEG"+zw+"IN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----", 200).Text; !strings.Contains(got, "redacted private key") {
		t.Errorf("private key: %q", got)
	}
}

func TestMoreInvisibleCharactersAreStrippedAndFlagged(t *testing.T) {
	bad := []string{"\u00AD", "\u034F", "\u115F", "\u3164", "\uFFA0", "\u2800", "\uFE01", "\U000E0041", "\U000E0100"}
	for _, ch := range bad {
		c := Clean("a"+ch+"b", 50)
		if c.Text != "ab" {
			t.Errorf("U+%X: %q", []rune(ch)[0], c.Text)
		}
		want := len(utf16Units(ch))
		if c.Hidden != want {
			t.Errorf("U+%X hidden=%d want %d (UTF-16 units, as in the Node hub)", []rune(ch)[0], c.Hidden, want)
		}
	}
	if !has(SafeText("ok\U000E0041\U000E0042", 50).Flags, "hidden_characters_removed") {
		t.Error("tag characters must be flagged")
	}
	if got := Clean("❤\uFE0F ok", 50).Text; got != "❤\uFE0F ok" {
		t.Errorf("the emoji presentation selector must survive: %q", got)
	}
}

func utf16Units(s string) []uint16 {
	var u []uint16
	for _, r := range s {
		if r >= 0x10000 {
			u = append(u, 0, 0)
		} else {
			u = append(u, uint16(r))
		}
	}
	return u
}

func TestCommandLineCredentialsAndMoreTokenShapesAreRedacted(t *testing.T) {
	cases := [][2]string{
		{"curl -u admin:hunter2 https://x", "hunter2"},
		{"curl --user admin:hunter2 https://x", "hunter2"},
		{"mysql -uroot -phunter2 db", "hunter2"},
		{"mysqldump -h x -phunter2 db", "hunter2"},
		{"sshpass -p hunter2 ssh x", "hunter2"},
		{"stripe sk_live_" + strings.Repeat("a", 24), strings.Repeat("a", 24)},
		{"npm_" + strings.Repeat("a", 36), strings.Repeat("a", 36)},
		{"glpat-" + strings.Repeat("a", 20), strings.Repeat("a", 20)},
		{"postgres://bob:pw123@db/x", "pw123"},
		{"AWS_SECRET_ACCESS_KEY=abcd1234efgh", "abcd1234efgh"},
		{"X-Api-Key: abcdefgh123", "abcdefgh123"},
		{`{"api_key": "abcdefgh"}`, "abcdefgh"},
	}
	for _, c := range cases {
		if strings.Contains(SafeText(c[0], 500).Text, c[1]) {
			t.Errorf("leaked from: %s", c[0])
		}
	}
	// ...without eating ordinary text
	if got := SafeText("curl -s https://example.com/a?b=c", 100).Text; got != "curl -s https://example.com/a?b=c" {
		t.Errorf("%q", got)
	}
	if got := SafeText("mysql -u root -p", 100).Text; got != "mysql -u root -p" {
		t.Errorf("%q", got)
	}
}

func fill(unit string, n int) string { return strings.Repeat(unit, n/len(unit)+1)[:n] }

// Text handling must stay linear (one tenant must not be able to stall the hub). The ceiling is generous so slow CI
// stays green and still catches super-linear behaviour.
func TestHostileInputsStayFast(t *testing.T) {
	hostile := map[string]string{
		"password. repeated": fill("password.", 60_000),
		"a. repeated":        fill("a.", 60_000),
		"aws repeated":       fill("aws ", 60_000),
		"BEGIN repeated":     fill("-----BEGIN A ", 60_000),
		"://a: repeated":     fill("://a:", 60_000),
		"mysql repeated":     fill("mysql -a ", 60_000),
		"secret: + spaces":   "secret:" + strings.Repeat(" ", 60_000),
		`token=" repeated`:   fill(`token="a`, 60_000),
		"-u repeated":        fill(" -u a", 60_000),
	}
	for name, text := range hostile {
		start := time.Now()
		Redact(text)
		SafeText(text, 8000)
		if d := time.Since(start); d > racecheck.Ceiling(3*time.Second) {
			t.Errorf("%s: %v", name, d)
		} else {
			t.Logf("%s: %v", name, d)
		}
	}
}

// ───────── details of the port ─────────

func TestSafeTextOfNothingIsNothing(t *testing.T) {
	r := SafeText("", 10)
	if r.Text != "" || r.Flags == nil || len(r.Flags) != 0 || r.Truncated != 0 {
		t.Errorf("%+v", r)
	}
	if got := SafeText("\u200b\u200b", 10); got.Text != "" || !has(got.Flags, "hidden_characters_removed") {
		t.Errorf("only hidden characters: %+v", got)
	}
}

func TestJavaScriptWhitespaceInPatterns(t *testing.T) {
	// JS \s includes NBSP; "Bearer<NBSP>token" was redacted by the Node hub.
	if got := Redact("Bearer\u00a0abcdefghijklmnopqrstuv"); strings.Contains(got, "abcdefghijklmnopqrstuv") {
		t.Errorf("NBSP separated bearer token leaked: %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if s, cut := Truncate("héllo", 5); s != "héllo" || cut != 0 {
		t.Errorf("%q %d", s, cut)
	}
	if s, cut := Truncate("héllo", 2); s != "hé…" || cut != 3 {
		t.Errorf("%q %d", s, cut)
	}
	if s, cut := Truncate("", 0); s != "" || cut != 0 {
		t.Errorf("%q %d", s, cut)
	}
}

// ───────── parity with the Node hub, computed by running sanitize.mjs on the same inputs ─────────

func TestParityWithNode(t *testing.T) {
	for _, c := range parityCases {
		r := SafeText(c.in, c.max)
		if r.Text != c.want {
			t.Errorf("SafeText(%q, %d).Text = %q, want %q", c.in, c.max, r.Text, c.want)
		}
		if !reflect.DeepEqual(r.Flags, c.wantFlags) {
			t.Errorf("SafeText(%q, %d).Flags = %v, want %v", c.in, c.max, r.Flags, c.wantFlags)
		}
		if r.Truncated != c.wantCut {
			t.Errorf("SafeText(%q, %d).Truncated = %d, want %d", c.in, c.max, r.Truncated, c.wantCut)
		}
	}
	for _, c := range redactParity {
		if got := Redact(c[0]); got != c[1] {
			t.Errorf("Redact(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	for _, c := range cleanParity {
		got := Clean(c.in, 50)
		if got.Text != c.want || got.Truncated != c.cut || got.Hidden != c.hidden {
			t.Errorf("Clean(%q) = %+v, want text=%q cut=%d hidden=%d", c.in, got, c.want, c.cut, c.hidden)
		}
	}
}

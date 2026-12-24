// Package text makes everything a human is about to read on a phone or a watch safe to show: secrets are redacted,
// hidden and bidirectional-control characters are stripped, newlines are normalised, and the result is truncated
// with an honest count of what was cut.
//
//   - Redact replaces common secret formats BEFORE display or logging. The payload hash is still computed on the
//     original (see ids.PayloadHash), so "what you saw" and "what runs" stay bound together.
//   - Strip/Clean remove control characters, bidi overrides and zero-width characters (the "Trojan Source" family).
//   - Flags raises cheap warnings (look-alike scripts mixed with Latin, hidden characters that were removed).
//
// Every pattern here runs on attacker-controlled text. Go's regexp is linear-time by construction (RE2), and the
// patterns are additionally bounded; SafeText also caps its input first. Order matters: hidden characters are stripped
// BEFORE redaction, so "ghp_AAAA<zero-width>AAAA" cannot dodge a pattern.
//
// Counting: lengths and truncation are in Unicode code points. The Node hub counted UTF-16 code units for the input
// cap (emoji counted twice) and code points for truncation; here both are code points. Only Clean's `Hidden` count
// keeps UTF-16 units, because that number is exposed and the Node tests pin it.
package text

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/c4po/unstick/hub/internal/jsre"
)

type secretPattern struct {
	re   *regexp.Regexp
	repl string
}

func p(src string, ignoreCase bool, repl string) secretPattern {
	return secretPattern{jsre.MustCompile(src, ignoreCase), repl}
}

var secretPatterns = []secretPattern{
	p(`-----BEGIN [A-Z ]{0,30}PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]{0,30}PRIVATE KEY-----|$)`, false, `[redacted private key]`),
	p(`\bahk_[A-Za-z0-9_-]{20,}`, false, `ahk_[redacted]`),
	p(`\bdvc_[A-Za-z0-9_-]{20,}`, false, `dvc_[redacted]`),
	p(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`, false, `AKIA[redacted]`),
	p(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`, false, `gh_[redacted]`),
	p(`\bgithub_pat_[A-Za-z0-9_]{30,}\b`, false, `github_pat_[redacted]`),
	p(`\bglpat-[A-Za-z0-9_-]{16,}`, false, `glpat-[redacted]`),
	p(`\bnpm_[A-Za-z0-9]{30,}\b`, false, `npm_[redacted]`),
	p(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{16,}\b`, false, `stripe_[redacted]`),
	p(`\bsk-[A-Za-z0-9_-]{20,}\b`, false, `sk-[redacted]`),
	p(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`, false, `xox-[redacted]`),
	p(`\bAIza[0-9A-Za-z_-]{30,}\b`, false, `AIza[redacted]`),
	p(`\bya29\.[0-9A-Za-z_-]{20,}\b`, false, `ya29.[redacted]`),
	p(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`, false, `[redacted jwt]`),
	p(`(\bBearer\s+)[A-Za-z0-9._~+/=-]{16,}`, true, `${1}[redacted]`),
	p(`(\bAuthorization:\s*(?:Basic|Bearer|Token)\s+)\S+`, true, `${1}[redacted]`),
	// scheme://user:password@host — anchored on "://" so there is no unbounded prefix to re-scan
	p(`(:\/\/[^\s/:@]{1,200}:)[^\s/@]{1,500}(@)`, false, `${1}[redacted]${2}`),
	// KEY=value / "password": "value" for names that look secret. The keyword is the anchor; only a SHORT suffix
	// (AWS_SECRET_ACCESS_KEY, api_key_id, …) may sit between it and the separator.
	p(`((?:password|passwd|secret|token|api[_-]?key|apikey|private[_-]?key|credential)[A-Za-z0-9_.-]{0,40}["']?\s*[=:]\s*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s"'&;]{4,})`, true, `${1}[redacted]`),
	p(`(--(?:password|passwd|token|secret|api-key)(?:=|\s+))("[^"\n]+"|'[^'\n]+'|\S+)`, true, `${1}[redacted]`),
	// credentials given on a command line: curl -u user:pw · sshpass -p pw · mysql -ppw
	p(`(\s(?:-u|--user)(?:=|\s+)[^\s:]{1,100}:)\S+`, false, `${1}[redacted]`),
	p(`(\bsshpass\s+-p\s*)("[^"\n]+"|'[^'\n]+'|\S+)`, true, `${1}[redacted]`),
	// The Node pattern had a lookahead (?!\s) before \S+; it is redundant (\S already cannot match whitespace).
	p(`(\bmysql(?:dump|admin)?\b[^\n]{0,200}?\s-p)\S+`, true, `${1}[redacted]`),
}

// Redact replaces common secret formats with a marker.
func Redact(s string) string {
	if s == "" {
		return s
	}
	for _, sp := range secretPatterns {
		s = sp.re.ReplaceAllString(s, sp.repl)
	}
	return s
}

// isHidden reports the characters that are removed from display text: C0/C1 controls except \n and \t; soft hyphen;
// combining grapheme joiner; bidi embeddings/overrides/isolates; fillers (Hangul/Khmer/braille blank); zero-width and
// invisible formatters; variation selectors (not U+FE0F, which emoji need); Unicode "tag" characters (invisible text
// smuggling); BOM.
func isHidden(r rune) bool {
	switch {
	case r <= 0x08, r == 0x0b, r == 0x0c, r >= 0x0e && r <= 0x1f, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0xad, r == 0x34f, r == 0x61c, r == 0x115f, r == 0x1160, r == 0x17b4, r == 0x17b5:
		return true
	case r >= 0x180b && r <= 0x180e, r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x206f:
		return true
	case r == 0x2800, r == 0x3164, r >= 0xfe00 && r <= 0xfe0e, r == 0xfeff, r == 0xffa0, r >= 0xfff9 && r <= 0xfffb:
		return true
	case r >= 0xe0000 && r <= 0xe007f, r >= 0xe0100 && r <= 0xe01ef:
		return true
	}
	return false
}

// Stripped is the result of Strip.
type Stripped struct {
	Text   string
	Hidden int // number of removed UTF-16 code units (an astral character counts 2), as in the Node hub
}

// Strip normalises newlines (CRLF and lone CR become LF) and drops hidden characters. Linear.
func Strip(input string) Stripped {
	s := input
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	var b strings.Builder
	b.Grow(len(s))
	hidden := 0
	for _, r := range s {
		if isHidden(r) {
			if r >= 0x10000 {
				hidden += 2
			} else {
				hidden++
			}
			continue
		}
		b.WriteRune(r)
	}
	return Stripped{Text: b.String(), Hidden: hidden}
}

// Truncate keeps the first max code points and appends "…" when something was cut; cut is how many code points were
// dropped.
func Truncate(s string, max int) (out string, cut int) {
	n := utf8.RuneCountInString(s)
	if n <= max {
		return s, 0
	}
	i := 0
	for count := 0; count < max; count++ {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i] + "…", n - max
}

// Cleaned is the result of Clean.
type Cleaned struct {
	Text      string
	Truncated int
	Hidden    int
}

// Clean is Strip followed by Truncate.
func Clean(input string, max int) Cleaned {
	st := Strip(input)
	t, cut := Truncate(st.Text, max)
	return Cleaned{Text: t, Truncated: cut, Hidden: st.Hidden}
}

var (
	// Letters from scripts that are classic Latin look-alikes.
	lookalike = regexp.MustCompile("[\u0370-\u03FF\u0400-\u04FF\u0530-\u058F\u13A0-\u13FF\uFF00-\uFFEF]")
	latin     = regexp.MustCompile(`[A-Za-z]`)
)

// Flags are warnings for the human to see next to the text (they never block anything).
func Flags(original string, c Cleaned) []string {
	out := []string{}
	if c.Hidden > 0 {
		out = append(out, "hidden_characters_removed")
	}
	if c.Truncated > 0 {
		out = append(out, "truncated")
	}
	if lookalike.MatchString(original) && latin.MatchString(original) {
		out = append(out, "mixed_script")
	}
	return out
}

// Result is what SafeText returns. Text=="" stands for "nothing to show" (JavaScript undefined or empty).
type Result struct {
	Text      string
	Flags     []string // never nil
	Truncated int
}

// SafeText is strip → redact → truncate. The input is capped first (4× the display limit plus 64): redaction and
// hashing must stay cheap, and nothing beyond the cap could ever be shown anyway.
func SafeText(input string, max int) Result {
	if input == "" {
		return Result{Flags: []string{}}
	}
	cap := max*4 + 64
	capped := input
	total := utf8.RuneCountInString(input)
	if total > cap {
		capped, _ = cutRunes(input, cap)
	}
	st := Strip(capped)
	red := Redact(st.Text)
	text, truncated := Truncate(red, max)
	if total > cap {
		truncated += total - cap
		if !strings.HasSuffix(text, "…") {
			text += "…"
		}
	}
	return Result{Text: text, Flags: Flags(capped, Cleaned{Text: text, Truncated: truncated, Hidden: st.Hidden}), Truncated: truncated}
}

// cutRunes returns the first n code points of s.
func cutRunes(s string, n int) (string, int) {
	i := 0
	for count := 0; count < n && i < len(s); count++ {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i], n
}

// Package jsre compiles JavaScript-flavoured regular expression source into Go RE2 so that the few constructs
// whose meaning differs between the two engines behave the way the original Node hub's patterns expect.
//
// Differences handled here:
//
//   - \s and \S: in JavaScript \s is the Unicode "WhiteSpace + LineTerminator" set (NBSP, U+2028, U+FEFF, …);
//     in RE2 it is ASCII only. Both are rewritten to the JavaScript set, inside and outside character classes.
//   - '.': JavaScript's '.' does not match \n, \r, U+2028 or U+2029; RE2's only excludes \n.
//
// Everything else (\b, \d, \w are ASCII in both; lazy quantifiers; non-capturing groups) already agrees. Constructs
// RE2 does not have (lookahead, lookbehind, backreferences) are reported by Compile as errors, which is also what
// makes caller-supplied patterns linear-time by construction.
//
// Replacement strings are not translated: callers use Go's ${1} form.
package jsre

import (
	"fmt"
	"regexp"
	"strings"
)

// wsRanges is the JavaScript whitespace set as inclusive code point ranges, sorted.
var wsRanges = [][2]rune{
	{0x09, 0x0d},
	{0x20, 0x20},
	{0xa0, 0xa0},
	{0x1680, 0x1680},
	{0x2000, 0x200a},
	{0x2028, 0x2029},
	{0x202f, 0x202f},
	{0x205f, 0x205f},
	{0x3000, 0x3000},
	{0xfeff, 0xfeff},
}

var (
	wsClassBody    string // the ranges, ready to sit inside [...]
	nonWSClassBody string // the complement over U+0000..U+10FFFF
)

func init() {
	wsClassBody = rangesToClass(wsRanges)
	var comp [][2]rune
	next := rune(0)
	for _, r := range wsRanges {
		if r[0] > next {
			comp = append(comp, [2]rune{next, r[0] - 1})
		}
		next = r[1] + 1
	}
	comp = append(comp, [2]rune{next, 0x10ffff})
	nonWSClassBody = rangesToClass(comp)
}

func rangesToClass(rs [][2]rune) string {
	var b strings.Builder
	for _, r := range rs {
		if r[0] == r[1] {
			fmt.Fprintf(&b, `\x{%x}`, r[0])
		} else {
			fmt.Fprintf(&b, `\x{%x}-\x{%x}`, r[0], r[1])
		}
	}
	return b.String()
}

// Translate rewrites JavaScript regex source into RE2 source (without flags).
func Translate(src string) string {
	var out strings.Builder
	inClass := false
	rs := []rune(src)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < len(rs):
			n := rs[i+1]
			i++
			switch n {
			case 's':
				if inClass {
					out.WriteString(wsClassBody)
				} else {
					out.WriteString("[" + wsClassBody + "]")
				}
			case 'S':
				if inClass {
					out.WriteString(nonWSClassBody)
				} else {
					out.WriteString("[" + nonWSClassBody + "]")
				}
			default:
				out.WriteRune('\\')
				out.WriteRune(n)
			}
		case !inClass && c == '[':
			inClass = true
			out.WriteRune(c)
			// "[^" and a literal "]" right after the opening bracket are part of the class syntax.
			if i+1 < len(rs) && rs[i+1] == '^' {
				out.WriteRune('^')
				i++
			}
			if i+1 < len(rs) && rs[i+1] == ']' {
				out.WriteString(`\]`)
				i++
			}
		case inClass && c == ']':
			inClass = false
			out.WriteRune(c)
		case !inClass && c == '.':
			out.WriteString(`[^\n\r\x{2028}\x{2029}]`)
		default:
			out.WriteRune(c)
		}
	}
	return out.String()
}

// Compile translates src and compiles it, case-insensitively when ignoreCase is set (the JS "i" flag).
func Compile(src string, ignoreCase bool) (*regexp.Regexp, error) {
	t := Translate(src)
	if ignoreCase {
		t = "(?i)" + t
	}
	return regexp.Compile(t)
}

// MustCompile is Compile for patterns known at build time.
func MustCompile(src string, ignoreCase bool) *regexp.Regexp {
	re, err := Compile(src, ignoreCase)
	if err != nil {
		panic(fmt.Sprintf("jsre: %q: %v", src, err))
	}
	return re
}

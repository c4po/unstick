package jsre

import "testing"

func TestWhitespaceIsTheJavaScriptSet(t *testing.T) {
	re := MustCompile(`^a\sb$`, false)
	for _, ws := range []string{" ", "\t", "\n", "\v", "\f", "\r", "\u00a0", "\u1680", "\u2003", "\u200a", "\u2028", "\u2029", "\u202f", "\u205f", "\u3000", "\ufeff"} {
		if !re.MatchString("a" + ws + "b") {
			t.Errorf(`\s must match U+%04X`, []rune(ws)[0])
		}
	}
	for _, no := range []string{"", "x", "\u200b", "\u0085", "\u180e", "\u2007x"} {
		if re.MatchString("a" + no + "b") {
			t.Errorf(`\s must not match %q`, no)
		}
	}
}

func TestNonWhitespace(t *testing.T) {
	re := MustCompile(`^a\Sb$`, false)
	if !re.MatchString("axb") || !re.MatchString("a\u200bb") || !re.MatchString("a😀b") {
		t.Error(`\S must match non-whitespace, including zero-width space and astral characters`)
	}
	for _, ws := range []string{" ", "\u00a0", "\u2028", "\ufeff"} {
		if re.MatchString("a" + ws + "b") {
			t.Errorf(`\S must not match U+%04X`, []rune(ws)[0])
		}
	}
}

func TestInsideClasses(t *testing.T) {
	neg := MustCompile(`^[^\s"'&;]{4,}$`, false)
	if !neg.MatchString("abcd") || neg.MatchString("ab\u00a0cd") || neg.MatchString(`ab"cd`) || neg.MatchString("ab cd") {
		t.Error(`negated class with \s`)
	}
	pos := MustCompile(`^[\s,]+$`, false)
	if !pos.MatchString(" \u00a0,\u3000") || pos.MatchString("a") {
		t.Error(`positive class with \s`)
	}
	any := MustCompile(`^[\s\S]*$`, false)
	if !any.MatchString("a \u00a0\n😀\x00") {
		t.Error(`[\s\S] must match everything`)
	}
	notWS := MustCompile(`^[^\S]+$`, false)
	if !notWS.MatchString(" \u00a0\u2028") || notWS.MatchString("a") {
		t.Error(`[^\S] is whitespace`)
	}
}

func TestEscapedBackslashIsNotAClassEscape(t *testing.T) {
	re := MustCompile(`^\\s$`, false) // a literal backslash followed by "s"
	if !re.MatchString(`\s`) || re.MatchString(" ") {
		t.Error(`\\s must stay a literal backslash and "s"`)
	}
}

func TestBracketEdgeCases(t *testing.T) {
	// "]" first in a class is a literal in JS only inside "[^]" / "[]" quirks; here it just must not break compilation.
	if _, err := Compile(`[^\s/:@]{1,200}`, false); err != nil {
		t.Fatal(err)
	}
	if !MustCompile(`^[\]a]+$`, false).MatchString("a]a") {
		t.Error("escaped ] inside a class")
	}
	if !MustCompile(`^[+*{]$`, false).MatchString("{") {
		t.Error("{ inside a class")
	}
}

func TestDotFollowsJavaScript(t *testing.T) {
	re := MustCompile(`^a.b$`, false)
	if !re.MatchString("axb") || !re.MatchString("a\tb") || !re.MatchString("a\u00a0b") {
		t.Error("dot matches ordinary characters")
	}
	for _, no := range []string{"\n", "\r", "\u2028", "\u2029"} {
		if re.MatchString("a" + no + "b") {
			t.Errorf("dot must not match %q", no)
		}
	}
	if !MustCompile(`^a\.b$`, false).MatchString("a.b") || MustCompile(`^a\.b$`, false).MatchString("axb") {
		t.Error(`\. is a literal dot`)
	}
	if !MustCompile(`^[.]$`, false).MatchString(".") || MustCompile(`^[.]$`, false).MatchString("x") {
		t.Error("dot inside a class is literal")
	}
}

func TestIgnoreCase(t *testing.T) {
	if !MustCompile(`^abc$`, true).MatchString("AbC") || MustCompile(`^abc$`, false).MatchString("AbC") {
		t.Error("ignoreCase flag")
	}
}

func TestUnsupportedSyntaxIsAnError(t *testing.T) {
	for _, p := range []string{`(?=a)`, `(?!a)`, `(?<=a)b`, `(a)\1`, `(`, `[`, `a**`} {
		if _, err := Compile(p, false); err == nil {
			t.Errorf("%q must not compile under RE2", p)
		}
	}
}

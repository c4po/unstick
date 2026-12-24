package ids

import (
	"regexp"
	"strings"
	"testing"

	"github.com/c4po/unstick/hub/internal/model"
)

// The expected values below were computed with the Node hub's util.mjs (payloadHash, canonical, iso, base32,
// normalizeHubId) so a Go hub and a Node hub agree byte for byte.

func TestPayloadHashMatchesNode(t *testing.T) {
	cases := []struct {
		a    model.RawAction
		want string
	}{
		{model.RawAction{Kind: "bash", Command: "echo hi"}, "sha256:20f153d4903e3198fc96f263d04876d8c3e6c56e4c642fd3f83401f83d84c35f"},
		{model.RawAction{Kind: "bash", Command: "echo <b>&amp; \u2028 \u2029 \u007f \u0001"}, "sha256:dc5da74ae4841661508d838233a1c3806a1287fd2b2afe137455d7b6cdfde998"},
		{model.RawAction{Kind: "patch", Tool: "Edit", Detail: "😀 line1\nline2\t\"q\" \\ back", Cwd: "/tmp/é"}, "sha256:90c0958626dab30a39dbdf62377dff7a6ae7caa36174817ec5121610fe1d832d"},
		{model.RawAction{Kind: "other", Tool: "Weird\x00Tool"}, "sha256:e405145b62831ce705e1dbcf0f4831e2ea5bf8b4731d75cf51b8bc424fc1f974"},
	}
	for _, c := range cases {
		if got := PayloadHash(c.a); got != c.want {
			t.Errorf("PayloadHash(%+v) = %s, want %s", c.a, got, c.want)
		}
	}
}

func TestPayloadHashBindsTheOriginalNotTheRedaction(t *testing.T) {
	a := PayloadHash(model.RawAction{Kind: "bash", Command: "deploy --token ghp_abcdefghijklmnopqrstuvwxyz0123456789"})
	b := PayloadHash(model.RawAction{Kind: "bash", Command: "deploy --token [redacted]"})
	if a == b {
		t.Fatal("the hash must differ when the original differs")
	}
}

func TestCanonicalMatchesNode(t *testing.T) {
	x, y := 0.1, 0.2 // variables: constant arithmetic would be exact
	in := []any{
		map[string]any{"b": 1.0, "a": map[string]any{"z": nil, "y": []any{1.0, nil, "x"}, "é": 2.0, "😀": 3.0, "\ue000": 4.0}},
		"a<b>&\u2028",
		[]any{1.5, 1e21, 1e-7, 0.0, 0.0, 123456789012.0, x + y, 5e-324},
		map[string]any{"k": []any{}},
		true,
		nil,
		map[string]any{"a": 1.0},
	}
	want := []string{
		"{\"a\":{\"y\":[1,null,\"x\"],\"é\":2,\"😀\":3,\"\ue000\":4},\"b\":1}",
		"\"a<b>&\u2028\"",
		"[1.5,1e+21,1e-7,0,0,123456789012,0.30000000000000004,5e-324]",
		`{"k":[]}`,
		"true",
		"null",
		`{"a":1}`,
	}
	for i := range in {
		if got := Canonical(in[i]); got != want[i] {
			t.Errorf("case %d: got %q want %q", i, got, want[i])
		}
	}
}

func TestCanonicalKeyOrderIsUTF16NotUTF8(t *testing.T) {
	// U+E000 sorts before U+1F600 in UTF-8 bytes but after it in UTF-16 code units (D83D < E000), like JavaScript.
	got := Canonical(map[string]any{"\ue000": 1.0, "😀": 2.0})
	if !strings.HasPrefix(got, "{\"😀\"") {
		t.Fatalf("got %q", got)
	}
}

func TestStringEncodingIsJSONStringify(t *testing.T) {
	cases := map[string]string{
		"plain":        `"plain"`,
		"<a>&":         `"<a>&"`,
		"\u2028\u2029": "\"\u2028\u2029\"",
		"q\"b\\":       `"q\"b\\"`,
		"\b\t\n\f\r":   `"\b\t\n\f\r"`,
		"\x00\x01\x1f": `"\u0000\u0001\u001f"`,
		"\x7f":         "\"\x7f\"",
		"😀é":           `"😀é"`,
	}
	for in, want := range cases {
		if got := Canonical(in); got != want {
			t.Errorf("Canonical(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestJSONStringifyKeepsNullsCanonicalDropsThem(t *testing.T) {
	v := map[string]any{"a": nil, "b": 1.0}
	if got := JSONStringify(v); got != `{"a":null,"b":1}` {
		t.Errorf("JSONStringify: %s", got)
	}
	if got := Canonical(v); got != `{"b":1}` {
		t.Errorf("Canonical: %s", got)
	}
}

func TestNumberFormatting(t *testing.T) {
	for in, want := range map[float64]string{1: "1", -1.5: "-1.5", 1e20: "100000000000000000000", 1e21: "1e+21", 1e-6: "0.000001", 1e-7: "1e-7", 123e-9: "1.23e-7", 2.5e300: "2.5e+300"} {
		if got := jsNumber(in); got != want {
			t.Errorf("jsNumber(%v) = %s, want %s", in, got, want)
		}
	}
}

func TestISOMatchesNode(t *testing.T) {
	for ms, want := range map[int64]string{
		0:                 "1970-01-01T00:00:00.000Z",
		1_800_000_000_123: "2027-01-15T08:00:00.123Z",
		253402300799999:   "9999-12-31T23:59:59.999Z",
		951782400000:      "2000-02-29T00:00:00.000Z",
	} {
		if got := ISO(ms); got != want {
			t.Errorf("ISO(%d) = %s, want %s", ms, got, want)
		}
	}
	if ISOPtr(nil) != nil {
		t.Error("ISOPtr(nil) must be nil")
	}
	ms := int64(0)
	if p := ISOPtr(&ms); p == nil || *p != "1970-01-01T00:00:00.000Z" {
		t.Error("ISOPtr")
	}
}

func TestBase32MatchesNode(t *testing.T) {
	ff := make([]byte, 16)
	for i := range ff {
		ff[i] = 0xff
	}
	for _, c := range []struct {
		in   []byte
		want string
	}{
		{ff, "ZZZZZZZZZZZZZZZZZZZZZZZZZW"},
		{[]byte{1, 2, 3}, "04106"},
		{[]byte{0, 0, 0, 0, 0}, "00000000"},
		{[]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}, "VTPVXVR14D2PF2DBSQQG"},
	} {
		if got := Base32(c.in); got != c.want {
			t.Errorf("Base32(%x) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestAskIDsCarry128BitsAndAreUnique(t *testing.T) {
	re := regexp.MustCompile(`^ask_[0-9A-HJKMNP-TV-Z]{26}$`)
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		id := NewAskID()
		if !re.MatchString(id) {
			t.Fatalf("bad ask id %q", id)
		}
		seen[id] = true
	}
	if len(seen) != 2000 {
		t.Fatalf("collisions: %d unique of 2000", len(seen))
	}
}

func TestOtherIDsAndSecrets(t *testing.T) {
	if !regexp.MustCompile(`^key_[0-9A-HJKMNP-TV-Z]{20}$`).MatchString(NewID("key")) {
		t.Error("NewID shape")
	}
	if !regexp.MustCompile(`^ahk_[A-Za-z0-9_-]{43}$`).MatchString(NewAgentKey()) {
		t.Error("agent key shape")
	}
	if !regexp.MustCompile(`^dvc_[A-Za-z0-9_-]{43}$`).MatchString(NewDeviceCredential()) {
		t.Error("device credential shape")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`).MatchString(NewNonce()) {
		t.Error("nonce shape")
	}
	// the Node tests' regexes for credentials also accept these lengths (>= 20 chars after the prefix)
	if k1, k2 := NewAgentKey(), NewAgentKey(); k1 == k2 {
		t.Error("keys must be random")
	}
}

func TestHubIDsHaveACheckCharacterAndSurviveTyping(t *testing.T) {
	for i := 0; i < 200; i++ {
		id := NewHubID()
		if len(id) != 11 {
			t.Fatalf("len %d", len(id))
		}
		shown := FormatHubID(id)
		if !regexp.MustCompile(`^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{3}$`).MatchString(shown) {
			t.Fatalf("shape %q", shown)
		}
		if got, ok := NormalizeHubID(shown); !ok || got != id {
			t.Fatalf("normalize(%q) = %q %v", shown, got, ok)
		}
		typed := strings.ReplaceAll(strings.ToLower(shown), "-", " ")
		if got, ok := NormalizeHubID(typed); !ok || got != id {
			t.Fatalf("normalize(%q) = %q %v", typed, got, ok)
		}
	}
}

func TestHubIDGoldenValuesFromNode(t *testing.T) {
	for _, c := range []struct{ id, shown string }{
		{"0123456789A", "0123-4567-89A"},
		{"ABCDEFGHJKG", "ABCD-EFGH-JKG"},
		{"ZZZZZZZZZZ9", "ZZZZ-ZZZZ-ZZ9"},
		{"7MXQ4B2N9T3", "7MXQ-4B2N-9T3"},
	} {
		if FormatHubID(c.id) != c.shown {
			t.Errorf("FormatHubID(%s)", c.id)
		}
		if got, ok := NormalizeHubID(strings.ToLower(strings.ReplaceAll(c.shown, "-", " "))); !ok || got != c.id {
			t.Errorf("NormalizeHubID(%s) = %q %v", c.shown, got, ok)
		}
	}
}

func TestMistypedHubIDsAreRejected(t *testing.T) {
	id := NewHubID()
	flip := "A"
	if id[0] == 'A' {
		flip = "B"
	}
	for _, in := range []string{flip + id[1:], "short", "", "ILOILOILOIL", "o1o1-o1o1-o1", id[:10] + "AA", id + id} {
		if got, ok := NormalizeHubID(in); ok {
			t.Errorf("NormalizeHubID(%q) = %q, want rejection", in, got)
		}
	}
}

func TestHubIDTypingAllowances(t *testing.T) {
	// the JavaScript \s (here NBSP) counts as a separator
	if got, ok := NormalizeHubID("ABCDEFGHJK\u00a0G"); !ok || got != "ABCDEFGHJKG" {
		t.Errorf("NBSP separator: %q %v", got, ok)
	}
	// O/o for 0 and I/i/L/l for 1
	body := "0101010000"
	want := body + string(checkChar(body))
	if got, ok := NormalizeHubID("OlOl-OlOO-OO" + string(checkChar(body))); !ok || got != want {
		t.Errorf("O/I/L substitution: %q %v (want %s)", got, ok, want)
	}
}

func TestBindingCodesAvoidConfusableCharactersAndAreUniqueAmongTaken(t *testing.T) {
	re := regexp.MustCompile(`^[2-9A-HJKMNP-Z]{2,3}$`)
	taken := map[string]bool{}
	for i := 0; i < 300; i++ {
		c := NewBindingCode(taken)
		if taken[c] {
			t.Fatalf("duplicate %s", c)
		}
		if !re.MatchString(c) {
			t.Fatalf("bad code %q", c)
		}
		taken[c] = true
	}
}

func TestBindingCodeGrowsWhenTheTwoCharacterSpaceIsFull(t *testing.T) {
	taken := map[string]bool{}
	for _, a := range bindingAlphabet {
		for _, b := range bindingAlphabet {
			taken[string(a)+string(b)] = true
		}
	}
	c := NewBindingCode(taken)
	if len(c) != 3 {
		t.Fatalf("expected a 3 character code, got %q", c)
	}
}

func TestSafeEqual(t *testing.T) {
	if !SafeEqual("abc", "abc") || SafeEqual("abc", "abd") || SafeEqual("abc", "abcd") || SafeEqual("", "a") || !SafeEqual("", "") {
		t.Error("SafeEqual")
	}
}

func TestRisk(t *testing.T) {
	if RiskRank("low") != 0 || RiskRank("high") != 2 || RiskRank("nope") != -1 {
		t.Error("RiskRank")
	}
	if MaxRisk("low", "high", "medium") != "high" || MaxRisk() != "low" || MaxRisk("medium", "low") != "medium" || MaxRisk("bogus", "low") != "low" {
		t.Error("MaxRisk")
	}
}

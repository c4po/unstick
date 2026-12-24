package test

import (
	"fmt"
	"regexp"
	"testing"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

var uniqN int

// uniq is an approval body that differs from every other (so the hub does not de-duplicate it).
func uniq(extra M) M {
	uniqN++
	return Merge(M{"title": fmt.Sprintf("job %d", uniqN), "action": M{"kind": "bash", "command": fmt.Sprintf("echo %d", uniqN)}}, extra)
}

func mustMatch(t *testing.T, pattern, s string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(s) {
		t.Fatalf("%q does not match %s", s, pattern)
	}
}

func eq[T comparable](t *testing.T, got, want T, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

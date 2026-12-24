package test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Helpers shared by identity_, isolation_, hardening_, chaos_ and testrequest_test.go.

func bgCtx() context.Context { return context.Background() }

// dbInt runs a query that returns a single integer.
func dbInt(t *testing.T, h *Env, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := h.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// dbText concatenates the first (text) column of every row the query returns.
func dbText(t *testing.T, h *Env, sql string, args ...any) string {
	t.Helper()
	rows, err := h.Pool.Query(context.Background(), sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		b.WriteString(s)
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return b.String()
}

// newKey creates one more send key through the API, the way the account's device does, and returns its id and credentials.
func newKey(t *testing.T, h *Env, tn *Tenant, name string, extra M) (string, *Agent) {
	t.Helper()
	r := h.API("POST", "/v1/keys", Req{Device: tn.Device, Body: Merge(M{"name": name}, extra)})
	if r.Status != 201 {
		t.Fatalf("creating key %q: %d %s", name, r.Status, r.Text)
	}
	return r.Str("id"), &Agent{HubID: tn.HubID, Key: r.Str("secret")}
}

// callsFor counts everything the recording channel was asked to do for one user.
func callsFor(rec *Recording, userID string) int {
	n := 0
	for _, m := range []string{"requested", "reminded", "resolved"} {
		for _, c := range rec.Of(m, "") {
			if c.UserID == userID {
				n++
			}
		}
	}
	return n
}

// inParallel runs fn(0..n-1) at the same time and waits for all of them.
func inParallel(n int, fn func(i int)) {
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(i)
		}()
	}
	wg.Wait()
}

// inBackground runs fn in a goroutine and hands back its result.
func inBackground(fn func() Resp) <-chan Resp {
	ch := make(chan Resp, 1)
	go func() { ch <- fn() }()
	return ch
}

// awaitResp waits for a background call.
func awaitResp(t *testing.T, ch <-chan Resp, within time.Duration, what string) Resp {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(within):
		t.Fatalf("%s: no answer within %v", what, within)
		return Resp{}
	}
}

// idsOf returns the "id" of every object in an array of asks.
func idsOf(list []any) []string {
	out := make([]string, 0, len(list))
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				out = append(out, id)
			}
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// status of an ask as the owning tenant's device sees it ("" when the device cannot see it).
func statusOf(tn *Tenant, id string) string { return tn.View(id).Str("status") }

func must(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

func sprint(v any) string { return fmt.Sprint(v) }

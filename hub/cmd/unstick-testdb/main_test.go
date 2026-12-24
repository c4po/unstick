package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func testURL() string {
	if u := os.Getenv("UNSTICK_TEST_DATABASE_URL"); u != "" {
		return u
	}
	return defaultURL
}

func TestCreateAndDrop(t *testing.T) {
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, testURL())
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("test database not reachable: %v", err)
		}
		t.Skipf("no test database: %v", err)
	}
	defer func() { _ = admin.Close(ctx) }()

	var out bytes.Buffer
	getenv := func(k string) string {
		if k == "UNSTICK_TEST_DATABASE_URL" {
			return testURL()
		}
		return ""
	}
	if err := run([]string{"create"}, getenv, &out); err != nil {
		t.Fatal(err)
	}
	printed := strings.TrimSpace(out.String())

	// The printed URL selects the new schema: a table made through it lands there.
	conn, err := pgx.Connect(ctx, printed)
	if err != nil {
		t.Fatal(err)
	}
	var current string
	if err := conn.QueryRow(ctx, "SELECT current_schema()").Scan(&current); err != nil {
		t.Fatal(err)
	}
	if !schemaName.MatchString(current) {
		t.Fatalf("search_path did not select the new schema: %q", current)
	}
	if _, err := conn.Exec(ctx, "CREATE TABLE probe (x int)"); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(ctx)
	exists := func() bool {
		var n int
		if err := admin.QueryRow(ctx, "SELECT count(*) FROM information_schema.schemata WHERE schema_name = $1", current).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !exists() {
		t.Fatal("create did not create the schema")
	}

	if err := run([]string{"drop", printed}, getenv, &out); err != nil {
		t.Fatal(err)
	}
	if exists() {
		t.Fatal("drop did not remove the schema")
	}
	// Dropping twice is not an error (a harness that dies half way may retry).
	if err := run([]string{"drop", current}, getenv, &out); err != nil {
		t.Fatal(err)
	}
}

func TestDropRefusesForeignSchemas(t *testing.T) {
	getenv := func(string) string { return "" }
	for _, arg := range []string{"public", "t_0123456789ab", "acc_0123456789ab; DROP SCHEMA public", "", "postgres://x@127.0.0.1/db"} {
		if err := run([]string{"drop", arg}, getenv, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("drop %q: want a refusal, got %v", arg, err)
		}
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"create", "x"}, {"drop"}, {"frobnicate"}} {
		if err := run(args, func(string) string { return "" }, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: want usage error, got %v", args, err)
		}
	}
}

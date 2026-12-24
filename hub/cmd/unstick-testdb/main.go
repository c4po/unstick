// Command unstick-testdb makes and removes throw-away Postgres schemas for the external acceptance harness (the CLI and iOS
// test suites run against the compiled hub, and Node has no Postgres driver). It is a TEST tool: it must never be copied into a
// production image.
//
//	unstick-testdb create           creates a fresh schema and prints a connection URL whose search_path selects it
//	unstick-testdb drop SCHEMA|URL  drops a schema made by create (with everything in it)
//
// The server is UNSTICK_TEST_DATABASE_URL (default: the local development database, see hub/scripts/dev-db.sh).
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const defaultURL = "postgres://unstick@127.0.0.1:54017/unstick_test?sslmode=disable"

// schemaName is the only shape of schema this tool will ever drop, so a typo can never remove `public`.
var schemaName = regexp.MustCompile(`^acc_[0-9a-f]{12}$`)

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "unstick-testdb:", err)
		os.Exit(1)
	}
}

func run(args []string, getenv func(string) string, out io.Writer) error {
	base := getenv("UNSTICK_TEST_DATABASE_URL")
	if base == "" {
		base = defaultURL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch {
	case len(args) == 1 && args[0] == "create":
		u, err := create(ctx, base)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, u)
		return err
	case len(args) == 2 && args[0] == "drop":
		return drop(ctx, base, args[1])
	}
	return errors.New("usage: unstick-testdb create | drop SCHEMA|URL")
}

// create makes a schema and returns base with search_path pointing at it.
func create(ctx context.Context, base string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	schema := "acc_" + hex.EncodeToString(b[:])
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("database url: %w", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		return "", fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		return "", err
	}
	return u.String(), nil
}

// drop removes a schema made by create. arg is the schema name or the URL create printed.
func drop(ctx context.Context, base, arg string) error {
	schema := arg
	if strings.Contains(arg, "://") {
		u, err := url.Parse(arg)
		if err != nil {
			return fmt.Errorf("database url: %w", err)
		}
		schema = u.Query().Get("search_path")
	}
	if !schemaName.MatchString(schema) {
		return fmt.Errorf("refusing to drop %q: not a schema made by `create`", schema)
	}
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
	return err
}

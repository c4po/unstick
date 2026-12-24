// Package core is the hub's domain logic on top of Postgres: accounts, keys, devices, the ask state machine and the scheduler.
package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Open connects a pool. schema, when not empty, becomes the search_path of every connection (tests use one schema per test).
func Open(ctx context.Context, url string, maxConns int, schema string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = int32(maxConns)
	}
	if schema != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	return pool, nil
}

func provider(pool *pgxpool.Pool) (*goose.Provider, *sql.DB, error) {
	db := stdlib.OpenDBFromPool(pool)
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, nil, err
	}
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithSessionLocker(locker))
	if err != nil {
		return nil, nil, err
	}
	return p, db, nil
}

// Migrate applies every pending migration. Concurrent callers (several pods starting together) serialise on an advisory lock.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	p, db, err := provider(pool)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = p.Up(ctx)
	return err
}

// CheckSchema fails when the database is OLDER than this binary needs. A newer database is fine: during a rolling update the
// old pods keep running against the schema the new release already migrated (migrations are written to allow that).
func CheckSchema(ctx context.Context, pool *pgxpool.Pool) error {
	p, db, err := provider(pool)
	if err != nil {
		return err
	}
	defer db.Close()
	have, err := p.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("reading schema version: %w", err)
	}
	var need int64
	for _, s := range p.ListSources() {
		if s.Version > need {
			need = s.Version
		}
	}
	if have < need {
		return fmt.Errorf("database schema v%d is older than this server needs (v%d): run `unstick-hub migrate` first", have, need)
	}
	return nil
}

// Querier is what both a pool and a transaction offer.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// txn is one database transaction plus the notifications raised inside it. They are delivered only after COMMIT, so
// neither a waiting agent nor a push can ever react to a state that was rolled back.
type txn struct {
	pgx.Tx
	events []event
}

type event struct {
	kind string // "created" | "resolved" | "wake"
	ask  *model.Ask
	id   string // wake: the ask to wake
}

func (t *txn) emit(kind string, a *model.Ask) { t.events = append(t.events, event{kind: kind, ask: a}) }
func (t *txn) wake(id string)                 { t.events = append(t.events, event{kind: "wake", id: id}) }

// lockUser takes the account's row lock for the rest of the transaction. Everything that must not interleave with another change to
// the same account (creating asks, creating/rotating/revoking keys, pausing, revoking devices) takes it FIRST, and only then the key,
// device and ask rows, so these paths serialise with each other and cannot deadlock each other. An account that is gone is a 401.
func lockUser(ctx context.Context, q Querier, userID string) error {
	var one int
	if err := q.QueryRow(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID).Scan(&one); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.New(401, "unauthorized", "invalid credentials")
		}
		return err
	}
	return nil
}

func retryable(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "40001" || pe.Code == "40P01")
}

// inTx runs fn in a READ COMMITTED transaction and, after the commit, delivers the events it raised. A deadlock or
// serialisation failure (Postgres picks a victim) is retried: fn must therefore only touch the database and t.
func (s *Store) inTx(ctx context.Context, fn func(t *txn) error) error {
	for attempt := 0; ; attempt++ {
		t := &txn{}
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			t.Tx = tx
			if err := fn(t); err != nil {
				return err
			}
			// NOTIFY inside the transaction: Postgres hands it to the other instances only if this commits, so no poller ever
			// wakes for a change that was rolled back.
			for _, ev := range t.events {
				if ev.kind == "wake" {
					if err := s.waiters.Notify(ctx, tx, ev.id); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err == nil {
			for _, ev := range t.events {
				s.deliver(ev)
			}
			return nil
		}
		if attempt < 2 && retryable(err) {
			continue
		}
		return err
	}
}

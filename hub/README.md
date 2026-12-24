# Unstick hub (Go)

The hub is the service agents call to ask a human for a decision. This is the Go implementation: all state in a plain
PostgreSQL 17, designed to run as N replicas behind a load balancer on any Kubernetes. It speaks the same HTTP API as the Node
hub in `../server` (see `../docs/API.md`), which stays in place until this one has passed the same acceptance tests.

**Status: run ONE replica for now.** Phase G1 (this code) is single-instance: long-poll wake-ups, the one-waiter-per-ask rule,
the per-account waiter cap and the lease check are held in process memory, and the Apple push channel is not wired yet. Phase G2
moves the waiter registry into PostgreSQL, adds LISTEN/NOTIFY wake-ups across replicas, `/readyz`, `/metrics` and APNs; only then
is it safe to scale out.

## Layout

| Path | What is in it |
|---|---|
| `cmd/unstick-hub` | The binary: `serve`, `migrate`, `admin create-user / list-users / delete-user` |
| `internal/httpapi` | Routes, authentication, request/response handling, long-poll |
| `internal/hub` | Wires the store, the scheduler and the push channels together |
| `internal/core` | The state machine and everything that touches the database (asks, accounts, keys, devices) |
| `internal/validate`, `text`, `classify`, `ids`, `jsre` | Input validation, redaction, risk classification, identifiers, JavaScript-compatible regular expressions |
| `internal/testhub`, `test/` | Test harness (a private schema per test, a clock the test moves) and the black-box API tests |
| `migrations/` | Forward-only SQL migrations, embedded in the binary |
| `scripts/` | `dev-db.sh` (local Postgres for tests), `check-portability.sh` (CI rule: no cloud SDK, no cloud names) |

## Run it

```sh
hub/scripts/dev-db.sh start                     # a throw-away local Postgres 17; prints the connection string
cd hub
HUB_DATABASE_URL='postgres://unstick@127.0.0.1:54017/unstick_test?sslmode=disable' go run ./cmd/unstick-hub
```

The hub applies pending migrations when it starts (`HUB_AUTO_MIGRATE=0` turns that off; `unstick-hub migrate` does it as a
separate step). It refuses to start when the database schema is older than the code expects, and keeps running against a
newer one, so a rolling deploy can migrate first and roll the pods after.

## Test it

```sh
hub/scripts/dev-db.sh start
cd hub && go test -race ./...
```

The API tests need a database. Without one they skip locally and fail when `CI` is set. `UNSTICK_TEST_DATABASE_URL`
points them at another Postgres (CI uses a Postgres 17 service container).

## Configuration

Everything comes from the environment; defaults are safe on localhost.

| Variable | Default | |
|---|---|---|
| `HUB_DATABASE_URL` (or `DATABASE_URL`) | required | Postgres connection string |
| `PORT` | 8080 | HTTP port |
| `HUB_DB_MAX_CONNS` | 10 | Connections per pod |
| `HUB_PUBLIC_URL` | | The URL devices and agents reach the hub on |
| `HUB_TRUSTED_PROXY_HOPS` | 0 | How many reverse proxies in front of the hub append to `X-Forwarded-For` |
| `HUB_LANG` | `zh` | Language of the few lines the hub writes itself (`en`, `zh`) |
| `HUB_PUSH_CONTENT` | `minimal` | `minimal` keeps ask content out of the push payload; `full` includes it |
| `HUB_REGISTRATION`, `HUB_REGISTER_TOKEN` | open | Who may create accounts |
| `HUB_DEFAULT_TTL`, `HUB_MAX_TTL`, `HUB_GRACE_SEC`, `HUB_LEASE_SEC`, `HUB_POLL_INTERVAL`, `HUB_REMIND_SEC` | 300, 86400, 30, 60, 5, 45 | Ask timing (seconds) |
| `HUB_RATE_PER_MIN`, `HUB_DAILY_QUOTA`, `HUB_MAX_PENDING_PER_KEY`, `HUB_MAX_PENDING_PER_USER`, `HUB_MAX_KEYS`, `HUB_MAX_WAITERS` | 60, 2000, 50, 200, 20, 20 | Per-account limits |
| `HUB_AUTH_FAIL_PER_MIN`, `HUB_AUTH_FAIL_PER_HUB`, `HUB_REGISTER_PER_HOUR`, `HUB_TEST_REQUESTS_PER_HOUR` | 60, 30, 20, 30 | Abuse limits |
| `APNS_KEY_PATH` or `APNS_KEY_P8`, `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_TOPIC` | unset | Apple push. All or none: a half-configured set fails at start-up |

## Portability

The hub must run unchanged on GKE with Cloud SQL and on EKS with RDS. That is enforced, not hoped for:
`scripts/check-portability.sh` fails the build when a cloud SDK enters the dependency graph or a cloud name appears in
application code. Everything cloud-specific is configuration (connection string, proxy hops, ports) or lives in the Helm
overlays and Terraform, never in Go.

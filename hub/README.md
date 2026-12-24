# Unstick hub (Go)

The hub is the service agents call to ask a human for a decision. This is the Go implementation: all state in a plain
PostgreSQL 17, designed to run as N replicas behind a load balancer on any Kubernetes. It speaks the same HTTP API as the Node
hub in `../server` (see `../docs/API.md`), which stays in place until this one has passed the same acceptance tests.

## Running several replicas

Replicas are peers: no sticky sessions, no leader. Everything they share is in Postgres.

- **Long-polls.** Who is waiting on which ask lives in the `ask_waiters` table, so "one waiter per ask" (409 `waiter_conflict`) and
  the per-account cap (429 `too_many_waiters`) hold whichever replica a request lands on. A claim lasts as long as the poll can
  plus 15 s, so a replica that is killed leaves nothing behind that outlives it.
- **Wake-ups.** A state change calls `pg_notify` in the same transaction (delivered on commit). Every replica keeps one dedicated
  `LISTEN` connection and ends the polls it holds. That connection must go straight to Postgres, not through a transaction-pooling
  proxy (PgBouncer, RDS Proxy). When it is lost the replica reconnects and makes every poll it holds re-read.
- **Scheduler.** Every replica runs it. Each due row is claimed by a conditional `UPDATE`, so exactly one replica handles it.
- **Probes.** `/healthz` is liveness. `/readyz` is readiness: database reachable, schema new enough, listener connected, not draining.
- **Shutdown (SIGTERM).** `/readyz` turns 503 → keep serving for `HUB_DRAIN_SEC` (so the load balancer notices) → stop accepting
  connections and end every long-poll with `shutdown` (agents re-poll another replica) → stop the scheduler → release this
  replica's claims. Set the pod's `terminationGracePeriodSeconds` above `HUB_DRAIN_SEC` + 20.
- **Load balancer.** The backend/idle timeout must exceed the longest long-poll (50 s); 65 s or more.
- **Metrics.** `HUB_METRICS_ADDR=:9090` serves Prometheus text on a separate port (never route it through the public load balancer):
  request counts and latency by route, open long-polls, pending asks and the oldest one's age, push results, scheduler step time,
  listener state, pool usage.

## Layout

| Path | What is in it |
|---|---|
| `cmd/unstick-hub` | The binary: `serve`, `migrate`, `admin create-user / list-users / delete-user` |
| `internal/httpapi` | Routes, authentication, request/response handling, long-poll |
| `internal/hub` | Wires the store, the scheduler and the push channels together |
| `internal/notify`, `internal/notify/apns` | The push channel interface and the Apple push (APNs) channel; `apnstest` is the stand-in for Apple the tests use |
| `internal/render` | The text of a notification, byte-identical to the Node hub's and to the iOS app's own renderer |
| `internal/core` | The state machine and everything that touches the database (asks, accounts, keys, devices) |
| `internal/metrics` | A small Prometheus text-format registry (no client library) |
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
| `HUB_METRICS_ADDR` | unset | Address of the `/metrics` listener (e.g. `:9090`); unset = no metrics endpoint |
| `HUB_DRAIN_SEC` | 0 | On SIGTERM, keep serving this long after `/readyz` turned 503 |
| `HUB_LANG` | `zh` | Language of the few lines the hub writes itself (`en`, `zh`) |
| `HUB_PUSH_CONTENT` | `minimal` | `minimal` sends Apple only an ask id and a generic line (the app fetches the text from the hub); `full` puts the text in the push |
| `HUB_REGISTRATION`, `HUB_REGISTER_TOKEN` | open | Who may create accounts |
| `HUB_DEFAULT_TTL`, `HUB_MAX_TTL`, `HUB_GRACE_SEC`, `HUB_LEASE_SEC`, `HUB_POLL_INTERVAL`, `HUB_REMIND_SEC` | 300, 86400, 30, 60, 5, 45 | Ask timing (seconds) |
| `HUB_RATE_PER_MIN`, `HUB_DAILY_QUOTA`, `HUB_MAX_PENDING_PER_KEY`, `HUB_MAX_PENDING_PER_USER`, `HUB_MAX_KEYS`, `HUB_MAX_WAITERS` | 60, 2000, 50, 200, 20, 20 | Per-account limits |
| `HUB_AUTH_FAIL_PER_MIN`, `HUB_AUTH_FAIL_PER_HUB`, `HUB_REGISTER_PER_HOUR`, `HUB_TEST_REQUESTS_PER_HOUR` | 60, 30, 20, 30 | Abuse limits |
| `APNS_KEY_PATH` or `APNS_KEY_P8`, `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_TOPIC` | unset | Apple push: the `.p8` key (a file path, or PEM / base64 of the PEM in the variable), its key id, the team id and the app's bundle id. All or none: a half-configured set, or a key Apple cannot use, fails at start-up |

## Apple push

With the `APNS_*` settings the hub pushes straight to Apple over HTTP/2 (standard library only): an ES256 token signed with the
`.p8` key, reused for 45 minutes, and a connection to each Apple host (production or sandbox, by the device's `apns_env`) that is
kept open and shared by all pushes, and redialled when it dies. Where a push goes is always read from the database for the ask's owner, never taken
from a request. The notification category follows the type and risk of the ask (`APPROVAL`, `APPROVAL_UNLOCK`, `APPROVAL_HIGH`,
`ASK_TEXT`, `ASK_OPEN`); a settled ask is pushed again with the same `apns-collapse-id`, quietly, so the old alert is replaced in
place; a token Apple reports dead (410, `BadDeviceToken`, `Unregistered`, `DeviceTokenNotForTopic`) is dropped. An Apple
rejection or a network failure shows up in the `delivery` of the ask and in the log, and never fails the ask.

Without `APNS_*` the hub only logs what it would have pushed, and `require_delivery` asks are refused.

## Portability

The hub must run unchanged on GKE with Cloud SQL and on EKS with RDS. That is enforced, not hoped for:
`scripts/check-portability.sh` fails the build when a cloud SDK enters the dependency graph or a cloud name appears in
application code. Everything cloud-specific is configuration (connection string, proxy hops, ports) or lives in the Helm
overlays and Terraform, never in Go.

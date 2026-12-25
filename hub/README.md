# Unstick hub (Go)

The hub is the service agents call to ask a human for a decision. This is the Go implementation: all state in a plain
PostgreSQL 17, designed to run as N replicas behind a load balancer on any Kubernetes. The wire format is in `../docs/API.md`.

It replaced a first implementation in Node (SQLite, one instance), which was removed once this one had passed the same acceptance
tests. The last commit that contains it is `6996b0f` (under `server/`). Comments here that say "ported from server/…", and the
golden files under `testdata/`, refer to it: the goldens were generated once from the Node code and are fixed fixtures now (the
generator scripts are in that commit).

## Running several replicas

Replicas are peers: no sticky sessions, no leader. Everything they share is in Postgres.

- **Long-polls.** Who is waiting on which ask lives in the `ask_waiters` table, so "one waiter per ask" (409 `waiter_conflict`) and
  the per-account cap (429 `too_many_waiters`) hold whichever replica a request lands on. A claim lasts as long as the poll can
  plus 15 s, so a replica that is killed leaves nothing behind that outlives it.
- **Wake-ups.** A state change calls `pg_notify` in the same transaction (delivered on commit). Every replica keeps one dedicated
  `LISTEN` connection and ends the polls it holds. That connection must go straight to Postgres, not through a transaction-pooling
  proxy (PgBouncer, RDS Proxy). When it is lost the replica reconnects and makes every poll it holds re-read.
- **Scheduler.** Every replica runs it. Each due row is claimed by a conditional `UPDATE`, so exactly one replica handles it.
- **Retention.** Every replica runs a cleanup pass 30 s after start and then every `HUB_RETENTION_INTERVAL_SEC` (1 h); one pass deletes in
  batches of 1000, each in its own short transaction behind a Postgres advisory lock, so replicas never delete at the same time and
  the scheduler never waits for it. It deletes asks that are no longer pending 30 days after they were resolved (title, body,
  action and answer, with their audit rows), the activity log after 90 days (it holds no request text), and revoked keys (with the
  address they were last used from) and revoked devices after 30 days. It never touches a pending ask, a live key or device, or
  an account (deleting the account removes everything at once). A failed pass only logs and counts; it cannot delay a push.
  `unstick_retention_*` metrics show the work and when the last pass succeeded (alert if that gets old). The defaults are what the
  hosted service's privacy policy says; `0` keeps that kind forever. Backups are separate (the database's own).
- **Probes.** `/healthz` is liveness. `/readyz` is readiness: database reachable, schema new enough, listener connected, not draining.
- **Shutdown (SIGTERM).** `/readyz` turns 503 → keep serving for `HUB_DRAIN_SEC` (so the load balancer notices) → stop accepting
  connections and end every long-poll with `shutdown` (agents re-poll another replica) → stop the scheduler → release this
  replica's claims. Set the pod's `terminationGracePeriodSeconds` above `HUB_DRAIN_SEC` + 20.
- **Load balancer.** Its response timeout must exceed the longest long-poll (50 s), and the hub's own keep-alive
  (`HUB_IDLE_TIMEOUT_SEC`, default 65 s) must be longer than the load balancer's idle timeout toward the hub (an AWS ALB: default 60 s,
  so the default fits), or it will send a request into a connection the hub has just closed and answer 502. Google's external
  Application Load Balancer keeps backend connections for 600 s and recommends a backend keep-alive of 620 s: set
  `HUB_IDLE_TIMEOUT_SEC=620` there. Both figures are from the providers' documentation, not yet measured here.
- **Sign-up.** With `HUB_REQUIRE_REGISTER_TOKEN=1` the hub refuses to start when sign-up is open and `HUB_REGISTER_TOKEN` is empty (the
  chart sets it, so a Secret key that exists but holds nothing cannot silently leave sign-up open).
- **Metrics.** `HUB_METRICS_ADDR=:9090` serves Prometheus text on a separate port (never route it through the public load balancer):
  request counts and latency by route, open long-polls, pending asks and the oldest one's age, push results, scheduler step time,
  listener state, pool usage.

## Container image

`Dockerfile` (build context: this directory) puts the one static binary on a pinned distroless base and runs it as uid 65532; the
test tools (`cmd/unstick-testdb`, tests, fixtures) are left out. It is cross-compiled, so amd64 and arm64 need no emulation.

```
docker build --tag unstick-hub hub
docker run --rm -e HUB_DATABASE_URL=… unstick-hub migrate      # the other commands: serve (default), admin …
```

`scripts/check-image.sh IMAGE` states what has to stay true of it (user, entrypoint, no test tools, no shell, CA certificates); CI
runs it. The Kubernetes side is the chart in `../deploy/helm/unstick`. On Kubernetes the pods start with `HUB_AUTO_MIGRATE=0` and the
chart's migration job runs `migrate` first.

## Layout

| Path | What is in it |
|---|---|
| `cmd/unstick-hub` | The binary: `serve`, `migrate`, `admin create-user / list-users / delete-user` |
| `internal/httpapi` | Routes, authentication, request/response handling, long-poll |
| `internal/hub` | Wires the store, the scheduler and the push channels together |
| `internal/notify`, `internal/notify/apns` | The push channel interface and the Apple push (APNs) channel; `apnstest` is the stand-in for Apple the tests use |
| `internal/render` | The text of a notification, identical to the iOS app's own renderer (both are tested against one golden file) |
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

## Acceptance tests against the compiled binary

The consumers of the HTTP API were written independently of the hub, so they are the best detector of protocol drift. They run
against the real `unstick-hub` process, on a fresh Postgres schema per run: the CLI tests (65) and the iOS contract (4) and UI (6) tests.

```sh
hub/scripts/dev-db.sh start                                   # or any Postgres 17: UNSTICK_TEST_DATABASE_URL
(cd hub && go build -o /tmp/unstick-bin/ ./cmd/unstick-hub ./cmd/unstick-testdb)
export HUB_BIN=/tmp/unstick-bin/unstick-hub                   # optional: without it the harness builds the hub itself (needs Go)

(cd cli && npm test)                                          # the CLI's 65 tests, over the network
node ios/scripts/contract-test.mjs                            # the 4 iOS contract tests (macOS, Xcode; see ios/)
node ios/scripts/ui-test.mjs                                  # the 6 iOS UI tests (boots a simulator)
```

* The harness is `scripts/hub-harness/`: `go-hub.mjs` starts the binary on a new schema (and drops the schema when the hub stops),
  `helpers.mjs` is the `startHub()` the CLI tests use, `ios/scripts/hub-process.mjs` is the same for the iOS scripts.
* The database server is `UNSTICK_TEST_DATABASE_URL` (default: the `dev-db.sh` database). Node has no Postgres driver and the repo
  has no dependencies, so `cmd/unstick-testdb` creates and drops the schema (`create` prints a connection URL whose `search_path`
  selects the new schema; `drop <schema|url>` removes it). **It is a test tool: build it next to the hub for the harness, never
  copy it into a production image.** The harness looks for it next to the hub binary, then in `UNSTICK_TESTDB_BIN`, then falls back to
  `go run ./cmd/unstick-testdb`.
* Over the network a test cannot look inside the hub. The CLI tests that inspect the push channel read the hub's own log
  channel instead (`HUB_LOG_NOTIFIER=1`: one `notify` line per push, by ask id), and a tenant that must have no reachable push
  channel lives on a second hub process.

### Where this hub deliberately differs from the Node hub it replaced

Before the Node hub was removed, a differential smoke sent the same 232 requests to both and compared status, headers and every JSON
field: 214 identical, 18 differences, all of them design decisions (the rest of the API is the same, and the CLI and iOS suites
pass on this hub):

* `text.pattern` in an ask is a Go (RE2) regular expression, not a JavaScript one.
* Length limits count code points, not UTF-16 units.
* A NUL character in client text (`thread`, `corr`, `idempotency_key`, `meta`, answer text, comment, device name) is a `400`.
* No ntfy channel (`PUT /v1/channels/ntfy`, `ntfy_topic_set` in `/v1/me`) and no `/d/…` decision-link pages.

The smoke could not see one more difference: this hub keeps running on a database a newer hub has migrated (the Node hub refused to
start on one), so a rolling deploy can migrate first and roll the pods after.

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
| `HUB_REQUIRE_REGISTER_TOKEN` | unset | `1`: refuse to start when sign-up is open and `HUB_REGISTER_TOKEN` is empty |
| `HUB_IDLE_TIMEOUT_SEC` | 65 | How long the hub keeps an idle client connection open (5..3600); longer than the load balancer's idle timeout toward the hub |
| `HUB_RETENTION_ASK_DAYS`, `HUB_RETENTION_AUDIT_DAYS`, `HUB_RETENTION_REVOKED_DAYS` | 30, 90, 30 | Days to keep finished asks (with their content), the activity log, and revoked keys and devices; `0` = keep forever (1..3650) |
| `HUB_RETENTION_INTERVAL_SEC` | 3600 | How often the cleanup runs (60..86400) |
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

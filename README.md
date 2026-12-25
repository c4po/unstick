# Unstick

**Unstick lets an AI agent ask a human for a decision on their phone or watch — and carry on with the answer.**
Delivery is to iPhone → Apple Watch / AirPods; the answer goes back to the agent.

It is an optional **assist, not a gate** (a core design principle): it only mirrors questions the agent's harness would ask you anyway. If the hub is down, slow, paused, has no phone to reach, or you simply answer at the keyboard first, the agent behaves exactly as if Unstick were not installed — the hook prints nothing and the normal local prompt stands. There is no "deny on timeout".

> Status: the hub, the CLI and hook adapters, and the iPhone + Apple Watch app (push notifications, answers from the lock screen, Watch dictation, AirPods read-out) are implemented and covered by automated tests and real-device checks. Deployment, CI/CD and App Store preparation are in progress: see [docs/DEPLOY.md](docs/DEPLOY.md) and [docs/APPSTORE.md](docs/APPSTORE.md). The app speaks English and Simplified Chinese (it follows the phone's language; English is the fallback).

## Layout

| Path | What |
|---|---|
| `hub/` | The hub (Go): multi-tenant HTTP API, ask state machine, scheduler, Apple push. All state in PostgreSQL 17; runs as several replicas behind a load balancer. See [hub/README.md](hub/README.md). |
| `cli/approve.mjs` | `approve` — CLI plus the Claude Code / Codex hook adapters. One file, zero dependencies, Node ≥ 18. |
| `ios/` | The iPhone app, notification service extension and Watch app (XcodeGen project; run `xcodegen generate` in `ios/`). |
| `deploy/helm/` | The Helm chart for the hub (`unstick`), its GCP and AWS overlays, and the Kubernetes tests that run on a kind cluster in CI. |
| `.github/workflows/` | CI, TestFlight upload. |
| `scripts/` | `check-public.sh` (the public-repository scan CI runs) and `hub-harness/` (starts the compiled hub for the CLI and iOS tests). |
| `integrations/` | Hook configuration snippets and an example CLI config. |
| `docs/` | [API](docs/API.md) (wire format) · [DEPLOY](docs/DEPLOY.md) (CI/CD and hosting plan) · [APPSTORE](docs/APPSTORE.md) (release checklist) |

## Try it

```bash
# the hub needs PostgreSQL 17; this starts a throw-away local one (no Docker) and prints its connection string
hub/scripts/dev-db.sh start

# tests
cd hub && go test -race ./...     # the hub: unit tests and black-box API tests, each on its own schema
cd cli && npm test                # the real CLI against the compiled hub (builds it with Go; HUB_BIN=<path> uses a binary you built)

# run a hub locally, and make an account to try the CLI with
cd hub && HUB_DATABASE_URL="$(scripts/dev-db.sh url)" go run ./cmd/unstick-hub
cd hub && HUB_DATABASE_URL="$(scripts/dev-db.sh url)" go run ./cmd/unstick-hub admin create-user
```

Hook configuration snippets are in `integrations/`; the wire format is in [docs/API.md](docs/API.md).

## Security notes

* Credentials are 256-bit random secrets; the hub stores only SHA-256 hashes. Agent keys can ask and notify but can **never** answer or manage anything.
* Never commit `*.p8` (APNs signing keys), `.env*` or databases — `.gitignore` excludes them.
* Before exposing a hub to the internet set `HUB_REGISTER_TOKEN` or `HUB_REGISTRATION=closed` (App Attest sign-up protection arrives with the iOS app).

No licence has been chosen yet.

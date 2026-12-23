# Unstick

**Unstick lets an AI agent ask a human for a decision on their phone or watch — and carry on with the answer.**
Delivery is to iPhone → Apple Watch / AirPods; the answer goes back to the agent. 中文设计文档见 [docs/DESIGN.md](docs/DESIGN.md)。

It is an optional **assist, not a gate** (design principle D0): it only mirrors questions the agent's harness would ask you anyway. If the hub is down, slow, paused, has no phone to reach, or you simply answer at the keyboard first, the agent behaves exactly as if Unstick were not installed — the hook prints nothing and the normal local prompt stands. There is no "deny on timeout".

> Status: **M1 (core hub + CLI + hook adapters)** is implemented and covered by automated tests; real-device acceptance is pending. The iOS/watchOS app (M2) is not started. See [docs/M1-PROGRESS.md](docs/M1-PROGRESS.md).

## Layout

| Path | What |
|---|---|
| `server/` | The hub: multi-tenant HTTP API, ask state machine, scheduler, APNs + ntfy channels. Zero dependencies (Node ≥ 22.13, `node:sqlite`). |
| `cli/approve.mjs` | `approve` — CLI plus the Claude Code / Codex hook adapters. One file, zero dependencies, Node ≥ 18. |
| `integrations/` | Hook configuration snippets and an example CLI config. |
| `docs/` | [DESIGN](docs/DESIGN.md) · [API](docs/API.md) · [RESEARCH](docs/RESEARCH.md) · [FINDINGS](docs/FINDINGS.md) (M0 experiments) · [M1-PROGRESS](docs/M1-PROGRESS.md) · [RUNBOOK-M1](docs/RUNBOOK-M1.md) (real-device acceptance) |
| `m0/` | M0 feasibility experiments: lab scripts, captured hook payloads (`evidence/`, paths scrubbed), iOS lab app sources. Not production code. |

## Try it

```bash
# tests (no network, no external services)
cd server && npm test        # ~7 s
cd cli    && npm test        # ~30 s, spawns the real CLI against a real hub

# run a hub locally
cd server && HUB_DB=./data/hub.db node src/index.mjs
node src/admin.mjs create-user      # prints hub_id, agent key, device credential — once
```

Hook setup and the phone-side acceptance steps are in [docs/RUNBOOK-M1.md](docs/RUNBOOK-M1.md); wire format in [docs/API.md](docs/API.md).

## Security notes

* Credentials are 256-bit random secrets; the hub stores only SHA-256 hashes. Agent keys can ask and notify but can **never** answer or manage anything.
* Never commit `*.p8` (APNs signing keys), `.env*` or databases — `.gitignore` excludes them.
* Before exposing a hub to the internet set `HUB_REGISTER_TOKEN` or `HUB_REGISTRATION=closed` (App Attest sign-up protection arrives with the iOS app).

No licence has been chosen yet.

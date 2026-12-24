# Unstick — HTTP API v1

Wire format of the hub implemented in `server/`. This file only says what goes over the wire. Anything not listed here is not implemented (no MCP adapter, no request signing, no App Attest, no `extend`, no pairing).

Base URL: `https://unstick.bonesoul.com` for the official hosted service (once deployed), or your own server. All bodies are JSON (`content-type: application/json`), all times ISO-8601 UTC, all ids opaque strings.

## 1. Who is calling

Three kinds of caller, three kinds of credential. Credentials are 256-bit random secrets; the hub stores only their SHA-256.

| Caller | Credential | Header | Can do |
|---|---|---|---|
| **Agent** (Claude Code hook, script, CI) | send-only key `ahk_…` + the account's public `hub_id` | `Authorization: Basic base64(hub_id:key)` | create / read / cancel **its own** asks; send notices; set presence. **Never** answer, never manage keys/devices (P11) |
| **Device** (the phone/watch app) | device credential `dvc_…` | `Authorization: Bearer dvc_…` | see pushed asks, answer, manage keys / devices / account |
| **Public** | — | — | `GET /healthz`, `GET /readyz`, `GET /v1/capabilities`, `POST /v1/register`, `GET`/`POST /d/…` (signed link) |

`hub_id` is shown as `K7M2-9QXR-4T3` (10 Crockford-base32 characters + 1 check character); dashes, case and the look-alikes O/I/L are normalised. It only routes — it grants nothing.

Credentials never go in a URL or query string.

### Errors

```json
{ "error": { "code": "paused", "message": "this account is paused (approve off)" }, "state": { … } }
```

`state` is present when the caller's view of an ask is stale (409) so it can re-render without another round trip. 429 and some 4xx carry `Retry-After`.

| Status | `code` | Meaning |
|---|---|---|
| 400 | `invalid_request`, `payload_hash_mismatch` | malformed or out-of-range input; `message` says which field |
| 401 | `unauthorized` | **one identical answer** for unknown hub id, wrong key, revoked key, deleted account (so nobody can probe which part was wrong). Carries `WWW-Authenticate`. Only *failures* are rate-limited (per source address and per hub id), so a valid credential is never refused because someone else guessed wrong; behind a reverse proxy run the hub with `HUB_TRUST_PROXY=1` so the address is the client's, not the proxy's |
| 403 | `forbidden`, `scope`, `key_paused`, `bad_nonce`, `bad_signature`, `needs_device`, `registration_closed` | authenticated, but not allowed. `forbidden` = a *valid* credential of the wrong kind (an agent key on a device endpoint, or the reverse) |
| 404 | `not_found` | no such ask **or** it belongs to someone else (the two cases are indistinguishable) |
| 409 | `paused`, `already_<status>`, `version_conflict`, `waiter_conflict`, `channel_unavailable` | state conflict; first writer wins |
| 424 | `undeliverable` | `require_delivery` was set and no device/channel is reachable; `state` holds the ask (status `undeliverable`) |
| 429 | `rate_limited`, `slow_down`, `too_many_waiters`, quota codes | back off for `Retry-After` seconds |

**What a client must do with errors is part of the contract.** Hook adapters treat *every* non-success as "no opinion" and fall back to the harness's local prompt (Unstick is an assist, not a gate). They never deny because of an error.

## 2. Asks

An **ask** is a question for a human. Types: `approval` (allow / deny), `choice` (pick 1..n), `text` (free text), `notify` (one-way notice).

### Status machine

```
pending ─┬─► answered      a human answered (answer.action = accept | decline | defer)
         ├─► expired       ttl elapsed with no answer
         ├─► cancelled     status_reason ∈ agent · answered_locally · session_ended · agent_gone ·
         │                 key_revoked · key_paused · device_revoked · account_deleted
         ├─► superseded    a newer ask `replaces` it
         └─► undeliverable nobody reachable (only with require_delivery)
```

All states except `pending` are terminal. Every transition bumps the ask's `version` and the account's `seq`. `defer` ("decide later / ask me at the computer") is an *answered* ask with `answer.action = "defer"`; agents must treat it as "no decision".

### `POST /v1/asks` — create (agent)

```jsonc
{
  "type": "approval",                  // approval (default) | choice | text | notify
  "title": "Bash: terraform apply",    // required, ≤200 chars after sanitising
  "body": "claude-code@mac · infra",   // optional context, ≤4000
  "source": "hook",                    // hook | mcp | api — SELF-declared; the phone labels it "由「key 名」自述"
  "risk": "low",                       // low | medium | high — can only be RAISED by the server's classifier, never lowered
  "action": {                          // approval only; at least one of command | detail | tool
    "kind": "bash",                    // bash | patch | tool | other
    "tool": "Bash", "command": "terraform apply", "cwd": "/work/infra", "detail": "…"
  },
  "options": [                         // approval: optional (default: allow/deny); choice: 2..10 required
    { "id": "allow", "label": "批准", "effect": "allow", "style": "primary" },
    { "id": "deny",  "label": "拒绝", "effect": "deny",  "style": "destructive", "stop": false }
  ],                                   // label ≤12 characters (Watch-sized) or the request is rejected
  "multi": false, "min": 1, "max": 2,  // choice only
  "text": { "max_len": 200, "min_len": 0, "pattern": "^[A-Z]+-\\d+$" },   // text only
  "allow_comment": false,              // approvals always allow a comment
  "thread": "<session id>",            // groups asks of one agent session
  "corr": "<correlation key>",         // opaque; the CLI uses sha256(session, tool, tool_input)
  "idempotency_key": "…",              // same key ⇒ same ask back (200, "deduplicated": true)
  "replaces": "ask_…",                 // supersede an older pending ask of the same key
  "ttl_sec": 300,                      // 10 .. 86400 (server cap)
  "max_total_sec": 330,                // how long the agent promises to wait at most (≥ ttl)
  "mode": "wait",                      // wait: agent holds a lease (renewed by every read) | async: fire and forget
  "require_delivery": true,            // fail fast with 424 when no device/channel is reachable
  "push_after_sec": 0,                 // 0..600; default: grace period (30 s) for source=hook approvals, else 0; away mode forces 0
  "meta": { "agent": "claude-code@mac" }   // ≤2000 bytes, shown as plain text
}
```

Rules worth knowing:

* Everything a human will read is **redacted** (tokens, keys, URL credentials…), stripped of control/bidi/zero-width characters, and truncated — the stored `payload_hash` is computed on the original action so the phone can show "this is exactly what will run".
* `auth` on an option (`none | unlock | biometric | app_only`) can only be *raised* above the floor the server derives from risk (high allow ⇒ `app_only`).
* Sending the same `idempotency_key` again returns the existing ask. Without a key, an identical pending approval (same key, same `payload_hash`, same `thread`) is reused instead of buzzing the phone twice.
* Limits: per-key rate and daily quota, pending asks per key and per account → `429` (the agent must fall back to its local prompt).
* `text.pattern` is matched like JavaScript's `RegExp.test` (anywhere in the answer, so anchor it with `^…$` to match the whole answer) and is evaluated as an [RE2](https://github.com/google/re2/wiki/Syntax) expression, in linear time. Look-ahead and back-references are not available and are rejected with `400`, as are invalid patterns and ones with a quantified group that itself contains a quantifier, such as `(a+)+`.

**Responses**

* `201` new ask, `200` existing ask (idempotent replay / dedupe) — body is the **agent view**:

```jsonc
{
  "id": "ask_7K3M…",                 // ask_ + 128 random bits (26 base32 chars)
  "type": "approval", "status": "pending", "status_reason": null, "version": 1,
  "binding_code": "K7",              // 2 chars, also on the phone: "is this the question I'm looking at?"
  "risk": "high", "title": "…", "payload_hash": "sha256:…", "thread": "…",
  "created_at": "…", "expires_at": "…", "ttl_remaining_sec": 300,
  "interval": 5,                     // pending only: poll no faster than this when not long-polling
  "answer": null,                    // once answered: {action, comment, option_ids, text, reason, stop, by, via, at, …}
  "delivery": { "deferred_until": "…" }   // create response only: when the push is due (grace period), or the push result
}
```

* `409 paused` — the account's pause switch is on · `403 key_paused` · `403 scope` (notify-only key asking) · `424 undeliverable` · `429 …`

### `POST /v1/notify` — one-way notice (agent)

`{"title", "body"?, "level": "info|warn|urgent", "thread"?, …}`. `level` maps to risk (`low|medium|high`); `urgent` may break through Focus. Always `mode: async`, default ttl 3600. Works with **notify-only** keys, which cannot create any other kind of ask.

### `GET /v1/asks/{id}` — read / long-poll (agent, own asks only)

* `?wait=N` (max 50) holds the connection until the ask changes or N seconds pass, then returns the current view. Re-issue immediately for as long as `status` is `pending`.
* `?waiter=<stable id>` identifies the poller: **one** poller per ask; the same id reconnecting takes over, a different id gets `409 waiter_conflict`.
* Every read — and every held connection — renews the lease (60 s). A `mode: wait` ask nobody has read for a whole lease is cancelled as `agent_gone`.
* Without `wait`, polling faster than `interval` gets `429 slow_down` (the interval grows by 5 s each time).

### `GET /v1/asks` — list

* Agent: its own asks. `?status=pending` (default) `&thread=` `&limit=`.
* Device: `?status=pending|answered|…`, or `?after_seq=N` for incremental sync → `{asks, user_seq, has_more, next_seq}`. **Devices only ever see asks that have been pushed** (after the grace period, or immediately in away mode); an ask answered locally during the grace period is never shown or pushed at all.

### `POST /v1/asks/{id}/cancel` — withdraw (agent)

`{"reason": "agent | answered_locally | session_ended | agent_gone"}` (closed set; any other value is `400 invalid_request`). Idempotent: cancelling a settled ask returns its current state. If the ask had already reached the phone, the phone gets a quiet "resolved" replacement notification and the prompt turns into "handled on the computer".

### `POST /v1/asks/{id}/ack` — acknowledge a notice (agent)

### `POST /v1/asks/{id}/answer` — answer (device)

```jsonc
{
  "nonce": "…",                  // from GET /v1/asks/{id}; binds the answer to this exact ask
  "action": "accept",            // accept | decline | defer
  "option_id": "allow",          // approval accept/decline, single choice   (option_ids for multi choice)
  "text": "ENG-1234",            // text asks
  "comment": "go ahead",         // ≤500, approvals (and asks with allow_comment)
  "reason": "scope",             // decline only: scope | args | env
  "stop": false,                 // decline only: "and stop the agent"
  "expected_version": 3,         // optional optimistic check → 409 version_conflict + fresh state
  "idempotency_key": "…",        // same device + same key replays the stored result
  "via": "app", "by": "iphone"   // provenance: notification | app | siri | link
}
```

First valid answer wins; everyone else gets `409 already_<status>` with the winning state. An answer to an expired ask (or one the agent has abandoned) is refused and recorded as a *late answer* in the audit trail. A phone approval is always **allow once** — there are no grants or standing rules.

### `POST /v1/asks/{id}/receipts` — `{ "kind": "delivered" | "seen" }` (device)

### `POST /d/{ask}/{option}?s=<signature>` — one-time decision link (public)

Used by the transitional ntfy channel. The signature binds (ask, option, nonce); only approvals up to `HUB_LINK_MAX_RISK` (default `medium`) can be answered this way — `high` risk asks answer `403 needs_device`.

A link can be opened by anything — mail scanners, chat previews, browsers prefetching — so **opening it decides nothing**:

* `GET /d/{ask}/{option}?s=…` returns a small HTML confirmation page (what is being approved, risk, binding code, expiry) with one `<form method="post">` button. No state or audit row changes. Every shown string is HTML-escaped; the page carries `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'` (no scripts at all), `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`. A bad signature is a `403` page without a button; an answered, expired, high-risk or non-approval ask shows a one-line explanation and no button.
* `POST` to the same URL answers. With `Accept: text/html` (the form on the confirmation page) the result is an HTML page — also for errors (`403`, `409 already_answered`/`already_expired`); anything else gets JSON.
* A link is invalid (`403 bad_signature`) until the ask has actually been pushed, and it only ever works for its own ask: the signature covers the ask id, option id and the ask's private nonce.

## 3. Account

| | |
|---|---|
| `POST /v1/register` *(public)* | Body `{device_name?, apns_token?, apns_env?}` (+ header `x-register-token` if the server demands an invitation). `201` → `{hub_id, agent_key:{id,name,scope,secret}, device:{id,credential}}`. **Secrets are shown once.** Rate-limited per address; closed with `HUB_REGISTRATION=closed` |
| `GET /v1/me` | Agent: hub id, own key, paused/away, channels. Device: also keys, devices (each with `current: true` for the device that is asking), usage |
| `DELETE /v1/me` *(device)* | Deletes the account and everything under it (cascade); open long-polls are woken |
| `POST /v1/pause` *(device)* | `{paused: bool}` — account-wide off switch: new asks get `409 paused` and hooks fall back to local prompts |
| `PUT /v1/presence` *(device or ask-scope key)* | `{away: bool, for_sec?: 60..604800}` — away ⇒ no grace period. Grants nothing, so agents may set it |
| `PUT /v1/prefs` *(device only)* | `{announce: bool}` — every question the human can answer (approval, choice, text) is pushed as **time-sensitive**, so Siri reads it out on AirPods and it breaks through Focus. Default off (only high risk is time-sensitive). Returned as `announce` by `GET /v1/me`. An agent key cannot set it (403) |
| `PUT /v1/channels/ntfy` *(device)* | `{topic}`, `{topic: null}` or `{generate: true}` — transitional push channel. The topic is a bearer secret (anyone who knows it can read your questions), so it must be 24–64 chars `[A-Za-z0-9_-]` and **unique** across accounts (`409 topic_in_use`). `{generate: true}` makes the hub pick one with 128 random bits and returns `{ok, topic}` |
| `GET/POST /v1/keys` *(device)* | list / create `{name, scope: ask\|notify_only, rate_per_min?, daily_quota?}` |
| `POST /v1/keys/{id}/rotate` | new secret, old one valid for 24 h more |
| `POST /v1/keys/{id}/pause` | `{paused: bool}`; pausing cancels the key's queued asks |
| `DELETE /v1/keys/{id}` | revoke; queued asks cancelled (`key_revoked`) |
| `GET/PUT /v1/devices`, `DELETE /v1/devices/{id}` | manage devices / APNs tokens (the last device cannot be removed). The list marks the asking device with `current: true` |

### `POST /v1/test-request` — send yourself a sample ask *(device only)*

Body (optional): `{ "type": "approval" | "choice" | "text", "lang": "en" | "zh" }`; `type` defaults to `approval`. `lang` (a BCP 47 tag such as `en-US` or `zh-Hans` also works) is the language the sample is written in: the app sends the language of its own interface, so an English reviewer does not get Chinese text from a Chinese-default hub. Without it, or for any other language, the sample follows `HUB_LANG`. The hub creates a sample ask for **this account's own devices** and pushes it
through the normal path, so a person (and App Review) can try the notification buttons, the Watch, the AirPods read-out and the in-app list without an agent.
The ask is attributed to a built-in sender called **Unstick test**: a key that was born revoked, so no secret exists for it, nothing can authenticate as it,
and it is not in the key list. Samples are low risk, `mode: async` (no agent lease, so they are not cancelled as `agent_gone`), expire after 10 minutes, and
nothing is ever run: the answer is only recorded. Answers: `201` with the ask (agent view); `200` with `deduplicated: true` (and the existing ask) if a
sample of that type is still waiting, so pressing the button twice does not pile requests onto the phone; `400` unknown type; `403` agent credentials; `409 paused`; `429 rate_limited` (default 30 per account per hour, `HUB_TEST_REQUESTS_PER_HOUR`).

### Push content

What the hub puts in an APNs push is a server setting, `HUB_PUSH_CONTENT`:

* **`minimal` (default)** — Apple (and, for self-hosting, a relay) only see an ask id and a generic line. `aps.alert` is `{title: "Unstick", body: "有新的请求，点开查看"}`, `aps.category` is the **open-only** `ASK_OPEN`, `aps.mutable-content` is `1`, and there is no `thread-id`. `hub` carries routing metadata: `{v, id, type, nonce, risk, code, expires_at, min: true, category, reminder?}`. `hub.category` is the category the notification **should end up with** (`APPROVAL`, `APPROVAL_UNLOCK`, `APPROVAL_HIGH`, `ASK_OPEN`). The app's notification extension fetches `GET /v1/asks/{id}` with the device credential, builds the real title/subtitle/body (`ios/Shared/NotificationRenderer.swift`, identical to the hub's own text) and only then switches to `hub.category`. If it cannot fetch, the human sees the generic text with "open" only, never an Approve button on something they cannot read. The "already handled" replacement carries the outcome line only (no key name, no title).
* **`full`** — the same text and category go in the push itself (the original behaviour). Use it only if you operate the hub for yourself and do not run the extension.

Risk (`interruption-level`) and ids are metadata, not content, and stay in the push in both modes.

## 4. Discovery and health

* `GET /healthz` → `{ok: true}` (liveness: the process is up; it does not look at the database)
* `GET /readyz` → `{ok: true}`, or `503 {ok: false, error}` when this instance should not receive traffic (database unreachable, schema too old, wake-up listener down, shutting down). For load balancers and Kubernetes readiness probes; the Go hub only.
* `GET /v1/capabilities` → supported types, limits (`ttl_sec`, `option_label`, `rate_per_min`, `long_poll_max_sec`…), `registration: open|closed`, `server_time`.

## 5. Identifiers

| | Format |
|---|---|
| hub id | 10 Crockford base32 + 1 check char (`K7M2-9QXR-4T3`) |
| ask | `ask_` + 26 base32 (128 bits) |
| key / device | `key_` / `dev_` + 20 base32 |
| agent key / device credential | `ahk_…` / `dvc_…` (256 bits) |
| binding code | 2 characters from an alphabet without `0 1 I O L` |

## 6. Hook adapter contract (what `approve hook …` does)

| Harness event | CLI | Hub traffic |
|---|---|---|
| Claude `PermissionRequest` / Codex `PermissionRequest` | `approve hook claude` / `codex` | `POST /v1/asks` (`source: hook`, `thread` = session, `corr` = hash(session, tool, input), `require_delivery`) → long-poll → print **allow**/**deny** only for an explicit human accept/decline; everything else prints nothing |
| Any tool named `mcp__unstick__*` / `mcp__approval-hub__*` | same hooks | none: the hub's own tools ask the human themselves (A16) |
| Claude `PostToolUse` | `approve hook claude-post` | none if nothing is pending locally; else `POST …/cancel` (`answered_locally`) |
| Claude `Stop` / `SessionEnd` | `approve hook claude-stop` | none if nothing is pending locally; else `POST …/cancel` (`session_ended`) for each |
| `SIGTERM` to the hook (local deny, hook timeout, `/exit`) | — | `POST …/cancel` (`answered_locally`) |

Hook exit code is always `0`. Local state lives under `${XDG_STATE_HOME:-~/.local/state}/approval-hub/` (`off` switch file, `pending/` files).

`approve register` creates an account and prints the agent key. It refuses to run without a terminal, or when it detects an agent environment (`CLAUDECODE`, `CLAUDE_CODE_*`, `CODEX_*`), unless `APPROVAL_HUB_ALLOW_REGISTER=1`; and the device credential — the one that can answer — is never printed unless `--show-device-credential` is given. Accounts are meant to be created from the phone app; this command exists for tests and self-hosting.

Limitation worth knowing: an agent that can rewrite its own hook configuration can point the hook somewhere else. The hooks are a convenience for the human, not a sandbox boundary around the agent.

-- +goose Up
-- Multi-tenant from the first table: every row hangs off users(id) with ON DELETE CASCADE, so "delete my account" is one
-- DELETE and nothing can be left behind. Times are milliseconds since the Unix epoch (bigint) like the wire logic expects.

CREATE TABLE users (
    id           text PRIMARY KEY,
    hub_id       text NOT NULL UNIQUE,            -- public routing id (not a secret), 11 chars incl. check char
    created_at   bigint NOT NULL,
    seq          bigint NOT NULL DEFAULT 0,       -- last change sequence handed out (device incremental sync)
    paused       boolean NOT NULL DEFAULT false,  -- hub-side "approve off" for this user
    away         boolean NOT NULL DEFAULT false,  -- away mode: no grace period, push immediately
    away_until   bigint,
    announce     boolean NOT NULL DEFAULT false,  -- every answerable ask is time-sensitive
    last_seen_at bigint
);

CREATE TABLE devices (
    id           text PRIMARY KEY,
    user_id      text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text,
    cred_hash    text NOT NULL UNIQUE,
    apns_token   text,
    apns_env     text CHECK (apns_env IS NULL OR apns_env IN ('sandbox', 'production')),
    created_at   bigint NOT NULL,
    last_seen_at bigint,
    revoked_at   bigint
);
CREATE INDEX devices_user ON devices(user_id);

CREATE TABLE keys (
    id              text PRIMARY KEY,
    user_id         text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name            text NOT NULL,
    scope           text NOT NULL CHECK (scope IN ('ask', 'notify_only')),
    hash            text NOT NULL UNIQUE,
    prev_hash       text,                          -- old secret stays valid until prev_expires_at (rotation overlap)
    prev_expires_at bigint,
    rate_per_min    integer,
    daily_quota     integer,
    paused          boolean NOT NULL DEFAULT false,
    created_at      bigint NOT NULL,
    last_used_at    bigint,
    last_used_ip    text,
    revoked_at      bigint
);
CREATE INDEX keys_user ON keys(user_id);
CREATE INDEX keys_prev ON keys(prev_hash) WHERE prev_hash IS NOT NULL;

CREATE TABLE asks (
    id               text PRIMARY KEY,
    user_id          text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key_id           text NOT NULL REFERENCES keys(id) ON DELETE CASCADE,
    type             text NOT NULL CHECK (type IN ('approval', 'choice', 'text', 'notify')),
    source           text NOT NULL,                -- what the caller CLAIMS (hook|mcp|api); the UI always shows the key name
    status           text NOT NULL CHECK (status IN ('pending', 'answered', 'expired', 'cancelled', 'superseded', 'undeliverable')),
    status_reason    text,
    version          integer NOT NULL DEFAULT 1,
    seq              bigint NOT NULL,
    title            text NOT NULL,
    body             text,
    risk             text NOT NULL,
    action           jsonb,                         -- redacted/cleaned for display
    options          jsonb,
    spec             jsonb,                         -- {multi,min,max} | {text:{…}}
    allow_comment    boolean NOT NULL DEFAULT false,
    thread           text,
    replaces         text,
    idem_key         text,
    payload_hash     text,
    corr             text,                          -- hook correlation key (session+tool+input hash)
    challenge        text,
    binding_code     text NOT NULL,
    nonce            text NOT NULL,
    meta             jsonb,
    flags            jsonb,
    mode             text NOT NULL DEFAULT 'wait',
    require_delivery boolean NOT NULL DEFAULT false,
    ttl_sec          integer NOT NULL,
    max_total_sec    integer NOT NULL,
    push_after_sec   integer NOT NULL,
    created_at       bigint NOT NULL,
    expires_at       bigint NOT NULL,
    push_at          bigint NOT NULL,
    pushed_at        bigint,                        -- set when the ask became visible to the user's devices
    reminded_at      bigint,
    delivered_at     bigint,
    seen_at          bigint,
    lease_until      bigint,
    acked_at         bigint,
    resolved_at      bigint,
    answer           jsonb,
    late_answers     jsonb                          -- audit only, never takes effect
);
CREATE UNIQUE INDEX asks_idem ON asks(key_id, idem_key) WHERE idem_key IS NOT NULL;
CREATE INDEX asks_user_status ON asks(user_id, status);
CREATE INDEX asks_user_seq ON asks(user_id, seq);
CREATE INDEX asks_key_status ON asks(key_id, status);
CREATE INDEX asks_expiry ON asks(status, expires_at);
CREATE INDEX asks_push ON asks(status, push_at) WHERE pushed_at IS NULL;
CREATE INDEX asks_lease ON asks(status, lease_until) WHERE lease_until IS NOT NULL;
CREATE INDEX asks_thread ON asks(key_id, thread, status);

CREATE TABLE audit (
    id      bigserial PRIMARY KEY,
    ts      bigint NOT NULL,
    user_id text REFERENCES users(id) ON DELETE CASCADE,
    ask_id  text,
    event   text NOT NULL,
    actor   text,
    data    jsonb
);
CREATE INDEX audit_ask ON audit(ask_id);
CREATE INDEX audit_user ON audit(user_id, id);

-- +goose Down
DROP TABLE audit, asks, keys, devices, users;

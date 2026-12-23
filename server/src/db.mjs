import { DatabaseSync } from 'node:sqlite';

export const SCHEMA_VERSION = 2;

/**
 * Multi-tenant from the first table (P10): every row hangs off users(id) with ON DELETE CASCADE,
 * so "delete my account" (F10) is one DELETE and nothing can be left behind.
 */
const SCHEMA = `
CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT NOT NULL);

CREATE TABLE IF NOT EXISTS users(
  id          TEXT PRIMARY KEY,
  hub_id      TEXT NOT NULL UNIQUE,      -- public routing id (not a secret), 11 chars incl. check char
  created_at  INTEGER NOT NULL,
  seq         INTEGER NOT NULL DEFAULT 0, -- last change sequence handed out (device incremental sync)
  paused      INTEGER NOT NULL DEFAULT 0, -- hub-side "approve off" for this user
  away        INTEGER NOT NULL DEFAULT 0, -- away mode: no grace period, push immediately
  away_until  INTEGER,
  announce    INTEGER NOT NULL DEFAULT 0, -- every answerable ask is time-sensitive (Siri reads it through AirPods; breaks through Focus). v2
  ntfy_topic  TEXT,                       -- optional transitional text channel
  last_seen_at INTEGER
);

CREATE TABLE IF NOT EXISTS devices(
  id           TEXT PRIMARY KEY,
  user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         TEXT,
  cred_hash    TEXT NOT NULL UNIQUE,
  apns_token   TEXT,
  apns_env     TEXT CHECK(apns_env IS NULL OR apns_env IN ('sandbox','production')),
  created_at   INTEGER NOT NULL,
  last_seen_at INTEGER,
  revoked_at   INTEGER
);
CREATE INDEX IF NOT EXISTS devices_user ON devices(user_id);

CREATE TABLE IF NOT EXISTS keys(
  id              TEXT PRIMARY KEY,
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name            TEXT NOT NULL,
  scope           TEXT NOT NULL CHECK(scope IN ('ask','notify_only')),
  hash            TEXT NOT NULL UNIQUE,
  prev_hash       TEXT,                    -- old secret stays valid until prev_expires_at (rotation overlap)
  prev_expires_at INTEGER,
  rate_per_min    INTEGER,
  daily_quota     INTEGER,
  paused          INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL,
  last_used_at    INTEGER,
  last_used_ip    TEXT,
  revoked_at      INTEGER
);
CREATE INDEX IF NOT EXISTS keys_user ON keys(user_id);
CREATE INDEX IF NOT EXISTS keys_prev ON keys(prev_hash) WHERE prev_hash IS NOT NULL;

CREATE TABLE IF NOT EXISTS asks(
  id             TEXT PRIMARY KEY,
  user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  key_id         TEXT NOT NULL REFERENCES keys(id) ON DELETE CASCADE,
  type           TEXT NOT NULL CHECK(type IN ('approval','choice','text','notify')),
  source         TEXT NOT NULL,            -- what the caller CLAIMS (hook|mcp|api); the UI always shows the key name
  status         TEXT NOT NULL CHECK(status IN ('pending','answered','expired','cancelled','superseded','undeliverable')),
  status_reason  TEXT,
  version        INTEGER NOT NULL DEFAULT 1,
  seq            INTEGER NOT NULL,
  title          TEXT NOT NULL,
  body           TEXT,
  risk           TEXT NOT NULL,
  action         TEXT,                     -- JSON, redacted/cleaned for display
  options        TEXT,                     -- JSON
  spec           TEXT,                     -- JSON: {multi,min,max} | {text:{...}}
  allow_comment  INTEGER NOT NULL DEFAULT 0,
  thread         TEXT,
  replaces       TEXT,
  idem_key       TEXT,
  payload_hash   TEXT,
  corr           TEXT,                     -- hook correlation key (session+tool+input hash)
  challenge      TEXT,
  binding_code   TEXT NOT NULL,
  nonce          TEXT NOT NULL,
  meta           TEXT,
  flags          TEXT,
  mode           TEXT NOT NULL DEFAULT 'wait',
  require_delivery INTEGER NOT NULL DEFAULT 0,
  ttl_sec        INTEGER NOT NULL,
  max_total_sec  INTEGER NOT NULL,
  push_after_sec INTEGER NOT NULL,
  created_at     INTEGER NOT NULL,
  expires_at     INTEGER NOT NULL,
  push_at        INTEGER NOT NULL,
  pushed_at      INTEGER,                  -- set when the ask became visible to the user's devices
  reminded_at    INTEGER,
  delivered_at   INTEGER,
  seen_at        INTEGER,
  lease_until    INTEGER,
  acked_at       INTEGER,
  resolved_at    INTEGER,
  answer         TEXT,                     -- JSON
  late_answers   TEXT                      -- JSON array; audit only, never takes effect
);
CREATE UNIQUE INDEX IF NOT EXISTS asks_idem ON asks(key_id, idem_key) WHERE idem_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS asks_user_status ON asks(user_id, status);
CREATE INDEX IF NOT EXISTS asks_user_seq ON asks(user_id, seq);
CREATE INDEX IF NOT EXISTS asks_key_status ON asks(key_id, status);
CREATE INDEX IF NOT EXISTS asks_expiry ON asks(status, expires_at);
CREATE INDEX IF NOT EXISTS asks_push ON asks(status, push_at) WHERE pushed_at IS NULL;
CREATE INDEX IF NOT EXISTS asks_lease ON asks(status, lease_until) WHERE lease_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS asks_thread ON asks(key_id, thread, status);

CREATE TABLE IF NOT EXISTS audit(
  id      INTEGER PRIMARY KEY AUTOINCREMENT,
  ts      INTEGER NOT NULL,
  user_id TEXT REFERENCES users(id) ON DELETE CASCADE,
  ask_id  TEXT,
  event   TEXT NOT NULL,
  actor   TEXT,
  data    TEXT
);
CREATE INDEX IF NOT EXISTS audit_ask ON audit(ask_id);
CREATE INDEX IF NOT EXISTS audit_user ON audit(user_id, id);
`;

export function openDb(path = ':memory:') {
  const db = new DatabaseSync(path);
  db.exec('PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000; PRAGMA foreign_keys = ON; PRAGMA synchronous = NORMAL;');
  db.exec(SCHEMA);
  const have = Number(getMeta(db, 'schema_version') ?? 0);
  if (have > SCHEMA_VERSION) {
    throw new Error(`database schema v${have} is newer than this server (v${SCHEMA_VERSION}); refusing to start`);
  }
  // Migrations are additive (D9). A fresh database already has every column, so each step first checks it is missing.
  if (have < 2 && !db.prepare('PRAGMA table_info(users)').all().some((c) => c.name === 'announce')) {
    db.exec('ALTER TABLE users ADD COLUMN announce INTEGER NOT NULL DEFAULT 0');
  }
  setMeta(db, 'schema_version', String(SCHEMA_VERSION));
  return db;
}

export function getMeta(db, k) {
  return db.prepare('SELECT v FROM meta WHERE k = ?').get(k)?.v;
}
export function setMeta(db, k, v) {
  db.prepare('INSERT INTO meta(k, v) VALUES(?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v').run(k, v);
}

const depth = new WeakMap();

/** Run fn inside one SQLite transaction (nested calls join the outer one). fn must be synchronous. */
export function tx(db, fn) {
  const d = depth.get(db) ?? 0;
  if (d > 0) return fn();
  db.exec('BEGIN IMMEDIATE');
  depth.set(db, 1);
  try {
    const out = fn();
    db.exec('COMMIT');
    return out;
  } catch (e) {
    db.exec('ROLLBACK');
    throw e;
  } finally {
    depth.set(db, 0);
  }
}

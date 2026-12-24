import { randomBytes } from 'node:crypto';
import { tx } from './db.mjs';
import { TEST_SENDER_NAME } from './testrequest.mjs';
import { safeText } from './sanitize.mjs';
import {
  HubError, base32, formatHubId, iso, newAgentKey, newDeviceCredential, newHubId, newId, normalizeHubId, sha256,
} from './util.mjs';

const ROTATION_OVERLAP_MS = 24 * 3600 * 1000; // old key keeps working for 24 h after a rotation (D11)

/**
 * Users, devices and send-keys (3.7).
 *
 *   hub_id      routing only, not a secret
 *   agent key   `ahk_…`, Basic hub_id:key — create/read/cancel its OWN asks, nothing else (P11)
 *   device cred `dvc_…`, Bearer — answer asks, manage keys/devices/account
 *
 * Authentication failures of every kind return null here and become one identical 401 in the HTTP layer.
 */
export class Accounts {
  constructor(db, { now = Date.now, store, cfg }) {
    this.db = db;
    this.now = now;
    this.store = store;
    this.cfg = cfg;
  }

  // ───────────────────────── sign-up ─────────────────────────

  /** Self-service account: a user, a primary send-key, and the first device credential. Secrets are returned ONCE. */
  register({ deviceName, apnsToken, apnsEnv, keyName = 'default' } = {}) {
    return tx(this.db, () => {
      const now = this.now();
      const userId = newId('usr');
      let hubId;
      for (let i = 0; i < 20; i++) {
        hubId = newHubId();
        if (!this.db.prepare('SELECT 1 FROM users WHERE hub_id = ?').get(hubId)) break;
      }
      this.db.prepare('INSERT INTO users(id, hub_id, created_at, last_seen_at) VALUES(?,?,?,?)').run(userId, hubId, now, now);
      const key = this.#insertKey(userId, { name: keyName, scope: 'ask' }, now);
      const device = this.#insertDevice(userId, { name: deviceName, apnsToken, apnsEnv }, now);
      this.store.audit(userId, null, 'registered', 'system');
      return {
        user: this.store.user(userId),
        hub_id: formatHubId(hubId),
        key: { id: key.id, name: key.name, scope: key.scope, secret: key.secret },
        device: { id: device.id, credential: device.credential },
      };
    });
  }

  #insertKey(userId, { name, scope = 'ask', ratePerMin = null, dailyQuota = null }, now) {
    const secret = newAgentKey();
    const id = newId('key');
    this.db
      .prepare('INSERT INTO keys(id, user_id, name, scope, hash, rate_per_min, daily_quota, created_at) VALUES(?,?,?,?,?,?,?,?)')
      .run(id, userId, name, scope, sha256(secret), ratePerMin, dailyQuota, now);
    return { id, name, scope, secret };
  }

  /**
   * The sender of the app's "send a test request". A key that was born revoked: nobody holds a secret for it, nothing can ever
   * authenticate as it and the key list does not show it, but an ask needs a key to be attributed to ("Unstick test").
   */
  testSender(user) {
    const marker = `internal:test-sender:${user.id}`; // not a SHA-256 hex digest, so no credential can ever hash to it
    return tx(this.db, () => {
      const have = this.db.prepare('SELECT * FROM keys WHERE user_id = ? AND hash = ?').get(user.id, marker);
      if (have) return have;
      const id = newId('key');
      const now = this.now();
      this.db
        .prepare('INSERT INTO keys(id, user_id, name, scope, hash, created_at, revoked_at) VALUES(?,?,?,?,?,?,?)')
        .run(id, user.id, TEST_SENDER_NAME, 'ask', marker, now, now);
      return this.db.prepare('SELECT * FROM keys WHERE id = ?').get(id);
    });
  }

  #insertDevice(userId, { name, apnsToken, apnsEnv }, now) {
    const credential = newDeviceCredential();
    const id = newId('dev');
    this.db
      .prepare('INSERT INTO devices(id, user_id, name, cred_hash, apns_token, apns_env, created_at, last_seen_at) VALUES(?,?,?,?,?,?,?,?)')
      .run(id, userId, name ?? null, sha256(credential), apnsToken ?? null, apnsEnv ?? null, now, now);
    return { id, credential };
  }

  // ───────────────────────── authentication ─────────────────────────

  /** `Authorization: Basic base64(hub_id:key)` → {user, key} or null. Same work for hit and miss. */
  authAgent(header, ip) {
    const m = /^Basic\s+([A-Za-z0-9+/=_-]+)$/i.exec(header || '');
    let hubId = null;
    let secret = '';
    if (m) {
      const dec = Buffer.from(m[1], 'base64').toString('utf8');
      const i = dec.indexOf(':');
      if (i > 0) {
        hubId = normalizeHubId(dec.slice(0, i));
        secret = dec.slice(i + 1);
      }
    }
    const hash = sha256(secret);
    const now = this.now();
    const user = hubId ? this.db.prepare('SELECT * FROM users WHERE hub_id = ?').get(hubId) : undefined;
    const key = user
      ? this.db
          .prepare(
            `SELECT * FROM keys WHERE user_id = ? AND revoked_at IS NULL AND (hash = ? OR (prev_hash = ? AND prev_expires_at > ?))`,
          )
          .get(user.id, hash, hash, now)
      : undefined;
    // The secret is a 256-bit random value looked up by its SHA-256, so there is no useful timing signal;
    // hit and miss do the same work and the HTTP layer returns one identical 401 for every failure (F2).
    if (!key || !secret.startsWith('ahk_')) return { ok: false, hubId };
    if (!key.last_used_at || now - key.last_used_at > 60_000) {
      this.db.prepare('UPDATE keys SET last_used_at = ?, last_used_ip = ? WHERE id = ?').run(now, ip ?? null, key.id);
      this.db.prepare('UPDATE users SET last_seen_at = ? WHERE id = ?').run(now, user.id);
    }
    return { ok: true, kind: 'agent', user, key, hubId };
  }

  /** `Authorization: Bearer dvc_…` → {user, device} or null. */
  authDevice(header) {
    const m = /^Bearer\s+(dvc_[A-Za-z0-9_-]{20,})$/.exec(header || '');
    const hash = sha256(m ? m[1] : '');
    const device = m ? this.db.prepare('SELECT * FROM devices WHERE cred_hash = ? AND revoked_at IS NULL').get(hash) : undefined;
    if (!device) return { ok: false };
    const now = this.now();
    if (!device.last_seen_at || now - device.last_seen_at > 60_000) {
      this.db.prepare('UPDATE devices SET last_seen_at = ? WHERE id = ?').run(now, device.id);
      this.db.prepare('UPDATE users SET last_seen_at = ? WHERE id = ?').run(now, device.user_id);
    }
    return { ok: true, kind: 'device', user: this.store.user(device.user_id), device };
  }

  // ───────────────────────── keys ─────────────────────────

  #keyName(name) {
    const t = safeText(typeof name === 'string' ? name.trim() : '', 64).text;
    if (!t) throw new HubError(400, 'invalid_request', 'name is required (1..64 characters)');
    return t;
  }

  createKey(user, { name, scope = 'ask', ratePerMin, dailyQuota }) {
    if (!['ask', 'notify_only'].includes(scope)) throw new HubError(400, 'invalid_request', 'scope must be ask|notify_only');
    const n = this.#keyName(name);
    for (const [v, nm] of [[ratePerMin, 'rate_per_min'], [dailyQuota, 'daily_quota']]) {
      if (v !== undefined && v !== null && (!Number.isInteger(v) || v < 1 || v > 100_000)) throw new HubError(400, 'invalid_request', `${nm} must be an integer in 1..100000`);
    }
    return tx(this.db, () => {
      const live = this.db.prepare('SELECT name FROM keys WHERE user_id = ? AND revoked_at IS NULL').all(user.id);
      if (live.length >= this.cfg.maxKeysPerUser) throw new HubError(429, 'too_many_keys', `at most ${this.cfg.maxKeysPerUser} active keys`);
      if (live.some((k) => k.name === n)) throw new HubError(409, 'name_taken', 'a key with this name already exists');
      const k = this.#insertKey(user.id, { name: n, scope, ratePerMin: ratePerMin ?? null, dailyQuota: dailyQuota ?? null }, this.now());
      this.store.audit(user.id, null, 'key_created', 'device', { key: n, scope });
      return k;
    });
  }

  #ownKey(user, id) {
    const k = this.db.prepare('SELECT * FROM keys WHERE id = ? AND user_id = ? AND revoked_at IS NULL').get(id, user.id);
    if (!k) throw new HubError(404, 'not_found', 'no such key');
    return k;
  }

  listKeys(user) {
    return this.db
      .prepare('SELECT * FROM keys WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at')
      .all(user.id)
      .map((k) => this.keyView(k));
  }

  keyView(k) {
    return {
      id: k.id,
      name: k.name,
      scope: k.scope,
      paused: !!k.paused,
      rate_per_min: k.rate_per_min,
      daily_quota: k.daily_quota,
      created_at: iso(k.created_at),
      last_used_at: iso(k.last_used_at),
      last_used_ip: k.last_used_ip,
      rotating_until: k.prev_expires_at && k.prev_expires_at > this.now() ? iso(k.prev_expires_at) : null,
    };
  }

  rotateKey(user, id) {
    return tx(this.db, () => {
      const k = this.#ownKey(user, id);
      const secret = newAgentKey();
      this.db
        .prepare('UPDATE keys SET hash = ?, prev_hash = ?, prev_expires_at = ? WHERE id = ?')
        .run(sha256(secret), k.hash, this.now() + ROTATION_OVERLAP_MS, id);
      this.store.audit(user.id, null, 'key_rotated', 'device', { key: k.name });
      return { id, name: k.name, secret, old_key_valid_until: iso(this.now() + ROTATION_OVERLAP_MS) };
    });
  }

  pauseKey(user, id, paused) {
    const k = this.#ownKey(user, id);
    this.db.prepare('UPDATE keys SET paused = ? WHERE id = ?').run(paused ? 1 : 0, id);
    this.store.audit(user.id, null, paused ? 'key_paused' : 'key_resumed', 'device', { key: k.name });
    if (paused) this.store.cancelAllForKey(id, 'key_paused');
    return this.keyView({ ...k, paused: paused ? 1 : 0 });
  }

  /** Revoking cancels everything the key still had queued (A7). */
  revokeKey(user, id) {
    const k = this.#ownKey(user, id);
    this.db.prepare('UPDATE keys SET revoked_at = ?, prev_hash = NULL, prev_expires_at = NULL WHERE id = ?').run(this.now(), id);
    this.store.audit(user.id, null, 'key_revoked', 'device', { key: k.name });
    this.store.cancelAllForKey(id, 'key_revoked');
  }

  // ───────────────────────── devices ─────────────────────────

  listDevices(user) {
    return this.db
      .prepare('SELECT * FROM devices WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at')
      .all(user.id)
      .map((d) => this.deviceInfo(d));
  }

  deviceInfo(d) {
    return {
      id: d.id,
      name: d.name,
      apns_env: d.apns_env,
      reachable: !!d.apns_token,
      created_at: iso(d.created_at),
      last_seen_at: iso(d.last_seen_at),
    };
  }

  setApnsToken(device, { apnsToken, apnsEnv, name }) {
    if (typeof apnsToken !== 'string' || !/^[0-9a-fA-F]{32,200}$/.test(apnsToken)) throw new HubError(400, 'invalid_request', 'apns_token must be a hex string');
    if (!['sandbox', 'production'].includes(apnsEnv)) throw new HubError(400, 'invalid_request', 'apns_env must be sandbox|production');
    const t = apnsToken.toLowerCase();
    tx(this.db, () => {
      // A token belongs to exactly one device: a reinstall/new login must not leave a stale duplicate delivering elsewhere.
      this.db.prepare('UPDATE devices SET apns_token = NULL, apns_env = NULL WHERE apns_token = ? AND id != ?').run(t, device.id);
      this.db
        .prepare('UPDATE devices SET apns_token = ?, apns_env = ?, name = COALESCE(?, name) WHERE id = ?')
        .run(t, apnsEnv, name ? safeText(String(name), 80).text : null, device.id);
    });
  }

  revokeDevice(user, id) {
    const d = this.db.prepare('SELECT * FROM devices WHERE id = ? AND user_id = ? AND revoked_at IS NULL').get(id, user.id);
    if (!d) throw new HubError(404, 'not_found', 'no such device');
    const left = this.db.prepare('SELECT COUNT(*) AS n FROM devices WHERE user_id = ? AND revoked_at IS NULL').get(user.id).n;
    if (left <= 1) throw new HubError(409, 'last_device', 'cannot revoke your only device; delete the account instead');
    this.db.prepare('UPDATE devices SET revoked_at = ?, apns_token = NULL WHERE id = ?').run(this.now(), id);
    this.store.audit(user.id, null, 'device_revoked', 'device', { device: id });
  }

  /** APNs said 410/BadDeviceToken: stop pushing to it (F9). */
  markUnreachable(apnsToken) {
    this.db.prepare('UPDATE devices SET apns_token = NULL WHERE apns_token = ?').run(apnsToken);
  }

  /** Reachable push targets for one user. Never accepts a target from the client (F7). */
  pushTargets(userId) {
    return this.db.prepare('SELECT * FROM devices WHERE user_id = ? AND revoked_at IS NULL AND apns_token IS NOT NULL').all(userId);
  }

  // ───────────────────────── account state ─────────────────────────

  setPaused(user, paused) {
    this.db.prepare('UPDATE users SET paused = ? WHERE id = ?').run(paused ? 1 : 0, user.id);
    this.store.audit(user.id, null, paused ? 'paused' : 'resumed', 'device');
    if (paused) {
      for (const k of this.db.prepare('SELECT id FROM keys WHERE user_id = ? AND revoked_at IS NULL').all(user.id)) this.store.cancelAllForKey(k.id, 'key_paused');
    }
  }

  /** Opt in to "every question I can answer is time-sensitive": Siri reads it out on AirPods, and it breaks through Focus. */
  setAnnounce(user, on) {
    this.db.prepare('UPDATE users SET announce = ? WHERE id = ?').run(on ? 1 : 0, user.id);
    this.store.audit(user.id, null, on ? 'announce_on' : 'announce_off', 'device');
  }

  announceFor(userId) {
    return !!this.db.prepare('SELECT announce FROM users WHERE id = ?').get(userId)?.announce;
  }

  setAway(user, away, forSec) {
    const until = away && forSec ? this.now() + forSec * 1000 : null;
    this.db.prepare('UPDATE users SET away = ?, away_until = ? WHERE id = ?').run(away ? 1 : 0, until, user.id);
    this.store.audit(user.id, null, away ? 'away_on' : 'away_off', 'client');
  }

  /**
   * The ntfy topic is the ONLY secret protecting the text channel (anyone who knows it can read the notifications and use
   * the decision links inside them), so it must be long and unique. `generateNtfyTopic` is the recommended way to get one.
   */
  setNtfyTopic(userId, topic) {
    if (topic !== null) {
      if (!/^[A-Za-z0-9_-]{24,64}$/.test(topic)) {
        throw new HubError(400, 'invalid_request', 'ntfy topic must be 24..64 of [A-Za-z0-9_-]; it works like a password, so let the hub generate one');
      }
      if (this.db.prepare('SELECT 1 FROM users WHERE ntfy_topic = ? AND id != ?').get(topic, userId)) {
        throw new HubError(409, 'topic_in_use', 'that ntfy topic is already in use');
      }
    }
    this.db.prepare('UPDATE users SET ntfy_topic = ? WHERE id = ?').run(topic, userId);
  }

  /** 128 random bits → a topic nobody can guess. */
  generateNtfyTopic(userId) {
    const topic = `unstick-${base32(randomBytes(16))}`;
    this.setNtfyTopic(userId, topic);
    return topic;
  }

  /** Account deletion (F10): one DELETE, everything cascades. Waiting agents get 404/401 on their next call and fall back. */
  deleteUser(user) {
    const waiting = this.db.prepare('SELECT id FROM asks WHERE user_id = ? AND status = ?').all(user.id, 'pending');
    this.db.prepare('DELETE FROM users WHERE id = ?').run(user.id);
    for (const a of waiting) this.store.waiters.get(a.id)?.wake('deleted');
  }

  userByHubId(input) {
    const id = normalizeHubId(input);
    return id ? this.db.prepare('SELECT * FROM users WHERE hub_id = ?').get(id) : undefined;
  }

  listUsers() {
    return this.db.prepare('SELECT * FROM users ORDER BY created_at').all();
  }

  usage(user) {
    const now = this.now();
    const q = (sql, ...a) => this.db.prepare(sql).get(...a).n;
    return {
      pending: q(`SELECT COUNT(*) AS n FROM asks WHERE user_id = ? AND status = 'pending'`, user.id),
      asks_24h: q('SELECT COUNT(*) AS n FROM asks WHERE user_id = ? AND created_at > ?', user.id, now - 86_400_000),
      limits: {
        max_pending_per_key: this.cfg.maxPendingPerKey,
        max_pending_per_user: this.cfg.maxPendingPerUser,
        rate_per_min: this.cfg.ratePerMin,
        daily_quota: this.cfg.dailyQuota,
      },
    };
  }
}

import { tx } from './db.mjs';
import { validateAnswer } from './validate.mjs';
import { HubError, iso, newAskId, newBindingCode, newNonce, parseJson, safeEqual } from './util.mjs';

export const TERMINAL = new Set(['answered', 'expired', 'cancelled', 'superseded', 'undeliverable']);
export const CANCEL_REASONS = ['agent', 'answered_locally', 'session_ended', 'agent_gone', 'key_revoked', 'key_paused', 'device_revoked', 'account_deleted'];

const JSON_FIELDS = ['action', 'options', 'spec', 'meta', 'flags', 'answer', 'late_answers'];

/** DB row -> plain object with JSON columns parsed. */
export function hydrate(row) {
  if (!row) return null;
  const o = { ...row };
  for (const f of JSON_FIELDS) o[f] = parseJson(row[f], f === 'flags' || f === 'late_answers' ? [] : null);
  o.allow_comment = !!row.allow_comment;
  o.require_delivery = !!row.require_delivery;
  return o;
}

const remaining = (row, now) => (row.status === 'pending' ? Math.max(0, Math.ceil((row.expires_at - now) / 1000)) : 0);

/** What an AGENT sees of its own ask. No nonce (that goes to devices), no other keys' data. */
export function agentView(row, now, { interval } = {}) {
  const a = hydrate(row);
  return {
    id: a.id,
    type: a.type,
    status: a.status,
    status_reason: a.status_reason,
    version: a.version,
    binding_code: a.binding_code,
    risk: a.risk,
    title: a.title,
    payload_hash: a.payload_hash,
    thread: a.thread,
    created_at: iso(a.created_at),
    expires_at: iso(a.expires_at),
    ttl_remaining_sec: remaining(a, now),
    ...(a.status === 'pending' ? { interval: interval ?? 5 } : {}),
    answer: a.answer ? { ...a.answer } : null,
  };
}

/** What a DEVICE (the phone) sees: everything needed to render and answer, including the nonce. */
export function deviceView(row, now) {
  const a = hydrate(row);
  return {
    id: a.id,
    type: a.type,
    status: a.status,
    status_reason: a.status_reason,
    version: a.version,
    seq: a.seq,
    origin: { key_name: row.key_name ?? null, source_claimed: a.source, label: row.key_name ? `由「${row.key_name}」自述` : '由 agent 自述' },
    title: a.title,
    body: a.body,
    risk: a.risk,
    action: a.action,
    options: a.options,
    spec: a.spec,
    allow_comment: a.allow_comment,
    thread: a.thread,
    binding_code: a.binding_code,
    payload_hash: a.payload_hash,
    flags: a.flags,
    created_at: iso(a.created_at),
    expires_at: iso(a.expires_at),
    ttl_remaining_sec: remaining(a, now),
    ...(a.status === 'pending' ? { nonce: a.nonce } : {}),
    delivered_at: iso(a.delivered_at),
    seen_at: iso(a.seen_at),
    answer: a.answer,
    late_answers: a.late_answers?.length ? a.late_answers : undefined,
  };
}

export class Store {
  /**
   * @param {import('node:sqlite').DatabaseSync} db
   * @param {{now?: () => number, cfg: object, onEvent?: (kind: string, row: object) => void}} o
   */
  constructor(db, { now = Date.now, cfg, onEvent = () => {} }) {
    this.db = db;
    this.now = now;
    this.cfg = cfg;
    this.onEvent = onEvent;
    /** askId -> {waiterId, wake} : at most ONE long-poller per ask (A14). */
    this.waiters = new Map();
    this.polls = new Map(); // askId -> {last, interval} for wait=0 pollers
    this.txDepth = 0;
    this.queue = []; // events raised inside a transaction are delivered only after it commits
  }

  #tx(fn) {
    const outer = this.txDepth === 0;
    this.txDepth++;
    let ok = false;
    try {
      const out = tx(this.db, fn);
      ok = true;
      return out;
    } finally {
      this.txDepth--;
      if (outer) {
        const q = this.queue;
        this.queue = [];
        if (ok) for (const [kind, row] of q) this.#emitNow(kind, row);
      }
    }
  }

  // ───────────────────────── plumbing ─────────────────────────

  audit(userId, askId, event, actor, data) {
    this.db
      .prepare('INSERT INTO audit(ts, user_id, ask_id, event, actor, data) VALUES(?,?,?,?,?,?)')
      .run(this.now(), userId ?? null, askId ?? null, event, actor ?? null, data ? JSON.stringify(data) : null);
  }

  nextSeq(userId) {
    return this.db.prepare('UPDATE users SET seq = seq + 1 WHERE id = ? RETURNING seq').get(userId).seq;
  }

  #emit(kind, row) {
    if (this.txDepth > 0) this.queue.push([kind, row]);
    else this.#emitNow(kind, row);
  }

  #emitNow(kind, row) {
    try {
      this.onEvent(kind, row);
    } catch {
      /* notifier problems never break state transitions */
    }
  }

  #wake(id) {
    const w = this.waiters.get(id);
    if (w) w.wake('changed');
  }

  user(id) {
    return this.db.prepare('SELECT * FROM users WHERE id = ?').get(id);
  }

  isAway(user) {
    return !!user.away && (user.away_until == null || user.away_until > this.now());
  }

  // ───────────────────────── agent side ─────────────────────────

  getOwn(keyId, id) {
    return this.db.prepare('SELECT * FROM asks WHERE id = ? AND key_id = ?').get(id, keyId);
  }

  listOwn(keyId, { thread, status = 'pending', limit = 50 } = {}) {
    const n = Math.max(1, Math.min(200, Number(limit) | 0 || 50));
    const where = ['key_id = ?'];
    const args = [keyId];
    if (thread) {
      where.push('thread = ?');
      args.push(thread);
    }
    if (status !== 'all') {
      where.push('status = ?');
      args.push(status);
    }
    return this.db.prepare(`SELECT * FROM asks WHERE ${where.join(' AND ')} ORDER BY created_at DESC LIMIT ${n}`).all(...args);
  }

  /**
   * @returns {{row: object, created: boolean}}
   * Throws HubError for quota problems (429), so callers fall back to the local prompt.
   */
  createAsk({ user, key }, input) {
    const out = this.#tx(() => {
      const now = this.now();
      if (input.idemKey) {
        const dup = this.db.prepare('SELECT * FROM asks WHERE key_id = ? AND idem_key = ?').get(key.id, input.idemKey);
        if (dup) return { row: dup, created: false };
      } else if (input.payloadHash) {
        // Same agent re-asking for the exact same thing while it is still pending: reuse, don't spam the phone (A2).
        const dup = this.db
          .prepare(
            `SELECT * FROM asks WHERE key_id = ? AND status = 'pending' AND payload_hash = ?
               AND COALESCE(thread,'') = ? AND expires_at > ?`,
          )
          .get(key.id, input.payloadHash, input.thread ?? '', now);
        if (dup) return { row: dup, created: false };
      }

      this.#checkQuotas(user, key, now);

      let superseded;
      if (input.replaces) {
        const old = this.getOwn(key.id, input.replaces);
        if (old?.status === 'pending') superseded = this.#transition(old, 'superseded', { reason: 'replaced', actor: key.name });
      }

      const taken = new Set(
        this.db.prepare(`SELECT binding_code FROM asks WHERE user_id = ? AND status = 'pending'`).all(user.id).map((r) => r.binding_code),
      );
      const away = this.isAway(user);
      // Grace period only makes sense for prompts the harness ALSO shows locally (hook-sourced approvals).
      const mirrored = input.type === 'approval' && input.source === 'hook';
      const pushAfterSec = away ? 0 : (input.pushAfterSec ?? (mirrored ? this.cfg.graceSec : 0));
      const id = newAskId();
      const row = {
        id,
        user_id: user.id,
        key_id: key.id,
        type: input.type,
        source: input.source,
        status: 'pending',
        version: 1,
        seq: this.nextSeq(user.id),
        title: input.title,
        body: input.body ?? null,
        risk: input.risk,
        action: input.action ? JSON.stringify(input.action) : null,
        options: input.options ? JSON.stringify(input.options) : null,
        spec: input.spec ? JSON.stringify(input.spec) : null,
        allow_comment: input.allowComment ? 1 : 0,
        thread: input.thread ?? null,
        replaces: input.replaces ?? null,
        idem_key: input.idemKey ?? null,
        payload_hash: input.payloadHash ?? null,
        corr: input.corr ?? null,
        challenge: input.challenge ?? null,
        binding_code: newBindingCode(taken),
        nonce: newNonce(),
        meta: input.meta ? JSON.stringify(input.meta) : null,
        flags: JSON.stringify(input.flags ?? []),
        mode: input.mode,
        require_delivery: input.requireDelivery ? 1 : 0,
        ttl_sec: input.ttlSec,
        max_total_sec: input.maxTotalSec,
        push_after_sec: pushAfterSec,
        created_at: now,
        expires_at: now + input.ttlSec * 1000,
        push_at: now + pushAfterSec * 1000,
        lease_until: input.mode === 'wait' ? now + this.cfg.leaseSec * 1000 : null,
      };
      this.db
        .prepare(
          `INSERT INTO asks(id,user_id,key_id,type,source,status,version,seq,title,body,risk,action,options,spec,allow_comment,thread,replaces,
              idem_key,payload_hash,corr,challenge,binding_code,nonce,meta,flags,mode,require_delivery,ttl_sec,max_total_sec,push_after_sec,
              created_at,expires_at,push_at,lease_until)
           VALUES(@id,@user_id,@key_id,@type,@source,@status,@version,@seq,@title,@body,@risk,@action,@options,@spec,@allow_comment,@thread,@replaces,
              @idem_key,@payload_hash,@corr,@challenge,@binding_code,@nonce,@meta,@flags,@mode,@require_delivery,@ttl_sec,@max_total_sec,@push_after_sec,
              @created_at,@expires_at,@push_at,@lease_until)`,
        )
        .run(row);
      this.audit(user.id, id, 'created', key.name, { type: row.type, risk: row.risk, push_after_sec: pushAfterSec });
      return { row: this.getOwn(key.id, id), created: true, superseded };
    });
    if (out.created) this.#emit('created', out.row);
    return out;
  }

  /** A waiting, unexpired ask of this type from this key, if there is one (the app's test requests use it so samples do not pile up). */
  pendingOfType(keyId, type) {
    return this.db
      .prepare(`SELECT * FROM asks WHERE key_id = ? AND type = ? AND status = 'pending' AND expires_at > ? ORDER BY created_at DESC LIMIT 1`)
      .get(keyId, type, this.now());
  }

  #checkQuotas(user, key, now) {
    const c = this.cfg;
    const perMin = key.rate_per_min ?? c.ratePerMin;
    if (perMin) {
      const n = this.db.prepare('SELECT COUNT(*) AS n FROM asks WHERE key_id = ? AND created_at > ?').get(key.id, now - 60_000).n;
      if (n >= perMin) throw new HubError(429, 'rate_limited', `max ${perMin} asks/minute for this key`, { retryAfter: 30 });
    }
    const daily = key.daily_quota ?? c.dailyQuota;
    if (daily) {
      const n = this.db.prepare('SELECT COUNT(*) AS n FROM asks WHERE key_id = ? AND created_at > ?').get(key.id, now - 86_400_000).n;
      if (n >= daily) throw new HubError(429, 'daily_quota_exceeded', `daily quota of ${daily} asks reached for this key`, { retryAfter: 3600 });
    }
    const pk = this.db.prepare(`SELECT COUNT(*) AS n FROM asks WHERE key_id = ? AND status = 'pending'`).get(key.id).n;
    if (pk >= c.maxPendingPerKey) throw new HubError(429, 'too_many_pending', `this key already has ${pk} pending asks`, { retryAfter: 30 });
    const pu = this.db.prepare(`SELECT COUNT(*) AS n FROM asks WHERE user_id = ? AND status = 'pending'`).get(user.id).n;
    if (pu >= c.maxPendingPerUser) throw new HubError(429, 'too_many_pending', `this account already has ${pu} pending asks`, { retryAfter: 30 });
  }

  /** Records an ask that could not be delivered anywhere (require_delivery) as a terminal row, for audit. */
  markUndeliverable(row) {
    return this.#transition(row, 'undeliverable', { reason: 'no_reachable_device', actor: 'system' });
  }

  /** A one-way notice with nothing to answer is finished once it has been delivered. */
  completeNotify(row) {
    const answer = { action: 'accept', option_ids: [], text: null, comment: null, reason: null, stop: false, by: 'system', via: 'system', at: iso(this.now()), human: false, late: false };
    return this.#transition(row, 'answered', { reason: 'notified', answer, actor: 'system' });
  }

  cancelOwn(keyId, id, reason = 'agent', actor = 'agent') {
    const row = this.getOwn(keyId, id);
    if (!row) throw new HubError(404, 'not_found', 'no such ask');
    if (!CANCEL_REASONS.includes(reason)) throw new HubError(400, 'invalid_request', `reason must be one of ${CANCEL_REASONS}`);
    if (row.status !== 'pending') return row; // idempotent: late PostToolUse, double cancel, …
    return this.#transition(row, 'cancelled', { reason, actor }) ?? this.getOwn(keyId, id);
  }

  ackOwn(keyId, id) {
    const row = this.getOwn(keyId, id);
    if (!row) throw new HubError(404, 'not_found', 'no such ask');
    if (!row.acked_at) this.db.prepare('UPDATE asks SET acked_at = ? WHERE id = ?').run(this.now(), id);
    return this.getOwn(keyId, id);
  }

  /** Revoking / pausing a key or deleting an account cancels whatever it still had queued (A7). */
  cancelAllForKey(keyId, reason, actor = 'system') {
    const rows = this.db.prepare(`SELECT * FROM asks WHERE key_id = ? AND status = 'pending'`).all(keyId);
    return rows.map((r) => this.#transition(r, 'cancelled', { reason, actor })).filter(Boolean);
  }

  cancelAllForDevice() {
    /* a revoked device does not own asks; nothing is queued per device */
  }

  // ───────────────────────── state machine ─────────────────────────

  /** Conditional UPDATE = atomic first-writer-wins (D6). Returns the new row, or null if someone got there first. */
  #transition(row, status, { reason = null, answer = null, actor = 'system', data } = {}) {
    const now = this.now();
    const res = this.#tx(() => {
      const seq = this.nextSeq(row.user_id);
      const r = this.db
        .prepare(
          `UPDATE asks SET status = ?, status_reason = ?, version = version + 1, seq = ?, resolved_at = ?, answer = ?
             WHERE id = ? AND status = 'pending'`,
        )
        .run(status, reason, seq, now, answer ? JSON.stringify(answer) : null, row.id);
      if (r.changes !== 1) return null;
      this.audit(row.user_id, row.id, status, actor, { reason, ...(data ?? {}) });
      return this.db.prepare('SELECT * FROM asks WHERE id = ?').get(row.id);
    });
    if (!res) return null;
    this.#wake(row.id);
    this.#emit('resolved', res);
    return res;
  }

  /**
   * A human's answer. `device` is the authenticated phone/watch, `user` its owner.
   * Everything about concurrency lives here: first answer wins, same idempotency key replays, stale views get 409.
   */
  answer(user, device, id, body) {
    const row = this.db.prepare('SELECT asks.*, keys.name AS key_name FROM asks JOIN keys ON keys.id = asks.key_id WHERE asks.id = ? AND asks.user_id = ?').get(id, user.id);
    if (!row || row.pushed_at == null) throw new HubError(404, 'not_found', 'no such ask'); // never-pushed asks are invisible to devices
    const idem = typeof body?.idempotency_key === 'string' ? body.idempotency_key.slice(0, 128) : undefined;
    const ask = hydrate(row);
    const state = () => deviceView(this.db.prepare('SELECT asks.*, keys.name AS key_name FROM asks JOIN keys ON keys.id = asks.key_id WHERE asks.id = ?').get(id), this.now());

    if (row.status !== 'pending') {
      if (row.status === 'answered' && idem && ask.answer?.idem === idem && ask.answer?.device_id === device.id) return { row, replay: true };
      if (row.status === 'expired' || (row.status === 'cancelled' && row.status_reason === 'agent_gone')) this.#recordLate(row, device, body);
      throw new HubError(409, `already_${row.status}`, `this ask is already ${row.status}`, { state: state() });
    }
    if (row.expires_at <= this.now()) {
      this.#transition(row, 'expired', { actor: 'system' });
      this.#recordLate(this.db.prepare('SELECT * FROM asks WHERE id = ?').get(id), device, body);
      throw new HubError(409, 'already_expired', 'this ask has expired; the agent has already fallen back to its local prompt', { state: state() });
    }
    if (!(typeof body?.nonce === 'string' && safeEqual(row.nonce, body.nonce))) {
      this.audit(user.id, id, 'bad_nonce', `device:${device.id}`);
      throw new HubError(403, 'bad_nonce', 'nonce does not match this ask');
    }
    if (body.expected_version !== undefined && body.expected_version !== row.version) {
      throw new HubError(409, 'version_conflict', 'the ask changed since you loaded it', { state: state() });
    }
    const ans = validateAnswer(ask, body);
    const full = {
      ...ans,
      by: typeof body.by === 'string' ? body.by.slice(0, 32) : 'iphone',
      via: ['notification', 'app', 'siri', 'link'].includes(body.via) ? body.via : 'app',
      at: iso(this.now()),
      human: true,
      late: false,
      device_id: device.id,
      ...(idem ? { idem } : {}),
    };
    const updated = this.#transition(row, 'answered', { answer: full, actor: `device:${device.id}`, data: { action: ans.action } });
    if (!updated) {
      // Lost the race to another device (B3): report the winner's state.
      const now = this.db.prepare('SELECT * FROM asks WHERE id = ?').get(id);
      throw new HubError(409, `already_${now.status}`, `this ask is already ${now.status}`, { state: state() });
    }
    return { row: updated, replay: false };
  }

  #recordLate(row, device, body) {
    const late = parseJson(row.late_answers, []);
    if (late.length >= 5) return;
    late.push({ at: iso(this.now()), device_id: device.id, action: String(body?.action ?? '').slice(0, 16) });
    this.db.prepare('UPDATE asks SET late_answers = ? WHERE id = ?').run(JSON.stringify(late), row.id);
    this.audit(row.user_id, row.id, 'late_answer', `device:${device.id}`);
  }

  receipt(user, id, kind) {
    if (!['delivered', 'seen'].includes(kind)) throw new HubError(400, 'invalid_request', 'kind must be delivered|seen');
    const row = this.db.prepare('SELECT * FROM asks WHERE id = ? AND user_id = ?').get(id, user.id);
    if (!row || row.pushed_at == null) throw new HubError(404, 'not_found', 'no such ask');
    const col = kind === 'delivered' ? 'delivered_at' : 'seen_at';
    if (!row[col]) this.db.prepare(`UPDATE asks SET ${col} = ? WHERE id = ?`).run(this.now(), id);
    if (kind === 'seen' && !row.delivered_at) this.db.prepare('UPDATE asks SET delivered_at = ? WHERE id = ?').run(this.now(), id);
    return this.db.prepare('SELECT * FROM asks WHERE id = ?').get(id);
  }

  // ───────────────────────── device side ─────────────────────────

  /**
   * Device views only contain asks that have actually been pushed ("visible"): while an ask sits in its
   * grace period, or if it was answered at the computer first, the phone never hears about it (B18).
   */
  listForDevice(userId, { status = 'pending', afterSeq, limit = 100 } = {}) {
    const n = Math.max(1, Math.min(200, Number(limit) | 0 || 100));
    const base = 'SELECT asks.*, keys.name AS key_name FROM asks JOIN keys ON keys.id = asks.key_id WHERE asks.user_id = ? AND asks.pushed_at IS NOT NULL';
    const userSeq = this.user(userId)?.seq ?? 0;
    if (afterSeq !== undefined && afterSeq !== null) {
      const rows = this.db.prepare(`${base} AND asks.seq > ? ORDER BY asks.seq ASC LIMIT ${n + 1}`).all(userId, Number(afterSeq) || 0);
      const more = rows.length > n;
      const page = rows.slice(0, n);
      return { rows: page, has_more: more, next_seq: page.length ? page[page.length - 1].seq : Number(afterSeq) || 0, user_seq: userSeq };
    }
    if (status === 'pending') {
      const rows = this.db.prepare(`${base} AND asks.status = 'pending' AND asks.expires_at > ? ORDER BY asks.created_at DESC LIMIT ${n}`).all(userId, this.now());
      return { rows, user_seq: userSeq };
    }
    if (status === 'all') {
      return { rows: this.db.prepare(`${base} ORDER BY asks.created_at DESC LIMIT ${n}`).all(userId), user_seq: userSeq };
    }
    return { rows: this.db.prepare(`${base} AND asks.status = ? ORDER BY asks.created_at DESC LIMIT ${n}`).all(userId, status), user_seq: userSeq };
  }

  getForDevice(userId, id) {
    const row = this.db
      .prepare('SELECT asks.*, keys.name AS key_name FROM asks JOIN keys ON keys.id = asks.key_id WHERE asks.id = ? AND asks.user_id = ? AND asks.pushed_at IS NOT NULL')
      .get(id, userId);
    return row ?? null;
  }

  // ───────────────────────── waiting ─────────────────────────

  /**
   * One long-poller per ask. Same waiterId reconnecting takes over; a different one gets 409.
   * Resolves when the ask changes, the timer fires or the signal aborts.
   */
  wait(id, ms, waiterId, signal) {
    const cur = this.waiters.get(id);
    if (cur && cur.waiterId !== waiterId) throw new HubError(409, 'waiter_conflict', 'another client is already waiting on this ask');
    if (cur) cur.wake('superseded');
    return new Promise((resolve) => {
      const entry = { waiterId, wake: () => {} };
      const done = (why) => {
        clearTimeout(timer);
        signal?.removeEventListener('abort', onAbort);
        if (this.waiters.get(id) === entry) this.waiters.delete(id);
        resolve(why);
      };
      const onAbort = () => done('aborted');
      entry.wake = (why) => done(why ?? 'changed');
      const timer = setTimeout(() => done('timeout'), ms);
      signal?.addEventListener('abort', onAbort, { once: true });
      this.waiters.set(id, entry);
    });
  }

  hasWaiter(id) {
    return this.waiters.has(id);
  }

  wakeAll() {
    for (const w of [...this.waiters.values()]) w.wake('shutdown');
  }

  /** A held connection proves the agent is alive; every agent read extends the lease. */
  touchLease(row) {
    if (row.status !== 'pending' || row.lease_until == null) return;
    this.db.prepare('UPDATE asks SET lease_until = ? WHERE id = ?').run(this.now() + this.cfg.leaseSec * 1000, row.id);
  }

  /** wait=0 pollers must respect `interval`; faster polls get 429 slow_down (A14). */
  checkPollInterval(id) {
    const now = this.now();
    const p = this.polls.get(id);
    const base = this.cfg.pollIntervalSec * 1000;
    if (p && now - p.last < p.interval) {
      p.interval += base; // CIBA: back off by 5 s each time
      p.last = now;
      throw new HubError(429, 'slow_down', `poll slower: interval is now ${p.interval / 1000}s`, { retryAfter: Math.ceil(p.interval / 1000), interval: p.interval / 1000 });
    }
    this.polls.set(id, { last: now, interval: p?.interval ?? base });
    if (this.polls.size > 5000) this.polls.delete(this.polls.keys().next().value);
  }

  // ───────────────────────── scheduler steps ─────────────────────────

  expireDue() {
    const due = this.db.prepare(`SELECT * FROM asks WHERE status = 'pending' AND expires_at <= ?`).all(this.now());
    return due.map((r) => this.#transition(r, 'expired', { actor: 'system' })).filter(Boolean);
  }

  /**
   * After a restart nobody can be holding a connection, so every lease looks expired even though the agents are alive
   * and about to reconnect. Give each waiting ask one full lease from now before the first sweep (D1: nothing is lost
   * across a deploy). Agents that really died during the downtime are cancelled one lease later.
   */
  renewLeases() {
    this.db.prepare(`UPDATE asks SET lease_until = ? WHERE status = 'pending' AND lease_until IS NOT NULL`).run(this.now() + this.cfg.leaseSec * 1000);
  }

  /** Agents that vanished without cancelling (SIGKILL, crash, network gone): lease ran out and nobody is waiting. */
  expireLeases() {
    const due = this.db
      .prepare(`SELECT * FROM asks WHERE status = 'pending' AND lease_until IS NOT NULL AND lease_until < ?`)
      .all(this.now())
      .filter((r) => !this.hasWaiter(r.id));
    return due.map((r) => this.#transition(r, 'cancelled', { reason: 'agent_gone', actor: 'system' })).filter(Boolean);
  }

  /** Asks whose grace period is over: they become visible to the user's devices (and get pushed). */
  takePushDue() {
    const now = this.now();
    const due = this.db
      .prepare(`SELECT * FROM asks WHERE status = 'pending' AND pushed_at IS NULL AND push_at <= ? ORDER BY created_at`)
      .all(now);
    return due.map((r) => this.markPushed(r.id)).filter(Boolean);
  }

  markPushed(id) {
    return this.#tx(() => {
      const row = this.db.prepare('SELECT * FROM asks WHERE id = ?').get(id);
      if (!row || row.status !== 'pending' || row.pushed_at != null) return null;
      this.db.prepare('UPDATE asks SET pushed_at = ?, seq = ? WHERE id = ?').run(this.now(), this.nextSeq(row.user_id), id);
      this.audit(row.user_id, id, 'pushed', 'system');
      return this.db.prepare('SELECT * FROM asks WHERE id = ?').get(id);
    });
  }

  /** High-risk asks that are still unread get one louder reminder (5.5); reading (seen) stops reminders (B9). */
  takeReminders() {
    const c = this.cfg;
    if (!(c.remindSec > 0)) return [];
    const now = this.now();
    const rows = this.db
      .prepare(
        `SELECT * FROM asks WHERE status = 'pending' AND risk = 'high' AND pushed_at IS NOT NULL AND reminded_at IS NULL
           AND seen_at IS NULL AND pushed_at + ? <= ? AND expires_at - ? > ?`,
      )
      .all(c.remindSec * 1000, now, now, 15_000);
    for (const r of rows) {
      this.db.prepare('UPDATE asks SET reminded_at = ? WHERE id = ?').run(now, r.id);
      this.audit(r.user_id, r.id, 'reminded', 'system');
    }
    return rows;
  }

  pendingCounts(userId) {
    return this.db.prepare(`SELECT COUNT(*) AS n FROM asks WHERE user_id = ? AND status = 'pending'`).get(userId).n;
  }
}

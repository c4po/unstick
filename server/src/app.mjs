import { randomBytes } from 'node:crypto';
import http from 'node:http';
import { Accounts } from './accounts.mjs';
import { getMeta, setMeta } from './db.mjs';
import { HTML_HEADERS, confirmPage, messagePage, pageText } from './confirm.mjs';
import { createNotifier } from './notify/index.mjs';
import { TEST_TYPES, sampleLanguage, testRequestBody } from './testrequest.mjs';
import { LIMITS, validateAsk } from './validate.mjs';
import { Store, agentView, deviceView, hydrate } from './store.mjs';
import { HubError, formatHubId, hmac, iso, riskRank, safeEqual } from './util.mjs';

const MAX_WAIT_SEC = 50; // stay under common 60 s proxy idle timeouts
const ASK_ID = '(ask_[0-9A-Z]{26})';

function send(res, status, body, extra = {}) {
  const s = JSON.stringify(body);
  res.writeHead(status, {
    'content-type': 'application/json; charset=utf-8',
    'cache-control': 'no-store',
    'x-content-type-options': 'nosniff',
    'content-length': Buffer.byteLength(s),
    ...extra,
  });
  res.end(s);
}

async function readJson(req, max = 65_536) {
  const chunks = [];
  let n = 0;
  for await (const c of req) {
    n += c.length;
    if (n > max) throw new HubError(413, 'too_large', 'request body too large');
    chunks.push(c);
  }
  if (!n) return {};
  try {
    const v = JSON.parse(Buffer.concat(chunks).toString('utf8'));
    return v === null ? {} : v;
  } catch {
    throw new HubError(400, 'invalid_json', 'body is not valid JSON');
  }
}

/** Tiny fixed-window counter (per process). Keys are pruned lazily. */
class Window {
  constructor(now, ms) {
    this.now = now;
    this.ms = ms;
    this.m = new Map();
  }
  hit(k) {
    const t = this.now();
    let w = this.m.get(k);
    if (!w || t - w.start >= this.ms) this.m.set(k, (w = { start: t, n: 0 }));
    w.n++;
    if (this.m.size > 20_000) this.prune();
    return w.n;
  }
  count(k) {
    const w = this.m.get(k);
    return w && this.now() - w.start < this.ms ? w.n : 0;
  }
  retryAfter(k) {
    const w = this.m.get(k);
    return w ? Math.max(1, Math.ceil((w.start + this.ms - this.now()) / 1000)) : 1;
  }
  prune() {
    const t = this.now();
    for (const [k, w] of this.m) if (t - w.start >= this.ms) this.m.delete(k);
  }
}

/**
 * Source address for rate limiting. Only with HUB_TRUST_PROXY=1 (i.e. the hub sits behind exactly one proxy you run):
 * Fly's `fly-client-ip` is set by the proxy itself; for a generic proxy we take the LAST X-Forwarded-For entry (the one
 * our own proxy appended) because everything before it is supplied by the client and can be spoofed.
 * Without a trusted proxy in front, every client behind it would share one address and one rate-limit budget.
 */
const clientIp = (req, trustProxy) => {
  if (trustProxy) {
    const fly = String(req.headers['fly-client-ip'] || '').trim();
    if (fly) return fly;
    const xff = String(req.headers['x-forwarded-for'] || '').split(',').map((x) => x.trim()).filter(Boolean);
    if (xff.length) return xff[xff.length - 1];
  }
  return req.socket.remoteAddress ?? 'unknown';
};

/**
 * Builds the whole hub. Everything time- or network-dependent is injectable so tests can drive it
 * deterministically (now, fetch, sweepMs=0 + manual tick()).
 */
export function createHub({ cfg, db, now = Date.now, fetch = globalThis.fetch, log = (o) => console.log(JSON.stringify(o)), extraChannels = [] }) {
  let secret = cfg.secret || getMeta(db, 'link_secret');
  if (!secret) {
    secret = randomBytes(32).toString('base64url');
    setMeta(db, 'link_secret', secret);
  }
  const sign = (id, optionId, nonce) => hmac(secret, `${id}.${optionId}.${nonce}`);

  const store = new Store(db, { now, cfg, onEvent: (kind, row) => onStoreEvent(kind, row) });
  const accounts = new Accounts(db, { now, store, cfg });
  const notifier = createNotifier({ cfg, store, accounts, sign, log, fetch, now, extra: extraChannels });

  const authFails = new Window(now, 60_000);
  const registers = new Window(now, 3_600_000);
  const testRequests = new Window(now, 3_600_000);
  const userWaiters = new Map(); // userId -> open long-polls

  // ───────────────────────── store events → pushes ─────────────────────────

  function viewFor(row) {
    const r = store.getForDevice(row.user_id, row.id);
    return r ? deviceView(r, now()) : null;
  }

  function onStoreEvent(kind, row) {
    // An ask that was pushed and is now resolved gets its notification replaced ("已在电脑上处理", "已批准 ✓", …).
    // An ask that never reached the phone (still in its grace period, or answered at the computer first) sends nothing (B18).
    if (kind !== 'resolved' || row.pushed_at == null || row.status_reason === 'notified') return;
    const v = viewFor(row);
    if (v) notifier.resolved(v, row.user_id).catch(() => {});
  }

  async function pushNow(row) {
    const pushed = store.markPushed(row.id);
    if (!pushed) return { sent: 0, failed: 0, note: 'not pending' };
    const v = viewFor(pushed);
    const delivery = await notifier.deliver(v, pushed.user_id);
    if (pushed.type === 'notify' && !hydrate(pushed).options) store.completeNotify(pushed); // one-way notices are done once delivered
    return delivery;
  }

  // ───────────────────────── routing ─────────────────────────

  const routes = [];
  /** kinds: 'public' | array of 'agent' | 'device' */
  const route = (method, pattern, kinds, fn) => routes.push({ method, re: new RegExp(`^${pattern}$`), kinds, fn });

  async function authenticate(req, kinds, ip) {
    // Verify first, count only FAILURES: credentials are 256-bit, so checking them is cheap and gives a guesser nothing,
    // while refusing a valid key because someone else behind the same address (shared NAT, a proxy) guessed wrong
    // would hand any stranger a lock-out switch.
    const h = req.headers.authorization || '';
    let r = { ok: false };
    if (/^Basic\s/i.test(h)) r = accounts.authAgent(h, ip);
    else if (/^Bearer\s/i.test(h)) r = accounts.authDevice(h);
    if (!r.ok) {
      const overIp = authFails.hit(`ip:${ip}`) > cfg.authFailPerMin;
      // Per-account budget: an attacker guessing at someone's hub_id burns THEIR address budget; the account's own
      // budget only ever throttles further failures. Every failure — unknown id, wrong key, revoked key, deleted
      // account — is the same 401 (F2).
      const overHub = r.hubId && authFails.hit(`hub:${r.hubId}`) > cfg.authFailPerHub;
      if (overHub) throw new HubError(429, 'rate_limited', 'too many failed attempts', { retryAfter: authFails.retryAfter(`hub:${r.hubId}`) });
      if (overIp) throw new HubError(429, 'rate_limited', 'too many failed attempts', { retryAfter: authFails.retryAfter(`ip:${ip}`) });
      throw new HubError(401, 'unauthorized', 'invalid credentials');
    }
    if (!kinds.includes(r.kind)) throw new HubError(403, 'forbidden', `this endpoint needs ${kinds.join(' or ')} credentials`);
    return r;
  }

  // ───────────────────────── public ─────────────────────────

  route('GET', '/healthz', 'public', async ({ res }) => send(res, 200, { ok: true }));

  route('GET', '/v1/capabilities', 'public', async ({ res }) =>
    send(res, 200, {
      api: 'v1',
      types: ['approval', 'choice', 'text', 'notify'],
      effects: ['allow', 'deny'],
      answer_actions: ['accept', 'decline', 'defer'],
      limits: {
        title: LIMITS.title, body: LIMITS.body, option_label: LIMITS.label, options: LIMITS.options,
        ttl_sec: { default: cfg.defaultTtlSec, max: cfg.maxTtlSec },
        push_after_sec: { default_hook_approval: cfg.graceSec },
        max_pending_per_key: cfg.maxPendingPerKey,
        rate_per_min: cfg.ratePerMin,
        daily_quota: cfg.dailyQuota,
        long_poll_max_sec: MAX_WAIT_SEC,
      },
      registration: cfg.registration,
      min_app_version: null,
      server_time: iso(now()),
    }),
  );

  route('POST', '/v1/register', 'public', async ({ req, res, ip }) => {
    if (cfg.registration === 'closed') throw new HubError(403, 'registration_closed', 'sign-ups are closed on this server');
    if (cfg.registerToken && !safeEqual(String(req.headers['x-register-token'] ?? ''), cfg.registerToken)) {
      throw new HubError(403, 'registration_closed', 'sign-ups need an invitation on this server');
    }
    if (registers.hit(`ip:${ip}`) > cfg.registerPerHour) {
      throw new HubError(429, 'rate_limited', 'too many sign-ups from this address', { retryAfter: registers.retryAfter(`ip:${ip}`) });
    }
    const b = await readJson(req);
    const apnsOk = typeof b.apns_token === 'string' && /^[0-9a-fA-F]{32,200}$/.test(b.apns_token) && ['sandbox', 'production'].includes(b.apns_env);
    const out = accounts.register({
      deviceName: typeof b.device_name === 'string' ? b.device_name.slice(0, 80) : undefined,
      apnsToken: apnsOk ? b.apns_token.toLowerCase() : undefined,
      apnsEnv: apnsOk ? b.apns_env : undefined,
    });
    send(res, 201, {
      hub_id: out.hub_id,
      agent_key: { id: out.key.id, name: out.key.name, scope: out.key.scope, secret: out.key.secret },
      device: { id: out.device.id, credential: out.device.credential },
      note: 'The agent key secret and the device credential are shown once and cannot be recovered.',
    });
  });

  // One-time signed decision link (ntfy buttons / plain-text links). No credentials: the signature is bound to
  // (ask, option, nonce), the ask can only be answered once, and high-risk asks refuse links altogether.
  //
  // GET shows a confirmation page and changes nothing (link previews, mail scanners and prefetchers all GET URLs);
  // only the button on that page — a POST to the very same URL — answers.
  const linkTarget = (m, url) => {
    const row = db.prepare('SELECT * FROM asks WHERE id = ?').get(m[1]);
    const sig = url.searchParams.get('s') ?? '';
    const opt = row ? hydrate(row).options?.find((o) => o.id === m[2]) : undefined;
    if (!row || !opt || row.pushed_at == null || !safeEqual(sig, sign(row.id, opt.id, row.nonce))) throw new HubError(403, 'bad_signature', 'invalid link');
    return { row, opt, sig };
  };
  const linkNeedsApp = (row) => row.type !== 'approval' || riskRank(row.risk) > riskRank(cfg.linkMaxRisk);
  const wantsHtml = (req) => /\btext\/html\b/i.test(String(req.headers.accept ?? ''));
  const sendHtml = (res, status, html) => {
    res.writeHead(status, { ...HTML_HEADERS, 'content-length': Buffer.byteLength(html) });
    res.end(html);
  };

  route('GET', `/d/${ASK_ID}/([\\w.-]+)`, 'public', async ({ res, url, m }) => {
    const t = pageText(cfg.lang);
    let target;
    try {
      target = linkTarget(m, url);
    } catch (e) {
      if (!(e instanceof HubError)) throw e;
      return sendHtml(res, 403, messagePage(cfg.lang, t.invalid, t.nothing));
    }
    const { row, opt, sig } = target;
    if (row.status !== 'pending') return sendHtml(res, 200, messagePage(cfg.lang, t.answered, t.nothing));
    if (row.expires_at <= now()) return sendHtml(res, 200, messagePage(cfg.lang, t.expired, t.nothing));
    if (linkNeedsApp(row)) return sendHtml(res, 200, messagePage(cfg.lang, t.needsApp, t.nothing));
    sendHtml(
      res,
      200,
      confirmPage({ a: hydrate(row), option: opt, lang: cfg.lang, postPath: `/d/${row.id}/${opt.id}?s=${encodeURIComponent(sig)}`, expiresAt: iso(row.expires_at) }),
    );
  });

  route('POST', `/d/${ASK_ID}/([\\w.-]+)`, 'public', async ({ req, res, url, m }) => {
    const html = wantsHtml(req);
    try {
      const { row, opt } = linkTarget(m, url);
      if (linkNeedsApp(row)) throw new HubError(403, 'needs_device', 'this ask can only be answered in the app');
      const user = store.user(row.user_id);
      const action = opt.effect === 'allow' ? 'accept' : 'decline';
      store.answer(user, { id: 'link' }, row.id, { action, option_id: opt.id, nonce: row.nonce, via: 'link', by: 'link' });
      if (html) return sendHtml(res, 200, messagePage(cfg.lang, pageText(cfg.lang).done[action], ''));
      send(res, 200, { ok: true });
    } catch (e) {
      if (!html || !(e instanceof HubError)) throw e;
      const t = pageText(cfg.lang);
      const heading = e.code === 'bad_signature' || e.code === 'not_found' ? t.invalid : e.code === 'needs_device' ? t.needsApp : e.code === 'already_expired' ? t.expired : e.status === 409 ? t.answered : e.message;
      sendHtml(res, e.status, messagePage(cfg.lang, heading, t.nothing));
    }
  });

  // ───────────────────────── account ─────────────────────────

  route('GET', '/v1/me', ['agent', 'device'], async ({ res, auth }) => {
    const { user } = auth;
    const common = { hub_id: formatHubId(user.hub_id), paused: !!user.paused, away: store.isAway(user), away_until: iso(user.away_until), created_at: iso(user.created_at) };
    if (auth.kind === 'agent') {
      return send(res, 200, { ...common, key: accounts.keyView(auth.key), notifiers: notifier.channels });
    }
    send(res, 200, {
      ...common,
      keys: accounts.listKeys(user),
      devices: accounts.listDevices(user).map((d) => ({ ...d, current: d.id === auth.device.id })),
      usage: accounts.usage(user),
      announce: !!user.announce,
      notifiers: notifier.channels,
      ntfy_topic_set: !!user.ntfy_topic,
    });
  });

  route('DELETE', '/v1/me', ['device'], async ({ res, auth }) => {
    accounts.deleteUser(auth.user);
    send(res, 200, { ok: true, deleted: true });
  });

  route('POST', '/v1/pause', ['device'], async ({ req, res, auth }) => {
    const b = await readJson(req);
    if (typeof b.paused !== 'boolean') throw new HubError(400, 'invalid_request', 'paused must be a boolean');
    accounts.setPaused(auth.user, b.paused);
    send(res, 200, { paused: b.paused });
  });

  // Notification preferences. Only the human's device may change them (an agent must not be able to make itself louder).
  route('PUT', '/v1/prefs', ['device'], async ({ req, res, auth }) => {
    const b = await readJson(req);
    if (typeof b.announce !== 'boolean') throw new HubError(400, 'invalid_request', 'announce must be a boolean');
    accounts.setAnnounce(auth.user, b.announce);
    send(res, 200, { announce: b.announce });
  });

  // Away mode only changes the push grace period (5.6); it grants nothing, so ask-scope keys may set it too.
  route('PUT', '/v1/presence', ['device', 'agent'], async ({ req, res, auth }) => {
    if (auth.kind === 'agent' && auth.key.scope !== 'ask') throw new HubError(403, 'scope', 'this key is notify-only');
    const b = await readJson(req);
    if (typeof b.away !== 'boolean') throw new HubError(400, 'invalid_request', 'away must be a boolean');
    if (b.for_sec !== undefined && (!Number.isInteger(b.for_sec) || b.for_sec < 60 || b.for_sec > 7 * 86_400)) throw new HubError(400, 'invalid_request', 'for_sec must be 60..604800');
    accounts.setAway(auth.user, b.away, b.for_sec);
    send(res, 200, { away: b.away, away_until: b.away && b.for_sec ? iso(now() + b.for_sec * 1000) : null });
  });

  route('PUT', '/v1/channels/ntfy', ['device'], async ({ req, res, auth }) => {
    const b = await readJson(req);
    if (!cfg.ntfy) throw new HubError(409, 'channel_unavailable', 'this server has no ntfy channel configured');
    if (b.generate === true) return send(res, 200, { ok: true, topic: accounts.generateNtfyTopic(auth.user.id) });
    accounts.setNtfyTopic(auth.user.id, b.topic === null || b.topic === undefined ? null : String(b.topic));
    send(res, 200, { ok: true });
  });

  // ───────────────────────── keys ─────────────────────────

  route('GET', '/v1/keys', ['device'], async ({ res, auth }) => send(res, 200, { keys: accounts.listKeys(auth.user) }));

  route('POST', '/v1/keys', ['device'], async ({ req, res, auth }) => {
    const b = await readJson(req);
    const k = accounts.createKey(auth.user, { name: b.name, scope: b.scope, ratePerMin: b.rate_per_min, dailyQuota: b.daily_quota });
    send(res, 201, { id: k.id, name: k.name, scope: k.scope, secret: k.secret, hub_id: formatHubId(auth.user.hub_id) });
  });

  route('POST', '/v1/keys/(key_[0-9A-Z]{20})/rotate', ['device'], async ({ res, auth, m }) => send(res, 200, accounts.rotateKey(auth.user, m[1])));

  route('POST', '/v1/keys/(key_[0-9A-Z]{20})/pause', ['device'], async ({ req, res, auth, m }) => {
    const b = await readJson(req);
    send(res, 200, accounts.pauseKey(auth.user, m[1], b.paused !== false));
  });

  route('DELETE', '/v1/keys/(key_[0-9A-Z]{20})', ['device'], async ({ res, auth, m }) => {
    accounts.revokeKey(auth.user, m[1]);
    send(res, 200, { ok: true });
  });

  // ───────────────────────── devices ─────────────────────────

  route('GET', '/v1/devices', ['device'], async ({ res, auth }) => send(res, 200, { devices: accounts.listDevices(auth.user).map((d) => ({ ...d, current: d.id === auth.device.id })) }));

  route('PUT', '/v1/devices', ['device'], async ({ req, res, auth }) => {
    const b = await readJson(req);
    accounts.setApnsToken(auth.device, { apnsToken: b.apns_token, apnsEnv: b.apns_env, name: b.name });
    send(res, 200, { ok: true });
  });

  route('DELETE', '/v1/devices/(dev_[0-9A-Z]{20})', ['device'], async ({ res, auth, m }) => {
    accounts.revokeDevice(auth.user, m[1]);
    send(res, 200, { ok: true });
  });

  // ───────────────────────── asks: agent side ─────────────────────────

  async function createAsk({ req, res, auth }, { forceType, mapBody = (b) => b, body } = {}) {
    const { user, key } = auth;
    if (user.paused) throw new HubError(409, 'paused', 'this account is paused (approve off)');
    if (key.paused) throw new HubError(403, 'key_paused', 'this key is paused');
    const input = validateAsk(mapBody(body ?? (await readJson(req))), cfg, { forceType });
    if (key.scope === 'notify_only' && input.type !== 'notify') throw new HubError(403, 'scope', 'this key can only send notifications');
    const { row, created } = store.createAsk({ user, key }, input);
    if (!created) return send(res, 200, { ...agentView(row, now()), deduplicated: true });

    if (input.requireDelivery && !notifier.reachable(user.id)) {
      const u = store.markUndeliverable(row) ?? row;
      throw new HubError(424, 'undeliverable', 'no reachable device for this account', { state: agentView(u, now()) });
    }
    let delivery = { deferred_until: iso(row.push_at) };
    if (row.push_at <= now()) delivery = await pushNow(row);
    const fresh = store.getOwn(key.id, row.id);
    send(res, 201, { ...agentView(fresh, now()), delivery });
  }

  route('POST', '/v1/asks', ['agent'], (ctx) => createAsk(ctx));

  /** One-way notice. `level` maps onto risk so a "urgent" notice can break through Focus like a high-risk ask. */
  const LEVEL_RISK = { info: 'low', warn: 'medium', urgent: 'high' };
  route('POST', '/v1/notify', ['agent'], (ctx) =>
    createAsk(ctx, {
      forceType: 'notify',
      mapBody: (b) => ({
        ...b,
        mode: 'async',
        ttl_sec: b.ttl_sec ?? 3600,
        risk: b.risk ?? LEVEL_RISK[b.level] ?? 'low',
      }),
    }),
  );

  /**
   * "Send a test request" in the app: a sample ask from the hidden "Unstick test" sender to this account's own devices.
   * It lets a person (and App Review) try the whole flow without an agent. Device credentials only; rate limited per account.
   * Body (optional): { type: "approval" | "choice" | "text" (default approval), lang: "en" | "zh" | a BCP 47 tag starting with one of them }.
   * The sample text is written in `lang` (the app sends its own UI language); without it, or for another language, in the hub's HUB_LANG.
   */
  route('POST', '/v1/test-request', ['device'], async (ctx) => {
    const { user } = ctx.auth;
    const input = await readJson(ctx.req);
    const type = input?.type ?? 'approval';
    if (input?.lang !== undefined && typeof input.lang !== 'string') throw new HubError(400, 'invalid_request', 'lang must be a string');
    const body = testRequestBody(type, sampleLanguage(input?.lang) ?? cfg.lang);
    if (!body) throw new HubError(400, 'invalid_request', `type must be one of ${TEST_TYPES}`);
    const key = accounts.testSender(user);
    // One waiting sample per type: pressing the button twice must not pile requests onto the phone.
    const waiting = store.pendingOfType(key.id, type);
    if (waiting) return send(ctx.res, 200, { ...agentView(waiting, now()), deduplicated: true });
    if (testRequests.hit(`user:${user.id}`) > cfg.testRequestsPerHour) {
      throw new HubError(429, 'rate_limited', 'too many test requests', { retryAfter: testRequests.retryAfter(`user:${user.id}`) });
    }
    return createAsk({ ...ctx, auth: { ...ctx.auth, key } }, { body });
  });

  route('GET', '/v1/asks', ['agent', 'device'], async ({ res, auth, url }) => {
    const q = url.searchParams;
    if (auth.kind === 'agent') {
      const rows = store.listOwn(auth.key.id, { thread: q.get('thread') ?? undefined, status: q.get('status') ?? 'pending', limit: q.get('limit') });
      return send(res, 200, { asks: rows.map((r) => agentView(r, now())) });
    }
    const afterSeq = q.get('after_seq');
    const out = store.listForDevice(auth.user.id, { status: q.get('status') ?? 'pending', afterSeq: afterSeq === null ? undefined : afterSeq, limit: q.get('limit') });
    send(res, 200, {
      asks: out.rows.map((r) => deviceView(r, now())),
      user_seq: out.user_seq,
      ...(afterSeq !== null ? { has_more: out.has_more, next_seq: out.next_seq } : {}),
    });
  });

  route('GET', `/v1/asks/${ASK_ID}`, ['agent', 'device'], async ({ res, auth, url, m }) => {
    if (auth.kind === 'device') {
      const r = store.getForDevice(auth.user.id, m[1]);
      if (!r) throw new HubError(404, 'not_found', 'no such ask');
      return send(res, 200, deviceView(r, now()));
    }
    const { key, user } = auth;
    let row = store.getOwn(key.id, m[1]);
    if (!row) throw new HubError(404, 'not_found', 'no such ask');
    const wait = Math.min(Math.max(Number.parseInt(url.searchParams.get('wait') ?? '0', 10) || 0, 0), MAX_WAIT_SEC);
    store.touchLease(row);
    let interval;
    if (row.status === 'pending' && wait > 0) {
      const open = userWaiters.get(user.id) ?? 0;
      if (open >= cfg.maxWaitersPerUser) throw new HubError(429, 'too_many_waiters', 'too many open long-polls for this account', { retryAfter: 5 });
      userWaiters.set(user.id, open + 1);
      const ac = new AbortController();
      const onClose = () => ac.abort();
      res.on('close', onClose);
      try {
        const waiterId = String(url.searchParams.get('waiter') || `anon-${randomBytes(6).toString('hex')}`).slice(0, 64);
        await store.wait(row.id, wait * 1000, waiterId, ac.signal);
      } finally {
        res.off('close', onClose);
        userWaiters.set(user.id, (userWaiters.get(user.id) ?? 1) - 1);
      }
      if (res.destroyed) return;
      row = store.getOwn(key.id, m[1]);
      if (!row) throw new HubError(404, 'not_found', 'no such ask');
      store.touchLease(row);
    } else if (row.status === 'pending') {
      store.checkPollInterval(row.id);
      interval = cfg.pollIntervalSec;
    }
    send(res, 200, agentView(row, now(), { interval }));
  });

  route('POST', `/v1/asks/${ASK_ID}/cancel`, ['agent'], async ({ req, res, auth, m }) => {
    const b = await readJson(req);
    const row = store.cancelOwn(auth.key.id, m[1], b.reason ?? 'agent', auth.key.name);
    send(res, 200, agentView(row, now()));
  });

  route('POST', `/v1/asks/${ASK_ID}/ack`, ['agent'], async ({ res, auth, m }) => send(res, 200, agentView(store.ackOwn(auth.key.id, m[1]), now())));

  // ───────────────────────── asks: device side ─────────────────────────

  route('POST', `/v1/asks/${ASK_ID}/answer`, ['device'], async ({ req, res, auth, m }) => {
    const { row } = store.answer(auth.user, auth.device, m[1], await readJson(req));
    const r = store.getForDevice(auth.user.id, row.id);
    send(res, 200, deviceView(r, now()));
  });

  route('POST', `/v1/asks/${ASK_ID}/receipts`, ['device'], async ({ req, res, auth, m }) => {
    const b = await readJson(req);
    store.receipt(auth.user, m[1], b.kind);
    send(res, 200, deviceView(store.getForDevice(auth.user.id, m[1]), now()));
  });

  // ───────────────────────── plumbing ─────────────────────────

  async function handler(req, res) {
    const t0 = now();
    const ip = clientIp(req, cfg.trustProxy);
    let routeLabel = '-';
    res.on('finish', () => log({ msg: 'req', method: req.method, route: routeLabel, status: res.statusCode, ms: now() - t0 }));
    try {
      let url;
      try {
        url = new URL(req.url, 'http://hub');
      } catch {
        throw new HubError(400, 'invalid_request', 'malformed request target');
      }
      for (const r of routes) {
        if (r.method !== req.method) continue;
        const m = r.re.exec(url.pathname);
        if (!m) continue;
        routeLabel = `${r.method} ${url.pathname.replace(/ask_[0-9A-Z]{26}/, ':id').replace(/(key|dev)_[0-9A-Z]{20}/, ':id')}`;
        const auth = r.kinds === 'public' ? null : await authenticate(req, r.kinds, ip);
        return await r.fn({ req, res, url, m, auth, ip });
      }
      throw new HubError(404, 'not_found', 'no such route');
    } catch (e) {
      if (e instanceof HubError) {
        const headers = e.extra?.retryAfter ? { 'retry-after': e.extra.retryAfter } : {};
        if (e.status === 401) headers['www-authenticate'] = 'Basic realm="unstick"';
        const { interval, state } = e.extra ?? {};
        return send(res, e.status, { error: { code: e.code, message: e.message, ...(interval ? { interval } : {}) }, ...(state ? { state } : {}) }, headers);
      }
      log({ msg: 'unhandled error', error: e?.message, stack: String(e?.stack).split('\n').slice(0, 4).join(' | ') });
      if (!res.headersSent) send(res, 500, { error: { code: 'internal', message: 'internal error' } });
      else res.destroy();
    }
  }

  const server = http.createServer(handler);
  server.keepAliveTimeout = 65_000;
  // Bounds how long a client may take to SEND a request (slow-loris bodies). It does not limit how long a response is
  // held, so long-polls are unaffected.
  server.requestTimeout = 30_000;
  server.headersTimeout = 15_000;

  /**
   * One scheduler step. Everything here is derived from the database, so a restart loses nothing (D1):
   * overdue asks expire, vanished agents are cancelled, asks whose grace period is over are pushed, loud reminders go out.
   */
  async function tick() {
    store.expireDue();
    store.expireLeases();
    const due = store.takePushDue();
    await Promise.allSettled(
      due.map(async (row) => {
        const v = viewFor(row);
        if (!v) return;
        await notifier.deliver(v, row.user_id);
        if (row.type === 'notify' && !hydrate(row).options) store.completeNotify(row);
      }),
    );
    await Promise.allSettled(
      store.takeReminders().map((row) => {
        const v = viewFor(row);
        return v ? notifier.remind(v, row.user_id) : undefined;
      }),
    );
    authFails.prune();
    registers.prune();
  }

  let timer;
  return {
    server,
    store,
    accounts,
    notifier,
    sign,
    tick,
    listen: async (port = cfg.port, host = '0.0.0.0') => {
      store.renewLeases(); // a restart must not make live agents look dead
      await tick(); // startup sweep: anything that came due while we were down is handled before taking traffic
      return new Promise((resolve) => {
        server.listen(port, host, () => {
          if (cfg.sweepMs > 0) timer = setInterval(() => tick().catch((e) => log({ msg: 'tick error', error: e.message })), cfg.sweepMs).unref();
          resolve(server.address());
        });
      });
    },
    close: () =>
      new Promise((resolve) => {
        clearInterval(timer);
        store.wakeAll();
        notifier.close();
        server.close(() => resolve());
        server.closeIdleConnections?.();
        setTimeout(() => server.closeAllConnections?.(), 200).unref();
      }),
  };
}

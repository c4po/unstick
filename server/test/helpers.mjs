import { createHub } from '../src/app.mjs';
import { loadConfig } from '../src/config.mjs';
import { openDb } from '../src/db.mjs';

/** A notifier channel that records what the hub asked it to do. */
export class RecordingChannel {
  name = 'rec';
  constructor({ silent = false } = {}) {
    this.silent = silent; // silent: records, but reports nothing sent (so real channels' counts stand alone)
    this.calls = [];
    this.reachableUsers = new Set();
    this.fail = false;
  }
  reachable(userId) {
    return this.reachableUsers.has(userId);
  }
  #rec(method, ask, userId) {
    if (this.fail) throw new Error('channel down');
    this.calls.push({ method, id: ask.id, userId, ask });
    return this.silent ? { sent: 0, failed: 0 } : { sent: 1, failed: 0 };
  }
  requested(ask, { userId }) {
    return this.#rec('requested', ask, userId);
  }
  reminded(ask, { userId }) {
    return this.#rec('reminded', ask, userId);
  }
  resolved(ask, { userId }) {
    return this.#rec('resolved', ask, userId);
  }
  of(method, id) {
    return this.calls.filter((c) => c.method === method && (!id || c.id === id));
  }
}

const live = new Set();
/** Closes every hub a test file started — wired into `after()` so a failing test cannot leave a server running. */
export const closeAll = () => Promise.all([...live].map((h) => h.close()));

const basic = (hubId, key) => `Basic ${Buffer.from(`${hubId}:${key}`).toString('base64')}`;

/** What a signed-up tenant can do, over HTTP only (shared by the in-process hub and HUB_BIN mode). */
function tenantHandle(api, r) {
  const hubId = r.body.hub_id;
  const agent = { hubId, key: r.body.agent_key.secret };
  const device = r.body.device.credential;
  return {
    hubId, agent, device, keyId: r.body.agent_key.id, deviceId: r.body.device.id,
    /** approval ask (source=api → no grace period → pushed immediately unless overridden) */
    ask: (body = {}, who = agent) =>
      api('POST', '/v1/asks', { agent: who, body: { type: 'approval', title: 'Run tests', action: { kind: 'bash', command: 'npm test' }, ...body } }),
    get: (id, qs = '', who = agent) => api('GET', `/v1/asks/${id}${qs}`, { agent: who }),
    cancel: (id, body = {}, who = agent) => api('POST', `/v1/asks/${id}/cancel`, { agent: who, body }),
    /** device side: fetch the ask (for its nonce/version), then answer */
    view: (id) => api('GET', `/v1/asks/${id}`, { device }),
    answer: async (id, body = { action: 'accept', option_id: 'allow' }, { raw = false } = {}) => {
      const v = await api('GET', `/v1/asks/${id}`, { device });
      const nonce = v.body?.nonce ?? 'missing';
      return api('POST', `/v1/asks/${id}/answer`, { device, body: raw ? body : { nonce, ...body } });
    },
  };
}

/** One HTTP call; `baseFor` decides which server a credential belongs to (always the one hub, except in HUB_BIN mode with two). */
function makeApi(baseFor) {
  return async function api(method, path, { agent, device, body, headers = {}, raw, base: forced } = {}) {
    const auth = agent ? basic(agent.hubId, agent.key) : device ? `Bearer ${device}` : undefined;
    const res = await globalThis.fetch((forced ?? baseFor({ agent, device })) + path, {
      method,
      headers: { ...(auth ? { authorization: auth } : {}), ...(body !== undefined ? { 'content-type': 'application/json' } : {}), ...headers },
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const text = await res.text();
    return { status: res.status, body: raw ? text : text ? JSON.parse(text) : null, headers: res.headers };
  };
}

/**
 * Boots a hub on a random port with an in-memory (or given) DB and a controllable clock.
 *
 * With the environment variable HUB_BIN set to a compiled Go `unstick-hub`, the SAME call instead starts that binary as a
 * separate process on a fresh Postgres schema (see go-hub.mjs) and returns the same handle, limited to what exists over the
 * network: `base`, `api`, `signup`, `close`, and `channel` (derived from the hub's log lines, see GoLogChannel). Real time only:
 * `clock`, `fetch` and a custom `channel` are in-process features and are refused; `hub`, `db`, `cfg`, `advance` and `tick`
 * throw. Without HUB_BIN nothing changes.
 */
export async function startHub(opts = {}) {
  if (process.env.HUB_BIN) return startBinaryHub(opts);
  return startInProcessHub(opts);
}

async function startInProcessHub({ env = {}, fetch, dbPath = ':memory:', clock, channel = new RecordingChannel(), realTime = false } = {}) {
  const cfg = loadConfig({ HUB_DB: dbPath, ...env });
  cfg.sweepMs = realTime ? 100 : 0; // fake clock: tests drive tick() by hand; real time: the hub sweeps itself (CLI tests spawn real processes)
  const c = clock ?? { t: 1_800_000_000_000 };
  const db = openDb(dbPath);
  const logs = [];
  const hub = createHub({ cfg, db, now: realTime ? () => Date.now() : () => c.t, fetch, log: (o) => logs.push(o), extraChannels: [channel] });
  const { port } = await hub.listen(0, '127.0.0.1');
  hub.server.unref(); // a failing test must not leave the process hanging on an open server
  const base = `http://127.0.0.1:${port}`;

  const api = makeApi(() => base);

  /** Sign up a fresh tenant and return handles that carry their own credentials. */
  async function signup({ reachable = true } = {}) {
    const r = await api('POST', '/v1/register', { body: { device_name: 'test phone' } });
    if (r.status !== 201) throw new Error(`register failed: ${r.status} ${JSON.stringify(r.body)}`);
    const t = tenantHandle(api, r);
    t.user = hub.accounts.userByHubId(t.hubId);
    if (reachable) channel.reachableUsers.add(t.user.id);
    return t;
  }

  const handle = {
    hub, db, cfg, clock: c, base, logs, api, signup, channel,
    advance: (ms) => (c.t += ms),
    tick: () => hub.tick(),
    close: async () => {
      if (!live.has(handle)) return; // idempotent
      live.delete(handle);
      await hub.close();
      db.close();
    },
  };
  live.add(handle);
  return handle;
}

/**
 * The push channel of a hub that runs as a separate process: all the tests can see of it is the Go hub's log channel, which
 * writes one JSON log line per push it was asked to make (`notify`, and `remind` for the louder reminder). It never says whom a
 * push was for, so `userId` is undefined: tests that need it must go by ask id. "Resolved" pushes are not logged, so
 * `of('resolved')` is always empty here. Log lines reach this process a moment after the hub made the call: use `until`.
 */
class GoLogChannel {
  name = 'log';
  calls = [];
  watch(goHub) {
    goHub.onLog((o) => {
      if (o.msg === 'notify') this.calls.push({ method: 'requested', id: o.id, userId: undefined, ask: undefined });
      else if (o.msg === 'remind') this.calls.push({ method: 'reminded', id: o.id, userId: undefined, ask: undefined });
    });
  }
  of(method, id) {
    return this.calls.filter((c) => c.method === method && (!id || c.id === id));
  }
}

const notOverTheNetwork = (what) => () => {
  throw new Error(`${what} only exists in-process: it is not available with HUB_BIN (the hub is a separate process)`);
};

async function startBinaryHub({ env = {}, fetch, dbPath, clock, channel, realTime = false } = {}) {
  for (const [name, v] of Object.entries({ fetch, clock, channel })) {
    if (v !== undefined) throw new Error(`startHub({ ${name} }) is in-process only and cannot be used with HUB_BIN`);
  }
  if (dbPath !== undefined && dbPath !== ':memory:') throw new Error('startHub({ dbPath }) cannot be used with HUB_BIN: the hub runs on a fresh Postgres schema');
  if (!realTime) throw new Error('HUB_BIN needs realTime: true: the hub runs on the wall clock');
  const { startGoHub } = await import('./go-hub.mjs');
  const chan = new GoLogChannel();
  const main = await startGoHub({ env });
  chan.watch(main);
  // The Go hub has one switch for "a push channel is reachable" for the whole process (HUB_LOG_NOTIFIER=1). A tenant that must be
  // unreachable (`signup({ reachable: false })`) therefore lives on a second hub process with its own schema; `api` finds the right
  // one from the credentials, `t.base` says which it is.
  let silent = null;
  const routes = new Map(); // hub id / device credential → base URL of the hub that owns that tenant
  const api = makeApi(({ agent, device }) => routes.get(agent?.hubId) ?? routes.get(device) ?? main.base);

  async function signup({ reachable = true } = {}) {
    let target = main;
    if (!reachable) {
      silent ??= await startGoHub({ env: { ...env, HUB_LOG_NOTIFIER: '0' } }).then((h) => (chan.watch(h), h));
      target = silent;
    }
    const r = await api('POST', '/v1/register', { body: { device_name: 'test phone' }, base: target.base });
    if (r.status !== 201) throw new Error(`register failed: ${r.status} ${JSON.stringify(r.body)}`);
    const t = tenantHandle(api, r);
    t.base = target.base;
    routes.set(t.hubId, target.base);
    routes.set(t.device, target.base);
    return t;
  }

  const handle = {
    get hub() { return notOverTheNetwork('hub')(); },
    get db() { return notOverTheNetwork('db')(); },
    get cfg() { return notOverTheNetwork('cfg')(); },
    get clock() { return notOverTheNetwork('clock')(); },
    advance: notOverTheNetwork('advance'),
    tick: notOverTheNetwork('tick'),
    base: main.base, logs: main.logs, api, signup, channel: chan, process: main.process,
    close: async () => {
      if (!live.has(handle)) return; // idempotent
      live.delete(handle);
      await Promise.all([main.stop(), silent?.stop()]);
    },
  };
  live.add(handle);
  return handle;
}

export const until = async (fn, ms = 3000) => {
  const t0 = Date.now();
  while (!(await fn())) {
    if (Date.now() - t0 > ms) throw new Error('timed out waiting for condition');
    await new Promise((r) => setTimeout(r, 10));
  }
};
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

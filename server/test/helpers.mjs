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

/** Boots a hub on a random port with an in-memory (or given) DB and a controllable clock. */
export async function startHub({ env = {}, fetch, dbPath = ':memory:', clock, channel = new RecordingChannel(), realTime = false } = {}) {
  const cfg = loadConfig({ HUB_DB: dbPath, ...env });
  cfg.sweepMs = realTime ? 100 : 0; // fake clock: tests drive tick() by hand; real time: the hub sweeps itself (CLI tests spawn real processes)
  const c = clock ?? { t: 1_800_000_000_000 };
  const db = openDb(dbPath);
  const logs = [];
  const hub = createHub({ cfg, db, now: realTime ? () => Date.now() : () => c.t, fetch, log: (o) => logs.push(o), extraChannels: [channel] });
  const { port } = await hub.listen(0, '127.0.0.1');
  hub.server.unref(); // a failing test must not leave the process hanging on an open server
  const base = `http://127.0.0.1:${port}`;

  async function api(method, path, { agent, device, body, headers = {}, raw } = {}) {
    const auth = agent ? basic(agent.hubId, agent.key) : device ? `Bearer ${device}` : undefined;
    const res = await globalThis.fetch(base + path, {
      method,
      headers: { ...(auth ? { authorization: auth } : {}), ...(body !== undefined ? { 'content-type': 'application/json' } : {}), ...headers },
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const text = await res.text();
    return { status: res.status, body: raw ? text : text ? JSON.parse(text) : null, headers: res.headers };
  }

  /** Sign up a fresh tenant and return handles that carry their own credentials. */
  async function signup({ reachable = true } = {}) {
    const r = await api('POST', '/v1/register', { body: { device_name: 'test phone' } });
    if (r.status !== 201) throw new Error(`register failed: ${r.status} ${JSON.stringify(r.body)}`);
    const hubId = r.body.hub_id;
    const agent = { hubId, key: r.body.agent_key.secret };
    const device = r.body.device.credential;
    const user = hub.accounts.userByHubId(hubId);
    if (reachable) channel.reachableUsers.add(user.id);
    const t = {
      hubId, agent, device, user, keyId: r.body.agent_key.id, deviceId: r.body.device.id,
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

export const until = async (fn, ms = 3000) => {
  const t0 = Date.now();
  while (!(await fn())) {
    if (Date.now() - t0 > ms) throw new Error('timed out waiting for condition');
    await new Promise((r) => setTimeout(r, 10));
  }
};
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

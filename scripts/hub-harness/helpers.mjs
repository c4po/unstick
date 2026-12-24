// What the CLI tests (cli/test) need from a hub: `startHub()` runs the compiled Go hub (see go-hub.mjs for which binary and which
// database) as a separate process and hands back what exists over the network: `base`, `api`, `signup`, `logs`, `channel`, `close`.
// Real time only, and a test cannot look inside the hub: the Go hub's own tests (hub/test) are the ones that move a clock and read
// the database.
import { startGoHub } from './go-hub.mjs';

const live = new Set();
/** Closes every hub a test file started — wired into `after()` so a failing test cannot leave a server running. */
export const closeAll = () => Promise.all([...live].map((h) => h.close()));

const basic = (hubId, key) => `Basic ${Buffer.from(`${hubId}:${key}`).toString('base64')}`;

/** What a signed-up tenant can do, over HTTP only. */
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

/** One HTTP call; `baseFor` decides which hub process a credential belongs to. */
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
 * The push channel of a hub that runs as a separate process: all the tests can see of it is the hub's log channel, which writes one
 * JSON log line per push it was asked to make (`notify`, and `remind` for the louder reminder). It never says whom a push was for,
 * so `userId` is undefined: tests that need it must go by ask id. "Resolved" pushes are not logged, so `of('resolved')` is always
 * empty here. Log lines reach this process a moment after the hub made the call: use `until`.
 */
class LogChannel {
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

/**
 * Starts a hub on a random port and a fresh Postgres schema. `env` is added to the hub's environment (settings such as
 * HUB_REGISTRATION=closed).
 */
export async function startHub({ env = {} } = {}) {
  const chan = new LogChannel();
  const main = await startGoHub({ env });
  chan.watch(main);
  // The hub has one switch for "a push channel is reachable" for the whole process (HUB_LOG_NOTIFIER=1). A tenant that must be
  // unreachable (`signup({ reachable: false })`) therefore lives on a second hub process with its own schema; `api` finds the right
  // one from the credentials, `t.base` says which it is.
  let silent = null;
  const routes = new Map(); // hub id / device credential → base URL of the hub that owns that tenant
  const api = makeApi(({ agent, device }) => routes.get(agent?.hubId) ?? routes.get(device) ?? main.base);

  /** Sign up a fresh tenant and return handles that carry their own credentials. */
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

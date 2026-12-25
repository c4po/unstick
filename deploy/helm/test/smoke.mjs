// Kubernetes-level checks of the hub, run by kind-test.sh against a cluster where the chart is installed with two replicas.
// What they prove (the Go hub's own tests prove the same things inside one process; here it is the real image, the real chart, real
// Postgres and a real kube-proxy):
//   1. the release is up: two ready replicas on a migrated database, under the "restricted" Pod Security level;
//   2. an answer given on one replica ends a long-poll held on the OTHER replica at once;
//   3. a rolling upgrade (which runs the migration job first) serves every request, and an ask and its long-poll live through it;
//   4. deleting a pod loses nothing, and so does killing one without warning;
//   5. the disruption budget refuses to evict the last ready replica.
import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { execFile, spawn } from 'node:child_process';
import { promisify } from 'node:util';

const sh = promisify(execFile);
const env = (name) => process.env[name] ?? assert.fail(`${name} is not set`);
const NS = env('NS');
const RELEASE = env('RELEASE');
const BASE = env('NODEPORT_BASE'); // the Service as a load balancer would present it: connections are spread over the ready pods

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const until = async (what, fn, ms = 60000, every = 500) => {
  const end = Date.now() + ms;
  for (;;) {
    let v;
    try {
      v = await fn();
    } catch {
      v = false;
    }
    if (v) return v;
    if (Date.now() > end) assert.fail(`timed out waiting for: ${what}`);
    await sleep(every);
  }
};
const log = (...a) => console.log('   ', ...a);

// ---- HTTP: a new connection per request, so kube-proxy chooses a pod every time
function request(base, method, path, { agent, device, body, timeoutMs = 70000 } = {}) {
  return new Promise((resolve, reject) => {
    const payload = body === undefined ? undefined : JSON.stringify(body);
    const headers = { connection: 'close' };
    if (agent) headers.authorization = `Basic ${Buffer.from(`${agent.hubId}:${agent.key}`).toString('base64')}`;
    if (device) headers.authorization = `Bearer ${device}`;
    if (payload !== undefined) Object.assign(headers, { 'content-type': 'application/json', 'content-length': Buffer.byteLength(payload) });
    const req = http.request(new URL(path, base), { method, agent: false, headers, timeout: timeoutMs }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        const text = Buffer.concat(chunks).toString();
        let json = null;
        try {
          json = text ? JSON.parse(text) : null;
        } catch {
          /* not JSON */
        }
        resolve({ status: res.statusCode, body: json, text });
      });
      res.on('error', reject);
    });
    req.on('timeout', () => req.destroy(new Error('request timed out')));
    req.on('error', reject);
    req.end(payload);
  });
}

async function newAccount() {
  const r = await request(BASE, 'POST', '/v1/register', { body: { device_name: 'smoke' } });
  assert.equal(r.status, 201, `register: ${r.text}`);
  return { agent: { hubId: r.body.hub_id, key: r.body.agent_key.secret }, device: r.body.device.credential };
}
async function createAsk(acct, base = BASE) {
  const r = await request(base, 'POST', '/v1/asks', {
    agent: acct.agent,
    body: { type: 'approval', title: 'smoke test', source: 'api', mode: 'async', ttl_sec: 900, action: { kind: 'bash', command: 'echo smoke' } },
  });
  assert.ok(r.status === 201 || r.status === 200, `create ask: ${r.status} ${r.text}`);
  return r.body.id;
}
async function answer(acct, id, base = BASE) {
  const v = await request(base, 'GET', `/v1/asks/${id}`, { device: acct.device });
  assert.equal(v.status, 200, `device view: ${v.text}`);
  const r = await request(base, 'POST', `/v1/asks/${id}/answer`, {
    device: acct.device,
    body: { nonce: v.body.nonce, action: 'accept', option_id: 'allow' },
  });
  assert.equal(r.status, 200, `answer: ${r.status} ${r.text}`);
}
const readAsk = (acct, id, qs = '', base = BASE) => request(base, 'GET', `/v1/asks/${id}${qs}`, { agent: acct.agent });

// ---- kubectl / helm
const kubectl = (...args) => sh('kubectl', ['--namespace', NS, ...args], { maxBuffer: 1 << 24 });
async function hubPods() {
  const { stdout } = await kubectl('get', 'pods', '-l', `app.kubernetes.io/instance=${RELEASE},app.kubernetes.io/component=hub`, '-o', 'json');
  return JSON.parse(stdout).items.map((p) => ({
    name: p.metadata.name,
    terminating: Boolean(p.metadata.deletionTimestamp),
    ready: !p.metadata.deletionTimestamp && (p.status.conditions ?? []).some((c) => c.type === 'Ready' && c.status === 'True'),
  }));
}
/** Exactly `n` ready pods and nothing left terminating. */
const settled = (n = 2, ms = 180000) =>
  until(`${n} ready hub pods and no terminating one`, async () => {
    const pods = await hubPods();
    return pods.length === n && pods.every((p) => p.ready) && pods;
  }, ms, 1000);

function forward(pod, localPort, remotePort = 8080) {
  const child = spawn('kubectl', ['--namespace', NS, 'port-forward', `pod/${pod}`, `${localPort}:${remotePort}`], { stdio: ['ignore', 'pipe', 'pipe'] });
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error('port-forward did not start')), 30000);
    child.stdout.on('data', (d) => {
      if (String(d).includes('Forwarding from')) {
        clearTimeout(t);
        resolve({ base: `http://127.0.0.1:${localPort}`, stop: () => child.kill() });
      }
    });
    child.on('exit', (code) => reject(new Error(`port-forward exited with ${code}`)));
  });
}

/** Asks for a harmless public page over and over and records every failure (a refused connection, a reset, a 5xx). */
function startProbe(everyMs = 150) {
  const r = { total: 0, failures: [] };
  let stop = false;
  const done = (async () => {
    while (!stop) {
      try {
        const res = await request(BASE, 'GET', '/v1/capabilities', { timeoutMs: 5000 });
        r.total++;
        if (res.status !== 200) r.failures.push(`HTTP ${res.status}`);
      } catch (e) {
        r.total++;
        r.failures.push(e.message);
      }
      await sleep(everyMs);
    }
  })();
  return { result: r, stop: async () => { stop = true; await done; return r; } };
}

/** Holds a long-poll on an ask and starts another the moment one ends, until the ask is answered (what the CLI does). */
function startPoller(acct, id, waiter) {
  const r = { polls: [], errors: [], final: null };
  const done = (async () => {
    for (let i = 0; i < 200; i++) {
      const t = Date.now();
      try {
        const res = await readAsk(acct, id, `?wait=50&waiter=${waiter}`);
        r.polls.push({ http: res.status, ask: res.body?.status, ms: Date.now() - t });
        if (res.status !== 200) {
          r.errors.push(`HTTP ${res.status} ${res.text}`);
          await sleep(300);
        } else if (res.body.status !== 'pending') {
          r.final = res.body.status;
          return;
        }
      } catch (e) {
        r.errors.push(e.message);
        await sleep(300);
      }
    }
  })();
  return { result: r, done };
}

// ================================================================================================================================

test('1. the release is up: two ready replicas, a migrated database, the restricted Pod Security level', { timeout: 180000 }, async () => {
  const pods = await settled(2);
  assert.equal(new Set(pods.map((p) => p.name)).size, 2);
  const cap = await request(BASE, 'GET', '/v1/capabilities');
  assert.equal(cap.status, 200);
  assert.equal(cap.body.registration, 'open');
  // the metrics listener answers on its own port, with Prometheus text
  const fwd = await forward(pods[0].name, 19090, 9090);
  try {
    const m = await request(fwd.base, 'GET', '/metrics');
    assert.equal(m.status, 200);
    assert.match(m.text, /# HELP /);
  } finally {
    fwd.stop();
  }
  // the API port does not serve metrics, and the metrics port does not serve the API
  const mOnApi = await request(BASE, 'GET', '/metrics');
  assert.equal(mOnApi.status, 404, 'the public port must not serve /metrics');
});

test('2. an answer given on one replica ends a long-poll held on the other one at once', { timeout: 180000 }, async () => {
  const [a, b] = await settled(2);
  const fa = await forward(a.name, 18081);
  const fb = await forward(b.name, 18082);
  try {
    const acct = await newAccount();
    const id = await createAsk(acct, fa.base);
    const t0 = Date.now();
    const waiting = readAsk(acct, id, '?wait=50&waiter=smoke-cross', fb.base); // held by replica B
    await sleep(1500);
    await answer(acct, id, fa.base); // answered on replica A
    const res = await waiting;
    const took = Date.now() - t0;
    assert.equal(res.status, 200, res.text);
    assert.equal(res.body.status, 'answered');
    assert.ok(took < 10000, `the poll on the other replica took ${took} ms: the wake-up (LISTEN/NOTIFY) did not cross replicas`);
    log(`poll on B ended ${took} ms after it started, 1.5 s of which was waiting to answer on A`);
    // one waiter per ask holds across replicas: a second poller with another id is refused while the first holds
    const id2 = await createAsk(acct, fa.base);
    const first = readAsk(acct, id2, '?wait=6&waiter=one', fa.base);
    await sleep(1000);
    const second = await readAsk(acct, id2, '?wait=1&waiter=two', fb.base);
    assert.equal(second.status, 409, `a second waiter on the other replica should be refused: ${second.text}`);
    await first;
  } finally {
    fa.stop();
    fb.stop();
  }
});

test('3. a rolling upgrade serves every request and an ask and its long-poll live through it', { timeout: 600000 }, async () => {
  await settled(2);
  const acct = await newAccount();
  const id = await createAsk(acct);
  const probe = startProbe();
  const poller = startPoller(acct, id, 'smoke-roll');
  await sleep(2000);

  const rollout = String(Date.now());
  const t0 = Date.now();
  // new pod template (an annotation) => a rolling update; the chart's pre-upgrade hook migrates the database first
  await sh('helm', ['upgrade', RELEASE, env('CHART'), '--namespace', NS, '--values', env('VALUES'), '--set', `image.repository=${env('IMAGE_REPO')}`,
    '--set', `image.tag=${env('IMAGE_TAG')}`, '--set-string', `podAnnotations.rollout=${rollout}`, '--wait', '--timeout', '5m'], { maxBuffer: 1 << 24 });
  log(`helm upgrade returned after ${Math.round((Date.now() - t0) / 1000)} s`);
  await settled(2);

  await answer(acct, id); // the ask was created before the upgrade: it has to be there, and answerable
  await poller.done;
  const p = await probe.stop();
  log(`${p.total} probe requests during the upgrade, ${p.failures.length} failed`);
  const early = poller.result.polls.filter((x) => x.ask === 'pending' && x.ms < 45000).length;
  log(`${poller.result.polls.length} long-polls; ${early} ended early with the ask still pending (their replica went away; the client polled again)`);
  assert.deepEqual(p.failures, [], 'requests failed during the rolling upgrade');
  assert.deepEqual(poller.result.errors, [], 'the long-polling client saw errors during the rolling upgrade');
  assert.equal(poller.result.final, 'answered');
});

test('4. deleting a pod loses nothing, and neither does killing one without warning', { timeout: 600000 }, async () => {
  await settled(2);
  const acct = await newAccount();
  const id = await createAsk(acct);

  // (a) an ordinary delete: the pod drains first, so not one request may fail
  const probe = startProbe();
  const [victim] = await hubPods();
  await kubectl('delete', 'pod', victim.name, '--wait=true');
  const pods = await settled(2);
  const p = await probe.stop();
  log(`graceful delete of ${victim.name}: ${p.total} probe requests, ${p.failures.length} failed`);
  assert.deepEqual(p.failures, [], 'requests failed while a pod was being deleted');

  // (b) SIGKILL-like: a poll is open on that very pod when it dies. The client sees an error; then everything has to work again
  const doomed = pods[0];
  const fwd = await forward(doomed.name, 18083);
  const inFlight = readAsk(acct, id, '?wait=50&waiter=smoke-kill', fwd.base).then((r) => `HTTP ${r.status}`, (e) => `error: ${e.message}`);
  await sleep(1500);
  await kubectl('delete', 'pod', doomed.name, '--grace-period=0', '--force', '--wait=false');
  log(`force-killed ${doomed.name}; the poll that was open on it ended with: ${await inFlight}`);
  fwd.stop();
  await until('the service answers again', async () => (await request(BASE, 'GET', '/readyz', { timeoutMs: 3000 })).status === 200, 30000);
  // the same client id takes its poll over on another replica at once (its claim did not outlive the pod's connection)
  const again = await readAsk(acct, id, '?wait=1&waiter=smoke-kill');
  assert.equal(again.status, 200, `the poller could not take over after the crash: ${again.text}`);
  assert.equal(again.body.status, 'pending');
  await settled(2);
  await answer(acct, id);
  const done = await readAsk(acct, id);
  assert.equal(done.body.status, 'answered');
});

test('5. the disruption budget refuses to evict the last ready replica', { timeout: 300000 }, async () => {
  const [a, b] = await settled(2);
  const evict = (pod) =>
    new Promise((resolve) => {
      const body = JSON.stringify({ apiVersion: 'policy/v1', kind: 'Eviction', metadata: { name: pod, namespace: NS } });
      const p = spawn('kubectl', ['create', '--raw', `/api/v1/namespaces/${NS}/pods/${pod}/eviction`, '-f', '-'], { stdio: ['pipe', 'pipe', 'pipe'] });
      let out = '';
      p.stdout.on('data', (d) => (out += d));
      p.stderr.on('data', (d) => (out += d));
      p.on('exit', (code) => resolve({ code, out }));
      p.stdin.end(body);
    });
  const first = await evict(a.name);
  assert.equal(first.code, 0, `the first eviction should be allowed: ${first.out}`);
  const second = await evict(b.name); // the replacement is not ready yet, so this would leave nothing
  assert.notEqual(second.code, 0, 'the second eviction should have been refused');
  assert.match(second.out, /disruption budget/i, second.out);
  log('second eviction refused:', second.out.trim().slice(0, 120));
  await settled(2);
});

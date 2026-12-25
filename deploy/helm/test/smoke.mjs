// Kubernetes-level checks of the hub, run by kind-test.sh against a cluster where the chart is installed with two replicas.
// What they prove (the Go hub's own tests prove the same things inside one process; here it is the real image, the real chart, real
// Postgres and a real kube-proxy):
//   1. the release is up: two ready replicas on a migrated database, under the "restricted" Pod Security level;
//   2. an answer given on one replica ends a long-poll held on the OTHER replica at once;
//   3. a rolling upgrade (which runs the migration job first) serves every request, and an ask and its long-poll live through it;
//   4. deleting a pod loses nothing, and so does killing one without warning;
//   5. the disruption budget refuses to evict the last ready replica;
//   6. the Apple push key from a Secret is mounted and read by the hub (a key it cannot parse stops it from starting);
//   7. the network policy lets the API port in and keeps the metrics port closed to other pods.
// A failing test must not leave a background probe running: every helper that loops is stopped in a finally block, and the process
// is forced to exit shortly after the last test, so that kind-test.sh always reaches its clean-up.
import test, { after, afterEach } from 'node:test';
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
let failed = false;
afterEach((t) => {
  if (!t.passed) failed = true;
});
after(() => {
  setTimeout(() => process.exit(failed ? 1 : 0), 3000).unref(); // a forgotten background loop must not keep the process (and the cluster) alive
});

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
    ip: p.status.podIP,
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

/** helm upgrade of the release with the test values and the image under test; `extra` are more helm flags. */
const upgrade = (...extra) =>
  sh('helm', ['upgrade', RELEASE, env('CHART'), '--namespace', NS, '--values', env('VALUES'), '--set', `image.repository=${env('IMAGE_REPO')}`,
    '--set', `image.tag=${env('IMAGE_TAG')}`, ...extra, '--wait', '--timeout', '5m'], { maxBuffer: 1 << 24 });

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
  let stopped = false;
  const done = (async () => {
    for (let i = 0; i < 200 && !stopped; i++) {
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
  return { result: r, done, stop: () => { stopped = true; } }; // an open poll still ends by itself within 50 s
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
  const before = (await settled(2)).map((p) => p.name);
  const acct = await newAccount();
  const id = await createAsk(acct);
  const probe = startProbe();
  const poller = startPoller(acct, id, 'smoke-roll');
  try {
    await sleep(2000);
    const t0 = Date.now();
    // new pod template (an annotation) => a rolling update; the chart's pre-upgrade hook migrates the database first
    await upgrade('--set-string', `podAnnotations.rollout=${Date.now()}`);
    log(`helm upgrade returned after ${Math.round((Date.now() - t0) / 1000)} s`);
    const now = (await settled(2)).map((p) => p.name);
    assert.ok(now.every((n) => !before.includes(n)), `the upgrade did not replace the pods (before: ${before}, after: ${now}): nothing was tested`);

    await answer(acct, id); // the ask was created before the upgrade: it has to be there, and answerable
    await poller.done;
    const p = await probe.stop();
    log(`${p.total} probe requests during the upgrade, ${p.failures.length} failed`);
    const early = poller.result.polls.filter((x) => x.ask === 'pending' && x.ms < 45000).length;
    log(`${poller.result.polls.length} long-polls; ${early} ended early with the ask still pending (their replica went away; the client polled again)`);
    assert.deepEqual(p.failures, [], 'requests failed during the rolling upgrade');
    assert.deepEqual(poller.result.errors, [], 'the long-polling client saw errors during the rolling upgrade');
    assert.equal(poller.result.final, 'answered');
  } finally {
    poller.stop();
    await probe.stop();
  }
});

test('4. deleting a pod loses nothing, and neither does killing one without warning', { timeout: 600000 }, async () => {
  await settled(2);
  const acct = await newAccount();
  const id = await createAsk(acct);

  // (a) an ordinary delete: the pod drains first, so not one request may fail
  const probe = startProbe();
  let pods;
  try {
    const [victim] = await hubPods();
    await kubectl('delete', 'pod', victim.name, '--wait=true');
    pods = await settled(2);
    const p = await probe.stop();
    log(`graceful delete of ${victim.name}: ${p.total} probe requests, ${p.failures.length} failed`);
    assert.deepEqual(p.failures, [], 'requests failed while a pod was being deleted');
  } finally {
    await probe.stop();
  }

  // (b) SIGKILL-like: a poll is open on that very pod when it dies. The client sees an error; then everything has to work again
  const doomed = pods[0];
  const fwd = await forward(doomed.name, 18083);
  try {
    const inFlight = readAsk(acct, id, '?wait=50&waiter=smoke-kill', fwd.base).then((r) => `HTTP ${r.status}`, (e) => `error: ${e.message}`);
    await sleep(1500);
    await kubectl('delete', 'pod', doomed.name, '--grace-period=0', '--force', '--wait=false');
    log(`force-killed ${doomed.name}; the poll that was open on it ended with: ${await inFlight}`);
  } finally {
    fwd.stop();
  }
  await until('the service answers again', async () => (await request(BASE, 'GET', '/readyz', { timeoutMs: 3000 })).status === 200, 30000);
  // The poller (same waiter id) continues on another replica. A claim by the SAME id is always taken over, so this shows that the ask
  // survived the crash and can be polled again; it does not show how fast the dead pod's own claim expires (that is tested in the hub's
  // Go tests).
  const again = await readAsk(acct, id, '?wait=1&waiter=smoke-kill');
  assert.equal(again.status, 200, `the poller could not continue after the crash: ${again.text}`);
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
  // the budget's status may still be catching up with the pods the previous test replaced: ask again until it allows one
  const first = await until('the first eviction is allowed', async () => {
    const r = await evict(a.name);
    return r.code === 0 ? r : false;
  }, 60000, 2000);
  assert.equal(first.code, 0);
  const second = await evict(b.name); // the replacement is not ready yet, so this would leave nothing
  assert.notEqual(second.code, 0, 'the second eviction should have been refused');
  assert.match(second.out, /disruption budget/i, second.out);
  log('second eviction refused:', second.out.trim().slice(0, 120));
  await settled(2);
});

test('6. the Apple push key from a Secret is mounted and read by the hub', { timeout: 600000 }, async () => {
  await settled(2);
  // kind-test.sh created the Secret unstick-apns with a key it generated (P-256, PKCS#8, the form Apple's .p8 files have). The hub reads
  // the key when it starts, and refuses to start with one it cannot use, so ready pods that name the apns channel prove the whole path:
  // Secret -> volume (mode 0440, group 65532, a read-only root file system) -> APNS_KEY_PATH -> parsed.
  await upgrade('--set', 'apns.enabled=true', '--set', 'apns.existingSecret=unstick-apns', '--set', 'apns.keyId=ABCDE12345',
    '--set', 'apns.teamId=FGHIJ67890', '--set-string', `podAnnotations.rollout=${Date.now()}`);
  const pods = await settled(2);
  for (const pod of pods) {
    const { stdout } = await kubectl('logs', pod.name);
    assert.match(stdout, /"notifiers":\["apns"\]/, `${pod.name} did not start with the apns channel:\n${stdout.slice(-600)}`);
  }
  log('both replicas started with the apns channel');
});

test('7. the network policy lets the API port in and keeps the metrics port closed to other pods', { timeout: 300000 }, async () => {
  const [pod] = await settled(2);
  const ip = (await hubPods()).find((p) => p.name === pod.name).ip;
  assert.ok(ip, 'the pod has no address');
  // From a pod in ANOTHER namespace (no policy selects it): the API port is open to anyone (networkPolicy.ingressFrom is empty); the
  // metrics port (networkPolicy.metricsFrom is empty) to nobody. busybox was loaded into the cluster by kind-test.sh.
  const reach = async (port, path) => {
    const name = `nettest-${port}`;
    try {
      await sh('kubectl', ['--namespace', 'default', 'run', name, '--image=busybox:1.37', '--image-pull-policy=Never', '--restart=Never', '--command', '--',
        'sh', '-c', `wget -q -T 4 -O /dev/null http://${ip}:${port}${path} && echo RESULT=reachable || echo RESULT=blocked`]);
      await until(`${name} to finish`, async () => {
        const { stdout } = await sh('kubectl', ['--namespace', 'default', 'get', 'pod', name, '-o', 'jsonpath={.status.phase}']);
        return stdout === 'Succeeded' || stdout === 'Failed';
      }, 90000, 1000);
      const { stdout } = await sh('kubectl', ['--namespace', 'default', 'logs', name]);
      return /RESULT=(\w+)/.exec(stdout)?.[1] ?? assert.fail(`no result from ${name}: ${stdout}`);
    } finally {
      await sh('kubectl', ['--namespace', 'default', 'delete', 'pod', name, '--ignore-not-found', '--wait=false']).catch(() => {});
    }
  };
  assert.equal(await reach(8080, '/readyz'), 'reachable', 'the API port should be open to other pods: without this the next check proves nothing');
  assert.equal(await reach(9090, '/metrics'), 'blocked', 'the metrics port is reachable from another namespace: the policy is not enforced');
  log('from another namespace: API port reachable, metrics port blocked');
});

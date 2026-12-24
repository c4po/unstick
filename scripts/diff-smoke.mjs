#!/usr/bin/env node
// Differential smoke: sends ONE sequence of HTTP requests to the Node hub and to the Go hub, normalises what is volatile (ids,
// timestamps, secrets, nonces) and compares status, the headers that matter and the JSON bodies field by field.
// Dependency-free: needs only Node >= 22, and for the automatic mode the Go binary plus a Postgres (see hub/README.md).
//
//   HUB_BIN=/path/to/unstick-hub node scripts/diff-smoke.mjs          boots both hubs itself (Go on a fresh Postgres schema)
//   node scripts/diff-smoke.mjs --node http://127.0.0.1:8080 --go http://127.0.0.1:8081
//                                                                     compares two hubs that are already running
//   options: --verbose (show the normalised response of identical steps too) · --only REGEX (steps whose label matches)
//            --json (machine-readable report) · --help
//
// Both hubs must run with the same settings. The automatic mode starts them with HUB_LOG_NOTIFIER=1 (the log channel counts as a
// reachable push channel) and otherwise the defaults; with hubs you started yourself, set the same (the step that fills a key's
// pending-ask cap reads the limit from /v1/capabilities and adapts). Exit status: 0 = no unexpected difference, 1 = at least one,
// 2 = could not run.
//
// DELIBERATE differences (the Go hub is not meant to match the Node hub there) are marked on their step with `known: <id>` below
// and listed in KNOWN. They are reported, never fatal. Everything else is a finding.
import { spawn } from 'node:child_process';
import http from 'node:http';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..');

/** Deliberate differences between the hubs (design decisions of the Go rewrite). */
const KNOWN = {
  re2: 'text.pattern is an RE2 expression in Go (no look-ahead or back-references; rejected with 400); JavaScript regular expressions in Node',
  codepoints: 'string lengths count code points in Go and UTF-16 code units in Node',
  nul: 'NUL characters in client text are a 400 in Go',
  ntfy: 'the ntfy channel is dropped in Go (no PUT /v1/channels/ntfy, no ntfy_topic_set in /v1/me)',
  links: 'the /d/ decision-link pages are dropped in Go',
};
/** Differences that are deliberate wherever they show up (a field the Go hub no longer has). */
const KNOWN_PATHS = [{ path: /^body(\.\w+|\[\d+\])*\.ntfy_topic_set$/, id: 'ntfy' }];

// ───────────────────────────── command line ─────────────────────────────

const argv = process.argv.slice(2);
const opt = (name) => { const i = argv.indexOf(name); return i >= 0 ? argv[i + 1] : undefined; };
const flag = (name) => argv.includes(name);
if (flag('--help') || flag('-h')) {
  console.log(readHeader());
  process.exit(0);
}
function readHeader() {
  return `usage: HUB_BIN=<unstick-hub> node scripts/diff-smoke.mjs [--verbose] [--only REGEX] [--json]
       node scripts/diff-smoke.mjs --node <url> --go <url> [--verbose] [--only REGEX] [--json]
Sends the same ~230 requests to the Node hub and the Go hub and prints every difference (see the comment at the top of this file).`;
}

// ───────────────────────────── booting the hubs ─────────────────────────────

const SHARED_ENV = { HUB_LOG_NOTIFIER: '1' };

async function bootNode() {
  const child = spawn(process.execPath, ['src/index.mjs'], { cwd: join(ROOT, 'server'), env: { PATH: process.env.PATH, PORT: '0', HUB_DB: ':memory:', ...SHARED_ENV } });
  let log = '';
  const port = await new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error(`the Node hub did not start:\n${log}`)), 15_000);
    child.stdout.on('data', (c) => {
      log += c;
      const m = /"port":(\d+)/.exec(log);
      if (m) { clearTimeout(t); resolve(Number(m[1])); }
    });
    child.stderr.on('data', (c) => (log += c));
    child.on('exit', (code) => reject(new Error(`the Node hub exited (${code}):\n${log}`)));
  });
  return { base: `http://127.0.0.1:${port}`, stop: async () => { child.kill('SIGTERM'); } }; // the process started above
}

async function bootGo() {
  if (!process.env.HUB_BIN) throw new Error('set HUB_BIN to a compiled unstick-hub, or pass --node and --go with the URLs of two running hubs');
  const { startGoHub } = await import(pathToFileURL(join(ROOT, 'server', 'test', 'go-hub.mjs')).href);
  const h = await startGoHub({ env: SHARED_ENV });
  return { base: h.base, stop: () => h.stop() };
}

// ───────────────────────────── recording ─────────────────────────────

/** One request on a connection of its own, closed afterwards: for requests a server may answer without reading the body. */
function onceOnItsOwnConnection(url, method, headers, payload) {
  return new Promise((resolve, reject) => {
    const req = http.request(url, { method, headers: { ...headers, connection: 'close' }, agent: false }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => {
        const h = new Headers();
        for (const [k, v] of Object.entries(res.headers)) h.set(k, Array.isArray(v) ? v.join(', ') : String(v));
        resolve({ res: { status: res.statusCode, headers: h }, text: Buffer.concat(chunks).toString('utf8') });
      });
    });
    req.on('error', reject);
    req.end(payload);
  });
}

const basic = (hubId, key) => `Basic ${Buffer.from(`${hubId}:${key}`).toString('base64')}`;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const HEADERS_THAT_MATTER = ['content-type', 'retry-after', 'location', 'www-authenticate', 'cache-control', 'allow'];

/** One hub, as the scenario sees it: `call` sends a request, remembers what came back and returns it untouched. */
function makeHub(name, base) {
  const h = { name, base, steps: [], aliases: [], seen: new Set() };
  /** Names a value for the report (an ask id becomes <ask1/26>), so ids that differ per hub do not show up as differences. */
  h.alias = (value, label) => { if (typeof value === 'string' && value) h.aliases.push([value, `<${label}/${value.length}>`]); return value; };
  h.call = async (label, { method = 'GET', path, agent, device, auth, body, raw, headers = {}, known, expectGo, type, record = true, fresh = false } = {}) => {
    // created_at has millisecond resolution and the hubs order rows created in the same millisecond differently in lists (see the
    // report): one request per 2 ms keeps every comparison deterministic.
    await sleep(2);
    const authorization = auth ?? (agent ? basic(agent.hubId, agent.key) : device ? `Bearer ${device}` : undefined);
    const payload = raw !== undefined ? raw : body !== undefined ? JSON.stringify(body) : undefined;
    const t0 = Date.now();
    let res;
    let text;
    const allHeaders = { ...(authorization ? { authorization } : {}), ...(payload !== undefined && type !== null ? { 'content-type': type ?? 'application/json' } : {}), ...headers };
    try {
      if (fresh) ({ res, text } = await onceOnItsOwnConnection(base + path, method, allHeaders, payload));
      else {
        res = await fetch(base + path, { method, headers: allHeaders, body: payload });
        text = await res.text();
      }
    } catch (e) {
      if (record) h.steps.push({ label, method, path, known, expectGo, error: String(e?.message ?? e) });
      return { status: 0, body: null, headers: new Headers(), text: '' };
    }
    let json;
    try { json = text ? JSON.parse(text) : null; } catch { json = undefined; }
    if (record) h.steps.push({ label, method, path, known, expectGo, status: res.status, headers: res.headers, json, text, ms: Date.now() - t0 });
    return { status: res.status, body: json === undefined ? text : json, headers: res.headers, text };
  };
  return h;
}

// ───────────────────────────── the scenario ─────────────────────────────
//
// Runs once per hub, with that hub's own ids and secrets. Every request is recorded under its label; the two recordings are then
// compared step by step. Keep the steps independent of timing: no sleeps except the long-poll ones, which wait for fixed seconds.

const bad = (n, c = 'x') => c.repeat(n);
// Fake secrets, built from pieces so that no secret-shaped string appears in this file.
const FAKE_AWS = 'AKIA' + 'IOSFODNN7EXAMPLE';
const FAKE_GH = 'ghp_' + bad(36, 'a');

async function scenario(h) {
  const { call, alias } = h;
  const reg = async (label, who) => {
    const r = await call(label, { method: 'POST', path: '/v1/register', body: { device_name: `smoke ${who}` } });
    if (r.status !== 201) throw new Error(`${h.name}: register failed: ${r.status} ${r.text}`);
    alias(r.body.hub_id, `hub_${who}`);
    alias(r.body.agent_key.secret, `agent_key_${who}`);
    alias(r.body.agent_key.id, `key_${who}`);
    alias(r.body.device.credential, `device_${who}`);
    alias(r.body.device.id, `dev_${who}`);
    return { agent: { hubId: r.body.hub_id, key: r.body.agent_key.secret }, device: r.body.device.credential, keyId: r.body.agent_key.id, deviceId: r.body.device.id };
  };

  // ── public ──
  await call('healthz', { path: '/healthz' });
  await call('capabilities', { path: '/v1/capabilities' });
  const caps = (await call('capabilities (again, for the limits)', { path: '/v1/capabilities' })).body;
  await call('unknown route', { path: '/v1/nope' });
  await call('wrong method on a known route', { method: 'DELETE', path: '/v1/asks' });
  await call('OPTIONS on an API route', { method: 'OPTIONS', path: '/v1/asks' });
  await call('register: malformed JSON', { method: 'POST', path: '/v1/register', raw: '{oops' });
  await call('register: body is an array', { method: 'POST', path: '/v1/register', body: [1] });
  await call('register: empty body', { method: 'POST', path: '/v1/register' });
  await call('register: device_name is a number', { method: 'POST', path: '/v1/register', body: { device_name: 7 } });
  const A = await reg('register (account A)', 'a');
  const B = await reg('register (account B, for isolation)', 'b');

  // ── who am I, and who is allowed to ask ──
  await call('me (agent)', { path: '/v1/me', agent: A.agent });
  await call('me (device)', { path: '/v1/me', device: A.device });
  await call('me: no credentials', { path: '/v1/me' });
  await call('me: wrong agent key', { path: '/v1/me', agent: { hubId: A.agent.hubId, key: 'ahk_' + bad(43, 'z') } });
  await call('me: unknown hub id', { path: '/v1/me', agent: { hubId: 'AAAA-AAAA-AAA', key: A.agent.key } });
  await call('me: garbage Authorization header', { path: '/v1/me', auth: 'Basic !!!notbase64!!!' });
  await call('me: unknown authorization scheme', { path: '/v1/me', auth: 'Token abc' });
  await call('me: wrong device credential', { path: '/v1/me', device: 'dvc_' + bad(43, 'z') });
  await call('agent key on a device endpoint', { path: '/v1/keys', agent: A.agent });
  await call('device credential on an agent endpoint', { method: 'POST', path: '/v1/asks', device: A.device, body: { title: 't' } });

  // ── keys ──
  const k2 = await call('keys: create "second"', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'second' } });
  alias(k2.body.id, 'key_second');
  alias(k2.body.secret, 'agent_key_second');
  const second = { hubId: A.agent.hubId, key: k2.body.secret };
  const kn = await call('keys: create notify_only', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'notifier', scope: 'notify_only' } });
  alias(kn.body.id, 'key_notify');
  alias(kn.body.secret, 'agent_key_notify');
  const notifier = { hubId: A.agent.hubId, key: kn.body.secret };
  await call('keys: bad scope', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'x', scope: 'root' } });
  await call('keys: missing name', { method: 'POST', path: '/v1/keys', device: A.device, body: {} });
  await call('keys: name too long', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: bad(200) } });
  await call('keys: rate_per_min is not a number', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'r', rate_per_min: 'fast' } });
  await call('keys: agent may not create keys', { method: 'POST', path: '/v1/keys', agent: A.agent, body: { name: 'evil' } });
  await call('keys: list', { path: '/v1/keys', device: A.device });
  const rot = await call('keys: rotate "second"', { method: 'POST', path: `/v1/keys/${k2.body.id}/rotate`, device: A.device });
  alias(rot.body.secret, 'agent_key_second_rotated');
  await call('keys: the old secret still works during rotation', { path: '/v1/me', agent: second });
  await call('keys: rotate unknown key', { method: 'POST', path: '/v1/keys/key_00000000000000000000/rotate', device: A.device });
  await call('keys: pause "second"', { method: 'POST', path: `/v1/keys/${k2.body.id}/pause`, device: A.device, body: { paused: true } });
  await call('keys: ask with a paused key', { method: 'POST', path: '/v1/asks', agent: second, body: { title: 'paused key' } });
  await call('keys: unpause "second"', { method: 'POST', path: `/v1/keys/${k2.body.id}/pause`, device: A.device, body: { paused: false } });
  await call('keys: notify-only key may not ask', { method: 'POST', path: '/v1/asks', agent: notifier, body: { title: 'nope', action: { kind: 'bash', command: 'ls' } } });
  const n1 = await call('keys: notify-only key may notify', { method: 'POST', path: '/v1/notify', agent: notifier, body: { title: 'build done', level: 'info' } });
  alias(n1.body?.id, 'notice');

  // ── creating asks ──
  const hook = await call('ask: approval from a hook (grace period)', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'Bash: npm test', source: 'hook', thread: 'sess-1', corr: 'c-1', action: { kind: 'bash', command: 'npm test', cwd: '/work/app' }, ttl_sec: 120 } });
  alias(hook.body?.id, 'ask_hook');
  const ap = await call('ask: approval (api source, idempotency key)', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'Run the tests', body: 'ci job 42', action: { kind: 'bash', command: 'npm test' }, idempotency_key: 'smoke-1', thread: 'sess-2', meta: { agent: 'smoke@box' } } });
  alias(ap.body?.id, 'ask_approval');
  const replay = await call('ask: same idempotency key again', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'Run the tests', action: { kind: 'bash', command: 'npm test' }, idempotency_key: 'smoke-1' } });
  alias(replay.body?.id, 'ask_approval');
  await call('ask: identical pending approval is reused', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'Run the tests', body: 'ci job 42', action: { kind: 'bash', command: 'npm test' }, thread: 'sess-2' } });
  const hi = await call('ask: high-risk command is classified', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'Wipe', action: { kind: 'bash', command: 'rm -rf / --no-preserve-root' } } });
  alias(hi.body?.id, 'ask_high');
  const red = await call('ask: secrets in the command are redacted', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: `Deploy with ${FAKE_GH}`, body: `aws key ${FAKE_AWS}`, action: { kind: 'bash', command: `curl -H "Authorization: Bearer ${FAKE_GH}" https://user:hunter2@example.com/x` } } });
  alias(red.body?.id, 'ask_redacted');
  await call('ask: control, bidi and zero-width characters are stripped', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'a\u202Eb\u200Bc\u0007d', action: { kind: 'other', detail: 'x\u2066y' } } }).then((r) => alias(r.body?.id, 'ask_ctrl'));
  const ch = await call('ask: choice', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'choice', title: 'Which environment?', options: [{ id: 'staging', label: 'Staging' }, { id: 'prod', label: 'Production', style: 'destructive' }], ttl_sec: 600 } });
  alias(ch.body?.id, 'ask_choice');
  const multi = await call('ask: multi choice (min/max)', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'choice', title: 'Pick up to two', multi: true, min: 1, max: 2, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }, { id: 'c', label: 'C' }] } });
  alias(multi.body?.id, 'ask_multi');
  const tx = await call('ask: text with a pattern', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'text', title: 'Ticket?', text: { max_len: 20, min_len: 3, pattern: '^[A-Z]+-\\d+$' } } });
  alias(tx.body?.id, 'ask_text');
  const rep1 = await call('ask: to be replaced', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'old', action: { kind: 'bash', command: 'echo old' } } });
  alias(rep1.body?.id, 'ask_old');
  const rep2 = await call('ask: replaces another', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'new', action: { kind: 'bash', command: 'echo new' }, replaces: rep1.body?.id } });
  alias(rep2.body?.id, 'ask_new');
  await call('ask: the replaced one is superseded', { path: `/v1/asks/${rep1.body?.id}`, agent: A.agent });
  const nt = await call('notify: warn level with a thread', { method: 'POST', path: '/v1/notify', agent: A.agent, body: { title: 'disk almost full', body: '91%', level: 'warn', thread: 'sess-2' } });
  alias(nt.body?.id, 'ask_notice');
  await call('notify: ack', { method: 'POST', path: `/v1/asks/${nt.body?.id}/ack`, agent: A.agent });
  const away = await call('presence: away for 120 s', { method: 'PUT', path: '/v1/presence', agent: A.agent, body: { away: true, for_sec: 120 } });
  const pushed = await call('ask: while away there is no grace period', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'While away', source: 'hook', action: { kind: 'bash', command: 'echo away' } } });
  alias(pushed.body?.id, 'ask_away');
  await call('presence: back', { method: 'PUT', path: '/v1/presence', device: A.device, body: { away: false } });
  void away;
  await call('ask: require_delivery with a reachable channel', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'delivered', require_delivery: true, action: { kind: 'bash', command: 'echo d' } } }).then((r) => alias(r.body?.id, 'ask_rd'));

  // ── validation errors ──
  const bodyCases = [
    ['malformed JSON', { raw: '{"title":' }],
    ['body is null', { raw: 'null' }],
    ['body is an array', { raw: '[]' }],
    ['no title', { body: { type: 'approval', action: { kind: 'bash', command: 'ls' } } }],
    ['empty title', { body: { title: '   ', action: { kind: 'bash', command: 'ls' } } }],
    ['title too long', { body: { title: bad(201), action: { kind: 'bash', command: 'ls' } } }],
    ['title is a number', { body: { title: 5, action: { kind: 'bash', command: 'ls' } } }],
    ['unknown type', { body: { type: 'poll', title: 't' } }],
    ['approval without an action', { body: { type: 'approval', title: 't' } }],
    ['unknown action kind', { body: { title: 't', action: { kind: 'telepathy', command: 'ls' } } }],
    ['bad risk', { body: { title: 't', risk: 'extreme', action: { kind: 'bash', command: 'ls' } } }],
    ['ttl below the minimum', { body: { title: 't', ttl_sec: 9, action: { kind: 'bash', command: 'ls' } } }],
    ['ttl above the maximum', { body: { title: 't', ttl_sec: 10_000_000, action: { kind: 'bash', command: 'ls' } } }],
    ['ttl is a string', { body: { title: 't', ttl_sec: '60', action: { kind: 'bash', command: 'ls' } } }],
    ['max_total_sec below ttl_sec', { body: { title: 't', ttl_sec: 100, max_total_sec: 50, action: { kind: 'bash', command: 'ls' } } }],
    ['push_after_sec out of range', { body: { title: 't', push_after_sec: 601, action: { kind: 'bash', command: 'ls' } } }],
    ['option label over 12 characters', { body: { type: 'choice', title: 't', options: [{ id: 'a', label: bad(13) }, { id: 'b', label: 'B' }] } }],
    ['choice with one option', { body: { type: 'choice', title: 't', options: [{ id: 'a', label: 'A' }] } }],
    ['choice with 11 options', { body: { type: 'choice', title: 't', options: Array.from({ length: 11 }, (_, i) => ({ id: `o${i}`, label: `O${i}` })) } }],
    ['choice with duplicate option ids', { body: { type: 'choice', title: 't', options: [{ id: 'a', label: 'A' }, { id: 'a', label: 'B' }] } }],
    ['multi choice with min > max', { body: { type: 'choice', title: 't', multi: true, min: 3, max: 1, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] } }],
    ['text with min_len > max_len', { body: { type: 'text', title: 't', text: { min_len: 10, max_len: 5 } } }],
    ['text with an invalid pattern', { body: { type: 'text', title: 't', text: { pattern: '([' } } }],
    ['text with a nested-quantifier pattern', { body: { type: 'text', title: 't', text: { pattern: '(a+)+$' } } }],
    ['meta over 2000 bytes', { body: { title: 't', action: { kind: 'bash', command: 'ls' }, meta: { x: bad(2100) } } }],
    ['thread is not a string', { body: { title: 't', thread: 12, action: { kind: 'bash', command: 'ls' } } }],
    ['replaces an unknown ask', { body: { title: 't', replaces: 'ask_00000000000000000000000000', action: { kind: 'bash', command: 'ls' } } }],
    ['replaces something that is not an id', { body: { title: 't', replaces: 'nope', action: { kind: 'bash', command: 'ls' } } }],
    ['body over the size limit', { raw: JSON.stringify({ title: 't', body: bad(70_000) }), fresh: true }],
    ['JSON sent as text/plain', { body: { title: 't', action: { kind: 'bash', command: 'ls' } }, type: 'text/plain' }],
    ['JSON sent without a content type', { body: { title: 't', action: { kind: 'bash', command: 'ls' } }, type: null }],
  ];
  let caseNo = 0;
  for (const [name, spec] of bodyCases) {
    // Every case gets its own command: asks with the same action and thread are reused by the hub, which would hide the answer.
    const unique = spec.body ? { ...spec, body: JSON.parse(JSON.stringify(spec.body).replaceAll('"command":"ls"', `"command":"echo case ${++caseNo}"`)) } : spec;
    await call(`ask invalid: ${name}`, { method: 'POST', path: '/v1/asks', agent: A.agent, ...unique });
  }

  // ── reading asks ──
  await call('ask read: first read gives the poll interval', { path: `/v1/asks/${ap.body?.id}`, agent: A.agent });
  await call('ask read: reading again at once is too fast (wait=0)', { path: `/v1/asks/${ap.body?.id}?wait=0`, agent: A.agent });
  await call('ask read: unknown ask', { path: '/v1/asks/ask_00000000000000000000000000', agent: A.agent });
  await call('ask read: not an ask id', { path: '/v1/asks/nope', agent: A.agent });
  await call('ask read: another account gets 404', { path: `/v1/asks/${ap.body?.id}`, agent: B.agent });
  await call('ask read: another account\'s device gets 404', { path: `/v1/asks/${ap.body?.id}`, device: B.device });
  await call('ask read: device may not see an ask still in its grace period', { path: `/v1/asks/${hook.body?.id}`, device: A.device });
  await call('ask list (agent): pending', { path: '/v1/asks', agent: A.agent });
  await call('ask list (agent): by thread, limit 1', { path: '/v1/asks?thread=sess-2&limit=1', agent: A.agent });
  await call('ask list (agent): unknown status', { path: '/v1/asks?status=bogus', agent: A.agent });
  await call('ask list (agent): limit is not a number', { path: '/v1/asks?limit=abc', agent: A.agent });
  await call('ask list (device): pending (only what was pushed)', { path: '/v1/asks', device: A.device });
  await call('ask list (device): after_seq=0, limit 2', { path: '/v1/asks?after_seq=0&limit=2', device: A.device });
  await call('ask list (device): unknown status', { path: '/v1/asks?status=bogus', device: A.device });
  await call('ask list (device): after_seq is not a number', { path: '/v1/asks?after_seq=x', device: A.device });
  await call('ask list: no credentials', { path: '/v1/asks' });

  // ── long polls ──
  await call('long poll: wait=1 on a pending ask returns it unchanged after a second', { path: `/v1/asks/${ch.body?.id}?wait=1&waiter=w1`, agent: A.agent });
  const slow = call('long poll: first poller (held while a second one arrives)', { path: `/v1/asks/${multi.body?.id}?wait=4&waiter=first`, agent: A.agent });
  await sleep(400);
  await call('long poll: a second waiter id on the same ask is refused', { path: `/v1/asks/${multi.body?.id}?wait=1&waiter=second`, agent: A.agent });
  const dview = await call('device: view the multi choice (nonce)', { path: `/v1/asks/${multi.body?.id}`, device: A.device });
  alias(dview.body?.nonce, 'nonce');
  await call('answer: wakes the held long poll', { method: 'POST', path: `/v1/asks/${multi.body?.id}/answer`, device: A.device, body: { nonce: dview.body?.nonce, action: 'accept', option_ids: ['a', 'c'], via: 'app', by: 'iphone' } });
  await slow;

  // ── answering ──
  const view = async (name, id) => (await call(`device: view ${name}`, { path: `/v1/asks/${id}`, device: A.device })).body;
  const answer = (label, id, nonce, body, extra = {}) => call(label, { method: 'POST', path: `/v1/asks/${id}/answer`, device: A.device, body: nonce === undefined ? body : { nonce, ...body }, ...extra });
  const vAp = await view('the approval', ap.body?.id);
  alias(vAp?.nonce, 'nonce_approval');
  await answer('answer: no nonce', ap.body?.id, undefined, { action: 'accept', option_id: 'allow' });
  await answer('answer: wrong nonce', ap.body?.id, 'wrong-nonce', { action: 'accept', option_id: 'allow' });
  await answer('answer: unknown action', ap.body?.id, vAp?.nonce, { action: 'maybe' });
  await answer('answer: unknown option', ap.body?.id, vAp?.nonce, { action: 'accept', option_id: 'nope' });
  await answer('answer: expected_version is stale', ap.body?.id, vAp?.nonce, { action: 'accept', option_id: 'allow', expected_version: 99 });
  await answer('answer: another account\'s device', ap.body?.id, vAp?.nonce, { action: 'accept', option_id: 'allow' }, { device: B.device });
  await answer('answer: accept with a comment', ap.body?.id, vAp?.nonce, { action: 'accept', option_id: 'allow', comment: 'go ahead', via: 'notification', by: 'watch', idempotency_key: 'ans-1' });
  await answer('answer: the same idempotency key replays the result', ap.body?.id, vAp?.nonce, { action: 'accept', option_id: 'allow', comment: 'go ahead', via: 'notification', by: 'watch', idempotency_key: 'ans-1' });
  await answer('answer: a second answer loses', ap.body?.id, vAp?.nonce, { action: 'decline', option_id: 'deny' });
  await call('agent reads the answered ask', { path: `/v1/asks/${ap.body?.id}`, agent: A.agent });
  const lc = await call('ask: for the over-long comment', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'long comment', action: { kind: 'bash', command: 'echo long comment' } } });
  alias(lc.body?.id, 'ask_longcomment');
  const vLc = await view('the long-comment ask', lc.body?.id);
  await answer('answer: comment over 500 characters', lc.body?.id, vLc?.nonce, { action: 'accept', option_id: 'allow', comment: bad(501) });
  await call('agent reads the long comment', { path: `/v1/asks/${lc.body?.id}`, agent: A.agent });
  const vHi = await view('the high-risk ask', hi.body?.id);
  await answer('answer: decline with reason and stop', hi.body?.id, vHi?.nonce, { action: 'decline', option_id: 'deny', reason: 'scope', comment: 'no way', stop: true, via: 'app' });
  const vRed = await view('the redacted ask', red.body?.id);
  await answer('answer: decline with an invalid reason', red.body?.id, vRed?.nonce, { action: 'decline', option_id: 'deny', reason: 'because' });
  await answer('answer: defer', red.body?.id, vRed?.nonce, { action: 'defer' });
  const vCh = await view('the choice', ch.body?.id);
  await answer('answer: choice without an option', ch.body?.id, vCh?.nonce, { action: 'accept' });
  await answer('answer: choice with two options when single', ch.body?.id, vCh?.nonce, { action: 'accept', option_ids: ['staging', 'prod'] });
  await answer('answer: choice', ch.body?.id, vCh?.nonce, { action: 'accept', option_id: 'prod', via: 'app' });
  const vTx = await view('the text ask', tx.body?.id);
  await answer('answer: text too short', tx.body?.id, vTx?.nonce, { action: 'accept', text: 'a' });
  await answer('answer: text does not match the pattern', tx.body?.id, vTx?.nonce, { action: 'accept', text: 'abc-123' });
  await answer('answer: text too long', tx.body?.id, vTx?.nonce, { action: 'accept', text: 'ABCDEFGHIJKLMNOPQRSTU-1' });
  await answer('answer: text', tx.body?.id, vTx?.nonce, { action: 'accept', text: 'ENG-1234' });
  await call('agent reads the text answer', { path: `/v1/asks/${tx.body?.id}`, agent: A.agent });
  await call('receipts: delivered', { method: 'POST', path: `/v1/asks/${ap.body?.id}/receipts`, device: A.device, body: { kind: 'delivered' } });
  await call('receipts: bad kind', { method: 'POST', path: `/v1/asks/${ap.body?.id}/receipts`, device: A.device, body: { kind: 'telepathy' } });
  await call('receipts: unknown ask', { method: 'POST', path: '/v1/asks/ask_00000000000000000000000000/receipts', device: A.device, body: { kind: 'seen' } });

  // ── cancelling ──
  const toCancel = await call('ask: to be cancelled', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'cancel me', action: { kind: 'bash', command: 'echo c' } } });
  alias(toCancel.body?.id, 'ask_cancel');
  await call('cancel: invalid reason', { method: 'POST', path: `/v1/asks/${toCancel.body?.id}/cancel`, agent: A.agent, body: { reason: 'boredom' } });
  await call('cancel: another account', { method: 'POST', path: `/v1/asks/${toCancel.body?.id}/cancel`, agent: B.agent, body: {} });
  await call('cancel: as device', { method: 'POST', path: `/v1/asks/${toCancel.body?.id}/cancel`, device: A.device, body: {} });
  await call('cancel: answered_locally', { method: 'POST', path: `/v1/asks/${toCancel.body?.id}/cancel`, agent: A.agent, body: { reason: 'answered_locally' } });
  await call('cancel: again is idempotent', { method: 'POST', path: `/v1/asks/${toCancel.body?.id}/cancel`, agent: A.agent, body: {} });
  await call('cancel: an answered ask returns its state', { method: 'POST', path: `/v1/asks/${ap.body?.id}/cancel`, agent: A.agent, body: {} });
  await call('cancel: unknown ask', { method: 'POST', path: '/v1/asks/ask_00000000000000000000000000/cancel', agent: A.agent, body: {} });
  await call('cancel: no body at all', { method: 'POST', path: `/v1/asks/${hook.body?.id}/cancel`, agent: A.agent });
  const vc = await call('device: view a cancelled ask', { path: `/v1/asks/${toCancel.body?.id}`, device: A.device });
  await answer('answer: an ask that was cancelled', toCancel.body?.id, vc.body?.nonce, { action: 'accept', option_id: 'allow' });

  // ── time: the scheduler (about 12 s) ──
  const soon = await call('ask: ttl of 10 s', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'expires soon', ttl_sec: 10, action: { kind: 'bash', command: 'echo soon' } } });
  alias(soon.body?.id, 'ask_soon');
  const delayed = await call('ask: hook approval pushed after 1 s', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { type: 'approval', title: 'delayed push', source: 'hook', push_after_sec: 1, action: { kind: 'bash', command: 'echo delayed' } } });
  alias(delayed.body?.id, 'ask_delayed');
  await call('device: the delayed ask is not visible yet', { path: `/v1/asks/${delayed.body?.id}`, device: A.device });
  await sleep(2600);
  await call('device: the delayed ask has been pushed', { path: `/v1/asks/${delayed.body?.id}`, device: A.device });
  await call('device list: after_seq shows the push', { path: '/v1/asks?after_seq=0&limit=100', device: A.device });
  await sleep(9000);
  await call('agent reads the expired ask', { path: `/v1/asks/${soon.body?.id}`, agent: A.agent });
  const vSoon = await call('device: view the expired ask', { path: `/v1/asks/${soon.body?.id}`, device: A.device });
  await call('answer: an expired ask is refused', { method: 'POST', path: `/v1/asks/${soon.body?.id}/answer`, device: A.device, body: { nonce: vSoon.body?.nonce, action: 'accept', option_id: 'allow' } });
  await call('device list: expired asks', { path: '/v1/asks?status=expired', device: A.device });

  // ── account ──
  await call('prefs: announce on', { method: 'PUT', path: '/v1/prefs', device: A.device, body: { announce: true } });
  await call('prefs: not a boolean', { method: 'PUT', path: '/v1/prefs', device: A.device, body: { announce: 'yes' } });
  await call('prefs: an agent may not change them', { method: 'PUT', path: '/v1/prefs', agent: A.agent, body: { announce: true } });
  await call('presence: for_sec out of range', { method: 'PUT', path: '/v1/presence', agent: A.agent, body: { away: true, for_sec: 5 } });
  await call('presence: away is not a boolean', { method: 'PUT', path: '/v1/presence', agent: A.agent, body: { away: 'yes' } });
  await call('presence: notify-only key', { method: 'PUT', path: '/v1/presence', agent: notifier, body: { away: true } });
  await call('devices: list', { path: '/v1/devices', device: A.device });
  await call('devices: rename the current device', { method: 'PUT', path: '/v1/devices', device: A.device, body: { name: 'renamed phone' } });
  await call('devices: bad APNs token', { method: 'PUT', path: '/v1/devices', device: A.device, body: { apns_token: 'zz', apns_env: 'sandbox' } });
  await call('devices: the last device cannot be removed', { method: 'DELETE', path: `/v1/devices/${A.deviceId}`, device: A.device });
  await call('devices: unknown device', { method: 'DELETE', path: '/v1/devices/dev_00000000000000000000', device: A.device });
  await call('test-request: default (approval)', { method: 'POST', path: '/v1/test-request', device: A.device, body: { lang: 'en' } });
  await call('test-request: again is deduplicated', { method: 'POST', path: '/v1/test-request', device: A.device, body: { lang: 'en' } });
  await call('test-request: choice, Chinese', { method: 'POST', path: '/v1/test-request', device: A.device, body: { type: 'choice', lang: 'zh-Hans' } });
  await call('test-request: unknown type', { method: 'POST', path: '/v1/test-request', device: A.device, body: { type: 'poll' } });
  await call('test-request: lang is not a string', { method: 'POST', path: '/v1/test-request', device: A.device, body: { lang: 5 } });
  await call('test-request: no body', { method: 'POST', path: '/v1/test-request', device: A.device });
  await call('test-request: an agent may not', { method: 'POST', path: '/v1/test-request', agent: A.agent, body: {} });
  await call('me (device), after all of that', { path: '/v1/me', device: A.device });
  await call('pause: not a boolean', { method: 'POST', path: '/v1/pause', device: A.device, body: { paused: 1 } });
  await call('pause: on', { method: 'POST', path: '/v1/pause', device: A.device, body: { paused: true } });
  await call('pause: asks are refused', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { title: 't', action: { kind: 'bash', command: 'ls' } } });
  await call('pause: notices are refused', { method: 'POST', path: '/v1/notify', agent: A.agent, body: { title: 't' } });
  await call('pause: me shows it', { path: '/v1/me', agent: A.agent });
  await call('pause: off', { method: 'POST', path: '/v1/pause', device: A.device, body: { paused: false } });

  // ── limits that are cheap to hit ──
  const slowKey = await call('limits: key with rate_per_min = 1', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'slow', rate_per_min: 1 } });
  alias(slowKey.body?.id, 'key_slow');
  alias(slowKey.body?.secret, 'agent_key_slow');
  const slowAgent = { hubId: A.agent.hubId, key: slowKey.body?.secret };
  await call('limits: first ask passes', { method: 'POST', path: '/v1/asks', agent: slowAgent, body: { title: 'one', action: { kind: 'bash', command: 'echo 1' } } }).then((r) => alias(r.body?.id, 'ask_slow1'));
  await call('limits: second ask in the same minute is rate limited', { method: 'POST', path: '/v1/asks', agent: slowAgent, body: { title: 'two', action: { kind: 'bash', command: 'echo 2' } } });
  const quotaKey = await call('limits: key with daily_quota = 1', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'quota', daily_quota: 1 } });
  alias(quotaKey.body?.id, 'key_quota');
  alias(quotaKey.body?.secret, 'agent_key_quota');
  const quotaAgent = { hubId: A.agent.hubId, key: quotaKey.body?.secret };
  await call('limits: first ask of the day passes', { method: 'POST', path: '/v1/asks', agent: quotaAgent, body: { title: 'one', action: { kind: 'bash', command: 'echo 1' } } }).then((r) => alias(r.body?.id, 'ask_quota1'));
  await call('limits: the second exceeds the daily quota', { method: 'POST', path: '/v1/asks', agent: quotaAgent, body: { title: 'two', action: { kind: 'bash', command: 'echo 2' } } });
  const cap = caps?.limits?.max_pending_per_key ?? 0;
  if (cap > 0 && cap <= 100) {
    const pk = await call('limits: key for the pending cap', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'pending' } });
    alias(pk.body?.id, 'key_pending');
    alias(pk.body?.secret, 'agent_key_pending');
    const pa = { hubId: A.agent.hubId, key: pk.body?.secret };
    let filled = 0;
    for (; filled < cap + 5; filled++) {
      const r = await call(`limits: pending ask ${filled + 1}`, { method: 'POST', path: '/v1/asks', agent: pa, body: { title: `p${filled}`, action: { kind: 'bash', command: `echo ${filled}` } }, record: false });
      if (r.status !== 201) break;
    }
    h.steps.push({ label: 'limits: how many pending asks one key could hold', method: '-', path: '-', status: 200, headers: new Headers(), json: { held: filled, advertised: cap }, text: '' });
    await call('limits: one more pending ask is refused', { method: 'POST', path: '/v1/asks', agent: pa, body: { title: 'over', action: { kind: 'bash', command: 'echo over' } } });
    await call('limits: pausing the key cancels its queued asks', { method: 'POST', path: `/v1/keys/${pk.body?.id}/pause`, device: A.device, body: { paused: true } });
    await call('limits: the cancelled asks, listed', { path: '/v1/asks?status=cancelled&limit=2', agent: pa });
  }
  // Keys up to the cap: how many could be created, then the first refusal.
  let made = 0;
  for (; made < 60; made++) {
    const r = await call(`limits: key ${made + 1}`, { method: 'POST', path: '/v1/keys', device: A.device, body: { name: `bulk${made}` }, record: false });
    if (r.status !== 201) break;
  }
  h.steps.push({ label: 'limits: how many keys could be created before the cap', method: '-', path: '-', status: 200, headers: new Headers(), json: { created: made }, text: '' });
  await call('limits: the key over the cap is refused', { method: 'POST', path: '/v1/keys', device: A.device, body: { name: 'one too many' } });

  // ── key revocation and account deletion ──
  await call('keys: revoke "slow"', { method: 'DELETE', path: `/v1/keys/${slowKey.body?.id}`, device: A.device });
  await call('keys: the revoked key is refused', { path: '/v1/me', agent: slowAgent });
  await call('keys: revoke an unknown key', { method: 'DELETE', path: '/v1/keys/key_00000000000000000000', device: A.device });
  await call('keys: list after revocation', { path: '/v1/keys', device: A.device });

  // Deliberate differences (marked `known`): the same request is expected to be treated differently. They run last because the
  // hubs end up holding different asks afterwards, which would show in every later list, counter and sequence number.
  // `expectGo` is the status the Go hub must answer: a deliberate difference may not turn into some other failure.
  const nulAsk = await call('ask: a clean ask for the NUL answers', { method: 'POST', path: '/v1/asks', agent: A.agent, body: { title: 'nul answers', type: 'text', text: { max_len: 50 } } });
  const nulView = await call('device: view it', { path: `/v1/asks/${nulAsk.body?.id}`, device: A.device });

  const emoji = (n) => '\u{1F600}'.repeat(n);
  const cp = await call('ask: thread of 100 astral characters (200 UTF-16 units, limit 128)', { method: 'POST', path: '/v1/asks', agent: A.agent, known: 'codepoints', body: { title: 'astral thread', thread: emoji(100), action: { kind: 'bash', command: 'echo astral thread' } } });
  const cpv = await call('device: view the astral-thread ask', { path: `/v1/asks/${cp.body?.id}`, device: A.device, known: 'codepoints' });
  await call('answer: comment of 300 astral characters (600 UTF-16 units, limit 500)', { method: 'POST', path: `/v1/asks/${cp.body?.id}/answer`, device: A.device, known: 'codepoints', body: { nonce: cpv.body?.nonce, action: 'accept', option_id: 'allow', comment: emoji(300) } });
  await call('agent reads the astral comment', { path: `/v1/asks/${cp.body?.id}`, agent: A.agent, known: 'codepoints' });
  await call('ask: look-ahead in text.pattern', { method: 'POST', path: '/v1/asks', agent: A.agent, known: 're2', expectGo: 400, body: { type: 'text', title: 'lookahead', text: { pattern: '^(?=a)a$' } } });
  await call('ask: back-reference in text.pattern', { method: 'POST', path: '/v1/asks', agent: A.agent, known: 're2', expectGo: 400, body: { type: 'text', title: 'backref', text: { pattern: '(a)\\1' } } });
  const nul = '\u0000';
  const nulCases = [
    ['thread', { body: { title: 'nul thread', thread: `a${nul}b`, action: { kind: 'bash', command: 'echo nul thread' } } }],
    ['corr', { body: { title: 'nul corr', corr: `a${nul}b`, action: { kind: 'bash', command: 'echo nul corr' } } }],
    ['idempotency_key', { body: { title: 'nul idem', idempotency_key: `a${nul}b`, action: { kind: 'bash', command: 'echo nul idem' } } }],
    ['meta', { body: { title: 'nul meta', meta: { agent: `a${nul}b` }, action: { kind: 'bash', command: 'echo nul meta' } } }],
    ['option label', { body: { type: 'choice', title: 'nul label', options: [{ id: 'a', label: `a${nul}b` }, { id: 'b', label: 'B' }] } }],
    ['option id', { body: { type: 'choice', title: 'nul id', options: [{ id: `a${nul}b`, label: 'A' }, { id: 'b', label: 'B' }] } }],
    ['title', { body: { title: `a${nul}b`, action: { kind: 'bash', command: 'echo nul title' } } }],
    ['command', { body: { title: 'nul command', action: { kind: 'bash', command: `echo ${nul} nul command` } } }],
    ['body', { body: { title: 'nul body', body: `a${nul}b`, action: { kind: 'bash', command: 'echo nul body' } } }],
  ];
  for (const [field, spec] of nulCases) await call(`ask: NUL character in ${field}`, { method: 'POST', path: '/v1/asks', agent: A.agent, known: 'nul', ...spec });
  await call('answer: NUL character in the text', { method: 'POST', path: `/v1/asks/${nulAsk.body?.id}/answer`, device: A.device, known: 'nul', body: { nonce: nulView.body?.nonce, action: 'accept', text: `a${nul}b` } });
  await call('answer: NUL character in the comment', { method: 'POST', path: `/v1/asks/${nulAsk.body?.id}/answer`, device: A.device, known: 'nul', body: { nonce: nulView.body?.nonce, action: 'accept', text: 'ok', comment: `a${nul}b` } });
  await call('keys: NUL character in the name', { method: 'POST', path: '/v1/keys', device: A.device, known: 'nul', body: { name: `a${nul}b` } });
  await call('register: NUL character in the device name', { method: 'POST', path: '/v1/register', known: 'nul', body: { device_name: `a${nul}b` } });

  // ── dropped in Go ──
  await call('ntfy: configure a topic', { method: 'PUT', path: '/v1/channels/ntfy', device: A.device, known: 'ntfy', expectGo: 404, body: { generate: true } });
  await call('decision link page (GET /d/…)', { path: `/d/${ap.body?.id}/allow?s=bad`, known: 'links', expectGo: 404 });
  await call('decision link (POST /d/…)', { method: 'POST', path: `/d/${ap.body?.id}/allow?s=bad`, known: 'links', expectGo: 404 });

  await call('account B: delete', { method: 'DELETE', path: '/v1/me', device: B.device });
  await call('account B: deleted agent key is refused', { path: '/v1/me', agent: B.agent });
  await call('account A: delete', { method: 'DELETE', path: '/v1/me', device: A.device });
  await call('account A: deleted ask is gone', { path: `/v1/asks/${ap.body?.id}`, agent: A.agent });
}

// ───────────────────────────── normalising and comparing ─────────────────────────────

const ISO = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/;
const SHAPES = [
  [/^ask_[0-9A-Z]{26}$/, 'ask'], [/^key_[0-9A-Z]{20}$/, 'key'], [/^dev_[0-9A-Z]{20}$/, 'dev'],
  [/^ahk_[A-Za-z0-9_-]{20,}$/, 'agent_key'], [/^dvc_[A-Za-z0-9_-]{20,}$/, 'device_cred'],
  [/^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{3}$/, 'hub_id'],
];
const VOLATILE_KEYS = { nonce: 'nonce', binding_code: 'code', server_time: 'time' };
const TOLERANT = { ttl_remaining_sec: 3, 'header:retry-after': 3 };

function normString(h, s, key) {
  if (ISO.test(s)) return `<ts:${/\.(\d+)/.exec(s)?.[1]?.length ?? 0}${/Z$/.test(s) ? 'Z' : 'off'}>`; // the precision is part of the contract
  if (key && VOLATILE_KEYS[key]) return `<${VOLATILE_KEYS[key]}/${s.length}>`;
  let out = s;
  for (const [v, name] of [...h.aliases].sort((a, b) => b[0].length - a[0].length)) out = out.split(v).join(name);
  for (const [re, name] of SHAPES) if (re.test(out)) return `<${name}?/${out.length}>`; // an id nobody named: its shape is compared
  out = out.replace(/ask_[0-9A-Z]{26}/g, '<ask?>').replace(/\b(ahk|dvc)_[A-Za-z0-9_-]{20,}/g, '<secret?>');
  return out;
}
function norm(h, v, key) {
  if (typeof v === 'string') return normString(h, v, key);
  if (Array.isArray(v)) return v.map((x) => norm(h, x));
  if (v && typeof v === 'object') return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, norm(h, x, k)]));
  return v;
}

function diffValues(a, b, path, out) {
  const key = path.split(/[.[]/).pop().replace(/\]$/, '');
  if (typeof a === 'number' && typeof b === 'number' && TOLERANT[key] !== undefined && Math.abs(a - b) <= TOLERANT[key]) return;
  if (a === b) return;
  const type = (x) => (x === null ? 'null' : Array.isArray(x) ? 'array' : typeof x);
  if (type(a) !== type(b) || (type(a) !== 'object' && type(a) !== 'array')) { out.push({ path, node: a, go: b }); return; }
  if (Array.isArray(a)) {
    if (a.length !== b.length) out.push({ path: `${path}.length`, node: a.length, go: b.length });
    for (let i = 0; i < Math.min(a.length, b.length); i++) diffValues(a[i], b[i], `${path}[${i}]`, out);
    return;
  }
  for (const k of new Set([...Object.keys(a), ...Object.keys(b)])) {
    if (!(k in a)) out.push({ path: `${path}.${k}`, node: undefined, go: b[k] });
    else if (!(k in b)) out.push({ path: `${path}.${k}`, node: a[k], go: undefined });
    else diffValues(a[k], b[k], `${path}.${k}`, out);
  }
}

function compareStep(nodeHub, goHub, i) {
  const n = nodeHub.steps[i];
  const g = goHub.steps[i];
  const diffs = [];
  if (n.label !== g.label) return { label: n.label, diffs: [{ path: 'label', node: n.label, go: g.label }] };
  if (n.error || g.error) {
    if (n.error !== g.error) diffs.push({ path: 'transport', node: n.error ?? 'ok', go: g.error ?? 'ok' });
    return { label: n.label, n, g, diffs };
  }
  if (n.status !== g.status) diffs.push({ path: 'status', node: n.status, go: g.status });
  for (const name of HEADERS_THAT_MATTER) {
    let a = n.headers.get(name) ?? undefined;
    let b = g.headers.get(name) ?? undefined;
    if (name === 'retry-after' && a !== undefined && b !== undefined && Math.abs(Number(a) - Number(b)) <= TOLERANT['header:retry-after']) continue;
    if (name === 'content-type') { a = a?.toLowerCase().replace(/;\s*charset=utf-8$/, '; charset=utf-8'); b = b?.toLowerCase().replace(/;\s*charset=utf-8$/, '; charset=utf-8'); }
    if (a !== b) diffs.push({ path: `header.${name}`, node: a, go: b });
  }
  if (n.json !== undefined && g.json !== undefined) diffValues(norm(nodeHub, n.json), norm(goHub, g.json), 'body', diffs);
  else if (n.text !== g.text) {
    const a = normString(nodeHub, n.text);
    const b = normString(goHub, g.text);
    if (a !== b) diffs.push({ path: n.json === undefined && g.json === undefined ? 'body (not JSON)' : 'body (JSON vs not JSON)', node: clip(a), go: clip(b) });
  }
  return { label: n.label, n, g, diffs };
}

const clip = (s, n = 160) => (typeof s === 'string' && s.length > n ? `${s.slice(0, n)}…(${s.length})` : s);
const show = (v) => (v === undefined ? '(absent)' : clip(JSON.stringify(v)));

// ───────────────────────────── main ─────────────────────────────

async function main() {
  const only = opt('--only') ? new RegExp(opt('--only'), 'i') : null;
  const targets = { node: opt('--node'), go: opt('--go') };
  if (!!targets.node !== !!targets.go) throw new Error('pass both --node and --go, or neither');
  const started = [];
  try {
    if (!targets.node) {
      const booted = await Promise.allSettled([bootNode(), bootGo()]);
      for (const b of booted) if (b.status === 'fulfilled') started.push(b.value);
      const failed = booted.find((b) => b.status === 'rejected');
      if (failed) throw failed.reason;
      [targets.node, targets.go] = started.map((x) => x.base);
    }
    const hubs = [makeHub('node', targets.node), makeHub('go', targets.go)];
    await Promise.all(hubs.map(scenario));
    const [nodeHub, goHub] = hubs;
    if (nodeHub.steps.length !== goHub.steps.length) throw new Error(`the hubs recorded a different number of steps: ${nodeHub.steps.length} vs ${goHub.steps.length}`);

    const results = [];
    for (let i = 0; i < nodeHub.steps.length; i++) {
      const r = compareStep(nodeHub, goHub, i);
      r.index = i + 1;
      r.known = nodeHub.steps[i].known;
      r.unexpected = [];
      r.expected = [];
      const want = nodeHub.steps[i].expectGo; // a deliberate difference still has to be the deliberate one: not, say, a 500
      if (r.known && want !== undefined && ![].concat(want).includes(goHub.steps[i].status)) {
        r.unexpected.push({ path: `status (deliberate difference '${r.known}' expects the Go hub to answer ${[].concat(want).join(' or ')})`, node: nodeHub.steps[i].status, go: goHub.steps[i].status });
      }
      for (const d of r.diffs) {
        const kp = KNOWN_PATHS.find((k) => k.path.test(d.path));
        if (r.known || kp) r.expected.push({ ...d, id: r.known ?? kp.id });
        else r.unexpected.push(d);
      }
      results.push(r);
    }
    const shown = only ? results.filter((r) => only.test(r.label)) : results;
    const unexpected = shown.reduce((s, r) => s + r.unexpected.length, 0);
    const stepsWithUnexpected = shown.filter((r) => r.unexpected.length).length;
    const knownSteps = shown.filter((r) => r.expected.length);

    if (flag('--json')) {
      console.log(JSON.stringify({ node: targets.node, go: targets.go, steps: shown.length, unexpected: shown.filter((r) => r.unexpected.length).map((r) => ({ step: r.index, label: r.label, diffs: r.unexpected })), known: knownSteps.map((r) => ({ step: r.index, label: r.label, diffs: r.expected })) }, null, 2));
    } else {
      console.log(`differential smoke: node ${targets.node}  vs  go ${targets.go}\n`);
      for (const r of shown) {
        const tag = r.unexpected.length ? 'DIFF ' : r.expected.length ? 'known' : 'ok   ';
        const line = `${tag} ${String(r.index).padStart(3)} ${r.label}${r.n ? `   [${r.n.method} ${r.n.path.replace(/ask_[0-9A-Z]{26}/g, 'ask_…').slice(0, 60)} → ${r.n.status}${r.n.status !== r.g.status ? `/${r.g.status}` : ''}]` : ''}`;
        if (!r.unexpected.length && !r.expected.length && !flag('--verbose')) continue;
        console.log(line);
        for (const d of r.unexpected) console.log(`        ${d.path}\n          node: ${show(d.node)}\n          go:   ${show(d.go)}`);
        for (const d of r.expected) console.log(`        (deliberate: ${d.id}) ${d.path}: node=${show(d.node)} go=${show(d.go)}`);
        if (flag('--verbose') && !r.unexpected.length && r.n?.json !== undefined) console.log(`        ${clip(JSON.stringify(norm(nodeHub, r.n.json)), 300)}`);
      }
      const ids = [...new Set(knownSteps.flatMap((r) => r.expected.map((d) => d.id)))];
      console.log(`\n${shown.length} steps: ${shown.length - stepsWithUnexpected - knownSteps.filter((r) => !r.unexpected.length).length} identical, ${knownSteps.length} with deliberate differences, ${stepsWithUnexpected} with UNEXPECTED differences (${unexpected} fields)`);
      if (ids.length) console.log(`\nDeliberate differences seen:\n${ids.map((id) => `  ${id}: ${KNOWN[id]}`).join('\n')}`);
      const quiet = Object.keys(KNOWN).filter((id) => !ids.includes(id) && !only);
      if (quiet.length) console.log(`\nDeliberate differences that did NOT show up (the hubs agree now?): ${quiet.join(', ')}`);
    }
    return unexpected ? 1 : 0;
  } finally {
    await Promise.allSettled(started.map((s) => s.stop()));
  }
}

main().then((code) => process.exit(code), (e) => { console.error(String(e?.stack ?? e)); process.exit(2); });

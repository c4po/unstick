#!/usr/bin/env node
// Contract test: the app's Swift client and answer queue against a REAL hub process.
//   node ios/scripts/contract-test.mjs
// Boots a throw-away in-memory hub, signs up a user, has an "agent" ask four questions, runs the XCTest
// (UnstickTests/ContractTests) on the iPhone Air simulator with the hub's URL/credentials in its environment,
// then checks the hub's side: every answer arrived, with the right shape.
// Extra xcodebuild arguments (space separated) can be passed in UNSTICK_XCODEBUILD_ARGS; CI uses it for ad-hoc signing.
import { spawn } from 'node:child_process';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const iosDir = join(here, '..');
const serverDir = join(here, '..', '..', 'server');
const derived = process.env.UNSTICK_DERIVED_DATA ?? join(process.env.TMPDIR ?? '/tmp', 'unstick-contract-dd');
const destination = process.env.UNSTICK_SIM ?? 'platform=iOS Simulator,name=iPhone Air';

const hub = spawn(process.execPath, ['src/index.mjs'], { cwd: serverDir, env: { PATH: process.env.PATH, PORT: '0', HUB_DB: ':memory:', HUB_DEFAULT_TTL: '3600', HUB_LEASE_SEC: '3600' } });
let hubLog = '';
const port = await new Promise((resolve, reject) => {
  const t = setTimeout(() => reject(new Error(`hub did not start:\n${hubLog}`)), 10_000);
  hub.stdout.on('data', (c) => {
    hubLog += c;
    const m = /"port":(\d+)/.exec(hubLog);
    if (m) { clearTimeout(t); resolve(Number(m[1])); }
  });
  hub.stderr.on('data', (c) => (hubLog += c));
});
const base = `http://127.0.0.1:${port}`;
const j = async (method, path, { auth, body } = {}) => {
  const r = await fetch(base + path, { method, headers: { ...(auth ? { authorization: auth } : {}), ...(body ? { 'content-type': 'application/json' } : {}) }, body: body ? JSON.stringify(body) : undefined });
  const text = await r.text();
  if (!r.ok) throw new Error(`${method} ${path} -> ${r.status} ${text}`);
  return text ? JSON.parse(text) : null;
};

let failed = false;
try {
  const reg = await j('POST', '/v1/register', { body: { device_name: 'contract' } });
  const agent = `Basic ${Buffer.from(`${reg.hub_id}:${reg.agent_key.secret}`).toString('base64')}`;
  const ask = (body) => j('POST', '/v1/asks', { auth: agent, body }).then((a) => a.id);
  const ids = {
    ALLOW: await ask({ type: 'approval', title: 'Run the tests', action: { kind: 'bash', command: 'npm test' } }),
    DENY: await ask({ type: 'approval', title: 'Delete build', action: { kind: 'bash', command: 'rm -rf build' } }),
    CHOICE: await ask({ type: 'choice', title: 'Which environment?', options: [{ id: 'staging', label: 'Staging' }, { id: 'prod', label: 'Production' }] }),
    TEXT: await ask({ type: 'text', title: 'Commit message?', text: { max_len: 80 } }),
    NONCE: await ask({ type: 'approval', title: 'Answer me with a wrong nonce', action: { kind: 'bash', command: 'echo hi' } }),
  };

  const env = { ...process.env, TEST_RUNNER_UNSTICK_CONTRACT_URL: base, TEST_RUNNER_UNSTICK_CONTRACT_CRED: reg.device.credential, TEST_RUNNER_UNSTICK_CONTRACT_HUB_ID: reg.hub_id };
  for (const [k, v] of Object.entries(ids)) env[`TEST_RUNNER_UNSTICK_CONTRACT_ASK_${k}`] = v;
  const code = await new Promise((resolve) => {
    const x = spawn('xcodebuild', ['-project', 'Unstick.xcodeproj', '-scheme', 'Unstick', '-destination', destination, '-derivedDataPath', derived, '-only-testing:UnstickTests/ContractTests', ...(process.env.UNSTICK_XCODEBUILD_ARGS ? process.env.UNSTICK_XCODEBUILD_ARGS.split(' ').filter(Boolean) : []), 'test'], { cwd: iosDir, env, stdio: ['ignore', 'pipe', 'pipe'] });
    let out = '';
    x.stdout.on('data', (c) => (out += c));
    x.stderr.on('data', (c) => (out += c));
    x.on('close', (c) => {
      const lines = out.split('\n').filter((l) => /Test Case|error:|XCTAssert|TEST (SUCCEEDED|FAILED)|Executed \d+ test/.test(l));
      console.log(lines.join('\n'));
      resolve(c);
    });
  });
  if (code !== 0) {
    // What does the hub say about the asks the test was supposed to see? (A slow machine once made them expire.)
    for (const [k, id] of Object.entries(ids)) {
      const a = await j('GET', `/v1/asks/${id}`, { auth: agent }).catch((e) => ({ status: `unreadable: ${e.message}` }));
      console.log(`hub ask ${k}: status=${a.status} reason=${a.status_reason ?? '-'} expires_at=${a.expires_at ?? '-'}`);
    }
    console.log(`hub time now: ${new Date().toISOString()}`);
    throw new Error(`xcodebuild test exited ${code}`);
  }

  // The hub's side of the story.
  const get = (id) => j('GET', `/v1/asks/${id}`, { auth: agent });
  const [a, d, c, t, n] = await Promise.all([ids.ALLOW, ids.DENY, ids.CHOICE, ids.TEXT, ids.NONCE].map(get));
  const check = (name, ok) => { console.log(`${ok ? 'ok  ' : 'FAIL'} hub: ${name}`); if (!ok) failed = true; };
  check('approve answered accept, human, via notification', a.status === 'answered' && a.answer.action === 'accept' && a.answer.human === true && a.answer.via === 'notification');
  check('deny answered decline', d.status === 'answered' && d.answer.action === 'decline');
  check('choice answered with prod, via app', c.status === 'answered' && JSON.stringify(c.answer.option_ids) === '["prod"]' && c.answer.via === 'app');
  check('text answered with the typed text', t.status === 'answered' && t.answer.text === 'fix the flaky test');
  check('wrong-nonce answer did NOT settle the ask', n.status === 'pending');
} catch (e) {
  console.error(String(e?.message ?? e));
  failed = true;
} finally {
  hub.kill('SIGTERM'); // the hub this script started
}
process.exit(failed ? 1 : 0);

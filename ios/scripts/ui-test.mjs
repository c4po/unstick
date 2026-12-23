#!/usr/bin/env node
// UI test: the real app in the iPhone simulator against a throw-away hub.
//   node ios/scripts/ui-test.mjs
// Boots an in-memory hub, signs an account up, creates a second key, and runs UnstickUITests with the hub URL and the
// device credential in the environment (the DEBUG build signs itself in from them).
// Extra xcodebuild arguments (space separated) can be passed in UNSTICK_XCODEBUILD_ARGS; CI uses it for ad-hoc signing.
import { spawn } from 'node:child_process';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const iosDir = join(here, '..');
const serverDir = join(here, '..', '..', 'server');
const derived = process.env.UNSTICK_DERIVED_DATA ?? join(process.env.TMPDIR ?? '/tmp', 'unstick-ui-dd');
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
  const reg = await j('POST', '/v1/register', { body: { device_name: 'ui test' } });
  await j('POST', '/v1/keys', { auth: `Bearer ${reg.device.credential}`, body: { name: 'codex-test', scope: 'ask' } });
  const env = { ...process.env, TEST_RUNNER_UNSTICK_UITEST_URL: base, TEST_RUNNER_UNSTICK_UITEST_CRED: reg.device.credential };
  const only = process.env.UNSTICK_ONLY ?? 'UnstickUITests';
  const code = await new Promise((resolve) => {
    const x = spawn('xcodebuild', ['-project', 'Unstick.xcodeproj', '-scheme', 'Unstick', '-destination', destination, '-derivedDataPath', derived, `-only-testing:${only}`, ...(process.env.UNSTICK_XCODEBUILD_ARGS ? process.env.UNSTICK_XCODEBUILD_ARGS.split(' ').filter(Boolean) : []), 'test'], { cwd: iosDir, env, stdio: ['ignore', 'pipe', 'pipe'] });
    let out = '';
    x.stdout.on('data', (c) => (out += c));
    x.stderr.on('data', (c) => (out += c));
    x.on('close', (c) => {
      console.log(out.split('\n').filter((l) => /UITREE|Test Case|error:|XCTAssert|TEST (SUCCEEDED|FAILED)|Executed \d+ test/.test(l)).join('\n'));
      resolve(c);
    });
  });
  if (code !== 0) throw new Error(`xcodebuild test exited ${code}`);
} catch (e) {
  console.error(String(e?.message ?? e));
  failed = true;
} finally {
  hub.kill('SIGTERM'); // the hub this script started
}
process.exit(failed ? 1 : 0);

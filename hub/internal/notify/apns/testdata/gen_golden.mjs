// Regenerates wire_golden.json by running the Node hub's APNs notifier (server/src/notify/apns.mjs) on a set of asks and recording
// the exact JSON body, the collapse id and the expiration it would have sent. apns_test.go sends the same asks through the Go channel
// and requires the same bytes.
// Usage (from the repository root while server/ still exists):  node hub/internal/notify/apns/testdata/gen_golden.mjs
import crypto from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const { ApnsNotifier } = await import(pathToFileURL(join(here, '..', '..', '..', '..', '..', 'server', 'src', 'notify', 'apns.mjs')).href);
const key = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' }).privateKey.export({ type: 'pkcs8', format: 'pem' });

const approval = {
  id: 'ask_A9XVNYDFWS6F251G8Z0PR9T4SR', type: 'approval', status: 'pending', status_reason: null, version: 1, seq: 2,
  origin: { key_name: 'default', source_claimed: 'api', label: 'x' }, title: 'Run the tests', body: null, risk: 'low',
  action: { kind: 'bash', tool: 'Bash', command: 'npm test', cwd: '/srv/app' },
  options: [{ id: 'allow', label: 'Approve', effect: 'allow' }, { id: 'deny', label: 'Deny', effect: 'deny' }],
  spec: null, allow_comment: true, thread: null, binding_code: 'D6', flags: [], created_at: '2027-01-15T08:00:00.000Z',
  expires_at: '2027-01-15T08:05:00.000Z', ttl_remaining_sec: 300, nonce: 'vrOtIjJVjesN-LeMjF_xzQ', answer: null,
};
const choice = { ...approval, type: 'choice', action: null, body: 'Where to?', options: ['Staging', 'Prod'].map((l) => ({ id: l.toLowerCase(), label: l })) };
const text = { ...approval, type: 'text', action: null, options: [], spec: { text: { max_len: 500, min_len: 0 } } };
const notice = { ...approval, type: 'notify', action: null, body: 'Build finished', options: [] };
const cases = [];

const run = async (name, ask, { lang = 'zh', content = 'minimal', announce = false, kind = 'request' } = {}) => {
  const n = new ApnsNotifier({ key, keyId: 'KEY1234567', teamId: 'TEAM123456', topic: 'com.bonesoul.unstick', lang, pushContent: content, accounts: { announceFor: () => announce } });
  let sent;
  n.fanout = async (userId, payload, opts) => ((sent = { payload, opts }), { sent: 1, failed: 0 });
  if (kind === 'request') await n.requested(ask, { userId: 'u1' });
  else if (kind === 'reminder') await n.reminded(ask, { userId: 'u1' });
  else await n.resolved(ask, { userId: 'u1' });
  cases.push({
    name, lang, content, announce, kind, ask,
    body: JSON.stringify(sent.payload), collapse_id: sent.opts.collapseId ?? null, expiration: sent.opts.expiresAtSec ?? null,
  });
};

for (const content of ['minimal', 'full']) {
  for (const lang of ['zh', 'en']) {
    const o = { lang, content };
    await run(`low approval ${content} ${lang}`, approval, o);
    await run(`medium approval ${content} ${lang}`, { ...approval, risk: 'medium', action: { ...approval.action, command: 'make deploy' } }, o);
    await run(`high approval ${content} ${lang}`, { ...approval, risk: 'high', action: { ...approval.action, command: 'terraform apply' } }, o);
    await run(`choice ${content} ${lang}`, choice, o);
    await run(`text ${content} ${lang}`, text, o);
    await run(`high-risk text ${content} ${lang}`, { ...text, risk: 'high' }, o);
    await run(`notice ${content} ${lang}`, notice, o);
    await run(`reminder ${content} ${lang}`, { ...approval, risk: 'high', action: { ...approval.action, command: 'kubectl delete ns prod' } }, { ...o, kind: 'reminder' });
    await run(`resolved: approved ${content} ${lang}`, { ...approval, status: 'answered', answer: { action: 'accept' }, nonce: undefined }, { ...o, kind: 'resolved' });
    await run(`resolved: handled at the computer ${content} ${lang}`, { ...approval, status: 'cancelled', status_reason: 'answered_locally', nonce: undefined }, { ...o, kind: 'resolved' });
    await run(`resolved: choice answered ${content} ${lang}`, { ...choice, status: 'answered', answer: { action: 'accept' }, nonce: undefined }, { ...o, kind: 'resolved' });
  }
  const o = { content };
  await run(`announce: approval ${content}`, approval, { ...o, announce: true });
  await run(`announce: choice ${content}`, choice, { ...o, announce: true });
  await run(`announce: text ${content}`, text, { ...o, announce: true });
  await run(`announce: notice stays active ${content}`, notice, { ...o, announce: true });
  await run(`announce: reminder ${content}`, { ...approval, risk: 'high' }, { ...o, announce: true, kind: 'reminder' });
  await run(`thread from the agent ${content}`, { ...approval, thread: 'sess-A' }, o);
  await run(`no key name ${content}`, { ...approval, origin: { source_claimed: 'api' } }, o);
  await run(`key name as thread ${content}`, { ...approval, origin: { key_name: 'ci-bot', source_claimed: 'api' } }, o);
  await run(`resolved with a thread ${content}`, { ...approval, thread: 'sess-A', status: 'expired', nonce: undefined }, { ...o, kind: 'resolved' });
}

writeFileSync(join(here, 'wire_golden.json'), `${JSON.stringify(cases, null, 1)}\n`);
console.log(`wrote ${cases.length} cases`);

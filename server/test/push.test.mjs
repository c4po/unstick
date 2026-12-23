import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import http2 from 'node:http2';
import { after, before, describe, test } from 'node:test';
import { RecordingChannel, startHub, until, closeAll } from './helpers.mjs';
import { getMeta, openDb, setMeta } from '../src/db.mjs';

after(closeAll);

let n = 0;
const hookAsk = (extra = {}) => ({ source: 'hook', title: `Bash: job ${++n}`, action: { kind: 'bash', command: `echo ${n}` }, thread: 'sess-A', ...extra });

describe('when an ask reaches the phone (5.6, B18)', () => {
  let h;
  before(async () => (h = await startHub()));
  after(() => h.close());

  const pushed = (id) => h.channel.of('requested', id).length;

  test('a mirrored prompt waits out the grace period before anything is pushed', async () => {
    const t = await h.signup();
    const a = await t.ask(hookAsk());
    assert.equal(a.status, 201);
    assert.ok(a.body.delivery.deferred_until, 'tells the caller when the push will happen');
    assert.equal(pushed(a.body.id), 0);
    assert.equal((await t.view(a.body.id)).status, 404, 'the phone does not know about it yet');
    assert.deepEqual((await h.api('GET', '/v1/asks', { device: t.device })).body.asks, []);

    h.advance(29_000);
    await h.tick();
    assert.equal(pushed(a.body.id), 0);

    h.advance(2_000);
    await h.tick();
    assert.equal(pushed(a.body.id), 1);
    const v = (await t.view(a.body.id)).body;
    assert.equal(v.status, 'pending');
    assert.equal(v.origin.source_claimed, 'hook');
    // and it is only pushed once
    h.advance(5_000);
    await h.tick();
    assert.equal(pushed(a.body.id), 1);
  });

  test('answered at the computer inside the grace period: the phone is never bothered (B18)', async () => {
    const t = await h.signup();
    const a = await t.ask(hookAsk());
    h.advance(10_000);
    const c = await t.cancel(a.body.id, { reason: 'answered_locally' });
    assert.equal(c.body.status, 'cancelled');
    h.advance(60_000);
    await h.tick();
    assert.equal(pushed(a.body.id), 0);
    assert.equal(h.channel.of('resolved', a.body.id).length, 0, 'no "already handled" notification for something never shown');
    assert.equal((await t.view(a.body.id)).status, 404);
    assert.deepEqual((await h.api('GET', '/v1/asks?after_seq=0', { device: t.device })).body.asks, []);
  });

  test('answered at the computer AFTER the push: the notification is replaced, not left behind', async () => {
    const t = await h.signup();
    const a = await t.ask(hookAsk());
    h.advance(31_000);
    await h.tick();
    assert.equal(pushed(a.body.id), 1);
    await t.cancel(a.body.id, { reason: 'answered_locally' });
    const rec = h.channel.of('resolved', a.body.id);
    assert.equal(rec.length, 1);
    assert.equal(rec[0].ask.status, 'cancelled');
    assert.equal(rec[0].ask.status_reason, 'answered_locally');
    assert.equal(rec[0].userId, t.user.id);
  });

  test('answering on the phone also replaces the notification (that IS the delivery confirmation, B7)', async () => {
    const t = await h.signup();
    const a = await t.ask({ title: 'phone answers', action: { kind: 'bash', command: 'echo phone' } });
    await t.answer(a.body.id);
    const rec = h.channel.of('resolved', a.body.id);
    assert.equal(rec.length, 1);
    assert.equal(rec[0].ask.status, 'answered');
    assert.equal(rec[0].ask.answer.action, 'accept');
  });

  test('expiry and replacement also replace the notification', async () => {
    const t = await h.signup();
    const a = await t.ask({ title: 'will expire', ttl_sec: 20, action: { kind: 'bash', command: 'echo exp' } });
    const b = await t.ask({ title: 'replaced', action: { kind: 'bash', command: 'echo r1' } });
    const c = await t.ask({ title: 'replacement', replaces: b.body.id, action: { kind: 'bash', command: 'echo r2' } });
    h.advance(21_000);
    await h.tick();
    assert.equal(h.channel.of('resolved', a.body.id)[0].ask.status, 'expired');
    assert.equal(h.channel.of('resolved', b.body.id)[0].ask.status, 'superseded');
    assert.equal(h.channel.of('resolved', c.body.id).length, 0, 'the replacement itself is still pending');
  });

  test('away mode pushes at once, even for mirrored prompts', async () => {
    const t = await h.signup();
    assert.equal((await h.api('PUT', '/v1/presence', { agent: t.agent, body: { away: true } })).status, 200);
    const a = await t.ask(hookAsk());
    assert.ok(a.body.delivery.sent >= 1);
    assert.equal(pushed(a.body.id), 1);
    assert.equal((await t.view(a.body.id)).body.status, 'pending');
    await h.api('PUT', '/v1/presence', { device: t.device, body: { away: false } });
    const b = await t.ask(hookAsk());
    assert.equal(pushed(b.body.id), 0);
  });

  test('away can be timed and lapses by itself', async () => {
    const t = await h.signup();
    await h.api('PUT', '/v1/presence', { device: t.device, body: { away: true, for_sec: 3600 } });
    assert.equal(pushed((await t.ask(hookAsk())).body.id), 1);
    h.advance(3601_000);
    const later = await t.ask(hookAsk());
    assert.equal(pushed(later.body.id), 0);
    assert.equal((await h.api('GET', '/v1/me', { device: t.device })).body.away, false);
    assert.equal((await h.api('PUT', '/v1/presence', { device: t.device, body: { away: true, for_sec: 5 } })).status, 400);
    assert.equal((await h.api('PUT', '/v1/presence', { device: t.device, body: { away: 'yes' } })).status, 400);
  });

  test('things that are not mirrored locally (questions, notices, API approvals) push immediately', async () => {
    const t = await h.signup();
    const choice = await t.ask({ type: 'choice', action: undefined, title: 'where?', options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] });
    const api = await t.ask({ title: 'ci deploy', action: { kind: 'bash', command: 'echo ci' } });
    assert.equal(pushed(choice.body.id), 1);
    assert.equal(pushed(api.body.id), 1);
  });

  test('an explicit push_after_sec is honoured', async () => {
    const t = await h.signup();
    const a = await t.ask({ title: 'later', push_after_sec: 10, action: { kind: 'bash', command: 'echo later' } });
    assert.equal(pushed(a.body.id), 0);
    h.advance(11_000);
    await h.tick();
    assert.equal(pushed(a.body.id), 1);
  });

  test('a broken channel never breaks the ask', async () => {
    const t = await h.signup();
    h.channel.fail = true;
    const a = await t.ask({ title: 'channel down', action: { kind: 'bash', command: 'echo down' } });
    h.channel.fail = false;
    assert.equal(a.status, 201);
    assert.equal(a.body.status, 'pending');
    assert.ok(a.body.delivery.failed >= 1);
    assert.equal((await t.view(a.body.id)).body.status, 'pending'); // still answerable from the app
  });

  test('high-risk asks that nobody has looked at get one reminder; reading stops it (5.5, B9)', async () => {
    const t = await h.signup();
    const scary = await t.ask({ title: 'prod', action: { kind: 'bash', command: 'terraform apply' } });
    const read = await t.ask({ title: 'prod2', action: { kind: 'bash', command: 'kubectl delete pod x' } });
    const meh = await t.ask({ title: 'meh', action: { kind: 'bash', command: 'echo low' } });
    await h.api('POST', `/v1/asks/${read.body.id}/receipts`, { device: t.device, body: { kind: 'seen' } });
    h.advance(46_000);
    await h.tick();
    assert.equal(h.channel.of('reminded', scary.body.id).length, 1);
    assert.equal(h.channel.of('reminded', read.body.id).length, 0);
    assert.equal(h.channel.of('reminded', meh.body.id).length, 0);
    h.advance(46_000);
    await h.tick();
    assert.equal(h.channel.of('reminded', scary.body.id).length, 1, 'only one reminder');
  });

  test('one-way notices do not trigger a "resolved" replacement', async () => {
    const t = await h.signup();
    const r = await h.api('POST', '/v1/notify', { agent: t.agent, body: { title: 'FYI' } });
    assert.equal(h.channel.of('requested', r.body.id).length, 1);
    assert.equal(h.channel.of('resolved', r.body.id).length, 0);
  });
});

// ───────────────────────── APNs against a local HTTP/2 stand-in ─────────────────────────

const { privateKey } = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' });
const PEM = privateKey.export({ type: 'pkcs8', format: 'pem' });
const TOKEN_A = 'aa'.repeat(32);
const TOKEN_B = 'bb'.repeat(32);

function mockApns() {
  const received = [];
  let respond = () => ({ status: 200, body: '' });
  const server = http2.createServer();
  server.on('stream', (stream, headers) => {
    let body = '';
    stream.on('data', (c) => (body += c));
    stream.on('end', () => {
      const token = headers[':path'].split('/').pop();
      received.push({ headers, token, payload: JSON.parse(body) });
      const r = respond(token);
      stream.respond({ ':status': r.status });
      stream.end(r.body);
    });
  });
  return new Promise((resolve) =>
    server.listen(0, '127.0.0.1', () =>
      resolve({
        received,
        url: `http://127.0.0.1:${server.address().port}`,
        respond: (fn) => (respond = fn),
        close: () => new Promise((r) => (server.close(r), server.closeAllConnections?.())),
      }),
    ),
  );
}

describe('APNs channel, full content (per-user routing, F7)', () => {
  let apns;
  let h;
  before(async () => {
    apns = await mockApns();
    h = await startHub({
      channel: new RecordingChannel({ silent: true }),
      env: { APNS_KEY_P8: PEM, APNS_KEY_ID: 'KEY1234567', APNS_TEAM_ID: 'TEAM123456', APNS_TOPIC: 'com.bonesoul.unstick', APNS_HOST_OVERRIDE: apns.url, HUB_PUSH_CONTENT: 'full' },
    });
  });
  after(async () => {
    await h.close();
    await apns.close();
  });

  const setToken = (t, token) => h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: token, apns_env: 'sandbox', name: 'iPhone' } });

  test('without a registered device nothing is pushed, the ask still works, and require_delivery refuses', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask({ title: 'no phone', action: { kind: 'bash', command: 'echo nophone' } });
    assert.equal(r.status, 201);
    assert.equal(r.body.delivery.sent, 0);
    const strict = await t.ask({ title: 'strict', require_delivery: true, action: { kind: 'bash', command: 'echo strict' } });
    assert.equal(strict.status, 424);
  });

  test('an ask is delivered to its owner’s device only, with the right headers and payload', async () => {
    const A = await h.signup({ reachable: false });
    const B = await h.signup({ reachable: false });
    await setToken(A, TOKEN_A);
    await setToken(B, TOKEN_B);
    apns.received.length = 0;
    const r = await A.ask({ title: 'deploy', action: { kind: 'bash', command: 'terraform apply' } });
    assert.equal(r.body.delivery.sent, 1);
    await until(() => apns.received.length >= 1);
    assert.equal(apns.received.length, 1);
    const m = apns.received[0];
    assert.equal(m.token, TOKEN_A);
    assert.equal(m.headers['apns-topic'], 'com.bonesoul.unstick');
    assert.equal(m.headers['apns-push-type'], 'alert');
    assert.equal(m.headers['apns-collapse-id'], r.body.id);
    assert.match(m.headers.authorization, /^bearer [\w-]+\.[\w-]+\.[\w-]+$/);
    assert.ok(Number(m.headers['apns-expiration']) > 0);
    assert.equal(m.payload.aps.category, 'APPROVAL_HIGH');
    assert.equal(m.payload.aps['interruption-level'], 'time-sensitive'); // high risk only
    assert.match(m.payload.aps.alert.title, /^高风险：deploy/, 'a warning is the first thing heard');
    assert.match(m.payload.aps.alert.subtitle, /default · 高风险 {2}#[2-9A-Z]{2}/);
    assert.equal(m.payload.hub.id, r.body.id);
    assert.ok(m.payload.hub.nonce);
  });

  test('ordinary asks are normal alerts, not time-sensitive', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_A);
    apns.received.length = 0;
    await t.ask({ title: 'tests', action: { kind: 'bash', command: 'npm test' } });
    await until(() => apns.received.length >= 1);
    assert.equal(apns.received[0].payload.aps['interruption-level'], 'active');
    assert.equal(apns.received[0].payload.aps.category, 'APPROVAL');
  });

  test('the category follows the risk: low one-tap, medium needs unlock, high can only be denied from the notification', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_A);
    const categoryFor = async (risk) => {
      apns.received.length = 0;
      await t.ask({ title: `risk ${risk}`, risk, action: { kind: 'bash', command: `echo ${risk}` } });
      await until(() => apns.received.length >= 1);
      return apns.received[0].payload.aps.category;
    };
    assert.equal(await categoryFor('low'), 'APPROVAL');
    assert.equal(await categoryFor('medium'), 'APPROVAL_UNLOCK');
    assert.equal(await categoryFor('high'), 'APPROVAL_HIGH');
  });

  test('a high-risk alert says where to approve it, since the notification can only deny', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_A);
    const bodyFor = async (risk) => {
      apns.received.length = 0;
      await t.ask({ title: `hint ${risk}`, risk, action: { kind: 'bash', command: `echo ${risk}` } });
      await until(() => apns.received.length >= 1);
      return apns.received[0].payload.aps.alert.body;
    };
    assert.match(await bodyFor('high'), /Face ID/);
    assert.doesNotMatch(await bodyFor('low'), /Face ID/);
    assert.doesNotMatch(await bodyFor('medium'), /Face ID/);
  });

  test('resolving replaces the alert in place: same collapse id, passive, no sound', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_B);
    apns.received.length = 0;
    const r = await t.ask({ title: 'tests', action: { kind: 'bash', command: 'npm run lint' } });
    await until(() => apns.received.length >= 1);
    await t.answer(r.body.id);
    await until(() => apns.received.length >= 2);
    const second = apns.received[1];
    assert.equal(second.headers['apns-collapse-id'], r.body.id);
    assert.equal(second.payload.aps['interruption-level'], 'passive');
    assert.equal(second.payload.aps.sound, undefined);
    assert.match(second.payload.aps.alert.title, /已批准/);
  });

  test('a choice question uses the open-to-answer category', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_A);
    apns.received.length = 0;
    await t.ask({ type: 'choice', action: undefined, title: 'where?', options: [{ id: 'a', label: 'Staging' }, { id: 'b', label: 'Prod' }] });
    await until(() => apns.received.length >= 1);
    assert.equal(apns.received[0].payload.aps.category, 'ASK_OPEN');
    assert.match(apns.received[0].payload.aps.alert.body, /Staging \/ Prod/);
  });

  test('a free-text question can be answered on the notification itself, unless it is high risk', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_A);
    apns.received.length = 0;
    await t.ask({ type: 'text', action: undefined, title: 'commit message?' });
    await until(() => apns.received.length >= 1);
    assert.equal(apns.received[0].payload.aps.category, 'ASK_TEXT');
    apns.received.length = 0;
    await t.ask({ type: 'text', action: undefined, title: 'the root password?', risk: 'high' });
    await until(() => apns.received.length >= 1);
    assert.equal(apns.received[0].payload.aps.category, 'ASK_OPEN');
  });

  test('APNs 410 / BadDeviceToken marks the device unreachable so we stop pushing (F9)', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_B);
    apns.respond(() => ({ status: 410, body: JSON.stringify({ reason: 'Unregistered' }) }));
    const r = await t.ask({ title: 'dead token', action: { kind: 'bash', command: 'echo dead' } });
    assert.equal(r.body.delivery.failed, 1);
    apns.respond(() => ({ status: 200, body: '' }));
    const me = (await h.api('GET', '/v1/me', { device: t.device })).body;
    assert.equal(me.devices[0].reachable, false);
    const strict = await t.ask({ title: 'strict', require_delivery: true, action: { kind: 'bash', command: 'echo strict2' } });
    assert.equal(strict.status, 424);
  });

  test('an APNs rejection is reported but never fails the ask', async () => {
    const t = await h.signup({ reachable: false });
    await setToken(t, TOKEN_A);
    apns.respond(() => ({ status: 400, body: JSON.stringify({ reason: 'PayloadTooLarge' }) }));
    const r = await t.ask({ title: 'rejected', action: { kind: 'bash', command: 'echo rejected' } });
    apns.respond(() => ({ status: 200, body: '' }));
    assert.equal(r.status, 201);
    assert.equal(r.body.status, 'pending');
    assert.ok(r.body.delivery.failed >= 1);
  });
});

// ───────────────────────── ntfy (text channel) + one-time links ─────────────────────────

describe('ntfy text channel and one-time links (C8)', () => {
  let h;
  let posts;
  before(async () => {
    posts = [];
    h = await startHub({
      env: { NTFY_URL: 'https://ntfy.example', HUB_PUBLIC_URL: 'https://hub.example', HUB_LINK_MAX_RISK: 'medium' },
      fetch: async (url, init) => {
        posts.push({ url, body: JSON.parse(init.body) });
        return { ok: true, status: 200 };
      },
    });
  });
  after(() => h.close());

  // Topics are secrets and must be unique per account (24+ characters), so every test account gets its own.
  let topicSeq = 0;
  const newTopic = () => `ntfy-topic-0123456789-abcd-${++topicSeq}`;
  const topic = newTopic();
  const withTopic = async () => {
    const t = await h.signup({ reachable: false });
    t.topic = newTopic();
    assert.equal((await h.api('PUT', '/v1/channels/ntfy', { device: t.device, body: { topic: t.topic } })).status, 200);
    return t;
  };
  const linkPath = (u) => new URL(u).pathname + new URL(u).search;

  test('topic validation; users without a topic get nothing', async () => {
    const t = await h.signup({ reachable: false });
    assert.equal((await h.api('PUT', '/v1/channels/ntfy', { device: t.device, body: { topic: 'short' } })).status, 400);
    posts.length = 0;
    await t.ask({ title: 'silent', action: { kind: 'bash', command: 'echo silent' } });
    assert.equal(posts.length, 0);
  });

  test('a low-risk approval is posted with approve/deny links that answer it exactly once', async () => {
    const t = await withTopic();
    posts.length = 0;
    const r = await t.ask({ title: 'tests', action: { kind: 'bash', command: 'npm test' } });
    assert.equal(posts.length, 1);
    const msg = posts[0].body;
    assert.equal(msg.topic, t.topic);
    assert.equal(msg.actions.length, 2);
    assert.match(msg.message, /npm test/);
    assert.match(msg.message, /https:\/\/hub\.example\/d\//, 'links are also in the text, in case the buttons do not work');
    const allow = msg.actions.find((a) => a.label === '批准');
    const res = await h.api('POST', linkPath(allow.url));
    assert.equal(res.status, 200);
    const g = (await t.get(r.body.id)).body;
    assert.equal(g.answer.action, 'accept');
    assert.equal(g.answer.via, 'link');
    const again = await h.api('POST', linkPath(allow.url));
    assert.equal(again.status, 409);
    const deny = msg.actions.find((a) => a.label === '拒绝');
    assert.equal((await h.api('POST', linkPath(deny.url))).status, 409, 'the other link is dead too');
  });

  test('a deny link declines', async () => {
    const t = await withTopic();
    posts.length = 0;
    const r = await t.ask({ title: 'tests', action: { kind: 'bash', command: 'npm run build' } });
    const deny = posts[0].body.actions.find((a) => a.label === '拒绝');
    await h.api('POST', linkPath(deny.url));
    assert.equal((await t.get(r.body.id)).body.answer.action, 'decline');
  });

  test('tampered signatures and links for unknown options are refused', async () => {
    const t = await withTopic();
    posts.length = 0;
    const r = await t.ask({ title: 'tests', action: { kind: 'bash', command: 'npm run x' } });
    const allow = linkPath(posts[0].body.actions[0].url);
    assert.equal((await h.api('POST', allow.replace(/s=.{3}/, 's=AAA'))).status, 403);
    assert.equal((await h.api('POST', allow.split('?')[0])).status, 403);
    assert.equal((await h.api('POST', `/d/${r.body.id}/nothing?s=abc`)).status, 403);
    const peek = await h.api('GET', allow, { raw: true });
    assert.equal(peek.status, 200, 'a GET only shows the confirmation page');
    assert.match(peek.body, /<form method="post"/);
    assert.equal((await t.view(r.body.id)).body.status, 'pending');
  });

  test('high-risk asks get text only: no links, a pointer to the app, and even a valid signature is refused', async () => {
    const t = await withTopic();
    posts.length = 0;
    const r = await t.ask({ title: 'prod', action: { kind: 'bash', command: 'terraform apply' } });
    const msg = posts[0].body;
    assert.deepEqual(msg.actions, []);
    assert.doesNotMatch(msg.message, /\/d\//);
    assert.match(msg.message, /App/);
    const nonce = h.db.prepare('SELECT nonce FROM asks WHERE id = ?').get(r.body.id).nonce;
    const sig = h.hub.sign(r.body.id, 'allow', nonce);
    const forced = await h.api('POST', `/d/${r.body.id}/allow?s=${sig}`);
    assert.equal(forced.status, 403);
    assert.equal(forced.body.error.code, 'needs_device');
    assert.equal((await t.view(r.body.id)).body.status, 'pending');
  });

  test('links only exist for approvals', async () => {
    const t = await withTopic();
    posts.length = 0;
    const r = await t.ask({ type: 'choice', action: undefined, title: 'pick', options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] });
    assert.deepEqual(posts[0].body.actions, []);
    const nonce = h.db.prepare('SELECT nonce FROM asks WHERE id = ?').get(r.body.id).nonce;
    assert.equal((await h.api('POST', `/d/${r.body.id}/a?s=${h.hub.sign(r.body.id, 'a', nonce)}`)).status, 403);
  });

  test('a link cannot answer an ask the phone has not been shown yet (grace period)', async () => {
    const t = await withTopic();
    posts.length = 0;
    const r = await t.ask({ source: 'hook', title: 'grace', action: { kind: 'bash', command: 'echo grace' } });
    assert.equal(posts.length, 0);
    const nonce = h.db.prepare('SELECT nonce FROM asks WHERE id = ?').get(r.body.id).nonce;
    const link = `/d/${r.body.id}/allow?s=${h.hub.sign(r.body.id, 'allow', nonce)}`;
    assert.equal((await h.api('POST', link)).status, 403, 'not shown to the phone yet, so no link for it can be valid');
    assert.equal((await h.api('GET', link, { raw: true })).status, 403);
  });

  test('an unreachable ntfy server does not fail the ask', async () => {
    const h2 = await startHub({ env: { NTFY_URL: 'https://ntfy.example', HUB_PUBLIC_URL: 'https://hub.example' }, fetch: async () => { throw new Error('ENOTFOUND'); } });
    const t = await h2.signup({ reachable: false });
    await h2.api('PUT', '/v1/channels/ntfy', { device: t.device, body: { topic: newTopic() } });
    const r = await t.ask({ title: 'x', action: { kind: 'bash', command: 'echo x' } });
    assert.equal(r.status, 201);
    assert.ok(r.body.delivery.failed >= 1);
    await h2.close();
  });

  test('the ntfy channel needs server support', async () => {
    const h2 = await startHub();
    const t = await h2.signup();
    assert.equal((await h2.api('PUT', '/v1/channels/ntfy', { device: t.device, body: { topic } })).status, 409);
    await h2.close();
  });
});

describe('APNs channel, minimal content (the default: F12/E1/F16)', () => {
  let apns;
  let h;
  before(async () => {
    apns = await mockApns();
    h = await startHub({
      channel: new RecordingChannel({ silent: true }),
      env: { APNS_KEY_P8: PEM, APNS_KEY_ID: 'KEY1234567', APNS_TEAM_ID: 'TEAM123456', APNS_TOPIC: 'com.bonesoul.unstick', APNS_HOST_OVERRIDE: apns.url },
    });
  });
  after(async () => {
    await h.close();
    await apns.close();
  });

  const pushFor = async (t, body, who) => {
    await h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: TOKEN_A, apns_env: 'sandbox', name: 'iPhone' } });
    apns.received.length = 0;
    const r = await t.ask(body, who);
    await until(() => apns.received.length >= 1);
    return { ask: r.body, push: apns.received[0].payload };
  };

  test('minimal is the default', async () => {
    assert.equal(h.cfg.pushContent, 'minimal');
  });

  test('what goes through Apple has no title, no command, no path, no key name', async () => {
    const t = await h.signup({ reachable: false });
    const k = await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'acme-deploy-bot' } });
    const who = { hubId: t.hubId, key: k.body.secret };
    const { push } = await pushFor(t, { title: 'drop the production table', thread: 'session-42', action: { kind: 'bash', command: 'psql -c "DROP TABLE users"', cwd: '/srv/secret-project' } }, who);
    const wire = JSON.stringify(push);
    for (const secret of ['DROP TABLE', 'production', 'secret-project', 'psql', 'acme', 'session-42']) assert.ok(!wire.includes(secret), `leaked ${secret}: ${wire}`);
    assert.equal(push.aps.alert.title, 'Unstick');
    assert.match(push.aps.alert.body, /点开查看/);
    assert.equal(push.aps['thread-id'], undefined, 'the thread id would be the key name or session');
  });

  test('it asks the phone to fetch the text, and only OPEN is offered until it has', async () => {
    const t = await h.signup({ reachable: false });
    const { ask, push } = await pushFor(t, { title: 'tests', action: { kind: 'bash', command: 'npm test' } });
    assert.equal(push.aps['mutable-content'], 1);
    assert.equal(push.aps.category, 'ASK_OPEN', 'no Approve button on something the human cannot see');
    assert.equal(push.hub.min, true);
    assert.equal(push.hub.category, 'APPROVAL', 'what the extension upgrades to after fetching');
    assert.equal(push.hub.id, ask.id);
    assert.ok(push.hub.nonce, 'the nonce is routing metadata, not content');
  });

  test('the intended category still follows risk and type', async () => {
    const t = await h.signup({ reachable: false });
    const cat = async (extra) => (await pushFor(t, { title: `c ${Math.random()}`, action: { kind: 'bash', command: `echo ${Math.random()}` }, ...extra })).push.hub.category;
    assert.equal(await cat({ risk: 'low' }), 'APPROVAL');
    assert.equal(await cat({ risk: 'medium' }), 'APPROVAL_UNLOCK');
    assert.equal(await cat({ risk: 'high' }), 'APPROVAL_HIGH');
    assert.equal(await cat({ type: 'choice', action: undefined, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] }), 'ASK_OPEN');
    assert.equal(await cat({ type: 'text', action: undefined }), 'ASK_TEXT');
  });

  test('high risk can still break through Focus (that is risk metadata, not content)', async () => {
    const t = await h.signup({ reachable: false });
    const { push } = await pushFor(t, { title: 'urgent thing', risk: 'high', action: { kind: 'bash', command: 'echo hi' } });
    assert.equal(push.aps['interruption-level'], 'time-sensitive');
  });

  test('the "already handled" replacement says only the outcome', async () => {
    const t = await h.signup({ reachable: false });
    const { ask } = await pushFor(t, { title: 'private title', action: { kind: 'bash', command: 'echo private-cmd' } });
    await t.answer(ask.id);
    await until(() => apns.received.length >= 2);
    const second = apns.received[1].payload;
    assert.match(second.aps.alert.title, /已批准/);
    assert.equal(second.aps.alert.body, undefined);
    assert.ok(!JSON.stringify(second).includes('private'));
    assert.equal(apns.received[1].headers['apns-collapse-id'], ask.id, 'still replaces the first alert in place');
  });

  test('a reminder is generic too and says so', async () => {
    const t = await h.signup({ reachable: false });
    await pushFor(t, { title: 'wait for me', action: { kind: 'bash', command: 'terraform apply' } }); // high risk: unread ones get one reminder
    apns.received.length = 0;
    h.advance(46_000);
    await h.tick();
    await until(() => apns.received.length >= 1);
    const p = apns.received[0].payload;
    assert.equal(p.hub.reminder, true);
    assert.equal(p.aps.sound, undefined);
    assert.match(p.aps.alert.body, /仍在等待/);
  });
});

describe('announce preference: every answerable question is time-sensitive, so Siri reads it on AirPods', () => {
  for (const mode of ['minimal', 'full']) {
    describe(`${mode} content`, () => {
      let apns;
      let h;
      before(async () => {
        apns = await mockApns();
        h = await startHub({
          channel: new RecordingChannel({ silent: true }),
          env: { APNS_KEY_P8: PEM, APNS_KEY_ID: 'KEY1234567', APNS_TEAM_ID: 'TEAM123456', APNS_TOPIC: 'com.bonesoul.unstick', APNS_HOST_OVERRIDE: apns.url, HUB_PUSH_CONTENT: mode },
        });
      });
      after(async () => {
        await h.close();
        await apns.close();
      });

      const level = async (t, body) => {
        await h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: TOKEN_A, apns_env: 'sandbox', name: 'iPhone' } });
        apns.received.length = 0;
        await t.ask({ title: `q ${Math.random()}`, action: { kind: 'bash', command: `echo ${Math.random()}` }, ...body });
        await until(() => apns.received.length >= 1);
        return apns.received[0].payload.aps['interruption-level'];
      };
      const text = { type: 'text', action: undefined };
      const choice = { type: 'choice', action: undefined, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] };

      test('off by default: ordinary questions stay normal alerts', async () => {
        const t = await h.signup({ reachable: false });
        assert.equal((await h.api('GET', '/v1/me', { device: t.device })).body.announce, false);
        assert.equal(await level(t, {}), 'active');
      });

      test('on: approvals, choices and text are time-sensitive; reminders too', async () => {
        const t = await h.signup({ reachable: false });
        const r = await h.api('PUT', '/v1/prefs', { device: t.device, body: { announce: true } });
        assert.deepEqual([r.status, r.body], [200, { announce: true }]);
        assert.equal((await h.api('GET', '/v1/me', { device: t.device })).body.announce, true);
        assert.equal(await level(t, {}), 'time-sensitive');
        assert.equal(await level(t, text), 'time-sensitive');
        assert.equal(await level(t, choice), 'time-sensitive');
        assert.equal(await level(t, { risk: 'medium' }), 'time-sensitive');
      });

      test('it is per account, and can be turned off again', async () => {
        const on = await h.signup({ reachable: false });
        const off = await h.signup({ reachable: false });
        await h.api('PUT', '/v1/prefs', { device: on.device, body: { announce: true } });
        assert.equal(await level(off, {}), 'active', 'another account is not affected');
        assert.equal(await level(on, {}), 'time-sensitive');
        await h.api('PUT', '/v1/prefs', { device: on.device, body: { announce: false } });
        assert.equal(await level(on, {}), 'active');
      });

      test('announce changes how urgent the push is, never what it says', async () => {
        const quiet = await h.signup({ reachable: false });
        const loud = await h.signup({ reachable: false });
        await h.api('PUT', '/v1/prefs', { device: loud.device, body: { announce: true } });
        const wire = async (t) => {
          await h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: TOKEN_A, apns_env: 'sandbox', name: 'iPhone' } });
          apns.received.length = 0;
          await t.ask({ title: 'same question', action: { kind: 'bash', command: 'echo same' } }); // identical asks to one account are deduplicated
          await until(() => apns.received.length >= 1);
          return apns.received[0].payload;
        };
        const before = await wire(quiet);
        const after = await wire(loud);
        assert.equal(before.aps['interruption-level'], 'active');
        assert.equal(after.aps['interruption-level'], 'time-sensitive');
        // everything except the urgency, the ids and the per-ask binding code (which the full text shows as #XX)
        const strip = (p) => JSON.parse(JSON.stringify({ ...p, aps: { ...p.aps, 'interruption-level': undefined }, hub: { ...p.hub, id: undefined, nonce: undefined, code: undefined, expires_at: undefined } }).replace(/#[2-9A-Z]{2}/g, '#CODE'));
        assert.deepEqual(strip(after), strip(before), 'text, category and routing data are identical');
        assert.ok(!JSON.stringify(after).includes('Siri'), 'no instructions about Siri in the notification');
      });

      test('an agent key cannot make itself louder, and the value must be a boolean', async () => {
        const t = await h.signup({ reachable: false });
        assert.equal((await h.api('PUT', '/v1/prefs', { agent: t.agent, body: { announce: true } })).status, 403);
        assert.equal((await h.api('PUT', '/v1/prefs', { device: t.device, body: { announce: 'yes' } })).status, 400);
        assert.equal((await h.api('PUT', '/v1/prefs', { device: t.device, body: {} })).status, 400);
        assert.equal((await h.api('GET', '/v1/me', { device: t.device })).body.announce, false);
      });
    });
  }

  test('an old (v1) database gains the column and keeps its data', async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'unstick-migrate-'));
    const file = path.join(dir, 'hub.db');
    try {
      const first = openDb(file);
      first.prepare("INSERT INTO users(id, hub_id, created_at) VALUES('u1', 'HUBID000001', 1)").run();
      first.exec('ALTER TABLE users DROP COLUMN announce');
      setMeta(first, 'schema_version', '1');
      first.close();
      const migrated = openDb(file);
      const row = migrated.prepare('SELECT * FROM users WHERE id = ?').get('u1');
      assert.equal(row.hub_id, 'HUBID000001');
      assert.equal(row.announce, 0);
      assert.equal(getMeta(migrated, 'schema_version'), '2');
      migrated.close();
      openDb(file).close(); // and opening it again is a no-op
    } finally {
      fs.rmSync(dir, { recursive: true, force: true });
    }
  });
});

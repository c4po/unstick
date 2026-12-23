import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { startHub, closeAll } from './helpers.mjs';
import { newDeviceCredential, sha256 } from '../src/util.mjs';

after(closeAll);

describe('sign-up and credentials (3.7)', () => {
  let h;
  before(async () => (h = await startHub()));
  after(() => h.close());

  test('register returns a hub id, a send key and a device credential — once', async () => {
    const r = await h.api('POST', '/v1/register', { body: { device_name: 'iPhone' } });
    assert.equal(r.status, 201);
    assert.match(r.body.hub_id, /^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{3}$/);
    assert.match(r.body.agent_key.secret, /^ahk_[A-Za-z0-9_-]{43}$/);
    assert.match(r.body.device.credential, /^dvc_[A-Za-z0-9_-]{43}$/);
    // The database holds hashes only.
    const dump = JSON.stringify([h.db.prepare('SELECT * FROM keys').all(), h.db.prepare('SELECT * FROM devices').all()]);
    assert.ok(!dump.includes(r.body.agent_key.secret));
    assert.ok(!dump.includes(r.body.device.credential));
  });

  test('two sign-ups get different ids and keys', async () => {
    const a = await h.signup();
    const b = await h.signup();
    assert.notEqual(a.hubId, b.hubId);
    assert.notEqual(a.agent.key, b.agent.key);
  });

  test('hub id is accepted however a human types it', async () => {
    const t = await h.signup();
    const typed = t.hubId.toLowerCase().replace(/-/g, ' ');
    const r = await h.api('GET', '/v1/me', { agent: { hubId: typed, key: t.agent.key } });
    assert.equal(r.status, 200);
    assert.equal(r.body.hub_id, t.hubId);
  });

  test('every authentication failure is the same 401 (F2)', async () => {
    const t = await h.signup();
    const other = await h.signup();
    const attempts = [
      { hubId: 'ZZZZ-ZZZZ-ZZZ', key: t.agent.key }, // unknown id (and bad check char)
      { hubId: t.hubId, key: 'ahk_wrongwrongwrongwrongwrongwrongwrongwrong1' }, // right id, wrong key
      { hubId: t.hubId, key: other.agent.key }, // a real key, but another tenant's
      { hubId: t.hubId, key: 'not-even-a-key' },
      { hubId: 'garbage', key: '' },
    ];
    const seen = [];
    for (const agent of attempts) {
      const r = await h.api('GET', '/v1/me', { agent });
      seen.push({ status: r.status, body: JSON.stringify(r.body), www: r.headers.get('www-authenticate') });
    }
    const none = await h.api('GET', '/v1/me');
    seen.push({ status: none.status, body: JSON.stringify(none.body), www: none.headers.get('www-authenticate') });
    const bearer = await h.api('GET', '/v1/me', { device: 'dvc_nopenopenopenopenopenopenopenope' });
    seen.push({ status: bearer.status, body: JSON.stringify(bearer.body), www: bearer.headers.get('www-authenticate') });
    for (const s of seen) assert.deepEqual(s, seen[0]);
    assert.equal(seen[0].status, 401);
  });

  test('credentials never travel in the URL: unknown query keys do nothing', async () => {
    const t = await h.signup();
    const r = await h.api('GET', `/v1/me?key=${t.agent.key}&hub_id=${t.hubId}`);
    assert.equal(r.status, 401);
  });
});

describe('who may do what (P11, F6)', () => {
  let h;
  let t;
  before(async () => {
    h = await startHub();
    t = await h.signup();
  });
  after(() => h.close());

  test('a send key cannot answer, manage keys, manage devices, delete the account or pause', async () => {
    const created = await t.ask();
    assert.equal(created.status, 201);
    const id = created.body.id;
    const doomed = [
      ['POST', `/v1/asks/${id}/answer`, { action: 'accept', option_id: 'allow', nonce: 'x' }],
      ['POST', `/v1/asks/${id}/receipts`, { kind: 'seen' }],
      ['GET', '/v1/keys'],
      ['POST', '/v1/keys', { name: 'x' }],
      ['POST', `/v1/keys/${t.keyId}/rotate`],
      ['DELETE', `/v1/keys/${t.keyId}`],
      ['GET', '/v1/devices'],
      ['PUT', '/v1/devices', { apns_token: 'ab'.repeat(32), apns_env: 'sandbox' }],
      ['DELETE', `/v1/devices/${t.deviceId}`],
      ['DELETE', '/v1/me'],
      ['POST', '/v1/pause', { paused: true }],
    ];
    for (const [m, p, body] of doomed) {
      const r = await h.api(m, p, { agent: t.agent, body });
      assert.equal(r.status, 403, `${m} ${p} -> ${r.status}`);
    }
    // …and the ask is untouched.
    assert.equal((await t.get(id)).body.status, 'pending');
  });

  test('a device credential cannot create asks or poll on behalf of an agent', async () => {
    const r = await h.api('POST', '/v1/asks', { device: t.device, body: { title: 'x', action: { kind: 'bash', command: 'ls' } } });
    assert.equal(r.status, 403);
    const c = await t.ask();
    const poll = await h.api('POST', `/v1/asks/${c.body.id}/cancel`, { device: t.device });
    assert.equal(poll.status, 403);
  });

  test('a notify-only key can send notices but not questions', async () => {
    const k = await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'ci-notices', scope: 'notify_only' } });
    assert.equal(k.status, 201);
    const who = { hubId: t.hubId, key: k.body.secret };
    assert.equal((await t.ask({}, who)).status, 403);
    assert.equal((await t.ask({ type: 'choice', action: undefined, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] }, who)).status, 403);
    const n = await h.api('POST', '/v1/notify', { agent: who, body: { title: 'build finished' } });
    assert.equal(n.status, 201);
    assert.equal((await h.api('PUT', '/v1/presence', { agent: who, body: { away: true } })).status, 403);
  });
});

describe('key lifecycle (3.7, A7, F3)', () => {
  let h;
  before(async () => (h = await startHub()));
  after(() => h.close());

  const mkKey = async (t, name, extra = {}) => {
    const r = await h.api('POST', '/v1/keys', { device: t.device, body: { name, ...extra } });
    assert.equal(r.status, 201, JSON.stringify(r.body));
    return { id: r.body.id, who: { hubId: t.hubId, key: r.body.secret } };
  };

  test('create → list shows metadata but never the secret', async () => {
    const t = await h.signup();
    await mkKey(t, 'laptop');
    const list = await h.api('GET', '/v1/keys', { device: t.device });
    assert.equal(list.body.keys.length, 2);
    assert.ok(!JSON.stringify(list.body).includes('ahk_'));
    assert.ok(list.body.keys.every((k) => 'last_used_at' in k && 'scope' in k));
  });

  test('names are unique per user and bounded in number', async () => {
    const t = await h.signup();
    await mkKey(t, 'dup');
    assert.equal((await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'dup' } })).status, 409);
    assert.equal((await h.api('POST', '/v1/keys', { device: t.device, body: { name: '' } })).status, 400);
    assert.equal((await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'q', scope: 'root' } })).status, 400);
    for (let i = 0; i < h.cfg.maxKeysPerUser - 2; i++) await mkKey(t, `k${i}`);
    assert.equal((await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'one-too-many' } })).status, 429);
  });

  test('rotation: new key works at once, old key keeps working for 24 h, then stops', async () => {
    const t = await h.signup();
    const rot = await h.api('POST', `/v1/keys/${t.keyId}/rotate`, { device: t.device });
    assert.equal(rot.status, 200);
    const fresh = { hubId: t.hubId, key: rot.body.secret };
    assert.equal((await h.api('GET', '/v1/me', { agent: fresh })).status, 200);
    assert.equal((await h.api('GET', '/v1/me', { agent: t.agent })).status, 200); // overlap
    h.advance(24 * 3600 * 1000 + 1000);
    assert.equal((await h.api('GET', '/v1/me', { agent: t.agent })).status, 401);
    assert.equal((await h.api('GET', '/v1/me', { agent: fresh })).status, 200);
  });

  test('revoking a key cancels its queued asks and kills the key (A7)', async () => {
    const t = await h.signup();
    const k = await mkKey(t, 'compromised');
    const a = await t.ask({ title: 'one' }, k.who);
    const b = await t.ask({ title: 'two', action: { kind: 'bash', command: 'ls' } }, k.who);
    const mine = await t.ask({ title: 'mine' });
    assert.equal((await h.api('DELETE', `/v1/keys/${k.id}`, { device: t.device })).status, 200);
    assert.equal((await t.get(a.body.id)).status, 404); // the primary key cannot even see another key's asks (F6)
    // …so look through the device instead
    for (const id of [a.body.id, b.body.id]) {
      const v = await t.view(id);
      assert.equal(v.body.status, 'cancelled');
      assert.equal(v.body.status_reason, 'key_revoked');
    }
    assert.equal((await t.view(mine.body.id)).body.status, 'pending');
    assert.equal((await h.api('GET', '/v1/me', { agent: k.who })).status, 401);
  });

  test('pausing a key cancels its queue and refuses new asks until resumed', async () => {
    const t = await h.signup();
    const k = await mkKey(t, 'noisy');
    const a = await t.ask({}, k.who);
    assert.equal((await h.api('POST', `/v1/keys/${k.id}/pause`, { device: t.device, body: { paused: true } })).status, 200);
    assert.equal((await t.view(a.body.id)).body.status_reason, 'key_paused');
    const denied = await t.ask({ title: 'again' }, k.who);
    assert.equal(denied.status, 403);
    assert.equal(denied.body.error.code, 'key_paused');
    await h.api('POST', `/v1/keys/${k.id}/pause`, { device: t.device, body: { paused: false } });
    assert.equal((await t.ask({ title: 'again' }, k.who)).status, 201);
  });

  test('per-key quota overrides apply', async () => {
    const t = await h.signup();
    const k = await mkKey(t, 'tiny', { rate_per_min: 2 });
    assert.equal((await t.ask({ title: 'a', action: { kind: 'bash', command: 'a' } }, k.who)).status, 201);
    assert.equal((await t.ask({ title: 'b', action: { kind: 'bash', command: 'b' } }, k.who)).status, 201);
    const third = await t.ask({ title: 'c', action: { kind: 'bash', command: 'c' } }, k.who);
    assert.equal(third.status, 429);
    assert.ok(Number(third.headers.get('retry-after')) > 0);
    h.advance(61_000);
    assert.equal((await t.ask({ title: 'c', action: { kind: 'bash', command: 'c' } }, k.who)).status, 201);
  });
});

describe('devices and account (F9, F10)', () => {
  let h;
  before(async () => (h = await startHub()));
  after(() => h.close());

  test('apns token registration validates, and a token belongs to one device only', async () => {
    const t = await h.signup();
    const tok = 'ab'.repeat(32);
    assert.equal((await h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: 'zz', apns_env: 'sandbox' } })).status, 400);
    assert.equal((await h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: tok, apns_env: 'prod' } })).status, 400);
    assert.equal((await h.api('PUT', '/v1/devices', { device: t.device, body: { apns_token: tok, apns_env: 'sandbox' } })).status, 200);
    const me = await h.api('GET', '/v1/me', { device: t.device });
    assert.equal(me.body.devices[0].reachable, true);
    // The same token claimed by another account's device moves there (reinstall / new login).
    const u = await h.signup();
    await h.api('PUT', '/v1/devices', { device: u.device, body: { apns_token: tok, apns_env: 'sandbox' } });
    assert.equal(h.hub.accounts.pushTargets(t.user.id).length, 0);
    assert.equal(h.hub.accounts.pushTargets(u.user.id).length, 1);
  });

  test('the device list says which device is asking (so the app never removes itself by accident)', async () => {
    const t = await h.signup();
    const ipad = newDeviceCredential();
    h.db
      .prepare('INSERT INTO devices(id, user_id, name, cred_hash, created_at, last_seen_at) VALUES(?,?,?,?,?,?)')
      .run('dev_SECOND00000000000000', t.user.id, 'iPad', sha256(ipad), 1_900_000_000_000, 1_900_000_000_000);
    for (const path of ['/v1/me', '/v1/devices']) {
      const first = (await h.api('GET', path, { device: t.device })).body.devices;
      assert.deepEqual(first.map((d) => [d.name, d.current]), [['test phone', true], ['iPad', false]], path);
      const second = (await h.api('GET', path, { device: ipad })).body.devices;
      assert.deepEqual(second.map((d) => [d.name, d.current]), [['test phone', false], ['iPad', true]], path);
    }
    // an agent key never sees the device list at all
    assert.equal((await h.api('GET', '/v1/devices', { agent: t.agent })).status, 403);
  });

  test('you cannot revoke your only device', async () => {
    const t = await h.signup();
    assert.equal((await h.api('DELETE', `/v1/devices/${t.deviceId}`, { device: t.device })).status, 409);
  });

  test('deleting the account removes everything, and agents then get 401', async () => {
    const t = await h.signup();
    const a = await t.ask();
    assert.equal(a.status, 201);
    assert.equal((await h.api('DELETE', '/v1/me', { device: t.device })).status, 200);
    const count = (sql, ...a) => h.db.prepare(sql).get(...a).n;
    assert.equal(count('SELECT COUNT(*) AS n FROM users WHERE id = ?', t.user.id), 0);
    for (const table of ['keys', 'devices', 'asks', 'audit']) {
      assert.equal(count(`SELECT COUNT(*) AS n FROM ${table} WHERE user_id = ?`, t.user.id), 0, `${table} still has rows`);
    }
    assert.equal((await h.api('GET', '/v1/me', { agent: t.agent })).status, 401);
    assert.equal((await h.api('GET', '/v1/me', { device: t.device })).status, 401);
  });

  test('deleting the account wakes agents that are waiting on it', async () => {
    const t = await h.signup();
    const a = await t.ask();
    const poll = t.get(a.body.id, '?wait=20&waiter=w1');
    await new Promise((r) => setTimeout(r, 60));
    await h.api('DELETE', '/v1/me', { device: t.device });
    const r = await poll;
    assert.equal(r.status, 404); // the CLI maps this to "fall back to the local prompt"
  });
});

describe('sign-up controls (F1)', () => {
  test('can be closed entirely', async () => {
    const h = await startHub({ env: { HUB_REGISTRATION: 'closed' } });
    const r = await h.api('POST', '/v1/register', { body: {} });
    assert.equal(r.status, 403);
    assert.equal(r.body.error.code, 'registration_closed');
    await h.close();
  });

  test('an invitation token can be required', async () => {
    const h = await startHub({ env: { HUB_REGISTER_TOKEN: 'let-me-in-please' } });
    assert.equal((await h.api('POST', '/v1/register', { body: {} })).status, 403);
    assert.equal((await h.api('POST', '/v1/register', { body: {}, headers: { 'x-register-token': 'wrong' } })).status, 403);
    assert.equal((await h.api('POST', '/v1/register', { body: {}, headers: { 'x-register-token': 'let-me-in-please' } })).status, 201);
    await h.close();
  });

  test('sign-ups are rate limited per address', async () => {
    const h = await startHub({ env: { HUB_REGISTER_PER_HOUR: '3' } });
    for (let i = 0; i < 3; i++) assert.equal((await h.api('POST', '/v1/register', { body: {} })).status, 201);
    const r = await h.api('POST', '/v1/register', { body: {} });
    assert.equal(r.status, 429);
    assert.ok(Number(r.headers.get('retry-after')) > 0);
    h.advance(3_600_001);
    assert.equal((await h.api('POST', '/v1/register', { body: {} })).status, 201);
    await h.close();
  });

  test('repeated failed logins from one address get throttled, valid ones from elsewhere are unaffected', async () => {
    const h = await startHub({ env: { HUB_AUTH_FAIL_PER_MIN: '5' } });
    const t = await h.signup();
    for (let i = 0; i < 5; i++) assert.equal((await h.api('GET', '/v1/me', { agent: { hubId: t.hubId, key: `ahk_bad${i}` } })).status, 401);
    const blocked = await h.api('GET', '/v1/me', { agent: { hubId: t.hubId, key: 'ahk_bad6' } });
    assert.equal(blocked.status, 429);
    h.advance(61_000);
    assert.equal((await h.api('GET', '/v1/me', { agent: t.agent })).status, 200);
    await h.close();
  });

  test('guessing at someone’s hub id cannot lock them out', async () => {
    const h = await startHub({ env: { HUB_AUTH_FAIL_PER_MIN: '1000', HUB_AUTH_FAIL_PER_HUB: '3' } });
    const t = await h.signup();
    const statuses = [];
    for (let i = 0; i < 6; i++) statuses.push((await h.api('GET', '/v1/me', { agent: { hubId: t.hubId, key: `ahk_nope${i}` } })).status);
    assert.deepEqual(statuses, [401, 401, 401, 429, 429, 429]); // failures get throttled…
    assert.equal((await h.api('GET', '/v1/me', { agent: t.agent })).status, 200); // …but the real key still gets in
    await h.close();
  });
});

describe('capabilities (F14)', () => {
  test('is public and describes limits', async () => {
    const h = await startHub();
    const r = await h.api('GET', '/v1/capabilities');
    assert.equal(r.status, 200);
    assert.equal(r.body.api, 'v1');
    assert.deepEqual(r.body.types, ['approval', 'choice', 'text', 'notify']);
    assert.equal(r.body.limits.option_label, 12);
    assert.equal((await h.api('GET', '/healthz')).body.ok, true);
    await h.close();
  });
});

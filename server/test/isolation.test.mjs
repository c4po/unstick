import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { startHub, closeAll } from './helpers.mjs';

after(closeAll);

/**
 * Cross-tenant contract (P10, F6, F7): tenant A holds every kind of credential and tries every
 * verb against tenant B's every kind of object. Anything that exists answers 404 — not 403, so
 * nothing can be probed — and nothing of B's changes.
 */
describe('tenant isolation', () => {
  let h;
  let A;
  let B;
  let b; // B's objects
  before(async () => {
    h = await startHub();
    A = await h.signup();
    B = await h.signup();
    const ask = await B.ask({ title: 'B secret deploy', action: { kind: 'bash', command: 'echo b-only' } });
    const choice = await B.ask({ type: 'choice', action: undefined, title: 'B secret choice', options: [{ id: 'x', label: 'X' }, { id: 'y', label: 'Y' }] });
    const extraKey = await h.api('POST', '/v1/keys', { device: B.device, body: { name: 'b-second' } });
    b = { ask: ask.body.id, choice: choice.body.id, keyId: extraKey.body.id, keySecret: extraKey.body.secret, nonce: (await B.view(ask.body.id)).body.nonce };
    await A.ask({ title: 'A own', action: { kind: 'bash', command: 'echo a-only' } });
  });
  after(() => h.close());

  const stillIntact = async () => {
    for (const id of [b.ask, b.choice]) assert.equal((await B.view(id)).body.status, 'pending', `${id} was touched`);
    assert.equal((await h.api('GET', '/v1/keys', { device: B.device })).body.keys.length, 2);
    assert.equal((await h.api('GET', '/v1/devices', { device: B.device })).body.devices.length, 1);
  };

  test('A’s send key cannot see, cancel or ack B’s asks', async () => {
    for (const [m, p, body] of [
      ['GET', `/v1/asks/${b.ask}`],
      ['GET', `/v1/asks/${b.ask}?wait=1`],
      ['POST', `/v1/asks/${b.ask}/cancel`, {}],
      ['POST', `/v1/asks/${b.choice}/cancel`, { reason: 'session_ended' }],
      ['POST', `/v1/asks/${b.ask}/ack`, {}],
    ]) {
      const r = await h.api(m, p, { agent: A.agent, body });
      assert.equal(r.status, 404, `${m} ${p} -> ${r.status}`);
      assert.equal(r.body.error.code, 'not_found');
    }
    await stillIntact();
  });

  test('A’s device cannot read, answer or receipt B’s asks — even holding B’s nonce', async () => {
    for (const [m, p, body] of [
      ['GET', `/v1/asks/${b.ask}`],
      ['POST', `/v1/asks/${b.ask}/answer`, { action: 'accept', option_id: 'allow', nonce: b.nonce }],
      ['POST', `/v1/asks/${b.choice}/answer`, { action: 'accept', option_ids: ['x'], nonce: 'whatever' }],
      ['POST', `/v1/asks/${b.ask}/receipts`, { kind: 'seen' }],
    ]) {
      const r = await h.api(m, p, { device: A.device, body });
      assert.equal(r.status, 404, `${m} ${p} -> ${r.status}`);
    }
    await stillIntact();
  });

  test('A’s device cannot manage B’s keys or devices', async () => {
    for (const [m, p, body] of [
      ['POST', `/v1/keys/${b.keyId}/rotate`],
      ['POST', `/v1/keys/${b.keyId}/pause`, { paused: true }],
      ['DELETE', `/v1/keys/${b.keyId}`],
      ['DELETE', `/v1/devices/${B.deviceId}`],
    ]) {
      const r = await h.api(m, p, { device: A.device, body });
      assert.equal(r.status, 404, `${m} ${p} -> ${r.status}`);
    }
    // B's key still works afterwards
    assert.equal((await h.api('GET', '/v1/me', { agent: { hubId: B.hubId, key: b.keySecret } })).status, 200);
    await stillIntact();
  });

  test('listings only ever contain the caller’s own asks', async () => {
    const agentList = (await h.api('GET', '/v1/asks?status=all', { agent: A.agent })).body.asks;
    assert.ok(agentList.length >= 1);
    assert.ok(agentList.every((x) => x.id !== b.ask && x.id !== b.choice));
    const devList = (await h.api('GET', '/v1/asks?status=all', { device: A.device })).body.asks;
    assert.ok(devList.every((x) => x.id !== b.ask && x.id !== b.choice));
    const sync = (await h.api('GET', '/v1/asks?after_seq=0', { device: A.device })).body.asks;
    assert.ok(sync.every((x) => x.id !== b.ask && x.id !== b.choice));
  });

  test('nothing about B appears anywhere in A’s responses', async () => {
    const seen = [];
    seen.push((await h.api('GET', '/v1/me', { device: A.device })).body);
    seen.push((await h.api('GET', '/v1/me', { agent: A.agent })).body);
    seen.push((await h.api('GET', '/v1/keys', { device: A.device })).body);
    seen.push((await h.api('GET', '/v1/devices', { device: A.device })).body);
    seen.push((await h.api('GET', '/v1/asks?status=all', { agent: A.agent })).body);
    seen.push((await h.api('GET', '/v1/asks?status=all', { device: A.device })).body);
    seen.push((await h.api('GET', `/v1/asks/${b.ask}`, { device: A.device })).body);
    const blob = JSON.stringify(seen);
    for (const secret of [B.hubId, B.agent.key, B.device, b.keySecret, b.ask, b.choice, 'B secret', 'b-second', 'b-only', B.deviceId, b.nonce]) {
      assert.ok(!blob.includes(secret), `leaked ${secret}`);
    }
  });

  test('B’s hub id with A’s key (and vice versa) is just a 401', async () => {
    assert.equal((await h.api('GET', '/v1/me', { agent: { hubId: B.hubId, key: A.agent.key } })).status, 401);
    assert.equal((await h.api('GET', '/v1/me', { agent: { hubId: A.hubId, key: B.agent.key } })).status, 401);
    assert.equal((await h.api('POST', '/v1/asks', { agent: { hubId: B.hubId, key: A.agent.key }, body: { title: 'x', action: { kind: 'bash', command: 'ls' } } })).status, 401);
  });

  test('within one tenant, a second key sees nothing of the first key’s asks', async () => {
    const second = { hubId: B.hubId, key: b.keySecret };
    assert.equal((await h.api('GET', `/v1/asks/${b.ask}`, { agent: second })).status, 404);
    assert.equal((await h.api('POST', `/v1/asks/${b.ask}/cancel`, { agent: second, body: {} })).status, 404);
    assert.deepEqual((await h.api('GET', '/v1/asks?status=all', { agent: second })).body.asks, []);
    // while the device (the human) sees both keys' asks
    const mine = await B.ask({ title: 'from second key', action: { kind: 'bash', command: 'echo second' } }, second);
    const devIds = (await h.api('GET', '/v1/asks?status=all', { device: B.device })).body.asks.map((x) => x.id);
    assert.ok(devIds.includes(b.ask) && devIds.includes(mine.body.id));
    assert.equal((await B.view(mine.body.id)).body.origin.key_name, 'b-second');
  });

  test('push targets come from the database, never from the request', async () => {
    const before = h.channel.calls.length;
    const sneaky = await A.ask({
      title: 'please deliver to B',
      action: { kind: 'bash', command: 'echo sneaky' },
      user_id: B.user.id, hub_id: B.hubId, device: B.deviceId, apns_token: 'ab'.repeat(32), meta: { target: B.hubId },
    });
    assert.equal(sneaky.status, 201);
    const calls = h.channel.calls.slice(before).filter((c) => c.id === sneaky.body.id);
    assert.ok(calls.length >= 1);
    assert.ok(calls.every((c) => c.userId === A.user.id));
    assert.equal((await B.view(sneaky.body.id)).status, 404);
  });

  test('seq counters are independent per tenant', async () => {
    const x = await h.signup();
    const y = await h.signup();
    for (let i = 0; i < 4; i++) await x.ask({ title: `x${i}`, action: { kind: 'bash', command: `echo x${i}` } });
    await y.ask({ title: 'y', action: { kind: 'bash', command: 'echo y' } });
    const sx = (await h.api('GET', '/v1/asks', { device: x.device })).body.user_seq;
    const sy = (await h.api('GET', '/v1/asks', { device: y.device })).body.user_seq;
    assert.ok(sx > sy);
    assert.ok(sy <= 3);
  });

  test('deleting A leaves B exactly as it was', async () => {
    const C = await h.signup();
    await C.ask({ title: 'C ask', action: { kind: 'bash', command: 'echo c' } });
    const before = JSON.stringify((await h.api('GET', '/v1/asks?status=all', { device: B.device })).body.asks);
    await h.api('DELETE', '/v1/me', { device: C.device });
    assert.equal(JSON.stringify((await h.api('GET', '/v1/asks?status=all', { device: B.device })).body.asks), before);
    await stillIntact();
  });

  test('a signed link for one ask cannot answer another ask', async () => {
    const h2 = await startHub({ env: { NTFY_URL: 'http://ntfy.invalid', HUB_PUBLIC_URL: 'http://hub.test' }, fetch: async () => ({ ok: true }) });
    const t = await h2.signup();
    await h2.api('PUT', '/v1/channels/ntfy', { device: t.device, body: { topic: 'abcdefghij0123' } });
    const one = await t.ask({ title: 'one', action: { kind: 'bash', command: 'echo 1' } });
    const two = await t.ask({ title: 'two', action: { kind: 'bash', command: 'echo 2' } });
    const sig1 = h2.hub.sign(one.body.id, 'allow', h2.db.prepare('SELECT nonce FROM asks WHERE id = ?').get(one.body.id).nonce);
    const wrong = await h2.api('POST', `/d/${two.body.id}/allow?s=${sig1}`);
    assert.equal(wrong.status, 403);
    assert.equal((await t.get(two.body.id)).body.status, 'pending');
    const right = await h2.api('POST', `/d/${one.body.id}/allow?s=${sig1}`);
    assert.equal(right.status, 200);
    assert.equal((await t.get(one.body.id)).body.answer.via, 'link');
    await h2.close();
  });
});

import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { startHub, closeAll } from './helpers.mjs';

after(closeAll);

const send = (h, t, body) => h.api('POST', '/v1/test-request', { device: t.device, ...(body === undefined ? {} : { body }) });

describe('the app\'s "send a test request"', () => {
  let h;
  before(async () => (h = await startHub({ env: { HUB_LANG: 'en' } })));
  after(() => h.close());

  test('a device gets a sample approval that arrives like a real one and can be answered', async () => {
    const t = await h.signup();
    const r = await send(h, t);
    assert.equal(r.status, 201);
    assert.equal(r.body.type, 'approval');
    assert.equal(r.body.status, 'pending');
    assert.equal(r.body.risk, 'low');
    assert.equal(r.body.title, 'Test request from Unstick');

    // pushed through the normal path
    assert.equal(h.channel.of('requested', r.body.id).length, 1);

    // the phone sees it, attributed to "Unstick test", and answers it like any other ask
    const pending = await h.api('GET', '/v1/asks', { device: t.device });
    const mine = pending.body.asks.find((a) => a.id === r.body.id);
    assert.ok(mine, 'visible in the device\'s pending list');
    assert.equal(mine.origin.key_name, 'Unstick test');
    assert.deepEqual(mine.options.map((o) => o.effect), ['allow', 'deny']);
    const a = await t.answer(r.body.id);
    assert.equal(a.status, 200);
    assert.equal((await t.view(r.body.id)).body.status, 'answered');
  });

  test('choice and text samples have the shape the Watch and the notification expect', async () => {
    const t = await h.signup();
    const c = await send(h, t, { type: 'choice' });
    assert.equal(c.status, 201);
    const cv = (await t.view(c.body.id)).body;
    assert.equal(cv.type, 'choice');
    assert.deepEqual(cv.options.map((o) => o.label), ['Option A', 'Option B', 'Option C']);
    const x = await send(h, t, { type: 'text' });
    assert.equal(x.status, 201);
    const xv = (await t.view(x.body.id)).body;
    assert.equal(xv.type, 'text');
    assert.equal(xv.spec.text.max_len, 80);
    const a = await t.answer(x.body.id, { action: 'accept', text: 'hello' });
    assert.equal(a.status, 200);
  });

  test('an unknown type is refused', async () => {
    const t = await h.signup();
    const r = await send(h, t, { type: 'notify' });
    assert.equal(r.status, 400);
    assert.equal(r.body.error.code, 'invalid_request');
  });

  test('only a device may call it: agent keys and strangers cannot', async () => {
    const t = await h.signup();
    assert.equal((await h.api('POST', '/v1/test-request', { agent: t.agent })).status, 403);
    assert.equal((await h.api('POST', '/v1/test-request')).status, 401);
    assert.equal(h.channel.calls.filter((c) => c.userId === t.user.id).length, 0, 'nothing was pushed to this account');
  });

  test('the sender is internal: not in the key list, and nothing can authenticate as it', async () => {
    const t = await h.signup();
    await send(h, t);
    await send(h, t, { type: 'choice' });
    const me = await h.api('GET', '/v1/me', { device: t.device });
    assert.deepEqual(me.body.keys.map((k) => k.name), ['default'], 'the list shows only the real key');
    assert.equal(me.body.usage.keys?.length ?? me.body.keys.length, 1);

    const rows = h.db.prepare("SELECT * FROM keys WHERE user_id = ? AND name = 'Unstick test'").all(t.user.id);
    assert.equal(rows.length, 1, 'one hidden sender per account, reused');
    assert.ok(rows[0].revoked_at, 'born revoked');
    assert.ok(!/^[0-9a-f]{64}$/.test(rows[0].hash), 'its hash cannot be the digest of any secret');
    // the same account's key list is unchanged, and another account has its own sender
    const u = await h.signup();
    await send(h, u);
    const all = h.db.prepare("SELECT user_id FROM keys WHERE name = 'Unstick test'").all();
    assert.equal(new Set(all.map((r) => r.user_id)).size, all.length, 'senders are per account');
  });

  test('another account never sees my test request', async () => {
    const a = await h.signup();
    const b = await h.signup();
    const r = await send(h, a);
    assert.equal((await b.view(r.body.id)).status, 404);
    const pending = await h.api('GET', '/v1/asks', { device: b.device });
    assert.ok(!pending.body.asks.some((x) => x.id === r.body.id));
  });

  test('one waiting sample per type: choice and text do not pile up either', async () => {
    const t = await h.signup();
    for (const type of ['choice', 'text']) {
      const first = await send(h, t, { type });
      const second = await send(h, t, { type });
      assert.equal(first.status, 201, type);
      assert.equal(second.status, 200, type);
      assert.equal(second.body.deduplicated, true, type);
      assert.equal(second.body.id, first.body.id, type);
    }
    // a different type is a different sample
    const approval = await send(h, t);
    assert.equal(approval.status, 201);
    // a sample that has expired does not count as waiting
    h.advance(11 * 60_000);
    await h.tick();
    const fresh = await send(h, t, { type: 'choice' });
    assert.equal(fresh.status, 201);
  });

  test('sending again while one is waiting does not pile up requests', async () => {
    const t = await h.signup();
    const first = await send(h, t);
    const second = await send(h, t);
    assert.equal(second.status, 200);
    assert.equal(second.body.deduplicated, true);
    assert.equal(second.body.id, first.body.id);
    assert.equal(h.channel.of('requested').filter((c) => c.userId === t.user.id).length, 1);
    // once answered, the next one is new
    await t.answer(first.body.id);
    const third = await send(h, t);
    assert.equal(third.status, 201);
    assert.notEqual(third.body.id, first.body.id);
  });

  test('a paused account does not receive test requests', async () => {
    const t = await h.signup();
    const p = await h.api('POST', '/v1/pause', { device: t.device, body: { paused: true } });
    assert.ok([200, 204].includes(p.status), `pause: ${p.status}`);
    const r = await send(h, t);
    assert.equal(r.status, 409);
    assert.equal(r.body.error.code, 'paused');
  });

  test('a test ask has no agent lease, so it is not cancelled as "agent gone"', async () => {
    const t = await h.signup();
    const r = await send(h, t);
    h.advance(10 * 60_000 - 5_000); // just under its 10-minute lifetime, far past the 60 s agent lease
    await h.tick();
    assert.equal((await t.view(r.body.id)).body.status, 'pending');
  });

  test('it is rate limited per account', async () => {
    const limited = await startHub({ env: { HUB_LANG: 'en', HUB_TEST_REQUESTS_PER_HOUR: '2' } });
    try {
      const t = await limited.signup();
      assert.equal((await send(limited, t)).status, 201);
      await t.answer((await limited.api('GET', '/v1/asks', { device: t.device })).body.asks[0].id);
      assert.equal((await send(limited, t, { type: 'choice' })).status, 201);
      const third = await send(limited, t, { type: 'text' });
      assert.equal(third.status, 429);
      assert.equal(third.body.error.code, 'rate_limited');
      const other = await limited.signup();
      assert.equal((await send(limited, other)).status, 201, 'another account has its own budget');
      limited.advance(3_600_001);
      assert.equal((await send(limited, t, { type: 'text' })).status, 201, 'and the budget comes back');
    } finally {
      await limited.close();
    }
  });
});

describe('language of the sample', () => {
  let h0;
  before(async () => (h0 = await startHub({ env: { HUB_LANG: 'en' } })));
  after(() => h0.close());

  test('follows the hub language', async () => {
    const zh = await startHub({ env: { HUB_LANG: 'zh' } });
    try {
      const t = await zh.signup();
      const r = await send(zh, t);
      assert.equal(r.body.title, 'Unstick 测试请求');
    } finally {
      await zh.close();
    }
  });

  test('the app can ask for its own language, whatever the hub speaks', async () => {
    const zh = await startHub({ env: { HUB_LANG: 'zh' } });
    try {
      const t = await zh.signup();
      const en = await send(zh, t, { type: 'choice', lang: 'en' });
      assert.equal(en.status, 201);
      assert.equal(en.body.title, 'Test question: which one would you pick?');
      assert.deepEqual((await t.view(en.body.id)).body.options.map((o) => o.label), ['Option A', 'Option B', 'Option C']);
      // a language tag is fine, and so is the other language on an English hub
      const tagged = await send(zh, t, { type: 'text', lang: 'en-US' });
      assert.equal(tagged.body.title, 'Test question: type a short reply');
      const hans = await send(zh, t, { type: 'approval', lang: 'zh-Hans' });
      assert.equal(hans.body.title, 'Unstick 测试请求');
      const onEnglishHub = await send(h0, await h0.signup(), { lang: 'zh-Hans-CN' });
      assert.equal(onEnglishHub.body.title, 'Unstick 测试请求');
    } finally {
      await zh.close();
    }
  });

  test('another language, or none, means the hub language; a wrong type is refused', async () => {
    const t = await h0.signup();
    assert.equal((await send(h0, t, { type: 'approval', lang: 'ja-JP' })).body.title, 'Test request from Unstick');
    const bad = await send(h0, await h0.signup(), { lang: 7 });
    assert.equal(bad.status, 400);
    assert.equal(bad.body.error.code, 'invalid_request');
  });
});

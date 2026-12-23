import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, describe, test } from 'node:test';
import { openDb } from '../src/db.mjs';
import { CANCEL_REASONS } from '../src/store.mjs';
import { RecordingChannel, startHub, closeAll } from './helpers.mjs';

after(closeAll);

let n = 0;
const job = (extra = {}) => ({ title: `job ${++n}`, action: { kind: 'bash', command: `echo ${n}` }, ...extra });

const dirs = [];
const tmpDb = () => {
  const d = mkdtempSync(join(tmpdir(), 'unstick-test-'));
  dirs.push(d);
  return join(d, 'hub.db');
};
after(() => dirs.forEach((d) => rmSync(d, { recursive: true, force: true })));

describe('restart recovery (D1)', () => {
  test('nothing is lost across a restart: credentials, pending asks, nonces and counters all survive', async () => {
    const dbPath = tmpDb();
    const clock = { t: 1_800_000_000_000 };
    const h1 = await startHub({ dbPath, clock });
    const t = await h1.signup();
    const pending = await t.ask(job());
    const grace = await t.ask(job({ source: 'hook' }));
    const nonce = (await t.view(pending.body.id)).body.nonce;
    const seqBefore = h1.db.prepare('SELECT seq FROM users WHERE id = ?').get(t.user.id).seq;
    await h1.close();

    const h2 = await startHub({ dbPath, clock });
    h2.channel.reachableUsers.add(t.user.id);
    // same credentials still work against the new process
    const me = await h2.api('GET', '/v1/me', { agent: t.agent });
    assert.equal(me.status, 200);
    // the pending ask is still pending and answerable with the nonce the phone already has
    const ans = await h2.api('POST', `/v1/asks/${pending.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow', nonce } });
    assert.equal(ans.status, 200);
    // the ask still in its grace period gets pushed on schedule by the NEW process
    assert.equal((await h2.api('GET', `/v1/asks/${grace.body.id}`, { device: t.device })).status, 404);
    clock.t += 31_000;
    await h2.tick();
    assert.equal(h2.channel.of('requested', grace.body.id).length, 1);
    assert.equal((await h2.api('GET', `/v1/asks/${grace.body.id}`, { device: t.device })).status, 200);
    // counters keep climbing, never restart
    const after = (await h2.api('POST', '/v1/asks', { agent: t.agent, body: { title: 'after', action: { kind: 'bash', command: 'echo after' } } })).body;
    assert.ok(h2.db.prepare('SELECT seq FROM asks WHERE id = ?').get(after.id).seq > seqBefore);
    await h2.close();
  });

  test('asks that came due while the hub was down are handled at startup, before it takes traffic', async () => {
    const dbPath = tmpDb();
    const clock = { t: 1_800_000_000_000 };
    const h1 = await startHub({ dbPath, clock });
    const t = await h1.signup();
    const willExpire = await t.ask(job({ ttl_sec: 60 }));
    const dueForPush = await t.ask(job({ source: 'hook' }));
    const agentGone = await t.ask(job());
    await h1.close();

    clock.t += 5 * 60_000; // five minutes of downtime
    const h2 = await startHub({ dbPath, clock });
    const db = h2.db;
    const row = (id) => db.prepare('SELECT status, status_reason, pushed_at FROM asks WHERE id = ?').get(id);
    assert.equal(row(willExpire.body.id).status, 'expired');
    assert.equal(row(agentGone.body.id).status_reason === 'agent_gone' || row(agentGone.body.id).status === 'expired', true);
    // the hook ask was past its grace period AND past its ttl (300 s): it expired rather than being pushed late
    assert.equal(row(dueForPush.body.id).status, 'expired');
    await h2.close();
  });

  test('a database written by a newer server is refused rather than corrupted', () => {
    const dbPath = tmpDb();
    const db = openDb(dbPath);
    db.prepare("UPDATE meta SET v = '99' WHERE k = 'schema_version'").run();
    db.close();
    assert.throws(() => openDb(dbPath), /newer than this server/);
  });
});

describe('concurrency', () => {
  test('20 simultaneous creates with one idempotency key make exactly one ask', async () => {
    const h = await startHub();
    const t = await h.signup();
    const rs = await Promise.all(Array.from({ length: 20 }, () => t.ask(job({ idempotency_key: 'same-tool-use' }))));
    assert.equal(new Set(rs.map((r) => r.body.id)).size, 1);
    assert.equal(rs.filter((r) => r.status === 201).length, 1);
    assert.equal(h.db.prepare('SELECT COUNT(*) AS n FROM asks').get().n, 1);
    await h.close();
  });

  test('40 distinct simultaneous creates: all succeed, ids and binding codes are unique', async () => {
    const h = await startHub({ env: { HUB_RATE_PER_MIN: '1000' } });
    const t = await h.signup();
    const rs = await Promise.all(Array.from({ length: 40 }, () => t.ask(job())));
    assert.ok(rs.every((r) => r.status === 201));
    assert.equal(new Set(rs.map((r) => r.body.id)).size, 40);
    assert.equal(new Set(rs.map((r) => r.body.binding_code)).size, 40);
    const seqs = h.db.prepare('SELECT seq FROM asks WHERE user_id = ?').all(t.user.id).map((r) => r.seq);
    assert.equal(new Set(seqs).size, 40);
    await h.close();
  });

  test('answer racing against cancel: exactly one terminal state, and both callers see the same truth', async () => {
    const h = await startHub();
    const t = await h.signup();
    for (let i = 0; i < 15; i++) {
      const a = await t.ask(job());
      const v = (await t.view(a.body.id)).body;
      const [ans, can] = await Promise.all([
        h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow', nonce: v.nonce } }),
        t.cancel(a.body.id, { reason: 'answered_locally' }),
      ]);
      const final = (await t.view(a.body.id)).body;
      assert.ok(['answered', 'cancelled'].includes(final.status));
      assert.equal(can.body.status, final.status, 'cancel reports the winner');
      if (final.status === 'answered') assert.equal(ans.status, 200);
      else assert.equal(ans.status, 409);
      assert.equal(final.version, 2);
    }
    await h.close();
  });

  test('ten tenants hammering at once never see each other’s answers', async () => {
    const h = await startHub({ env: { HUB_RATE_PER_MIN: '1000' } });
    const tenants = await Promise.all(Array.from({ length: 10 }, () => h.signup()));
    await Promise.all(
      tenants.map(async (t, ti) => {
        const asks = await Promise.all(Array.from({ length: 8 }, () => t.ask(job({ title: `tenant ${ti}` }))));
        await Promise.all(asks.map((a, i) => t.answer(a.body.id, { action: 'accept', option_id: 'allow', comment: `T${ti}-${i}` })));
      }),
    );
    for (const [ti, t] of tenants.entries()) {
      const rows = (await h.api('GET', '/v1/asks?status=answered&limit=100', { agent: t.agent })).body.asks;
      assert.equal(rows.length, 8);
      assert.ok(rows.every((r) => r.answer.comment.startsWith(`T${ti}-`)), 'foreign comment found');
    }
    await h.close();
  });
});

describe('hostile and sloppy clients never crash the hub', () => {
  test('garbage in, 4xx out, and the hub keeps serving', async () => {
    const h = await startHub();
    const t = await h.signup();
    const auth = `Basic ${Buffer.from(`${t.hubId}:${t.agent.key}`).toString('base64')}`;
    const raw = (path, init = {}) => fetch(h.base + path, { ...init, headers: { authorization: auth, ...(init.headers ?? {}) } });
    const cases = [
      raw('/v1/asks', { method: 'POST', headers: { 'content-type': 'application/json' }, body: Buffer.from([0xff, 0xfe, 0xfd]) }),
      raw('/v1/asks', { method: 'POST', headers: { 'content-type': 'application/json' }, body: 'null' }),
      raw('/v1/asks', { method: 'POST', headers: { 'content-type': 'application/json' }, body: '"a string"' }),
      raw('/v1/asks', { method: 'POST', body: 'title=x' }),
      raw('/v1/asks/not-an-id'),
      raw('/v1/asks/ask_00000000000000000000000000'),
      raw('/v1/asks/ask_00000000000000000000000000/cancel', { method: 'POST' }),
      raw('/v1/nothing'),
      raw('/v1/asks', { method: 'PATCH' }),
      raw('/v1/asks?limit=-5&status=%00&thread=' + 'x'.repeat(5000)),
      raw('/%00%ff'),
    ];
    const results = await Promise.all(cases);
    // Strange query strings on a valid GET are tolerated (200); everything else malformed is a 4xx. Never a 5xx.
    results.forEach((r, i) => assert.ok(r.status < 500 && (i === 9 ? r.status === 200 : r.status >= 400), `case ${i}: got ${r.status}`));
    await Promise.all(results.map((r) => r.text()));
    const bogusAuth = [
      'Basic', 'Basic !!!', 'Basic ' + Buffer.from('nocolon').toString('base64'), 'Bearer', 'Bearer ' + 'x'.repeat(10_000), 'Digest abc', ''.padEnd(3, ' '),
    ];
    for (const a of bogusAuth) {
      const r = await fetch(h.base + '/v1/me', { headers: a.trim() ? { authorization: a } : {} });
      assert.equal(r.status, 401, a.slice(0, 20));
    }
    assert.equal((await t.ask(job())).status, 201, 'still healthy');
    assert.ok(!h.logs.some((l) => l.msg === 'unhandled error'), JSON.stringify(h.logs.filter((l) => l.msg === 'unhandled error')));
    await h.close();
  });

  test('request logs never contain credentials, bodies or secrets', async () => {
    const h = await startHub();
    const t = await h.signup();
    await t.ask(job({ action: { kind: 'bash', command: 'deploy --token ghp_abcdefghijklmnopqrstuvwxyz0123456789' } }));
    await h.api('GET', '/v1/me', { agent: { hubId: t.hubId, key: 'ahk_wrong' } });
    const dump = JSON.stringify(h.logs) + JSON.stringify(h.db.prepare('SELECT data FROM audit').all());
    for (const secret of [t.agent.key, t.device, 'ghp_abcdefghijklmnopqrstuvwxyz0123456789', 'ahk_wrong']) {
      assert.ok(!dump.includes(secret), `log leaked ${secret.slice(0, 8)}…`);
    }
    await h.close();
  });
});

// ───────────────────────── state-machine property test (D6) ─────────────────────────

/** mulberry32: tiny seeded PRNG so a failing run can be replayed from its seed. */
const rng = (seed) => () => {
  seed |= 0;
  seed = (seed + 0x6d2b79f5) | 0;
  let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
};

describe('state machine invariants under random operation sequences', () => {
  for (const seed of [1, 2, 3, 7, 42, 1234]) {
    test(`seed ${seed}`, async () => {
      const rand = rng(seed);
      const pick = (arr) => arr[Math.floor(rand() * arr.length)];
      const h = await startHub({ env: { HUB_RATE_PER_MIN: '100000', HUB_DAILY_QUOTA: '100000', HUB_MAX_PENDING_PER_KEY: '1000', HUB_MAX_PENDING_PER_USER: '1000', HUB_REMIND_SEC: '30' }, channel: new RecordingChannel() });
      const t = await h.signup();
      const k2 = await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'second' } });
      const second = { hubId: t.hubId, key: k2.body.secret };
      const ids = [];
      const terminal = new Map(); // id -> JSON of the row when it first became terminal
      const lastVersion = new Map();
      const get = (id) => h.db.prepare('SELECT * FROM asks WHERE id = ?').get(id);

      const ops = {
        create: async () => {
          const kind = pick(['approval', 'approval', 'hook', 'choice', 'text', 'notify']);
          const who = pick([t.agent, second]);
          let r;
          if (kind === 'choice') r = await t.ask({ type: 'choice', action: undefined, title: `c${++n}`, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] }, who);
          else if (kind === 'text') r = await t.ask({ type: 'text', action: undefined, title: `t${++n}`, text: { max_len: 10 } }, who);
          else if (kind === 'notify') r = await h.api('POST', '/v1/notify', { agent: who, body: { title: `n${++n}`, require_ack: rand() < 0.5 } });
          else r = await t.ask(job({ source: kind === 'hook' ? 'hook' : 'api', ttl_sec: pick([10, 60, 300]), command: undefined }), who);
          assert.ok([200, 201].includes(r.status), `create (${kind}) unexpectedly failed: ${r.status} ${JSON.stringify(r.body)}`);
          if (r.status === 201) ids.push(r.body.id);
        },
        answer: async () => {
          const id = pick(ids);
          if (!id) return;
          const row = get(id);
          const body = row.type === 'choice' ? { action: 'accept', option_ids: ['a'] } : row.type === 'text' ? { action: 'accept', text: 'hello' } : row.type === 'notify' ? { action: 'accept' } : pick([{ action: 'accept', option_id: 'allow' }, { action: 'decline', reason: 'env' }, { action: 'defer' }]);
          await t.answer(id, body);
        },
        cancel: async () => {
          const id = pick(ids);
          if (id) await t.cancel(id, { reason: pick(CANCEL_REASONS.slice(0, 4)) }, pick([t.agent, second]));
        },
        advance: async () => {
          h.advance(pick([1_000, 5_000, 20_000, 40_000, 70_000]));
          await h.tick();
        },
        replace: async () => {
          const id = pick(ids);
          if (id) await t.ask(job({ replaces: id }));
        },
        receipt: async () => {
          const id = pick(ids);
          if (id) await h.api('POST', `/v1/asks/${id}/receipts`, { device: t.device, body: { kind: pick(['seen', 'delivered']) } });
        },
        pauseKey: async () => {
          if (rand() < 0.15) {
            await h.api('POST', `/v1/keys/${k2.body.id}/pause`, { device: t.device, body: { paused: true } });
            await h.api('POST', `/v1/keys/${k2.body.id}/pause`, { device: t.device, body: { paused: false } });
          }
        },
      };
      const names = ['create', 'create', 'create', ...Object.keys(ops)]; // creation is weighted so there is always something to poke at

      for (let step = 0; step < 250; step++) {
        const op = pick(names);
        await ops[op]();
        const rows = h.db.prepare('SELECT * FROM asks WHERE user_id = ?').all(t.user.id);
        const userSeq = h.db.prepare('SELECT seq FROM users WHERE id = ?').get(t.user.id).seq;
        const seqs = new Set();
        for (const r of rows) {
          const ctx = `seed ${seed} step ${step} op ${op} ask ${r.id}`;
          assert.ok(['pending', 'answered', 'expired', 'cancelled', 'superseded', 'undeliverable'].includes(r.status), ctx);
          assert.ok(r.version >= (lastVersion.get(r.id) ?? 1), `${ctx}: version went backwards`);
          lastVersion.set(r.id, r.version);
          assert.ok(!seqs.has(r.seq), `${ctx}: duplicate seq`);
          seqs.add(r.seq);
          assert.ok(r.seq <= userSeq, `${ctx}: ask seq beyond user seq`);
          if (r.status === 'pending') {
            assert.equal(r.answer, null, ctx);
            assert.equal(r.resolved_at, null, ctx);
          } else {
            assert.ok(r.resolved_at != null, ctx);
            const snap = JSON.stringify([r.status, r.status_reason, r.answer, r.version]);
            if (terminal.has(r.id)) assert.equal(snap, terminal.get(r.id), `${ctx}: terminal state changed`);
            else terminal.set(r.id, snap);
            if (r.status === 'answered') assert.ok(r.answer, `${ctx}: answered without an answer`);
            if (['expired', 'cancelled', 'superseded'].includes(r.status)) assert.equal(r.answer, null, ctx);
            if (r.status === 'cancelled') assert.ok(CANCEL_REASONS.includes(r.status_reason), `${ctx}: reason ${r.status_reason}`);
          }
          if (r.status === 'answered' && r.status_reason !== 'notified') assert.ok(r.pushed_at != null, `${ctx}: answered by a device that was never shown it`);
          // a notification is replaced at most once, and only for asks that were actually shown
          const replaced = h.channel.of('resolved', r.id).length;
          assert.ok(replaced <= 1, `${ctx}: replaced ${replaced} times`);
          if (r.pushed_at == null) assert.equal(replaced, 0, `${ctx}: recall for something never pushed`);
          assert.ok(h.channel.of('requested', r.id).length <= 1 + (r.reminded_at ? 1 : 0), `${ctx}: pushed more than once`);
        }
        // the API's idea of "pending" agrees with the database
        const pendingDb = rows.filter((r) => r.status === 'pending' && r.pushed_at != null && r.expires_at > h.clock.t).length;
        const pendingApi = (await h.api('GET', '/v1/asks?status=pending&limit=200', { device: t.device })).body.asks.length;
        assert.equal(pendingApi, pendingDb, `seed ${seed} step ${step}: device pending list disagrees`);
      }
      assert.ok(ids.length > 25, `the run actually exercised something (${ids.length} asks)`);
      await h.close();
    });
  }
});

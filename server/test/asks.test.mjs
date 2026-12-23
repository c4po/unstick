import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { sleep, startHub, closeAll } from './helpers.mjs';

after(closeAll);

let n = 0;
const uniq = (extra = {}) => ({ title: `job ${++n}`, action: { kind: 'bash', command: `echo ${n}` }, ...extra });

describe('creating asks', () => {
  let h;
  let t;
  before(async () => {
    h = await startHub();
    t = await h.signup();
  });
  after(() => h.close());

  test('an approval gets defaults, a 128-bit id, a binding code and a pending status', async () => {
    const r = await t.ask(uniq());
    assert.equal(r.status, 201);
    assert.match(r.body.id, /^ask_[0-9A-HJKMNP-TV-Z]{26}$/);
    assert.equal(r.body.status, 'pending');
    assert.equal(r.body.version, 1);
    assert.match(r.body.binding_code, /^[2-9A-HJKMNP-Z]{2}$/);
    assert.equal(r.body.ttl_remaining_sec, 300);
    assert.equal(r.body.answer, null);
    assert.match(r.body.payload_hash, /^sha256:[0-9a-f]{64}$/);
    assert.equal(r.body.interval, 5);
    assert.ok(!('nonce' in r.body), 'the nonce goes to devices, never to the agent');
  });

  test('an agent only ever reads its own view: no nonce, no other keys’ data', async () => {
    const r = await t.ask(uniq());
    const g = await t.get(r.body.id);
    assert.ok(!JSON.stringify(g.body).includes('nonce'));
  });

  const bad = [
    ['missing title', { title: undefined }],
    ['unknown type', { type: 'poll' }],
    ['approval without action', { action: undefined }],
    ['action on a choice', { type: 'choice', options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] }],
    ['bad risk', { risk: 'extreme' }],
    ['ttl too short', { ttl_sec: 5 }],
    ['ttl too long', { ttl_sec: 10 * 86_400 }],
    ['ttl not an integer', { ttl_sec: 12.5 }],
    ['unknown action kind', { action: { kind: 'rm', command: 'x' } }],
    ['empty action', { action: { kind: 'bash' } }],
    ['option label over 12 characters', { options: [{ id: 'a', label: 'this label is way too long', effect: 'allow' }, { id: 'd', label: 'no', effect: 'deny' }] }],
    ['duplicate option ids', { options: [{ id: 'a', label: 'A', effect: 'allow' }, { id: 'a', label: 'B', effect: 'deny' }] }],
    ['approval option without effect', { options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B', effect: 'deny' }] }],
    ['approval without a deny option', { options: [{ id: 'a', label: 'A', effect: 'allow' }] }],
    ['unknown effect (must never read as allow)', { options: [{ id: 'a', label: 'A', effect: 'maybe' }, { id: 'b', label: 'B', effect: 'deny' }] }],
    ['payload hash mismatch', { payload_hash: 'sha256:deadbeef' }],
    ['meta too large', { meta: { blob: 'x'.repeat(3000) } }],
    ['bad mode', { mode: 'stream' }],
    ['bad replaces', { replaces: 'nope' }],
    ['push_after_sec out of range', { push_after_sec: 100000 }],
  ];
  for (const [name, patch] of bad) {
    test(`rejects: ${name}`, async () => {
      const r = await t.ask(patch);
      assert.equal(r.status, 400, JSON.stringify(r.body));
      assert.ok(['invalid_request', 'payload_hash_mismatch'].includes(r.body.error.code));
    });
  }

  test('rejects a body that is not an object / not JSON', async () => {
    const r = await h.api('POST', '/v1/asks', { agent: t.agent, body: [1, 2] });
    assert.equal(r.status, 400);
    const res = await fetch(`${h.base}/v1/asks`, {
      method: 'POST',
      headers: { authorization: `Basic ${Buffer.from(`${t.hubId}:${t.agent.key}`).toString('base64')}`, 'content-type': 'application/json' },
      body: '{nope',
    });
    assert.equal(res.status, 400);
    assert.equal((await res.json()).error.code, 'invalid_json');
  });

  test('oversize bodies are refused', async () => {
    const r = await h.api('POST', '/v1/asks', { agent: t.agent, body: { title: 'x'.repeat(70_000) } });
    assert.equal(r.status, 413);
  });

  test('risk can only go up: server rules raise it, an agent cannot talk it down (A4)', async () => {
    const up = await t.ask({ title: 'apply', risk: 'low', action: { kind: 'bash', command: 'terraform apply -auto-approve' } });
    assert.equal(up.body.risk, 'high');
    const stay = await t.ask({ title: 'ls', risk: 'high', action: { kind: 'bash', command: 'ls -la' } });
    assert.equal(stay.body.risk, 'high');
    const plain = await t.ask({ title: 'plain', action: { kind: 'bash', command: 'git status' } });
    assert.equal(plain.body.risk, 'low');
  });

  test('how hard the phone makes "yes" follows risk; agents may raise it, never lower it', async () => {
    const hi = await t.ask({ title: 'scary', action: { kind: 'bash', command: 'kubectl delete ns prod' }, options: [
      { id: 'go', label: '执行', effect: 'allow', auth: 'none' }, { id: 'no', label: '不', effect: 'deny' }] });
    const v = (await t.view(hi.body.id)).body;
    assert.equal(v.options.find((o) => o.id === 'go').auth, 'app_only'); // asked for none, got the floor
    assert.equal(v.options.find((o) => o.id === 'no').auth, 'none');
    const lo = await t.ask({ title: 'safe', action: { kind: 'bash', command: 'echo hi' }, options: [
      { id: 'go', label: '执行', effect: 'allow', auth: 'biometric' }, { id: 'no', label: '不', effect: 'deny' }] });
    assert.equal((await t.view(lo.body.id)).body.options.find((o) => o.id === 'go').auth, 'biometric');
  });

  test('what the human reads is redacted and cleaned; the hash still binds the original (A5, E2)', async () => {
    const cmd = 'deploy --token ghp_abcdefghijklmnopqrstuvwxyz0123456789 \u202Erm -rf /';
    const r = await t.ask({ title: 'deploy ghp_abcdefghijklmnopqrstuvwxyz0123456789', action: { kind: 'bash', command: cmd } });
    const v = (await t.view(r.body.id)).body;
    assert.ok(!JSON.stringify(v).includes('ghp_abcdefghijklmnopqrstuvwxyz0123456789'));
    assert.ok(!v.action.command.includes('\u202E'));
    assert.ok(v.flags.includes('command:hidden_characters_removed'));
    const same = await t.ask({ title: 'again', action: { kind: 'bash', command: cmd } });
    assert.equal(same.body.payload_hash, r.body.payload_hash);
  });

  test('origin is always labelled as self-reported by the key (F4)', async () => {
    const r = await t.ask(uniq({ source: 'hook' }));
    const v = (await t.view(r.body.id)).body ?? {};
    void v;
    const pushed = h.hub.store.markPushed(r.body.id);
    assert.equal(pushed.pushed_at != null, true);
    const dv = (await t.view(r.body.id)).body;
    assert.equal(dv.origin.key_name, 'default');
    assert.equal(dv.origin.label, '由「default」自述');
    assert.equal(dv.origin.source_claimed, 'hook');
  });

  test('idempotency key: the same logical request is one ask, even after it is answered (A2)', async () => {
    const body = uniq({ idempotency_key: 'tool-use-123' });
    const a = await t.ask(body);
    const b = await t.ask(body);
    assert.equal(b.status, 200);
    assert.equal(b.body.id, a.body.id);
    await t.answer(a.body.id);
    const c = await t.ask(body);
    assert.equal(c.body.id, a.body.id);
    assert.equal(c.body.status, 'answered');
    const d = await t.ask({ ...body, idempotency_key: 'tool-use-124' });
    assert.notEqual(d.body.id, a.body.id);
  });

  test('without a key, an identical PENDING request is reused; an answered one never is', async () => {
    const body = uniq({ thread: 'sess-1' });
    const a = await t.ask(body);
    const b = await t.ask(body);
    assert.equal(b.body.id, a.body.id);
    assert.equal(b.body.deduplicated, true);
    const c = await t.ask({ ...body, thread: 'sess-2' }); // different thread = different ask
    assert.notEqual(c.body.id, a.body.id);
    await t.answer(a.body.id);
    const d = await t.ask(body);
    assert.notEqual(d.body.id, a.body.id);
    assert.equal(d.status, 201);
  });

  test('replaces: the old ask becomes superseded', async () => {
    const a = await t.ask(uniq());
    const b = await t.ask(uniq({ replaces: a.body.id }));
    assert.equal(b.status, 201);
    const old = await t.get(a.body.id);
    assert.equal(old.body.status, 'superseded');
    assert.equal((await t.get(b.body.id)).body.status, 'pending');
  });

  test('binding codes are unique among one user’s pending asks (A13)', async () => {
    const fresh = await h.signup();
    const codes = new Set();
    for (let i = 0; i < 25; i++) codes.add((await fresh.ask(uniq())).body.binding_code);
    assert.equal(codes.size, 25);
  });

  test('a paused account refuses new asks so hooks fall back to the local prompt', async () => {
    const p = await h.signup();
    assert.equal((await h.api('POST', '/v1/pause', { device: p.device, body: { paused: true } })).status, 200);
    const r = await p.ask(uniq());
    assert.equal(r.status, 409);
    assert.equal(r.body.error.code, 'paused');
    await h.api('POST', '/v1/pause', { device: p.device, body: { paused: false } });
    assert.equal((await p.ask(uniq())).status, 201);
  });

  test('require_delivery with nowhere to deliver: 424, recorded as undeliverable (F9)', async () => {
    const lonely = await h.signup({ reachable: false });
    const r = await lonely.ask(uniq({ require_delivery: true }));
    assert.equal(r.status, 424);
    assert.equal(r.body.error.code, 'undeliverable');
    assert.equal(r.body.state.status, 'undeliverable');
    const fine = await lonely.ask(uniq()); // without require_delivery it is simply created
    assert.equal(fine.status, 201);
  });
});

describe('ask types and their answers', () => {
  let h;
  let t;
  before(async () => {
    h = await startHub();
    t = await h.signup();
  });
  after(() => h.close());

  test('approval accept → agent sees answer.action=accept with the allow option', async () => {
    const a = await t.ask(uniq());
    const r = await t.answer(a.body.id, { action: 'accept', option_id: 'allow', comment: '看起来没问题', via: 'notification', by: 'watch' });
    assert.equal(r.status, 200);
    const g = (await t.get(a.body.id)).body;
    assert.equal(g.status, 'answered');
    assert.equal(g.version, 2);
    assert.equal(g.answer.action, 'accept');
    assert.deepEqual(g.answer.option_ids, ['allow']);
    assert.equal(g.answer.comment, '看起来没问题');
    assert.equal(g.answer.by, 'watch');
    assert.equal(g.answer.via, 'notification');
    assert.equal(g.answer.human, true);
    assert.equal(g.answer.late, false);
  });

  test('approval decline carries reason preset and stop', async () => {
    const a = await t.ask(uniq());
    const r = await t.answer(a.body.id, { action: 'decline', reason: 'args', stop: true, comment: '参数不对' });
    assert.equal(r.status, 200);
    const g = (await t.get(a.body.id)).body;
    assert.equal(g.answer.action, 'decline');
    assert.equal(g.answer.reason, 'args');
    assert.equal(g.answer.stop, true);
    assert.deepEqual(g.answer.option_ids, ['deny']);
  });

  test('defer is an answer that is not a decision', async () => {
    const a = await t.ask(uniq());
    await t.answer(a.body.id, { action: 'defer' });
    const g = (await t.get(a.body.id)).body;
    assert.equal(g.status, 'answered');
    assert.equal(g.answer.action, 'defer');
    assert.deepEqual(g.answer.option_ids, []);
  });

  test('approval answer must name an allow option; bad answers leave the ask pending', async () => {
    const a = await t.ask(uniq());
    assert.equal((await t.answer(a.body.id, { action: 'accept' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_id: 'deny' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_id: 'nope' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'maybe' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'decline', reason: 'because' })).status, 400);
    assert.equal((await t.get(a.body.id)).body.status, 'pending');
  });

  const choice = (extra = {}) => ({ type: 'choice', action: undefined, title: `where? ${++n}`, options: [
    { id: 'staging', label: 'Staging' }, { id: 'canary', label: 'Canary 5%' }, { id: 'hold', label: '先别部署', style: 'destructive' }], ...extra });

  test('single choice: exactly one valid option', async () => {
    const a = await t.ask(choice({ allow_comment: true }));
    const strict = await t.ask(choice());
    assert.equal((await t.answer(strict.body.id, { action: 'accept', option_ids: ['canary'], comment: 'nobody asked' })).status, 400); // no comment unless the ask allows it
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: ['staging', 'canary'] })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: [] })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: ['prod'] })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: ['canary'], comment: '先观察 30 分钟' })).status, 200);
    const g = (await t.get(a.body.id)).body;
    assert.deepEqual(g.answer.option_ids, ['canary']);
    assert.equal(g.answer.comment, '先观察 30 分钟');
  });

  test('multi choice honours min/max', async () => {
    const a = await t.ask(choice({ multi: true, min: 1, max: 2 }));
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: [] })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: ['staging', 'canary', 'hold'] })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: ['staging', 'staging'] })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', option_ids: ['staging', 'hold'] })).status, 200);
  });

  test('a choice cannot be "declined", only postponed', async () => {
    const a = await t.ask(choice());
    assert.equal((await t.answer(a.body.id, { action: 'decline' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'defer' })).status, 200);
  });

  test('choice option bounds: 2..10 options', async () => {
    assert.equal((await t.ask(choice({ options: [{ id: 'a', label: 'A' }] }))).status, 400);
    const eleven = Array.from({ length: 11 }, (_, i) => ({ id: `o${i}`, label: `O${i}` }));
    assert.equal((await t.ask(choice({ options: eleven }))).status, 400);
  });

  const text = (spec) => ({ type: 'text', action: undefined, title: `version? ${++n}`, text: spec });

  test('text answers are validated before they are accepted (C7)', async () => {
    const a = await t.ask(text({ max_len: 8, pattern: '^v\\d+\\.\\d+\\.\\d+$' }));
    assert.equal((await t.answer(a.body.id, { action: 'accept' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', text: 'banana' })).status, 400);
    assert.equal((await t.answer(a.body.id, { action: 'accept', text: 'v10.20.300' })).status, 400); // too long
    assert.equal((await t.answer(a.body.id, { action: 'accept', text: 'v1.2.3' })).status, 200);
    const g = (await t.get(a.body.id)).body;
    assert.equal(g.answer.text, 'v1.2.3');
    assert.equal(g.answer.human, true);
  });

  test('text specs: bad patterns and pathological ones are refused up front', async () => {
    assert.equal((await t.ask(text({ pattern: '(' }))).status, 400);
    assert.equal((await t.ask(text({ pattern: '(a+)+$' }))).status, 400);
    assert.equal((await t.ask(text({ min_len: 5, max_len: 2 }))).status, 400);
  });

  test('notify with require_ack waits for "知道了"; a plain notify completes by itself', async () => {
    const plain = await h.api('POST', '/v1/notify', { agent: t.agent, body: { title: 'deploy finished' } });
    assert.equal(plain.status, 201);
    assert.equal(plain.body.type, 'notify');
    const done = (await t.get(plain.body.id)).body;
    assert.equal(done.status, 'answered');
    assert.equal(done.answer.human, false);

    const ack = await h.api('POST', '/v1/notify', { agent: t.agent, body: { title: 'need to know', require_ack: true, level: 'urgent' } });
    assert.equal(ack.body.risk, 'high'); // urgent notices may break through Focus
    assert.equal((await t.get(ack.body.id)).body.status, 'pending');
    assert.equal((await t.answer(ack.body.id, { action: 'accept' })).status, 200);
  });
});

describe('state machine and concurrency (D6, B3, C5)', () => {
  let h;
  let t;
  before(async () => {
    h = await startHub();
    t = await h.signup();
  });
  after(() => h.close());

  test('wrong or missing nonce: 403 and the ask stays pending (E4)', async () => {
    const a = await t.ask(uniq());
    const wrong = await t.answer(a.body.id, { action: 'accept', option_id: 'allow', nonce: 'guess' }, { raw: true });
    assert.equal(wrong.status, 403);
    assert.equal(wrong.body.error.code, 'bad_nonce');
    const none = await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow' } });
    assert.equal(none.status, 403);
    assert.equal((await t.get(a.body.id)).body.status, 'pending');
  });

  test('expected_version: a stale view is told so and gets the latest state (C5)', async () => {
    const a = await t.ask(uniq());
    const v = (await t.view(a.body.id)).body;
    const r = await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow', nonce: v.nonce, expected_version: v.version + 7 } });
    assert.equal(r.status, 409);
    assert.equal(r.body.error.code, 'version_conflict');
    assert.equal(r.body.state.version, v.version);
    const ok = await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow', nonce: v.nonce, expected_version: v.version } });
    assert.equal(ok.status, 200);
  });

  test('two devices answering at once: exactly one wins, the other sees who (B3)', async () => {
    const a = await t.ask(uniq());
    const v = (await t.view(a.body.id)).body;
    const call = (action, extra) => h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action, nonce: v.nonce, ...extra } });
    const results = await Promise.all([
      call('accept', { option_id: 'allow', by: 'iphone' }),
      call('decline', { by: 'watch' }),
      call('accept', { option_id: 'allow', by: 'ipad' }),
      call('defer', { by: 'mac' }),
      call('decline', { by: 'watch2' }),
    ]);
    const statuses = results.map((r) => r.status).sort();
    assert.deepEqual(statuses, [200, 409, 409, 409, 409]);
    const losers = results.filter((r) => r.status === 409);
    for (const l of losers) {
      assert.equal(l.body.error.code, 'already_answered');
      assert.equal(l.body.state.status, 'answered');
    }
    const winner = results.find((r) => r.status === 200).body;
    assert.equal((await t.get(a.body.id)).body.answer.by, winner.answer.by);
  });

  test('replaying the same answer with its idempotency key is a 200, a different one is a 409', async () => {
    const a = await t.ask(uniq());
    const v = (await t.view(a.body.id)).body;
    const body = { action: 'accept', option_id: 'allow', nonce: v.nonce, idempotency_key: 'tap-1' };
    assert.equal((await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body })).status, 200);
    assert.equal((await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body })).status, 200);
    const other = await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { ...body, idempotency_key: 'tap-2' } });
    assert.equal(other.status, 409);
    assert.equal((await t.get(a.body.id)).body.version, 2); // the replay did not bump anything
  });

  test('an answer after expiry never takes effect; it is kept for the audit (B6)', async () => {
    const a = await t.ask(uniq({ ttl_sec: 30 }));
    const v = (await t.view(a.body.id)).body;
    h.advance(31_000); // no tick: the answer path notices by itself
    const late = await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow', nonce: v.nonce } });
    assert.equal(late.status, 409);
    assert.equal(late.body.error.code, 'already_expired');
    const g = (await t.get(a.body.id)).body;
    assert.equal(g.status, 'expired');
    assert.equal(g.answer, null);
    const dv = (await t.view(a.body.id)).body;
    assert.equal(dv.late_answers.length, 1);
    // and a second late tap after the tick is recorded too, still without effect
    await h.tick();
    const again = await h.api('POST', `/v1/asks/${a.body.id}/answer`, { device: t.device, body: { action: 'accept', option_id: 'allow', nonce: v.nonce } });
    assert.equal(again.status, 409);
    assert.equal((await t.view(a.body.id)).body.late_answers.length, 2);
  });

  test('terminal states never change again', async () => {
    const a = await t.ask(uniq());
    await t.cancel(a.body.id, { reason: 'answered_locally' });
    const r = await t.answer(a.body.id, { action: 'accept', option_id: 'allow' });
    assert.equal(r.status, 409);
    assert.equal(r.body.error.code, 'already_cancelled');
    const again = await t.cancel(a.body.id, { reason: 'session_ended' });
    assert.equal(again.status, 200);
    assert.equal(again.body.status_reason, 'answered_locally'); // first reason wins
  });

  test('a late cancel (PostToolUse after the phone already answered) is ignored (A19)', async () => {
    const a = await t.ask(uniq());
    await t.answer(a.body.id);
    const c = await t.cancel(a.body.id, { reason: 'answered_locally' });
    assert.equal(c.status, 200);
    assert.equal(c.body.status, 'answered');
  });

  test('cancel reasons are a closed set', async () => {
    const a = await t.ask(uniq());
    assert.equal((await t.cancel(a.body.id, { reason: 'because I felt like it' })).status, 400);
    assert.equal((await t.cancel(a.body.id, { reason: 'session_ended' })).body.status_reason, 'session_ended');
  });

  test('version and seq only ever go up; device sync returns changes in order, with paging (D13)', async () => {
    const s = await h.signup();
    const ids = [];
    for (let i = 0; i < 5; i++) ids.push((await s.ask(uniq())).body.id);
    await s.answer(ids[1]);
    await s.cancel(ids[2], { reason: 'agent' });
    const all = (await h.api('GET', '/v1/asks?after_seq=0&limit=3', { device: s.device })).body;
    assert.equal(all.asks.length, 3);
    assert.equal(all.has_more, true);
    const seqs = all.asks.map((a) => a.seq);
    assert.deepEqual(seqs, [...seqs].sort((x, y) => x - y));
    const rest = (await h.api('GET', `/v1/asks?after_seq=${all.next_seq}&limit=10`, { device: s.device })).body;
    assert.equal(rest.has_more, false);
    const merged = [...all.asks, ...rest.asks];
    assert.equal(new Set(merged.map((a) => a.id)).size, 5);
    assert.ok(merged.find((a) => a.id === ids[1]).status === 'answered');
    // nothing new after the cursor
    const quiet = (await h.api('GET', `/v1/asks?after_seq=${rest.next_seq}`, { device: s.device })).body;
    assert.equal(quiet.asks.length, 0);
    // a change after the cursor shows up exactly once
    await s.answer(ids[3]);
    const delta = (await h.api('GET', `/v1/asks?after_seq=${rest.next_seq}`, { device: s.device })).body;
    assert.deepEqual(delta.asks.map((a) => a.id), [ids[3]]);
    assert.ok(delta.user_seq >= delta.next_seq);
  });

  test('device list: pending only by default; nonce only on pending ones', async () => {
    const s = await h.signup();
    const a = await s.ask(uniq());
    const b = await s.ask(uniq());
    await s.answer(b.body.id);
    const list = (await h.api('GET', '/v1/asks', { device: s.device })).body.asks;
    assert.deepEqual(list.map((x) => x.id), [a.body.id]);
    assert.ok(list[0].nonce);
    const all = (await h.api('GET', '/v1/asks?status=all', { device: s.device })).body.asks;
    assert.equal(all.length, 2);
    assert.ok(!all.find((x) => x.id === b.body.id).nonce);
  });

  test('receipts: delivered/seen are recorded and seen implies delivered', async () => {
    const a = await t.ask(uniq());
    const r = await h.api('POST', `/v1/asks/${a.body.id}/receipts`, { device: t.device, body: { kind: 'seen' } });
    assert.equal(r.status, 200);
    assert.ok(r.body.seen_at && r.body.delivered_at);
    assert.equal((await h.api('POST', `/v1/asks/${a.body.id}/receipts`, { device: t.device, body: { kind: 'telepathy' } })).status, 400);
  });

  test('ack is recorded and idempotent', async () => {
    const a = await t.ask(uniq());
    await t.answer(a.body.id);
    assert.equal((await h.api('POST', `/v1/asks/${a.body.id}/ack`, { agent: t.agent })).status, 200);
    assert.equal((await h.api('POST', `/v1/asks/${a.body.id}/ack`, { agent: t.agent })).status, 200);
  });
});

describe('waiting, leases and expiry (A1, A9, A14)', () => {
  let h;
  let t;
  before(async () => {
    h = await startHub();
    t = await h.signup();
  });
  after(() => h.close());

  test('a long-poll returns the moment the human answers', async () => {
    const a = await t.ask(uniq());
    const t0 = Date.now();
    const poll = t.get(a.body.id, '?wait=20&waiter=w1');
    await sleep(80);
    await t.answer(a.body.id);
    const r = await poll;
    assert.equal(r.body.status, 'answered');
    assert.ok(Date.now() - t0 < 2000, 'should not have waited for the timeout');
  });

  test('a long-poll that times out returns pending (not an error)', async () => {
    const a = await t.ask(uniq());
    const r = await t.get(a.body.id, '?wait=1&waiter=w1');
    assert.equal(r.status, 200);
    assert.equal(r.body.status, 'pending');
  });

  test('only one waiter per ask: a different waiter gets 409, the same waiter takes over (A14)', async () => {
    const a = await t.ask(uniq());
    const first = t.get(a.body.id, '?wait=20&waiter=w1');
    await sleep(60);
    const other = await t.get(a.body.id, '?wait=20&waiter=w2');
    assert.equal(other.status, 409);
    assert.equal(other.body.error.code, 'waiter_conflict');
    const takeover = t.get(a.body.id, '?wait=20&waiter=w1');
    const old = await first; // superseded: returns immediately with the current (pending) state
    assert.equal(old.status, 200);
    await sleep(60);
    await t.answer(a.body.id);
    assert.equal((await takeover).body.status, 'answered');
  });

  test('plain polling must respect `interval`: too fast gets 429 slow_down with a longer interval', async () => {
    const a = await t.ask(uniq());
    assert.equal((await t.get(a.body.id)).status, 200);
    const fast = await t.get(a.body.id);
    assert.equal(fast.status, 429);
    assert.equal(fast.body.error.code, 'slow_down');
    assert.ok(Number(fast.headers.get('retry-after')) >= 10);
    h.advance(30_000);
    assert.equal((await t.get(a.body.id)).status, 200);
  });

  test('ttl expiry: the ask expires, the human sees it as expired, the agent sees ttl 0', async () => {
    const a = await t.ask(uniq({ ttl_sec: 60 }));
    h.advance(59_000);
    await h.tick();
    assert.equal((await t.view(a.body.id)).body.status, 'pending');
    h.advance(2_000);
    await h.tick();
    const g = (await t.get(a.body.id)).body;
    assert.equal(g.status, 'expired');
    assert.equal(g.ttl_remaining_sec, 0);
    assert.ok(!('interval' in g));
  });

  test('a waiting long-poll is woken by expiry', async () => {
    const a = await t.ask(uniq({ ttl_sec: 10 }));
    const poll = t.get(a.body.id, '?wait=30&waiter=w9');
    await sleep(60);
    h.advance(11_000);
    await h.tick();
    assert.equal((await poll).body.status, 'expired');
  });

  test('a vanished agent (no cancel, no polling) is cancelled as agent_gone once its lease runs out (A1)', async () => {
    const a = await t.ask(uniq());
    h.advance(h.cfg.leaseSec * 1000 - 1000);
    await h.tick();
    assert.equal((await t.view(a.body.id)).body.status, 'pending');
    h.advance(2_000);
    await h.tick();
    const v = (await t.view(a.body.id)).body;
    assert.equal(v.status, 'cancelled');
    assert.equal(v.status_reason, 'agent_gone');
  });

  test('every agent read renews the lease', async () => {
    const a = await t.ask(uniq());
    for (let i = 0; i < 4; i++) {
      h.advance(40_000);
      assert.equal((await t.get(a.body.id)).status, 200);
      h.advance(6_000); // respect the poll interval
      await h.tick();
    }
    assert.equal((await t.view(a.body.id)).body.status, 'pending');
  });

  test('a held connection counts as alive even when the lease clock has run out', async () => {
    const a = await t.ask(uniq());
    const poll = t.get(a.body.id, '?wait=3&waiter=w1');
    await sleep(60);
    h.advance(h.cfg.leaseSec * 1000 + 5_000);
    await h.tick();
    assert.equal((await t.view(a.body.id)).body.status, 'pending');
    await poll;
  });

  test('async asks have no lease: they live until their TTL', async () => {
    const a = await t.ask(uniq({ mode: 'async' }));
    h.advance(h.cfg.leaseSec * 1000 * 3);
    await h.tick();
    assert.equal((await t.view(a.body.id)).body.status, 'pending');
  });

  test('an agent can find its own pending asks again by thread after a restart (A11)', async () => {
    const th = `sess-${++n}`;
    const a = await t.ask(uniq({ thread: th }));
    await t.ask(uniq({ thread: 'other-thread' }));
    const r = await h.api('GET', `/v1/asks?thread=${th}`, { agent: t.agent });
    assert.deepEqual(r.body.asks.map((x) => x.id), [a.body.id]);
  });
});

describe('quotas and fairness (A6, F11)', () => {
  test('pending cap per key, released by cancelling', async () => {
    const h = await startHub({ env: { HUB_MAX_PENDING_PER_KEY: '3', HUB_RATE_PER_MIN: '1000' } });
    const t = await h.signup();
    const ids = [];
    for (let i = 0; i < 3; i++) ids.push((await t.ask(uniq())).body.id);
    const over = await t.ask(uniq());
    assert.equal(over.status, 429);
    assert.equal(over.body.error.code, 'too_many_pending');
    await t.cancel(ids[0]);
    assert.equal((await t.ask(uniq())).status, 201);
    await h.close();
  });

  test('pending cap per user across keys', async () => {
    const h = await startHub({ env: { HUB_MAX_PENDING_PER_USER: '4', HUB_RATE_PER_MIN: '1000' } });
    const t = await h.signup();
    const k = await h.api('POST', '/v1/keys', { device: t.device, body: { name: 'second' } });
    const second = { hubId: t.hubId, key: k.body.secret };
    await t.ask(uniq());
    await t.ask(uniq());
    await t.ask(uniq(), second);
    await t.ask(uniq(), second);
    assert.equal((await t.ask(uniq())).status, 429);
    assert.equal((await t.ask(uniq(), second)).status, 429);
    await h.close();
  });

  test('daily quota per key', async () => {
    const h = await startHub({ env: { HUB_DAILY_QUOTA: '3', HUB_RATE_PER_MIN: '1000' } });
    const t = await h.signup();
    for (let i = 0; i < 3; i++) await t.cancel((await t.ask(uniq())).body.id);
    const r = await t.ask(uniq());
    assert.equal(r.status, 429);
    assert.equal(r.body.error.code, 'daily_quota_exceeded');
    h.advance(86_400_001);
    assert.equal((await t.ask(uniq())).status, 201);
    await h.close();
  });

  test('one tenant hitting its limits does not affect another', async () => {
    const h = await startHub({ env: { HUB_MAX_PENDING_PER_KEY: '2', HUB_RATE_PER_MIN: '1000' } });
    const noisy = await h.signup();
    const calm = await h.signup();
    await noisy.ask(uniq());
    await noisy.ask(uniq());
    assert.equal((await noisy.ask(uniq())).status, 429);
    assert.equal((await calm.ask(uniq())).status, 201);
    await h.close();
  });

  test('open long-polls are capped per account', async () => {
    const h = await startHub({ env: { HUB_MAX_WAITERS: '2' } });
    const t = await h.signup();
    const ids = [];
    for (let i = 0; i < 3; i++) ids.push((await t.ask(uniq())).body.id);
    const a = t.get(ids[0], '?wait=2&waiter=a');
    const b = t.get(ids[1], '?wait=2&waiter=b');
    await sleep(60);
    const c = await t.get(ids[2], '?wait=2&waiter=c');
    assert.equal(c.status, 429);
    await Promise.all([a, b]);
    await h.close();
  });
});

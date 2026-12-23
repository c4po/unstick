import assert from 'node:assert/strict';
import http from 'node:http';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, describe, test } from 'node:test';
import { classify } from '../src/classify.mjs';
import { clean, redact, safeText } from '../src/sanitize.mjs';
import { patternMatch, validateAnswer } from '../src/validate.mjs';
import { closeAll, startHub } from './helpers.mjs';

// Regression tests for the findings of the independent M1 review. Each one reproduced before the fix.

after(closeAll);

const dirs = [];
const tmpDb = () => {
  const d = mkdtempSync(join(tmpdir(), 'unstick-test-'));
  dirs.push(d);
  return join(d, 'hub.db');
};
after(() => dirs.forEach((d) => rmSync(d, { recursive: true, force: true })));

const fill = (unit, n) => unit.repeat(Math.ceil(n / unit.length)).slice(0, n);
const timed = (fn) => {
  const t0 = process.hrtime.bigint();
  const out = fn();
  return { out, ms: Number(process.hrtime.bigint() - t0) / 1e6 };
};

// The hub has ONE event loop shared by every tenant, so text handling must be linear in the size of the input.
// Before the fix these took 0.2–3 s each (cubic/quadratic regexes); now they take a few ms. The 250 ms ceiling is
// ~25x the measured worst case, so it stays green on slow CI and still catches any return of super-linear behaviour.
describe('text handling is linear (one tenant must not be able to freeze the hub)', () => {
  const hostile = {
    'password. repeated': fill('password.', 60_000),
    'a. repeated': fill('a.', 60_000),
    'aws repeated': fill('aws ', 60_000),
    'curl repeated': fill('curl ', 60_000),
    'git push repeated': fill('git push ', 60_000),
    'gcloud repeated': fill('gcloud ', 60_000),
    'rm -rrrr…': `rm -${'r'.repeat(60_000)}`,
    'git clean -…': fill('git clean -', 60_000),
    '://a: repeated': fill('://a:', 60_000),
    'BEGIN repeated': fill('-----BEGIN A ', 60_000),
    'mysql repeated': fill('mysql -a ', 60_000),
    'secret: + spaces': `secret:${' '.repeat(60_000)}`,
    'token=" repeated': fill('token="a', 60_000),
    '-u repeated': fill(' -u a', 60_000),
  };
  for (const [name, text] of Object.entries(hostile)) {
    test(`redact + classify + safeText: ${name}`, () => {
      const r = timed(() => {
        redact(text);
        classify({ kind: 'bash', command: text });
        return safeText(text, 8000);
      });
      assert.ok(r.ms < 250, `${name}: ${r.ms.toFixed(1)} ms`);
    });
  }

  test('through the real HTTP API: a hostile 7 KB command does not stall other tenants', async () => {
    const h = await startHub();
    const attacker = await h.signup();
    const victim = await h.signup();
    // event-loop probe: how long did the loop stay blocked while the attacker's request was processed?
    let worstGap = 0;
    let last = Date.now();
    const probe = setInterval(() => {
      const t = Date.now();
      worstGap = Math.max(worstGap, t - last);
      last = t;
    }, 5);
    const r = await attacker.ask({ title: 'x', action: { kind: 'bash', command: 'password.'.repeat(800) } });
    await victim.ask({ title: 'ok', action: { kind: 'bash', command: 'echo ok' } });
    clearInterval(probe);
    assert.equal(r.status, 201);
    assert.ok(worstGap < 250, `event loop was blocked for ${worstGap} ms`);
    await h.close();
  });

  test('the input is capped before redaction, and the cut is reported', () => {
    const r = safeText('x'.repeat(1_000_000), 100);
    assert.ok(r.text.length <= 101 + 1);
    assert.ok(r.truncated > 900_000);
    assert.ok(r.flags.includes('truncated'));
  });
});

describe('sanitiser gaps from the review', () => {
  test('a secret split by an invisible character is still redacted (strip happens BEFORE redact)', () => {
    const zw = '\u200B';
    assert.equal(safeText(`ghp_${'A'.repeat(12)}${zw}${'A'.repeat(30)}`, 200).text, 'gh_[redacted]');
    assert.equal(safeText(`PASS${zw}WORD=hunter22`, 200).text, 'PASSWORD=[redacted]');
    assert.match(safeText(`-----BEG${zw}IN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----`, 200).text, /redacted private key/);
  });

  test('more invisible characters are stripped (and flagged); emoji keep their presentation selector', () => {
    const bad = ['\u00AD', '\u034F', '\u115F', '\u3164', '\uFFA0', '\u2800', '\uFE01', '\u{E0041}', '\u{E0100}'];
    for (const ch of bad) {
      const c = clean(`a${ch}b`, 50);
      assert.equal(c.text, 'ab', `U+${ch.codePointAt(0).toString(16)}`);
      assert.equal(c.hidden, ch.length);
    }
    assert.equal(safeText('ok\u{E0041}\u{E0042}', 50).flags.includes('hidden_characters_removed'), true);
    assert.equal(clean('❤\uFE0F ok', 50).text, '❤\uFE0F ok');
  });

  test('command-line credentials and more token shapes are redacted', () => {
    const cases = [
      ['curl -u admin:hunter2 https://x', 'hunter2'],
      ['curl --user admin:hunter2 https://x', 'hunter2'],
      ['mysql -uroot -phunter2 db', 'hunter2'],
      ['mysqldump -h x -phunter2 db', 'hunter2'],
      ['sshpass -p hunter2 ssh x', 'hunter2'],
      [`stripe ${'sk_live_'}${'a'.repeat(24)}`, 'a'.repeat(24)],
      [`npm_${'a'.repeat(36)}`, 'a'.repeat(36)],
      [`glpat-${'a'.repeat(20)}`, 'a'.repeat(20)],
      ['postgres://bob:pw123@db/x', 'pw123'],
      ['AWS_SECRET_ACCESS_KEY=abcd1234efgh', 'abcd1234efgh'],
      ['X-Api-Key: abcdefgh123', 'abcdefgh123'],
      ['{"api_key": "abcdefgh"}', 'abcdefgh'],
    ];
    for (const [input, secret] of cases) assert.ok(!safeText(input, 500).text.includes(secret), `leaked from: ${input}`);
    // ...without eating ordinary text
    assert.equal(safeText('curl -s https://example.com/a?b=c', 100).text, 'curl -s https://example.com/a?b=c');
    assert.equal(safeText('mysql -u root -p', 100).text, 'mysql -u root -p');
  });

  test('classifier still sees dangerous commands (bounded patterns did not weaken it)', () => {
    for (const c of ['rm -rf /tmp/x', 'rm -fr build', 'rm --recursive x', 'git push origin main --force', 'git clean -fdx', 'gcloud compute instances delete a', 'aws ec2 terminate-instances --x']) {
      assert.equal(classify({ kind: 'bash', command: c }), 'high', c);
    }
    assert.equal(classify({ kind: 'bash', command: 'curl -X POST https://x' }), 'medium');
    assert.equal(classify({ kind: 'bash', command: 'ls -la' }), 'low');
  });
});

describe('caller-supplied regular expressions (text asks)', () => {
  const cfg = { defaultTtlSec: 300, maxTtlSec: 86_400, graceSec: 30 };

  test('patternMatch cuts off catastrophic backtracking instead of blocking', () => {
    const r = timed(() => patternMatch('^(a|aa)+$', `${'a'.repeat(60)}!`, 50));
    assert.equal(r.out, null);
    assert.ok(r.ms < 500, `${r.ms} ms`);
    assert.equal(patternMatch('^[A-Z]+-\\d+$', 'ENG-1234'), true);
    assert.equal(patternMatch('^[A-Z]+-\\d+$', 'nope'), false);
    assert.equal(patternMatch('(', 'x'), false, 'an invalid pattern is simply no match');
  });

  test('patterns the textual guard cannot see are refused at creation: (a|aa)+, (\\d|\\d\\d)+, (a+)+', async () => {
    const h = await startHub();
    const t = await h.signup();
    for (const pattern of ['^(a|aa)+$', '^(\\d|\\d\\d)+$', '^(a+)+$', '^(a|a)*$']) {
      const r = await t.ask({ type: 'text', action: undefined, text: { pattern, max_len: 100 } });
      assert.equal(r.status, 400, pattern);
      assert.match(r.body.error.message, /pattern/);
    }
    const ok = await t.ask({ type: 'text', action: undefined, text: { pattern: '^[A-Z]+-\\d+$', max_len: 100 } });
    assert.equal(ok.status, 201);
    await h.close();
  });

  test('even if a bad pattern got stored, answering it is bounded and counts as "no match"', () => {
    const ask = { type: 'text', spec: { text: { max_len: 100, min_len: 0, pattern: '^(a|aa)+$' } }, options: [] };
    const r = timed(() => {
      try {
        validateAnswer(ask, { action: 'accept', text: `${'a'.repeat(60)}!` });
        return 'accepted';
      } catch (e) {
        return e.status;
      }
    });
    assert.equal(r.out, 400);
    assert.ok(r.ms < 500, `${r.ms} ms`);
  });

  test('a good pattern still accepts and rejects normally, end to end', async () => {
    const h = await startHub();
    const t = await h.signup();
    const ask = (await t.ask({ type: 'text', action: undefined, text: { pattern: '^[A-Z]+-\\d+$', max_len: 30 } })).body;
    assert.equal((await t.answer(ask.id, { action: 'accept', text: 'nope' })).status, 400);
    assert.equal((await t.answer(ask.id, { action: 'accept', text: 'ENG-1234' })).status, 200);
    await h.close();
  });
});

describe('restart must not make live agents look dead (D1)', () => {
  test('an ask whose lease ran out DURING downtime survives the boot sweep and is cancelled one lease later if nobody returns', async () => {
    const dbPath = tmpDb();
    const clock = { t: 1_800_000_000_000 };
    const h1 = await startHub({ dbPath, clock });
    const t = await h1.signup();
    const a = (await t.ask({ title: 'waiting', action: { kind: 'bash', command: 'echo w' }, ttl_sec: 600 })).body;
    await h1.close();

    clock.t += 90_000; // down for 90 s: longer than the 60 s lease, shorter than the 600 s ttl
    const h2 = await startHub({ dbPath, clock });
    const row = () => h2.db.prepare('SELECT status, status_reason FROM asks WHERE id = ?').get(a.id);
    assert.equal(row().status, 'pending', 'the agent gets a full lease to reconnect');
    // the agent reconnects and holds the ask: it must stay alive well past one lease
    const poll = h2.api('GET', `/v1/asks/${a.id}?wait=1&waiter=w1`, { agent: t.agent });
    await poll;
    clock.t += 30_000;
    await h2.tick();
    assert.equal(row().status, 'pending');
    // …but if nobody ever comes back, the lease still does its job
    clock.t += 61_000;
    await h2.tick();
    assert.deepEqual([row().status, row().status_reason], ['cancelled', 'agent_gone']);
    await h2.close();
  });
});

describe('network edge', () => {
  test('valid credentials are never refused because of failed attempts from the same address', async () => {
    const h = await startHub({ env: { HUB_AUTH_FAIL_PER_MIN: '3' } });
    const t = await h.signup();
    const other = await h.signup();
    for (let i = 0; i < 6; i++) await h.api('GET', '/v1/me', { agent: { hubId: other.hubId, key: `ahk_bad${i}` } });
    assert.equal((await h.api('GET', '/v1/me', { agent: { hubId: other.hubId, key: 'ahk_bad-again' } })).status, 429, 'guessing is throttled');
    assert.equal((await h.api('GET', '/v1/me', { agent: t.agent })).status, 200, 'a real key from the same address is not');
    assert.equal((await h.api('GET', '/v1/me', { device: t.device })).status, 200);
    await h.close();
  });

  test('behind a trusted proxy each client gets its own budget; spoofed X-Forwarded-For entries are ignored', async () => {
    const h = await startHub({ env: { HUB_TRUST_PROXY: '1', HUB_AUTH_FAIL_PER_MIN: '3' } });
    const t = await h.signup();
    const bad = (headers) => h.api('GET', '/v1/me', { agent: { hubId: t.hubId, key: 'ahk_bad' }, headers });
    for (let i = 0; i < 5; i++) await bad({ 'fly-client-ip': '203.0.113.7' });
    assert.equal((await bad({ 'fly-client-ip': '203.0.113.7' })).status, 429, 'that client is throttled');
    assert.equal((await bad({ 'fly-client-ip': '203.0.113.8' })).status, 401, 'another client is not');
    // generic proxy: the client prepends whatever it likes, our proxy appends the real address last
    for (let i = 0; i < 5; i++) await bad({ 'x-forwarded-for': `10.0.0.${i}, 198.51.100.9` });
    assert.equal((await bad({ 'x-forwarded-for': '10.9.9.9, 198.51.100.9' })).status, 429, 'rotating the spoofed first entry does not help');
    await h.close();
  });

  test('a malformed request target is a 400, not a 500 with an error log', async () => {
    const h = await startHub();
    const status = await new Promise((resolve, reject) => {
      const req = http.request({ host: '127.0.0.1', port: new URL(h.base).port, method: 'GET', path: '//[' }, (res) => {
        res.resume();
        resolve(res.statusCode);
      });
      req.on('error', reject);
      req.end();
    });
    assert.equal(status, 400);
    assert.equal(h.logs.filter((l) => l.msg === 'unhandled error').length, 0);
    await h.close();
  });

  test('slow request bodies are bounded; long-polls are not affected', async () => {
    const h = await startHub();
    assert.equal(h.hub.server.requestTimeout, 30_000);
    const t = await h.signup();
    const a = (await t.ask({ title: 'lp', action: { kind: 'bash', command: 'echo lp' } })).body;
    const t0 = Date.now();
    const r = await t.get(a.id, '?wait=1&waiter=w');
    assert.equal(r.status, 200);
    assert.ok(Date.now() - t0 >= 900, 'the long-poll was held');
    await h.close();
  });
});

describe('ntfy topic is a password', () => {
  const put = (h, t, body) => h.api('PUT', '/v1/channels/ntfy', { device: t.device, body });

  test('short topics are refused, long ones accepted, and a topic can belong to one account only', async () => {
    const h = await startHub({ env: { NTFY_URL: 'https://ntfy.example', HUB_PUBLIC_URL: 'https://hub.example' }, fetch: async () => ({ ok: true, status: 200 }) });
    const a = await h.signup({ reachable: false });
    const b = await h.signup({ reachable: false });
    assert.equal((await put(h, a, { topic: 'mytopic1' })).status, 400);
    assert.equal((await put(h, a, { topic: 'x'.repeat(23) })).status, 400);
    assert.equal((await put(h, a, { topic: 'a-long-enough-topic-name-123' })).status, 200);
    const clash = await put(h, b, { topic: 'a-long-enough-topic-name-123' });
    assert.equal(clash.status, 409);
    assert.equal(clash.body.error.code, 'topic_in_use');
    assert.equal((await put(h, a, { topic: 'a-long-enough-topic-name-123' })).status, 200, 'setting your own topic again is fine');
    await h.close();
  });

  test('`generate` returns a 128-bit random topic that then works', async () => {
    const posts = [];
    const h = await startHub({
      env: { NTFY_URL: 'https://ntfy.example', HUB_PUBLIC_URL: 'https://hub.example' },
      fetch: async (url, init) => {
        posts.push(JSON.parse(init.body));
        return { ok: true, status: 200 };
      },
    });
    const a = await h.signup({ reachable: false });
    const b = await h.signup({ reachable: false });
    const ta = (await put(h, a, { generate: true })).body.topic;
    const tb = (await put(h, b, { generate: true })).body.topic;
    assert.match(ta, /^unstick-[0-9A-Z]{26}$/); // Crockford base32 = 128 random bits
    assert.notEqual(ta, tb);
    await a.ask({ title: 'hello', action: { kind: 'bash', command: 'echo hello' } });
    assert.equal(posts.at(-1).topic, ta);
    await h.close();
  });
});

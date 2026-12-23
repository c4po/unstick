import assert from 'node:assert/strict';
import { after, before, describe, test } from 'node:test';
import { closeAll, startHub } from './helpers.mjs';

// The one-time decision link opens a confirmation page. Opening it must never decide anything (link previews, mail
// scanners and prefetchers GET URLs); only the button — a POST to the same URL — answers.

after(closeAll);

const HTML = { accept: 'text/html' };

describe('decision link: confirmation page', () => {
  let h;
  before(async () => {
    h = await startHub();
  });

  const nonceOf = (id) => h.db.prepare('SELECT nonce FROM asks WHERE id = ?').get(id).nonce;
  const linkFor = (id, opt = 'allow') => `/d/${id}/${opt}?s=${h.hub.sign(id, opt, nonceOf(id))}`;
  const page = (path, headers = {}) => h.api('GET', path, { raw: true, headers });
  const state = (id) => h.db.prepare('SELECT status, version FROM asks WHERE id = ?').get(id);

  test('GET renders the ask, HTML-escaped, with one POST button — and decides nothing', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask({
      title: '<b>deploy</b> & "ship"',
      action: { kind: 'bash', command: 'echo "<script>alert(1)</script>"', cwd: '/srv/app' },
    });
    const before = state(r.body.id);
    const auditBefore = h.db.prepare('SELECT COUNT(*) AS n FROM audit').get().n;
    const res = await page(linkFor(r.body.id));
    assert.equal(res.status, 200);
    assert.match(res.headers.get('content-type'), /^text\/html/);
    assert.doesNotMatch(res.body, /<script>alert/);
    assert.doesNotMatch(res.body, /<b>deploy<\/b>/);
    assert.match(res.body, /&lt;b&gt;deploy&lt;\/b&gt; &amp; &quot;ship&quot;/);
    assert.match(res.body, /&lt;script&gt;alert\(1\)&lt;\/script&gt;/);
    assert.match(res.body, /cwd: \/srv\/app/);
    assert.equal((res.body.match(/<form /g) ?? []).length, 1);
    assert.match(res.body, new RegExp(`<form method="post" action="/d/${r.body.id}/allow\\?s=`));
    assert.match(res.body, /批准/);
    assert.match(res.body, new RegExp(`#?${r.body.binding_code}|${r.body.binding_code}`));
    assert.deepEqual(state(r.body.id), before, 'GET must not change the ask');
    assert.equal(h.db.prepare('SELECT COUNT(*) AS n FROM audit').get().n, auditBefore, 'nor write audit rows');
    assert.equal((await t.view(r.body.id)).body.status, 'pending');
  });

  test('the page is locked down: no scripts, no framing, no referrer, no caching', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask();
    const res = await page(linkFor(r.body.id));
    const csp = res.headers.get('content-security-policy');
    assert.match(csp, /default-src 'none'/);
    assert.doesNotMatch(csp, /script-src/);
    assert.match(csp, /form-action 'self'/);
    assert.match(csp, /frame-ancestors 'none'/);
    assert.match(csp, /base-uri 'none'/);
    assert.equal(res.headers.get('x-frame-options'), 'DENY');
    assert.equal(res.headers.get('referrer-policy'), 'no-referrer');
    assert.equal(res.headers.get('x-content-type-options'), 'nosniff');
    assert.equal(res.headers.get('cache-control'), 'no-store');
    assert.doesNotMatch(res.body, /<script|https?:\/\//i, 'no scripts and nothing loaded from elsewhere');
  });

  test('the deny link shows a deny button, and pressing it declines', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask();
    const link = linkFor(r.body.id, 'deny');
    const res = await page(link);
    assert.match(res.body, /class="deny"/);
    assert.match(res.body, /拒绝/);
    const post = await h.api('POST', link, { raw: true, headers: HTML });
    assert.equal(post.status, 200);
    assert.match(post.headers.get('content-type'), /^text\/html/);
    assert.match(post.body, /已拒绝/);
    const a = (await t.get(r.body.id)).body;
    assert.equal(a.status, 'answered');
    assert.equal(a.answer.action, 'decline');
    assert.equal(a.answer.human, true);
  });

  test('POST with Accept: text/html returns a page; replays and stale links get an HTML 409, JSON clients still get JSON', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask();
    const link = linkFor(r.body.id);
    const ok = await h.api('POST', link, { raw: true, headers: HTML });
    assert.equal(ok.status, 200);
    assert.match(ok.body, /已批准/);
    assert.equal((await t.get(r.body.id)).body.answer.action, 'accept');

    const replay = await h.api('POST', link, { raw: true, headers: HTML });
    assert.equal(replay.status, 409);
    assert.match(replay.headers.get('content-type'), /^text\/html/);
    assert.match(replay.body, /已经处理过/);
    assert.doesNotMatch(replay.body, /<form /);

    const json = await h.api('POST', link);
    assert.equal(json.status, 409);
    assert.equal(json.body.error.code, 'already_answered');
    assert.equal(json.headers.get('content-type'), 'application/json; charset=utf-8');
  });

  test('an answered ask shows "already handled", never a button', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask();
    const link = linkFor(r.body.id);
    await t.answer(r.body.id);
    const res = await page(link);
    assert.equal(res.status, 200);
    assert.match(res.body, /已经处理过/);
    assert.doesNotMatch(res.body, /<form /);
  });

  test('an expired (not yet swept) ask shows "expired", never a button, and a POST is refused', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask({ ttl_sec: 60 });
    const link = linkFor(r.body.id);
    h.advance(61_000);
    const res = await page(link);
    assert.equal(res.status, 200);
    assert.match(res.body, /过期/);
    assert.doesNotMatch(res.body, /<form /);
    const post = await h.api('POST', link, { raw: true, headers: HTML });
    assert.equal(post.status, 409);
    assert.match(post.body, /过期/);
    assert.notEqual((await t.get(r.body.id)).body.answer?.action, 'accept');
  });

  test('a tampered signature or unknown option is a 403 page with no button, and nothing changes', async () => {
    const t = await h.signup({ reachable: false });
    const r = await t.ask();
    const before = state(r.body.id);
    const good = linkFor(r.body.id);
    for (const bad of [good.replace(/s=.{3}/, 's=AAA'), good.split('?')[0], `/d/${r.body.id}/nothing?s=abc`, `${good}x`]) {
      const res = await page(bad);
      assert.equal(res.status, 403, bad);
      assert.match(res.headers.get('content-type'), /^text\/html/);
      assert.match(res.body, /链接无效/);
      assert.doesNotMatch(res.body, /<form /);
      const post = await h.api('POST', bad, { raw: true, headers: HTML });
      assert.equal(post.status, 403, bad);
      assert.match(post.body, /链接无效/);
    }
    assert.deepEqual(state(r.body.id), before);
  });

  test('a link signed for one tenant\'s ask does not open another tenant\'s', async () => {
    const a = await h.signup({ reachable: false });
    const b = await h.signup({ reachable: false });
    const ra = await a.ask({ title: 'tenant A' });
    const rb = await b.ask({ title: 'tenant B' });
    const forged = `/d/${rb.body.id}/allow?s=${h.hub.sign(ra.body.id, 'allow', nonceOf(ra.body.id))}`;
    const res = await page(forged);
    assert.equal(res.status, 403);
    assert.doesNotMatch(res.body, /tenant B/);
    assert.equal(state(rb.body.id).status, 'pending');
  });

  test('high-risk and non-approval asks show "answer in the app" and never a button', async () => {
    const t = await h.signup({ reachable: false });
    const risky = await t.ask({ title: 'prod', action: { kind: 'bash', command: 'terraform apply' } });
    const res = await page(linkFor(risky.body.id));
    assert.equal(res.status, 200);
    assert.match(res.body, /只能在 App 里处理/);
    assert.doesNotMatch(res.body, /<form /);
    const post = await h.api('POST', linkFor(risky.body.id), { raw: true, headers: HTML });
    assert.equal(post.status, 403);
    assert.match(post.body, /只能在 App 里处理/);
    assert.equal(state(risky.body.id).status, 'pending');

    const choice = await t.ask({ type: 'choice', action: undefined, title: 'pick', options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] });
    const c = await page(`/d/${choice.body.id}/a?s=${h.hub.sign(choice.body.id, 'a', nonceOf(choice.body.id))}`);
    assert.match(c.body, /只能在 App 里处理/);
    assert.doesNotMatch(c.body, /<form /);
  });

  test('HTML is not offered on API routes: errors there stay JSON even when the client accepts HTML', async () => {
    const res = await h.api('GET', '/v1/asks/ask_00000000000000000000000000', { headers: HTML, raw: true });
    assert.equal(res.status, 401);
    assert.equal(res.headers.get('content-type'), 'application/json; charset=utf-8');
  });
});

describe('decision link: English', () => {
  test('HUB_LANG=en renders the page in English', async () => {
    const h = await startHub({ env: { HUB_LANG: 'en' } });
    const t = await h.signup({ reachable: false });
    const r = await t.ask();
    const nonce = h.db.prepare('SELECT nonce FROM asks WHERE id = ?').get(r.body.id).nonce;
    const link = `/d/${r.body.id}/allow?s=${h.hub.sign(r.body.id, 'allow', nonce)}`;
    const res = await h.api('GET', link, { raw: true });
    assert.match(res.body, /<html lang="en">/);
    assert.match(res.body, />Approve</);
    assert.match(res.body, /Nothing happens until you press the button/);
    const post = await h.api('POST', link, { raw: true, headers: HTML });
    assert.match(post.body, /Approved/);
    const again = await h.api('GET', link, { raw: true });
    assert.match(again.body, /already been handled/);
    await h.close();
  });
});

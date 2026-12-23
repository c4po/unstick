import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { redact, safeText } from '../src/sanitize.mjs';
import { base32, formatHubId, newAskId, newBindingCode, newHubId, normalizeHubId, payloadHash } from '../src/util.mjs';

describe('redaction (E2)', () => {
  const cases = [
    ['AWS key', 'aws s3 ls --access AKIAABCDEFGHIJKLMNOP', 'AKIAABCDEFGHIJKLMNOP'],
    ['GitHub token', 'git clone https://x:ghp_abcdefghijklmnopqrstuvwxyz0123456789@github.com/o/r', 'ghp_abcdefghijklmnopqrstuvwxyz0123456789'],
    ['OpenAI-style key', 'export KEY=sk-abcdefghijklmnopqrstuvwxyz', 'sk-abcdefghijklmnopqrstuvwxyz'],
    ['Slack token', 'curl -H "x: xoxb-1234567890-abcdefghij"', 'xoxb-1234567890-abcdefghij'],
    ['bearer header', 'curl -H "Authorization: Bearer abcdefghijklmnop1234567890"', 'abcdefghijklmnop1234567890'],
    ['password flag', 'mysql --password hunter2hunter2 -e "select 1"', 'hunter2hunter2'],
    ['PASSWORD=', 'DB_PASSWORD=correcthorsebattery npm start', 'correcthorsebattery'],
    ['api_key json', '{"api_key": "supersecretvalue123"}', 'supersecretvalue123'],
    ['url credentials', 'psql postgres://admin:s3cr3tpass@db.internal/app', 's3cr3tpass'],
    ['JWT', 'token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop', 'eyJhbGciOiJIUzI1NiJ9'],
    ['our own keys', 'APPROVAL_HUB_KEY=ahk_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG', 'ahk_abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG'],
    ['private key block', '-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg\n-----END PRIVATE KEY-----', 'MIIEvQIBADANBg'],
  ];
  for (const [name, input, secret] of cases) {
    test(`redacts ${name}`, () => {
      const out = redact(input);
      assert.ok(!out.includes(secret), `still contains the secret: ${out}`);
      assert.match(out, /redacted/);
    });
  }

  test('leaves ordinary commands alone', () => {
    for (const c of ['npm test', 'git status --short', 'ls -la /tmp', 'echo "token count: 5"', 'grep -r password docs/']) {
      assert.equal(redact(c), c);
    }
  });
});

describe('text cleaning (A5)', () => {
  test('strips bidi overrides, zero-width and control characters and says so', () => {
    const evil = 'rm\u202E -rf /\u200B tmp\u0007\uFEFF';
    const r = safeText(evil, 200);
    assert.ok(!/[\u202E\u200B\u0007\uFEFF]/.test(r.text));
    assert.ok(r.flags.includes('hidden_characters_removed'));
  });

  test('truncates by code points and reports how much was cut', () => {
    const r = safeText('😀'.repeat(50), 10);
    assert.equal(Array.from(r.text).length, 11); // 10 + ellipsis
    assert.equal(r.truncated, 40);
    assert.ok(r.flags.includes('truncated'));
  });

  test('flags Latin text mixed with look-alike scripts', () => {
    assert.ok(safeText('git рush origin main', 100).flags.includes('mixed_script')); // Cyrillic р
    assert.ok(!safeText('git push origin main', 100).flags.includes('mixed_script'));
    assert.ok(!safeText('部署到生产环境', 100).flags.includes('mixed_script'));
  });

  test('keeps newlines and tabs, normalises CRLF', () => {
    assert.equal(safeText('a\r\nb\tc', 100).text, 'a\nb\tc');
  });

  test('redaction runs before display, hash runs on the original', () => {
    const a = { kind: 'bash', command: 'deploy --token ghp_abcdefghijklmnopqrstuvwxyz0123456789' };
    const b = { kind: 'bash', command: 'deploy --token [redacted]' };
    assert.notEqual(payloadHash(a), payloadHash(b));
  });
});

describe('identifiers (3.7)', () => {
  test('ask ids carry 128 bits and never look like timestamps', () => {
    const ids = new Set(Array.from({ length: 2000 }, newAskId));
    assert.equal(ids.size, 2000);
    for (const id of ids) assert.match(id, /^ask_[0-9A-HJKMNP-TV-Z]{26}$/);
    assert.equal(base32(Buffer.alloc(16, 0xff)).length, 26);
  });

  test('hub ids have a check character and survive human typing', () => {
    for (let i = 0; i < 200; i++) {
      const id = newHubId();
      assert.equal(id.length, 11);
      const shown = formatHubId(id);
      assert.match(shown, /^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{3}$/);
      assert.equal(normalizeHubId(shown), id);
      assert.equal(normalizeHubId(shown.toLowerCase().replace(/-/g, ' ')), id);
    }
  });

  test('a mistyped hub id is rejected locally by the check character', () => {
    const id = newHubId();
    const flip = id[0] === 'A' ? 'B' : 'A';
    assert.equal(normalizeHubId(flip + id.slice(1)), null);
    assert.equal(normalizeHubId('short'), null);
    assert.equal(normalizeHubId(undefined), null);
  });

  test('binding codes avoid confusable characters and stay unique among pending asks', () => {
    const taken = new Set();
    for (let i = 0; i < 300; i++) {
      const c = newBindingCode(taken);
      assert.ok(!taken.has(c));
      assert.match(c, /^[2-9A-HJKMNP-Z]{2,3}$/);
      taken.add(c);
    }
  });
});

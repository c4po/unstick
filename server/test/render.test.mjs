import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { renderAlert } from '../src/render.mjs';

// The notification is read out by Siri on AirPods, so what matters is the order and the length of what it says.
const approval = (extra = {}) => ({
  type: 'approval', risk: 'low', title: 'Bash: npm test', binding_code: 'KB', origin: { key_name: 'default' },
  action: { kind: 'bash', command: 'npm test', cwd: '/home/dev/workspaces/project/ios' }, ...extra,
});
const spoken = (a) => [a.title, a.subtitle, a.body].join('\n');
const EMOJI = /\p{Extended_Pictographic}/u;

describe('notification text: heard first, seen second', () => {
  test('the question comes first; who, how risky and the code come second', () => {
    const a = renderAlert(approval());
    assert.equal(a.title, 'Bash: npm test');
    assert.equal(a.subtitle, 'default · 低风险  #KB');
  });

  test('nothing is read twice: the command is dropped when the title already says it, kept when it does not', () => {
    assert.equal(renderAlert(approval()).body, '在 ios 目录');
    const other = renderAlert(approval({ title: 'Run the tests', action: { kind: 'bash', command: 'npm test --coverage' } }));
    assert.equal(other.body, 'npm test --coverage');
    const clipped = renderAlert(approval({ title: `Bash: ${'a'.repeat(80)}`, action: { kind: 'bash', command: 'a'.repeat(80) } }));
    assert.equal(clipped.body, 'a'.repeat(80), 'a clipped title must not hide the end of the command');
  });

  test('no emoji anywhere (Siri says their names) and no full path (only the last folder)', () => {
    for (const risk of ['low', 'medium', 'high']) {
      for (const lang of ['zh', 'en']) {
        const a = renderAlert(approval({ risk }), lang);
        assert.ok(!EMOJI.test(spoken(a)), `${risk}/${lang}: ${spoken(a)}`);
        assert.ok(!spoken(a).includes('/home'), spoken(a));
      }
    }
    assert.equal(renderAlert(approval({ action: { kind: 'bash', command: 'ls', cwd: '/srv/app/' } })).body, 'ls\n在 app 目录');
    assert.equal(renderAlert(approval({ action: { kind: 'bash', command: 'ls', cwd: '/' } })).body, 'ls', 'the root has no folder name');
    assert.equal(renderAlert(approval({ action: { kind: 'bash', command: 'ls', cwd: 'C:\\work\\proj' } }), 'en').body, 'ls\nin proj');
  });

  test('anything above low risk starts with the warning word, and a reminder says so before the title', () => {
    assert.match(renderAlert(approval({ risk: 'medium' })).title, /^中风险：/);
    assert.match(renderAlert(approval({ risk: 'high' }), 'en').title, /^High risk: /);
    assert.match(renderAlert(approval(), 'zh', { reminder: true }).title, /^仍在等待你的决定：Bash/);
  });

  test('the body stays short', () => {
    const a = renderAlert(approval({ title: 'x', action: { kind: 'bash', command: 'y'.repeat(500), cwd: '/a/b' } }), 'zh');
    assert.ok(a.body.length < 140 + 60, `${a.body.length}: ${a.body}`);
  });
});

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
      for (const announce of [false, true]) {
        const a = renderAlert(approval({ risk }), 'zh', { announce });
        assert.ok(!EMOJI.test(spoken(a)), `${risk}/${announce}: ${spoken(a)}`);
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
    const a = renderAlert(approval({ title: 'x', action: { kind: 'bash', command: 'y'.repeat(500), cwd: '/a/b' } }), 'zh', { announce: true });
    assert.ok(a.body.length < 140 + 60, `${a.body.length}: ${a.body}`);
  });
});

describe('the closing line that tells you what to say to Siri', () => {
  const hint = (ask, lang = 'zh') => renderAlert(ask, lang, { announce: true }).body.split('\n').pop();

  test('only when the account asked to be read to', () => {
    assert.ok(!renderAlert(approval()).body.includes('Siri'));
    assert.match(hint(approval()), /^要回复吗？对 Siri 说「批准 Unstick」或「拒绝 Unstick」。$/);
    assert.match(hint(approval(), 'en'), /^Reply\? Tell Siri "Approve Unstick" or "Deny Unstick"\.$/);
  });

  test('approving by voice is only offered where the app allows it (low risk); deny always', () => {
    assert.match(hint(approval({ risk: 'medium' })), /拒绝 Unstick.*批准要在手机上/);
    assert.ok(!hint(approval({ risk: 'medium' })).includes('「批准'));
    assert.match(hint(approval({ risk: 'high' })), /^要拒绝吗/);
    assert.ok(!hint(approval({ risk: 'high' })).includes('「批准'));
  });

  test('text and choice questions say what to say; unanswerable ones say nothing', () => {
    const text = { type: 'text', risk: 'low', title: 'Branch name?', binding_code: 'KB', origin: { key_name: 'default' } };
    const choice = { type: 'choice', risk: 'low', title: 'Which?', binding_code: 'KB', origin: { key_name: 'default' }, options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }] };
    assert.match(hint(text), /回答 Unstick/);
    assert.match(hint(choice), /选择 Unstick/);
    assert.ok(!renderAlert({ ...text, risk: 'high' }, 'zh', { announce: true }).body.includes('Siri'));
    assert.ok(!renderAlert({ ...choice, spec: { multi: true } }, 'zh', { announce: true }).body.includes('Siri'));
    assert.ok(!renderAlert({ ...choice, risk: 'medium' }, 'zh', { announce: true }).body.includes('Siri'));
    assert.ok(!renderAlert({ ...text, type: 'notify', body: 'done' }, 'zh', { announce: true }).body.includes('Siri'), 'a notice has nothing to answer');
  });
});

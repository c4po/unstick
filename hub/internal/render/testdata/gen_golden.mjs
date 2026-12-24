// Regenerates render_edge_golden.json by running the Node hub's render.mjs on cases that ios/Tests/Fixtures/render-golden.json
// (made by ios/scripts/make-render-golden.mjs) does not cover: renderResolved, and the corners of whitespace and clipping.
// Usage (from the repository root while server/ still exists):  node hub/internal/render/testdata/gen_golden.mjs
// No case here may end a clip inside a surrogate pair: Node would leave half of it, which has no UTF-8 form (the Go port and the
// Swift port both keep the pair whole; hub/test/render_test.go checks that separately).
import { writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const { renderAlert, renderResolved } = await import(pathToFileURL(join(here, '..', '..', '..', '..', 'server', 'src', 'render.mjs')).href);

const approval = {
  id: 'ask_X', type: 'approval', status: 'pending', status_reason: null, origin: { key_name: 'default', source_claimed: 'api' },
  title: 'Run the tests', body: null, risk: 'low', action: { kind: 'bash', tool: 'Bash', command: 'npm test', cwd: '/srv/app' },
  options: [{ id: 'allow', label: 'Approve' }, { id: 'deny', label: 'Deny' }], binding_code: 'D6', answer: null,
};
const choice = { ...approval, type: 'choice', action: null, options: ['Staging', 'Prod'].map((l) => ({ id: l.toLowerCase(), label: l })) };
const text = { ...approval, type: 'text', action: null, options: [] };
const labels = (n) => Array.from({ length: n }, (_, i) => ({ id: `o${i}`, label: `Option ${i}` }));

const alerts = [];
const alert = (name, ask, lang = 'zh', reminder = false) => alerts.push({ name, lang, reminder, ask, expected: renderAlert(ask, lang, { reminder }) });

alert('unknown language is Chinese', approval, 'fr');
alert('no language is Chinese', approval, undefined);
alert('whitespace JavaScript collapses', { ...approval, title: ' a\u00a0b\u2003c\ufeffd\u3000e\u2028f\u202fg ' });
alert('whitespace JavaScript does not collapse (NEL, zero-width space)', { ...approval, title: 'a\u0085b\u200bc' });
alert('title is only whitespace', { ...approval, title: ' \n\t ' });
alert('title of 60 units is kept', { ...approval, title: 'a'.repeat(60) });
alert('title of 61 units is clipped', { ...approval, title: 'a'.repeat(61) });
alert('emoji in the title, clip after a whole pair', { ...approval, title: `${'a'.repeat(57)}😀😀` });
alert('emoji count as two units', { ...approval, title: '😀'.repeat(29) });
alert('thirty emoji are exactly 60 units', { ...approval, title: '😀'.repeat(30) });
alert('CJK counts one unit each', { ...approval, title: '删'.repeat(61) });
alert('command only in detail', { ...approval, action: { kind: 'tool', tool: 'WebFetch', detail: 'GET https://example.com' } });
alert('command wins over detail and tool', { ...approval, action: { kind: 'bash', tool: 'Bash', command: 'ls -la', detail: 'list' } });
alert('command contained in the title is dropped', { ...approval, title: 'Please run: npm test now' });
alert('command with only whitespace', { ...approval, action: { kind: 'bash', command: '  \n ' } });
alert('cwd with doubled and trailing separators', { ...approval, action: { kind: 'bash', command: 'ls', cwd: '//srv//app//' } });
alert('cwd with mixed separators', { ...approval, action: { kind: 'bash', command: 'ls', cwd: 'C:\\work/proj\\' } });
alert('cwd folder name clipped at 40', { ...approval, action: { kind: 'bash', command: 'ls', cwd: `/srv/${'d'.repeat(60)}` } });
alert('high risk text question', { ...text, risk: 'high', body: 'the root password?' }, 'en');
alert('medium risk choice', { ...choice, risk: 'medium' }, 'en');
alert('choice with five options', { ...choice, options: labels(5) });
alert('choice with five options en', { ...choice, options: labels(5) }, 'en');
alert('choice with four options', { ...choice, options: labels(4) });
alert('choice without options', { ...choice, options: [] });
alert('choice body whitespace only', { ...choice, body: '  ' });
alert('choice body 121 chars', { ...choice, body: 'b'.repeat(121) });
alert('text body 161 chars', { ...text, body: 't'.repeat(161) });
alert('text without body', text);
alert('notice reminder', { ...text, type: 'notify', body: 'done' }, 'en', true);
alert('approval medium reminder en', { ...approval, risk: 'medium' }, 'en', true);
alert('empty key name', { ...approval, origin: { key_name: '' } });
alert('null key name', { ...approval, origin: { key_name: null } });

const resolved = [];
const settle = (name, ask) => {
  for (const lang of ['zh', 'en']) resolved.push({ name, lang, ask, expected: renderResolved(ask, lang) });
};
const done = (extra) => ({ ...approval, ...extra });
settle('approved', done({ status: 'answered', answer: { action: 'accept' } }));
settle('declined', done({ status: 'answered', answer: { action: 'decline' } }));
settle('deferred', done({ status: 'answered', answer: { action: 'defer' } }));
settle('choice answered', { ...choice, status: 'answered', answer: { action: 'accept' } });
settle('choice deferred', { ...choice, status: 'answered', answer: { action: 'defer' } });
settle('text answered', { ...text, status: 'answered', answer: { action: 'accept' } });
settle('answered without an answer', done({ status: 'answered', answer: null }));
settle('expired', done({ status: 'expired' }));
settle('superseded', done({ status: 'superseded' }));
settle('cancelled: answered at the computer', done({ status: 'cancelled', status_reason: 'answered_locally' }));
settle('cancelled: session ended', done({ status: 'cancelled', status_reason: 'session_ended' }));
settle('cancelled: agent gone', done({ status: 'cancelled', status_reason: 'agent_gone' }));
settle('cancelled: replaced', done({ status: 'cancelled', status_reason: 'replaced' }));
settle('cancelled: some other reason', done({ status: 'cancelled', status_reason: 'key_paused' }));
settle('cancelled: no reason', done({ status: 'cancelled', status_reason: null }));
settle('title clipped at 100', done({ status: 'expired', title: 'x'.repeat(130) }));
settle('title with whitespace', done({ status: 'expired', title: ' a\n b\u00a0c ' }));
settle('no key name', done({ status: 'expired', origin: {} }));

writeFileSync(join(here, 'render_edge_golden.json'), `${JSON.stringify({ alerts, resolved }, null, 1)}\n`);
console.log(`wrote ${alerts.length} alert and ${resolved.length} resolved cases`);

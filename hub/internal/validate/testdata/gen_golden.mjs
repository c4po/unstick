// Regenerates validate_cases.json and validate_golden.json by running the Node hub's validate.mjs.
// Usage (from the repository root while server/ still exists):  node hub/internal/validate/testdata/gen_golden.mjs
import { writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const src = join(here, '..', '..', '..', '..', 'server', 'src');
const { validateAsk, validateAnswer } = await import(pathToFileURL(join(src, 'validate.mjs')).href);
const { payloadHash } = await import(pathToFileURL(join(src, 'util.mjs')).href);

const cfg = { defaultTtlSec: 300, maxTtlSec: 86_400, graceSec: 30 };
const base = { title: 'deploy', action: { kind: 'bash', command: 'echo hi' } };
const hi = payloadHash({ kind: 'bash', command: 'echo hi' });
const opt = (id, label, extra = {}) => ({ id, label, ...extra });
const yes = (extra = {}) => opt('go', 'Go', { effect: 'allow', ...extra });
const no = (extra = {}) => opt('no', 'No', { effect: 'deny', ...extra });
const ch3 = [opt('staging', 'Staging'), opt('canary', 'Canary 5%'), opt('hold', '先别部署', { style: 'destructive' })];
const eleven = Array.from({ length: 11 }, (_, i) => opt(`o${i}`, `O${i}`));
const ten = Array.from({ length: 10 }, (_, i) => opt(`o${i}`, `O${i}`));
const ghp = 'ghp_abcdefghijklmnopqrstuvwxyz0123456789';

const asks = [
  ['approval defaults', base],
  ['approval defaults with unicode command', { title: '部署', action: { kind: 'bash', command: 'echo 你好 😀' } }],
  ['missing title', { ...base, title: undefined }],
  ['empty title', { ...base, title: '' }],
  ['numeric title', { ...base, title: 5 }],
  ['unknown type', { ...base, type: 'poll' }],
  ['non-string type', { ...base, type: 5 }],
  ['null type means approval', { ...base, type: null }],
  ['approval without action', { title: 'x' }],
  ['action null', { title: 'x', action: null }],
  ['action is a string', { title: 'x', action: 'rm -rf /' }],
  ['action on a choice', { title: 'x', type: 'choice', action: base.action, options: ch3 }],
  ['action on a text', { title: 'x', type: 'text', action: base.action }],
  ['bad risk', { ...base, risk: 'extreme' }],
  ['risk null', { ...base, risk: null }],
  ['ttl too short', { ...base, ttl_sec: 5 }],
  ['ttl too long', { ...base, ttl_sec: 10 * 86_400 }],
  ['ttl not an integer', { ...base, ttl_sec: 12.5 }],
  ['ttl integral float', { ...base, ttl_sec: 30.0 }],
  ['ttl string', { ...base, ttl_sec: '30' }],
  ['ttl boolean', { ...base, ttl_sec: true }],
  ['ttl null', { ...base, ttl_sec: null }],
  ['max_total_sec smaller than ttl', { ...base, ttl_sec: 100, max_total_sec: 50 }],
  ['max_total_sec too large', { ...base, max_total_sec: 100_000 }],
  ['unknown action kind', { ...base, action: { kind: 'rm', command: 'x' } }],
  ['action kind null defaults to other', { ...base, action: { kind: null, command: 'x' } }],
  ['empty action', { ...base, action: { kind: 'bash' } }],
  ['action tool only', { ...base, action: { tool: 'Edit' } }],
  ['action command not a string', { ...base, action: { kind: 'bash', command: 5 } }],
  ['patch with detail and cwd', { ...base, action: { kind: 'patch', tool: 'Edit', detail: 'edit server.pem', cwd: '/tmp' } }],
  ['option label over 12 characters', { ...base, options: [yes({ label: 'this label is way too long' }), no()] }],
  ['option label of 12 emoji is fine', { ...base, options: [yes({ label: '😀'.repeat(12) }), no()] }],
  ['option label of 13 emoji is too long', { ...base, options: [yes({ label: '😀'.repeat(13) }), no()] }],
  ['duplicate option ids', { ...base, options: [yes({ id: 'a' }), no({ id: 'a' })] }],
  ['approval option without effect', { ...base, options: [opt('a', 'A'), no()] }],
  ['approval without a deny option', { ...base, options: [yes()] }],
  ['approval without an allow option', { ...base, options: [no()] }],
  ['unknown effect', { ...base, options: [yes({ effect: 'maybe' }), no()] }],
  ['effect is not a string', { ...base, options: [yes({ effect: 5 }), no()] }],
  ['option not an object', { ...base, options: [yes(), 'no'] }],
  ['options not an array', { ...base, options: 'yes' }],
  ['options null falls back to defaults', { ...base, options: null }],
  ['empty options array', { ...base, options: [] }],
  ['option id with a space', { ...base, options: [yes({ id: 'a b' }), no()] }],
  ['option id too long is cut to 40', { ...base, options: [yes({ id: 'x'.repeat(50) }), no()] }],
  ['option id missing', { ...base, options: [{ label: 'A', effect: 'allow' }, no()] }],
  ['option label missing', { ...base, options: [{ id: 'a', effect: 'allow' }, no()] }],
  ['option description is cleaned and cut', { ...base, options: [yes({ description: `${ghp} ${'d'.repeat(300)}` }), no()] }],
  ['deny with stop', { ...base, options: [yes(), no({ stop: true })] }],
  ['allow with stop is ignored', { ...base, options: [yes({ stop: true }), no()] }],
  ['option style unknown', { ...base, options: [yes({ style: 'shiny' }), no()] }],
  ['option style null', { ...base, options: [yes({ style: null }), no()] }],
  ['option style valid', { ...base, options: [yes({ style: 'neutral' }), no({ style: 'primary' })] }],
  ['auth unknown', { ...base, options: [yes({ auth: 'sometimes' }), no()] }],
  ['auth null', { ...base, options: [yes({ auth: null }), no()] }],
  ['auth cannot be lowered below the high-risk floor', { title: 'x', action: { kind: 'bash', command: 'kubectl delete ns prod' }, options: [yes({ auth: 'none' }), no()] }],
  ['auth can be raised above the low-risk floor', { ...base, options: [yes({ auth: 'biometric' }), no()] }],
  ['auth on deny stays none unless raised', { title: 'x', action: { kind: 'bash', command: 'kubectl delete ns prod' }, options: [yes(), no({ auth: 'unlock' })] }],
  ['medium risk floor is unlock', { ...base, risk: 'medium' }],
  ['payload hash mismatch', { ...base, payload_hash: 'sha256:deadbeef' }],
  ['payload hash null', { ...base, payload_hash: null }],
  ['payload hash number', { ...base, payload_hash: 5 }],
  ['payload hash matches', { ...base, payload_hash: hi }],
  ['meta too large', { ...base, meta: { blob: 'x'.repeat(3000) } }],
  ['meta exactly at the limit', { ...base, meta: { b: 'x'.repeat(2000 - 8) } }],
  ['meta one over the limit', { ...base, meta: { b: 'x'.repeat(2000 - 7) } }],
  ['meta is an array', { ...base, meta: [1] }],
  ['meta null', { ...base, meta: null }],
  ['meta ok', { ...base, meta: { target: 'prod', n: 3, nested: { a: [1, 2] } } }],
  ['bad mode', { ...base, mode: 'stream' }],
  ['async mode', { ...base, mode: 'async' }],
  ['bad replaces', { ...base, replaces: 'nope' }],
  ['good replaces', { ...base, replaces: 'ask_0123456789ABCDEFGHJKMNPQRS' }],
  ['replaces not a string', { ...base, replaces: 7 }],
  ['push_after_sec out of range', { ...base, push_after_sec: 100_000 }],
  ['push_after_sec negative', { ...base, push_after_sec: -1 }],
  ['push_after_sec ok', { ...base, push_after_sec: 30 }],
  ['push_after_sec zero', { ...base, push_after_sec: 0 }],
  ['push_after_sec null', { ...base, push_after_sec: null }],
  ['push_after_sec string', { ...base, push_after_sec: '5' }],
  ['risk can only go up: terraform apply', { title: 'x', risk: 'low', action: { kind: 'bash', command: 'terraform apply -auto-approve' } }],
  ['risk stays high', { title: 'x', risk: 'high', action: { kind: 'bash', command: 'ls -la' } }],
  ['git push is medium', { title: 'x', action: { kind: 'bash', command: 'git push origin main' } }],
  ['claimed medium, command high', { title: 'x', risk: 'medium', action: { kind: 'bash', command: 'rm -rf /tmp/x' } }],
  ['redaction, hidden characters and flags', { title: `deploy ${ghp}`, body: 'a\r\nb', action: { kind: 'bash', command: `deploy --token ${ghp} \u202Erm -rf /`, cwd: '/tmp/\u200Bx' } }],
  ['mixed script flags', { title: 'git \u0440ush', action: { kind: 'bash', command: 'git \u0440ush' } }],
  ['title and body are cut', { title: 't'.repeat(500), body: 'b'.repeat(5000), action: base.action }],
  ['long command is cut', { title: 'x', action: { kind: 'bash', command: 'c'.repeat(9000) } }],
  ['source hook', { ...base, source: 'hook' }],
  ['source unknown', { ...base, source: 'cli' }],
  ['source null', { ...base, source: null }],
  ['optional strings', { ...base, thread: 'th', idempotency_key: 'idem-1', corr: 'c1', challenge: 'ch' }],
  ['optional strings are cut at 128', { ...base, thread: 't'.repeat(200), idempotency_key: 'i'.repeat(200), corr: 'c'.repeat(200), challenge: 'x'.repeat(200) }],
  ['optional string wrong type', { ...base, thread: 5 }],
  ['allow_comment and require_delivery', { ...base, allow_comment: true, require_delivery: true }],
  ['allow_comment as a string is not true', { ...base, type: 'choice', action: undefined, allow_comment: 'true', options: ch3 }],
  ['choice single', { title: 'where?', type: 'choice', options: ch3 }],
  ['choice with allow_comment', { title: 'where?', type: 'choice', allow_comment: true, options: ch3 }],
  ['choice with one option', { title: 'x', type: 'choice', options: [opt('a', 'A')] }],
  ['choice with eleven options', { title: 'x', type: 'choice', options: eleven }],
  ['choice with ten options', { title: 'x', type: 'choice', options: ten }],
  ['choice without options', { title: 'x', type: 'choice' }],
  ['choice ignores effect', { title: 'x', type: 'choice', options: [yes(), no()] }],
  ['choice risk floor from the risk claim', { title: 'x', type: 'choice', risk: 'high', options: ch3 }],
  ['multi defaults', { title: 'x', type: 'choice', multi: true, options: ch3 }],
  ['multi min max', { title: 'x', type: 'choice', multi: true, min: 1, max: 2, options: ch3 }],
  ['multi min greater than max', { title: 'x', type: 'choice', multi: true, min: 3, max: 1, options: ch3 }],
  ['multi min out of range', { title: 'x', type: 'choice', multi: true, min: 4, options: ch3 }],
  ['multi max zero', { title: 'x', type: 'choice', multi: true, max: 0, options: ch3 }],
  ['multi as a string is single', { title: 'x', type: 'choice', multi: 'true', options: ch3 }],
  ['min and max are ignored for single choice', { title: 'x', type: 'choice', min: 9, max: 9, options: ch3 }],
  ['text defaults', { title: 'version?', type: 'text' }],
  ['text spec', { title: 'version?', type: 'text', text: { max_len: 8, pattern: '^v\\d+\\.\\d+\\.\\d+$' } }],
  ['text spec not an object', { title: 'version?', type: 'text', text: 'x' }],
  ['text bad pattern', { title: 'x', type: 'text', text: { pattern: '(' } }],
  ['text nested quantifier', { title: 'x', type: 'text', text: { pattern: '(a+)+$' } }],
  ['text nested star', { title: 'x', type: 'text', text: { pattern: '^(a*)*$' } }],
  ['text min greater than max', { title: 'x', type: 'text', text: { min_len: 5, max_len: 2 } }],
  ['text max_len zero', { title: 'x', type: 'text', text: { max_len: 0 } }],
  ['text max_len too large', { title: 'x', type: 'text', text: { max_len: 1001 } }],
  ['text max_len string', { title: 'x', type: 'text', text: { max_len: '5' } }],
  ['text empty pattern is none', { title: 'x', type: 'text', text: { pattern: '' } }],
  ['text null pattern is none', { title: 'x', type: 'text', text: { pattern: null } }],
  ['text pattern number', { title: 'x', type: 'text', text: { pattern: 5 } }],
  ['text pattern is cut at 200', { title: 'x', type: 'text', text: { pattern: `^${'a'.repeat(300)}$` } }],
  ['text ticket pattern', { title: 'x', type: 'text', text: { pattern: '^[A-Z]+-\\d+$', max_len: 100 } }],
  ['text pattern with JS whitespace class', { title: 'x', type: 'text', text: { pattern: '^[\\s\\S]{1,5}$' } }],
  ['notify plain', { title: 'deploy finished', type: 'notify' }],
  ['notify with require_ack', { title: 'need to know', type: 'notify', require_ack: true }],
  ['notify with require_ack and options', { title: 'x', type: 'notify', require_ack: true, options: [opt('seen', 'Seen')] }],
  ['notify with empty options and require_ack', { title: 'x', type: 'notify', require_ack: true, options: [] }],
  ['notify options null', { title: 'x', type: 'notify', options: null }],
  ['notify custom options', { title: 'x', type: 'notify', options: [opt('a', 'A'), opt('b', 'B')] }],
  ['forced notify overrides the body type', { title: 'x', type: 'approval' }, 'notify'],
  ['forced notify with risk and ttl', { title: 'x', ttl_sec: 3600, risk: 'high', mode: 'async' }, 'notify'],
  ['body is an array', [1, 2]],
  ['body is a string', 'x'],
  ['body is null', null],
];

const answerAsks = {
  approval: { type: 'approval', allow_comment: true, options: [
    { id: 'allow', label: '批准', effect: 'allow', scope: 'once', style: 'primary', auth: 'none' },
    { id: 'allow2', label: 'Allow 2', effect: 'allow', scope: 'once', auth: 'none' },
    { id: 'deny', label: '拒绝', effect: 'deny', style: 'destructive', auth: 'none' },
    { id: 'deny_stop', label: 'Stop', effect: 'deny', stop: true, auth: 'none' }] },
  approvalStopDefault: { type: 'approval', allow_comment: true, options: [
    { id: 'allow', label: 'A', effect: 'allow', auth: 'none' },
    { id: 'deny', label: 'D', effect: 'deny', stop: true, auth: 'none' }] },
  choice: { type: 'choice', allow_comment: false, spec: { multi: false }, options: ch3.map((o) => ({ ...o, auth: 'none' })) },
  choiceComment: { type: 'choice', allow_comment: true, spec: { multi: false }, options: ch3.map((o) => ({ ...o, auth: 'none' })) },
  multi: { type: 'choice', allow_comment: false, spec: { multi: true, min: 1, max: 2 }, options: ch3.map((o) => ({ ...o, auth: 'none' })) },
  multiMinZero: { type: 'choice', allow_comment: false, spec: { multi: true, min: 0, max: 3 }, options: ch3.map((o) => ({ ...o, auth: 'none' })) },
  text: { type: 'text', allow_comment: false, spec: { text: { max_len: 8, min_len: 0, pattern: '^v\\d+\\.\\d+\\.\\d+$' } } },
  textMin: { type: 'text', allow_comment: false, spec: { text: { max_len: 10, min_len: 3 } } },
  textBare: { type: 'text', allow_comment: false },
  notifyAck: { type: 'notify', allow_comment: false, options: [{ id: 'ack', label: '知道了', style: 'primary', auth: 'none' }] },
  notifyPlain: { type: 'notify', allow_comment: false },
};
const answers = [
  ['approval', 'accept allow', { action: 'accept', option_id: 'allow' }],
  ['approval', 'accept second allow via option_ids', { action: 'accept', option_ids: ['allow2'] }],
  ['approval', 'accept with a comment', { action: 'accept', option_id: 'allow', comment: `ok ${ghp} \u202E` }],
  ['approval', 'accept without option', { action: 'accept' }],
  ['approval', 'accept a deny option', { action: 'accept', option_id: 'deny' }],
  ['approval', 'accept unknown option', { action: 'accept', option_id: 'nope' }],
  ['approval', 'accept with numeric option', { action: 'accept', option_id: 5 }],
  ['approval', 'unknown action', { action: 'maybe' }],
  ['approval', 'missing action', {}],
  ['approval', 'action not a string', { action: 5 }],
  ['approval', 'decline default deny', { action: 'decline' }],
  ['approval', 'decline specific deny', { action: 'decline', option_id: 'deny_stop' }],
  ['approval', 'decline unknown option falls back to first deny', { action: 'decline', option_id: 'nope' }],
  ['approval', 'decline with reason', { action: 'decline', reason: 'args' }],
  ['approval', 'decline with bad reason', { action: 'decline', reason: 'because' }],
  ['approval', 'decline with null reason', { action: 'decline', reason: null }],
  ['approval', 'decline stop true', { action: 'decline', stop: true }],
  ['approval', 'decline stop as a string', { action: 'decline', stop: 'true' }],
  ['approvalStopDefault', 'decline picks a stop option', { action: 'decline' }],
  ['approval', 'defer', { action: 'defer' }],
  ['approval', 'defer with comment', { action: 'defer', comment: 'later' }],
  ['approval', 'comment too long is cut', { action: 'defer', comment: 'c'.repeat(2000) }],
  ['approval', 'comment not a string', { action: 'defer', comment: 5 }],
  ['approval', 'empty comment is null', { action: 'defer', comment: '' }],
  ['approval', 'null comment', { action: 'defer', comment: null }],
  ['approval', 'body is an array', [1]],
  ['choice', 'single choice', { action: 'accept', option_ids: ['canary'] }],
  ['choice', 'single choice via option_id', { action: 'accept', option_id: 'canary' }],
  ['choice', 'comment refused', { action: 'accept', option_ids: ['canary'], comment: 'nobody asked' }],
  ['choiceComment', 'comment allowed', { action: 'accept', option_ids: ['canary'], comment: '先观察 30 分钟' }],
  ['choice', 'two options for single', { action: 'accept', option_ids: ['staging', 'canary'] }],
  ['choice', 'no options', { action: 'accept', option_ids: [] }],
  ['choice', 'no option at all', { action: 'accept' }],
  ['choice', 'unknown option', { action: 'accept', option_ids: ['prod'] }],
  ['choice', 'duplicate options', { action: 'accept', option_ids: ['staging', 'staging'] }],
  ['choice', 'numeric option', { action: 'accept', option_ids: [5] }],
  ['choice', 'null option', { action: 'accept', option_ids: [null] }],
  ['choice', 'option_ids not an array falls back to option_id', { action: 'accept', option_ids: 'canary', option_id: 'hold' }],
  ['choice', 'decline refused', { action: 'decline' }],
  ['choice', 'defer ok', { action: 'defer' }],
  ['multi', 'multi in range', { action: 'accept', option_ids: ['staging', 'hold'] }],
  ['multi', 'multi too many', { action: 'accept', option_ids: ['staging', 'canary', 'hold'] }],
  ['multi', 'multi too few', { action: 'accept', option_ids: [] }],
  ['multi', 'multi duplicates', { action: 'accept', option_ids: ['staging', 'staging'] }],
  ['multiMinZero', 'multi zero allowed', { action: 'accept', option_ids: [] }],
  ['text', 'text matches', { action: 'accept', text: 'v1.2.3' }],
  ['text', 'text missing', { action: 'accept' }],
  ['text', 'text wrong format', { action: 'accept', text: 'banana' }],
  ['text', 'text too long', { action: 'accept', text: 'v10.20.300' }],
  ['text', 'text not a string', { action: 'accept', text: 5 }],
  ['textMin', 'text too short', { action: 'accept', text: 'ab' }],
  ['textMin', 'text counts code points', { action: 'accept', text: '😀😀😀' }],
  ['textMin', 'text is NFC normalised', { action: 'accept', text: 'e\u0301e\u0301e\u0301' }],
  ['textMin', 'text longer in code points than max', { action: 'accept', text: '😀'.repeat(11) }],
  ['textBare', 'default max is 200', { action: 'accept', text: 'x'.repeat(200) }],
  ['textBare', 'over the default max', { action: 'accept', text: 'x'.repeat(201) }],
  ['notifyAck', 'ack', { action: 'accept' }],
  ['notifyPlain', 'ack without options', { action: 'accept' }],
];

const run = (fn) => {
  try {
    return { ok: fn() };
  } catch (e) {
    if (e?.status && e?.code) return { error: { status: e.status, code: e.code, message: e.message } };
    return { crash: String(e?.message ?? e) };
  }
};

const cases = { asks: [], answers: [] };
const golden = { asks: [], answers: [] };
for (const [name, body, forceType] of asks) {
  const wire = JSON.parse(JSON.stringify(body === undefined ? null : body)); // what the HTTP layer would hand over
  cases.asks.push({ name, body: wire, forceType: forceType ?? null });
  const out = run(() => validateAsk(wire, cfg, forceType ? { forceType } : {}));
  golden.asks.push({ name, ...out });
}
for (const [which, name, body] of answers) {
  const ask = answerAsks[which];
  const wire = JSON.parse(JSON.stringify(body));
  cases.answers.push({ name, ask, body: wire });
  golden.answers.push({ name, ...run(() => validateAnswer(ask, wire)) });
}
cases.cfg = cfg;
writeFileSync(join(here, 'validate_cases.json'), `${JSON.stringify(cases, null, 1)}\n`);
writeFileSync(join(here, 'validate_golden.json'), `${JSON.stringify(golden, null, 1)}\n`);
const crashes = [...golden.asks, ...golden.answers].filter((g) => g.crash);
console.log(`asks: ${asks.length}, answers: ${answers.length}, crashes: ${crashes.length}`);
for (const c of crashes) console.log('CRASH', c.name, c.crash);

#!/usr/bin/env node
// Writes ios/Tests/Fixtures/render-golden.json: the hub's REAL notification text (server/src/notify/apns.mjs alertFor) for a set of
// asks, so ios/Tests can prove the Swift port in ios/Shared/NotificationRenderer.swift says exactly the same thing.
//   node ios/scripts/make-render-golden.mjs        (rerun whenever server/src/render.mjs or alertFor changes)
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { alertFor } from '../../server/src/notify/apns.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const fx = join(here, '..', 'Tests', 'Fixtures');
const load = (n) => JSON.parse(readFileSync(join(fx, `${n}.json`), 'utf8'));
const approval = load('ask-approval-pending');
const choice = load('ask-choice-pending');
const text = load('ask-text-pending');

const withAction = (a, action, risk = a.risk) => ({ ...a, risk, action: { ...a.action, ...action } });
const long = (n, ch) => ch.repeat(n);
const cases = [];
const add = (name, ask, lang = 'zh', reminder = false, announce = false) => cases.push({ name, lang, reminder, announce, ask });

add('approval low zh', approval);
add('approval low en', approval, 'en');
add('approval low reminder', approval, 'zh', true);
add('approval medium multi-line command', withAction(approval, { command: 'set -e\n  npm ci   &&\n\tnpm test -- --runInBand', cwd: '/srv/app' }, 'medium'));
add('approval high zh (hint)', withAction(approval, { command: 'terraform apply -auto-approve' }, 'high'));
add('approval high en (hint)', withAction(approval, { command: 'terraform apply -auto-approve' }, 'high'), 'en');
add('approval high reminder en', withAction(approval, { command: 'kubectl delete ns prod' }, 'high'), 'en', true);
add('command 279 chars', withAction(approval, { command: long(279, 'x') }));
add('command 280 chars', withAction(approval, { command: long(280, 'x') }));
add('command 281 chars (clipped)', withAction(approval, { command: long(281, 'x') }));
add('command CJK 281 chars (clipped)', withAction(approval, { command: long(281, '删') }));
add('long cwd (clipped)', withAction(approval, { cwd: `/srv/${long(120, 'd')}` }));
add('no command, detail only', withAction({ ...approval, action: { kind: 'tool', tool: 'WebFetch', detail: 'GET https://example.com/a?b=c' } }, {}));
add('no command, tool only', { ...approval, action: { kind: 'tool', tool: 'Write' } });
add('no cwd', { ...approval, action: { kind: 'bash', command: 'ls' } });
add('long title (clipped)', { ...approval, title: long(130, 't') });
add('title with spaces and newlines', { ...approval, title: '  Deploy \n   the\tapp  ' });
add('no key name', { ...approval, origin: undefined });
add('choice', choice);
add('choice en', choice, 'en');
add('choice with body', { ...choice, body: 'Pick one\nplease' });
add('choice with six options', { ...choice, options: ['Alpha', 'Beta', 'Gamma', 'Delta', 'Epsilon', 'Zeta'].map((l) => ({ id: l.toLowerCase(), label: l })) });
add('choice six options en', { ...choice, options: ['Alpha', 'Beta', 'Gamma', 'Delta', 'Epsilon', 'Zeta'].map((l) => ({ id: l.toLowerCase(), label: l })) }, 'en');
add('choice with long body (clipped)', { ...choice, body: long(170, 'b') });
add('text', text);
add('text with body', { ...text, body: 'What should the commit say?' });
add('text reminder', text, 'zh', true);
add('notice', { ...text, type: 'notify', body: 'Build finished\nall green', options: undefined, spec: undefined });
add('notice en', { ...text, type: 'notify', body: 'Build finished', options: undefined, spec: undefined }, 'en');

// what the notification looks like and says: speech first, short, the command only when the title does not already say it
const hook = { ...approval, title: 'Bash: npm test', action: { kind: 'bash', command: 'npm test', cwd: '/home/dev/workspaces/project/ios' } };
add('hook ask: command already in the title', hook);
add('hook ask: title clipped, command kept', { ...hook, title: `Bash: ${long(80, 'a')}`, action: { ...hook.action, command: long(80, 'a') } });
add('cwd is only its last folder', withAction(approval, { cwd: '/srv/app/' }));
add('cwd root has no folder', withAction(approval, { cwd: '/' }));
add('cwd windows separators', withAction(approval, { cwd: 'C:\\work\\proj' }));
add('medium risk title starts with the warning', withAction(approval, { command: 'make deploy' }, 'medium'));
add('high risk reminder', withAction(approval, { command: 'kubectl delete ns prod' }, 'high'), 'zh', true);

// "announce": the same notification plus one line saying what to tell Siri
add('announce approval low zh', hook, 'zh', false, true);
add('announce approval low en', hook, 'en', false, true);
add('announce approval medium zh', withAction(hook, { command: 'make deploy' }, 'medium'), 'zh', false, true);
add('announce approval medium en', withAction(hook, { command: 'make deploy' }, 'medium'), 'en', false, true);
add('announce approval high zh', withAction(hook, { command: 'terraform apply' }, 'high'), 'zh', false, true);
add('announce approval high en', withAction(hook, { command: 'terraform apply' }, 'high'), 'en', false, true);
add('announce reminder', hook, 'zh', true, true);
add('announce choice', choice, 'zh', false, true);
add('announce choice en', choice, 'en', false, true);
add('announce choice multi (no voice hint)', { ...choice, spec: { multi: true } }, 'zh', false, true);
add('announce choice medium risk (no voice hint)', { ...choice, risk: 'medium' }, 'zh', false, true);
add('announce text', text, 'zh', false, true);
add('announce text with body en', { ...text, body: 'What should the commit say?' }, 'en', false, true);
add('announce text high risk (no voice hint)', { ...text, risk: 'high' }, 'zh', false, true);
add('announce notice (nothing to answer)', { ...text, type: 'notify', body: 'Build finished', options: undefined, spec: undefined }, 'zh', false, true);

const out = cases.map((c) => ({ ...c, expected: alertFor(c.ask, c.lang, { reminder: c.reminder, announce: c.announce }) }));
writeFileSync(join(fx, 'render-golden.json'), `${JSON.stringify(out, null, 2)}\n`);
console.log(`wrote ${out.length} cases`);

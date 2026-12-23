#!/usr/bin/env node
// M0 lab: a PermissionRequest/PreToolUse hook that LOGS everything it is given and answers
// according to a control file, so one settings file can drive many experiments.
//
//   M0_LOG   path of a JSONL log (required)
//   M0_CTL   path of a control file; first non-empty line is the mode (re-read on every call)
//
// modes:  answer-last (PreToolUse/AskUserQuestion) | allow | deny | deny-int | none | ask-bare | ask-nested | exit2 | badjson | sleep=<sec>,<mode>
// Only key NAMES of CLAUDE*/CODEX* env vars are logged (values may be secrets).
import { appendFileSync, existsSync, readFileSync } from 'node:fs';

const LOG = process.env.M0_LOG;
const CTL = process.env.M0_CTL;
const t0 = Date.now();
const log = (o) => LOG && appendFileSync(LOG, `${JSON.stringify({ ts: new Date().toISOString(), ms: Date.now() - t0, pid: process.pid, ppid: process.ppid, ...o })}\n`);

for (const sig of ['SIGTERM', 'SIGINT', 'SIGHUP', 'SIGPIPE']) {
  process.on(sig, () => {
    log({ event: 'signal', sig });
    process.exit(143);
  });
}
process.stdin.on('close', () => log({ event: 'stdin-close' }));

let raw = '';
for await (const c of process.stdin) raw += c;
let input;
try { input = JSON.parse(raw); } catch { input = { _unparsable: raw.slice(0, 500) }; }

const LOG_ONLY = process.argv.includes('--log-only'); // log the event, never answer (for PostToolUse etc.)
const mode = LOG_ONLY ? 'none' : (existsSync(CTL) ? readFileSync(CTL, 'utf8') : 'none').split('\n').map((s) => s.trim()).find(Boolean) || 'none';
log({
  event: 'start', mode,
  stdinTTY: !!process.stdin.isTTY, stdoutTTY: !!process.stdout.isTTY,
  envKeys: Object.keys(process.env).filter((k) => /^(CLAUDE|CODEX|MCP)/.test(k)).sort(),
  input,
});

const wrap = (decision) => JSON.stringify({ hookSpecificOutput: { hookEventName: input.hook_event_name ?? 'PermissionRequest', decision } });
async function run(m) {
  const sleep = /^sleep=(\d+),(.+)$/.exec(m);
  if (sleep) {
    await new Promise((r) => setTimeout(r, Number(sleep[1]) * 1000));
    return run(sleep[2]);
  }
  switch (m) {
    case 'answer-last': { // PreToolUse + AskUserQuestion: answer every question with its LAST option label
      const ti = input.tool_input ?? {};
      const answers = Object.fromEntries((ti.questions ?? []).map((q) => [q.question, q.options[q.options.length - 1].label]));
      return { out: JSON.stringify({ hookSpecificOutput: { hookEventName: 'PreToolUse', permissionDecision: 'allow', updatedInput: { ...ti, answers } } }) };
    }
    case 'allow': return { out: wrap({ behavior: 'allow' }) };
    case 'deny': return { out: wrap({ behavior: 'deny', message: 'M0 lab: denied by hook-logger (message for the model)' }) };
    case 'deny-int': return { out: wrap({ behavior: 'deny', message: 'M0 lab: denied + interrupt', interrupt: true }) };
    case 'ask-bare': return { out: JSON.stringify({ behavior: 'ask' }) };
    case 'ask-nested': return { out: wrap({ behavior: 'ask' }) };
    case 'badjson': return { out: '{not json' };
    case 'exit2': return { out: '', code: 2, err: 'M0 lab: exit 2 with stderr' };
    default: return { out: '' }; // 'none'
  }
}
const { out, code = 0, err } = await run(mode);
log({ event: 'decision', mode, out, code });
if (err) process.stderr.write(`${err}\n`);
if (out) process.stdout.write(out);
process.exit(code);

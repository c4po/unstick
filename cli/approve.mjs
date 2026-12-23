#!/usr/bin/env node
// approve — Unstick client: a CLI plus the Claude Code / Codex hook adapters.
// One file, zero dependencies, Node >= 18.
//
// THE rule of the hook adapters (DESIGN D0, "assist, not gate"):
//   Whatever goes wrong — hub down, bad key, 429, account paused, no phone reachable, timeout,
//   "decide later" — a hook prints NOTHING and the harness shows its normal local prompt.
//   The only things a hook ever prints are an explicit ALLOW or an explicit DENY that a human chose on
//   their phone/watch. There is no "deny on timeout" and no "deny on error", by design.
//
//   approve ask    --title T [--command C | --detail D | --tool N] [--option X ... | --choice a,b,c | --text]
//                  exit 0 answered/approved · 1 declined · 2 no answer (expired/cancelled/deferred) · 3 error
//   approve notify --title T [--body B] [--level info|warn|urgent]
//   approve hook claude | claude-post | claude-stop | codex      (JSON on stdin; always exits 0)
//   approve off [--for 2h] | on          local switch, zero network: hooks step aside immediately
//   approve away on [--for 2h] | off     "I'm away from the computer": push right away, no grace period
//   approve status | doctor | register
//
// Config (env wins over file):  APPROVAL_HUB_URL, APPROVAL_HUB_ID, APPROVAL_HUB_KEY,
//   APPROVAL_HUB_AGENT, APPROVAL_HUB_TTL, APPROVAL_HUB_GRACE_SEC (0 = push immediately, e.g. headless boxes)
// File: $APPROVAL_HUB_CONFIG or ${XDG_CONFIG_HOME:-~/.config}/approval-hub/config.json  (chmod 600)
//   {"url": "...", "hub_id": "K7M2-9QXR-4T3", "key": "ahk_...", "agent": "claude-code@work-mac", "ttl": 300}

import { createHash, randomBytes } from 'node:crypto';
import { chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { homedir, hostname } from 'node:os';
import { basename, join } from 'node:path';
import { parseArgs } from 'node:util';
import { pathToFileURL } from 'node:url';

export const VERSION = '0.2.0';
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const clip = (s, n) => (typeof s === 'string' && s.length > n ? `${s.slice(0, n)}…` : s);
const sha = (s) => createHash('sha256').update(s).digest('hex');
const hex = (n) => randomBytes(n).toString('hex');

// ───────────────────────── config ─────────────────────────

export const configDir = (env = process.env) => join(env.XDG_CONFIG_HOME || join(env.HOME || homedir(), '.config'), 'approval-hub');

const intOr = (v, dflt, min, max) => {
  if (v === undefined || v === null || v === '') return dflt;
  const n = Number(v);
  return Number.isInteger(n) && n >= min && n <= max ? n : dflt;
};

export function loadConfig(env = process.env) {
  const dir = configDir(env);
  const file = env.APPROVAL_HUB_CONFIG || join(dir, 'config.json');
  const warnings = [];
  let f = {};
  if (existsSync(file)) {
    if (statSync(file).mode & 0o077) warnings.push(`${file} is readable by other users; run: chmod 600 ${file}`);
    try {
      f = JSON.parse(readFileSync(file, 'utf8'));
    } catch (e) {
      throw new Error(`cannot parse ${file}: ${e.message}`);
    }
  }
  const pick = (name, key) => (env[name] !== undefined && env[name] !== '' ? env[name] : f[key]);
  return {
    url: String(pick('APPROVAL_HUB_URL', 'url') ?? '').replace(/\/+$/, ''),
    hubId: String(pick('APPROVAL_HUB_ID', 'hub_id') ?? ''),
    key: String(pick('APPROVAL_HUB_KEY', 'key') ?? ''),
    agent: String(pick('APPROVAL_HUB_AGENT', 'agent') ?? ''),
    ttl: intOr(pick('APPROVAL_HUB_TTL', 'ttl'), 300, 10, 86_400),
    graceSec: intOr(pick('APPROVAL_HUB_GRACE_SEC', 'grace_sec'), undefined, 0, 600),
    // knobs mostly for tests; the defaults are what production wants
    waitSec: intOr(pick('APPROVAL_HUB_WAIT_SEC', 'wait_sec'), 45, 1, 50),
    maxOutageSec: intOr(pick('APPROVAL_HUB_MAX_OUTAGE_SEC', 'max_outage_sec'), 60, 1, 3600),
    createTimeoutMs: intOr(pick('APPROVAL_HUB_CREATE_TIMEOUT_MS', 'create_timeout_ms'), 10_000, 100, 120_000),
    configFile: file,
    dir,
    stateDir: env.APPROVAL_HUB_STATE_DIR || join(env.XDG_STATE_HOME || join(env.HOME || homedir(), '.local', 'state'), 'approval-hub'),
    home: env.HOME || homedir(),
    warnings,
  };
}

export const isConfigured = (cfg) => Boolean(cfg.url && cfg.hubId && cfg.key);

function requireConfigured(cfg) {
  if (!isConfigured(cfg)) {
    throw new Error('not configured: set APPROVAL_HUB_URL, APPROVAL_HUB_ID and APPROVAL_HUB_KEY (or write the config file; see `approve register --help`)');
  }
}

// ───────────────────────── hub client ─────────────────────────

const basic = (cfg) => `Basic ${Buffer.from(`${cfg.hubId}:${cfg.key}`).toString('base64')}`;

/** One HTTP call. Throws only on network failure/timeout; HTTP errors come back as {status, body}. */
export async function call(cfg, method, path, body, { timeoutMs = 10_000, retries = 0, auth = true, headers = {} } = {}) {
  let lastErr;
  for (let i = 0; i <= retries; i++) {
    try {
      const res = await (cfg.fetch ?? fetch)(cfg.url + path, {
        method,
        headers: {
          'user-agent': `unstick-cli/${VERSION}`,
          ...(auth ? { authorization: basic(cfg) } : {}),
          ...(body !== undefined ? { 'content-type': 'application/json' } : {}),
          ...headers,
        },
        body: body !== undefined ? JSON.stringify(body) : undefined,
        signal: AbortSignal.timeout(timeoutMs),
      });
      const text = await res.text();
      let json;
      try {
        json = text ? JSON.parse(text) : {};
      } catch {
        json = { error: { code: 'bad_response', message: clip(text, 200) } };
      }
      if ([502, 503, 504].includes(res.status) && i < retries) {
        await sleep(300 * 2 ** i);
        continue;
      }
      const ra = Number(res.headers.get('retry-after'));
      return { status: res.status, body: json, retryAfter: Number.isFinite(ra) && ra > 0 ? ra : undefined };
    } catch (e) {
      lastErr = e;
      if (i < retries) await sleep(300 * 2 ** i);
    }
  }
  throw lastErr;
}

const errText = (r) => `${r.status} ${r.body?.error?.code ?? ''} ${r.body?.error?.message ?? ''}`.trim();

async function cancelAsk(cfg, id, reason) {
  try {
    const r = await call(cfg, 'POST', `/v1/asks/${id}/cancel`, { reason }, { timeoutMs: 3000 });
    return r.status === 200;
  } catch {
    return false;
  }
}

/**
 * Long-poll one ask until it is no longer pending. Returns {ask} when it settled, or {gone: why} when we gave up
 * (outage longer than `maxOutageSec`, auth/permission failure, someone else is waiting, local deadline).
 * Never throws: callers decide what "gave up" means (a hook: print nothing; `ask`: exit 3).
 */
export async function awaitAsk(cfg, id, { deadlineMs, waiter, stopped = () => false, log = () => {} }) {
  let outageSince = 0;
  let backoff = 300;
  while (!stopped()) {
    if (Date.now() > deadlineMs) return { gone: 'deadline' };
    let r;
    try {
      r = await call(cfg, 'GET', `/v1/asks/${id}?wait=${cfg.waitSec}&waiter=${waiter}`, undefined, { timeoutMs: (cfg.waitSec + 15) * 1000 });
    } catch (e) {
      r = { status: 0, body: { error: { message: e.message } } };
    }
    if (r.status === 200) {
      outageSince = 0;
      backoff = 300;
      if (r.body.status !== 'pending') return { ask: r.body };
      continue; // long-poll window elapsed; ask again
    }
    if (r.status === 0 || r.status >= 500) {
      outageSince ||= Date.now();
      if (Date.now() - outageSince > cfg.maxOutageSec * 1000) return { gone: 'outage' };
      await sleep(backoff);
      backoff = Math.min(backoff * 2, 5000);
      continue;
    }
    if (r.status === 429) {
      await sleep(Math.min((r.retryAfter ?? 5) * 1000, 15_000));
      continue;
    }
    log(`hub said ${errText(r)} while waiting`);
    return { gone: `http_${r.status}` };
  }
  return { gone: 'stopped' };
}

// ───────────────────────── local state: off switch + pending files ─────────────────────────

/** `approve off` — a plain file, so it works with the hub down and costs zero network. */
export function isOff(cfg, now = Date.now()) {
  const f = join(cfg.stateDir, 'off');
  if (!existsSync(f)) return false;
  const until = Number(readFileSync(f, 'utf8').trim());
  if (Number.isFinite(until) && until > 0 && until < now) {
    rmSync(f, { force: true });
    return false;
  }
  return true;
}

export function parseDuration(s) {
  const m = /^(\d+)\s*(s|m|h|d)?$/.exec(s ?? '');
  if (!m) throw new Error('--for expects e.g. 30m, 2h, 1d');
  return Number(m[1]) * { s: 1e3, m: 6e4, h: 36e5, d: 864e5 }[m[2] ?? 'm'];
}

const pendingDir = (cfg) => join(cfg.stateDir, 'pending');
const safeName = (s) => String(s ?? '').replace(/[^\w.-]/g, '_').slice(0, 64) || '_';

/**
 * Pending files let PostToolUse / Stop / SessionEnd answer "is anything of mine waiting?" without any network
 * call. One file per outstanding hook ask: {session, corr, ask_id (null until the hub answered the create), …}.
 */
function writePending(cfg, rec) {
  mkdirSync(pendingDir(cfg), { recursive: true, mode: 0o700 });
  const file = join(pendingDir(cfg), `${safeName(rec.session)}.${rec.corr.slice(0, 12)}.${hex(4)}.json`);
  rewritePending(file, rec);
  return file;
}

function rewritePending(file, rec) {
  const tmp = `${file}.${hex(3)}.tmp`;
  writeFileSync(tmp, JSON.stringify(rec), { mode: 0o600 });
  renameSync(tmp, file);
}

function readPending(cfg, session) {
  const dir = pendingDir(cfg);
  if (!existsSync(dir)) return [];
  const prefix = `${safeName(session)}.`;
  const out = [];
  for (const name of readdirSync(dir)) {
    if (!name.endsWith('.json') || !name.startsWith(prefix)) continue;
    try {
      const rec = JSON.parse(readFileSync(join(dir, name), 'utf8'));
      if (rec && rec.session === session) out.push({ file: join(dir, name), rec });
    } catch {
      /* half-written or foreign file: ignore */
    }
  }
  return out;
}

const dropPending = (file) => {
  rmSync(file, { force: true });
  rmSync(`${file}.done`, { force: true });
};

/** Files whose ask can no longer be pending (its hook process is long gone) are tidied up on every hook run. */
function gcPending(cfg, now = Date.now()) {
  const dir = pendingDir(cfg);
  if (!existsSync(dir)) return;
  for (const name of readdirSync(dir)) {
    const file = join(dir, name);
    try {
      const rec = name.endsWith('.json') ? JSON.parse(readFileSync(file, 'utf8')) : null;
      const stale = rec ? now > Number(rec.deadline) + 60_000 : now - statSync(file).mtimeMs > 3_600_000;
      if (stale) dropPending(file);
    } catch {
      try {
        if (now - statSync(file).mtimeMs > 3_600_000) rmSync(file, { force: true });
      } catch {
        /* raced with another hook run */
      }
    }
  }
}

// ───────────────────────── hook input → ask ─────────────────────────

const EDIT_TOOLS = new Set(['Edit', 'Write', 'MultiEdit', 'NotebookEdit']);
const short = (s, n = 70) => clip(String(s ?? '').replace(/\s+/g, ' ').trim(), n);

/** Turn a tool call (Claude Code / Codex shape) into the hub's structured `action`. */
export function actionFromTool(tool, input, cwd) {
  const ti = input && typeof input === 'object' ? input : {};
  if (tool === 'Bash') return { kind: 'bash', tool, command: clip(String(ti.command ?? ''), 50_000), cwd, detail: ti.description };
  if (tool === 'apply_patch') {
    const patch = typeof ti.command === 'string' ? ti.command : JSON.stringify(ti);
    const files = [...patch.matchAll(/^\*\*\* (Add|Update|Delete) File: (.+)$/gm)].map((m) => `${m[1]} ${m[2]}`);
    return { kind: 'patch', tool, command: files.length ? files.join(', ') : 'apply_patch', cwd, detail: clip(patch, 6000) };
  }
  if (EDIT_TOOLS.has(tool)) {
    const file = ti.file_path ?? ti.notebook_path ?? '';
    const body = ti.content ?? ti.new_string ?? ti.new_source ?? (ti.edits ? JSON.stringify(ti.edits) : '');
    return { kind: 'patch', tool, command: file, cwd, detail: clip(String(body), 1500) };
  }
  return { kind: 'tool', tool, cwd, detail: clip(JSON.stringify(ti), 2000) };
}

/** Stable JSON (sorted keys) so the same tool input always hashes the same. */
export function canonical(v) {
  if (Array.isArray(v)) return `[${v.map(canonical).join(',')}]`;
  if (v && typeof v === 'object') return `{${Object.keys(v).sort().map((k) => `${JSON.stringify(k)}:${canonical(v[k])}`).join(',')}}`;
  return JSON.stringify(v) ?? 'null';
}

/**
 * Correlation key between a PermissionRequest and the PostToolUse of the same call. PermissionRequest carries no
 * tool_use_id (M0 F4), but both events carry the same session_id, tool_name and byte-identical tool_input.
 */
export const corrKey = (input) => sha(`${input.session_id ?? ''}\0${input.tool_name ?? ''}\0${canonical(input.tool_input ?? null)}`).slice(0, 32);

const agentLabel = (source, cfg) => cfg.agent || `${source}@${hostname().split('.')[0]}`;

export function buildAskFromHook(input, { source, cfg }) {
  const tool = input.tool_name ?? 'unknown';
  const action = actionFromTool(tool, input.tool_input, input.cwd);
  const subject = action.kind === 'bash' || action.kind === 'patch' ? action.command : tool;
  const label = agentLabel(source, cfg);
  return {
    type: 'approval',
    source: 'hook',
    title: `${tool}: ${short(subject)}`,
    body: input.cwd ? `${label} · ${basename(input.cwd)}` : label,
    action,
    thread: input.session_id,
    corr: corrKey(input),
    idempotency_key: `hook-${hex(12)}`, // per invocation: safe to retry a create, never confuses two separate calls
    ttl_sec: cfg.ttl,
    max_total_sec: cfg.ttl + 30,
    require_delivery: true, // nobody reachable → fail fast, the local prompt is already up
    ...(cfg.graceSec !== undefined ? { push_after_sec: cfg.graceSec } : {}),
    meta: { agent: label, tool },
  };
}

const hookOut = (decision) => JSON.stringify({ hookSpecificOutput: { hookEventName: 'PermissionRequest', decision } });

const REASON_TEXT = {
  scope: 'the scope is too broad; propose something narrower',
  args: 'the command or arguments look wrong; fix them before asking again',
  env: 'this is the wrong environment or target; double-check where it should run',
};

export function declineMessage(answer) {
  const parts = ['The user declined this action from their phone/watch (Unstick).'];
  if (answer.reason && REASON_TEXT[answer.reason]) parts.push(`Reason: ${REASON_TEXT[answer.reason]}.`);
  const c = typeof answer.comment === 'string' ? answer.comment.replace(/\s+/g, ' ').trim() : '';
  if (c) parts.push(`The user said: "${clip(c, 500)}"`);
  parts.push('Do not retry it unchanged or work around it; adjust, or ask the user how to proceed.');
  return parts.join(' ');
}

/**
 * Pure mapping, hub result → hook stdout. '' means "no opinion": the harness uses its local prompt.
 * Only an explicit human accept/decline produces output. `interrupt` is Claude-only (Codex rejects it) and only
 * when the person chose "decline and stop".
 */
export function decisionToHookOutput(ask, { source }) {
  if (!ask || ask.status !== 'answered' || !ask.answer) return '';
  if (ask.type !== undefined && ask.type !== 'approval') return ''; // a notice the hub auto-completed is not a permission
  const a = ask.answer;
  if (a.human !== true) return ''; // only a person's answer counts; anything that does not positively say so (system transitions, future answer kinds) is no opinion
  if (a.action === 'accept') return hookOut({ behavior: 'allow' });
  if (a.action === 'decline') {
    const d = { behavior: 'deny', message: declineMessage(a) };
    if (source === 'claude-code' && a.stop === true) d.interrupt = true;
    return hookOut(d);
  }
  return ''; // defer, or anything unknown
}

// ───────────────────────── hook runners ─────────────────────────

const SIGNALS = ['SIGINT', 'SIGTERM', 'SIGHUP'];

/** PermissionRequest hook. `signals: true` only for the real process (tests drive the pure path). */
/** Tools that belong to the hub itself (its MCP server, M3). A permission question about asking a human is never itself put to a human. */
export const SELF_TOOLS = /^mcp__(?:approval-hub|unstick)__/;

export async function runPermissionHook(source, { stdin, cfg, log = (m) => console.error(`approve: ${m}`), signals = false }) {
  let input;
  try {
    input = JSON.parse(stdin || '{}');
  } catch {
    log('hook input is not JSON; stepping aside');
    return '';
  }
  if (!input || typeof input !== 'object' || Array.isArray(input) || typeof input.tool_name !== 'string' || !input.tool_name) return ''; // not a tool-permission payload: never invent a question
  if (input.hook_event_name && input.hook_event_name !== 'PermissionRequest') return '';
  if (SELF_TOOLS.test(input.tool_name)) return ''; // A16: the hub's own tools ask the human themselves; wrapping them would ask twice about asking
  if (isOff(cfg)) return '';
  if (!isConfigured(cfg)) {
    log('not configured; stepping aside (local prompt only)');
    return '';
  }
  gcPending(cfg);

  const body = buildAskFromHook(input, { source, cfg });
  // The pending file exists BEFORE the create call: a PostToolUse that lands while the create is still in flight
  // (you answered locally within milliseconds) leaves a ".done" marker instead of finding nothing.
  const rec = { v: 1, session: input.session_id ?? '', corr: body.corr, tool: input.tool_name, ask_id: null, pid: process.pid, created: Date.now(), deadline: Date.now() + (cfg.ttl + 30) * 1000 };
  let file;
  try {
    file = writePending(cfg, rec);
  } catch (e) {
    log(`cannot write pending file (${e.message}); continuing without local-answer cleanup`);
  }
  const finish = (out) => {
    if (file) dropPending(file);
    return out;
  };

  let created;
  try {
    created = await call(cfg, 'POST', '/v1/asks', body, { retries: 1, timeoutMs: cfg.createTimeoutMs });
  } catch (e) {
    log(`hub unreachable (${e.message}); local prompt only`);
    return finish('');
  }
  if (created.status !== 201 && created.status !== 200) {
    log(`hub said ${errText(created)}; local prompt only`);
    return finish('');
  }
  const id = created.body.id;
  const code = created.body.binding_code;
  if (created.body.status !== 'pending') return finish(decisionToHookOutput(created.body, { source })); // e.g. a deduplicated, already-settled ask

  const deadlineMs = Date.parse(created.body.expires_at) + 5000;
  if (file) {
    try {
      rewritePending(file, { ...rec, ask_id: id, deadline: deadlineMs });
    } catch (e) {
      log(`cannot update pending file (${e.message})`);
    }
    if (existsSync(`${file}.done`)) {
      await cancelAsk(cfg, id, 'answered_locally'); // answered locally before we even heard back
      return finish('');
    }
  }

  let stopped = false;
  const handlers = [];
  if (signals) {
    for (const sig of SIGNALS) {
      const h = async () => {
        stopped = true;
        // F3: the harness sends SIGTERM when you answer locally with "deny", when the hook times out, or on /exit.
        await cancelAsk(cfg, id, sig === 'SIGTERM' ? 'answered_locally' : 'agent');
        if (file) dropPending(file);
        process.exit(0);
      };
      process.once(sig, h);
      handlers.push([sig, h]);
    }
  }
  try {
    if (code) log(`waiting for your phone/watch — check code ${code} (local prompt still works)`);
    const r = await awaitAsk(cfg, id, { deadlineMs, waiter: `cli-${process.pid}-${hex(3)}`, stopped: () => stopped, log });
    if (!r.ask) {
      // We stopped caring (outage, auth, deadline). Best effort: tell the hub so the phone doesn't keep a stale prompt.
      if (r.gone === 'deadline' || r.gone === 'outage') await cancelAsk(cfg, id, 'agent_gone');
      return '';
    }
    return decisionToHookOutput(r.ask, { source });
  } finally {
    for (const [sig, h] of handlers) process.removeListener(sig, h);
    if (file) dropPending(file);
  }
}

/** PostToolUse: the tool ran, so whoever answered, the question is settled. Cancel the phone's copy. Zero network if nothing is pending. */
export async function runPostToolUse({ stdin, cfg, log = (m) => console.error(`approve: ${m}`) }) {
  let input;
  try {
    input = JSON.parse(stdin || '{}');
  } catch {
    return;
  }
  if (!input || typeof input !== 'object' || !input.session_id) return;
  const matches = readPending(cfg, input.session_id).filter((p) => p.rec.corr === corrKey(input));
  if (!matches.length) return;
  matches.sort((a, b) => b.rec.created - a.rec.created); // ambiguity (same call twice): the newest one is the one on screen
  const { file, rec } = matches[0];
  if (!rec.ask_id) {
    writeFileSync(`${file}.done`, ''); // the hook hasn't heard back from create yet; it will cancel itself
    return;
  }
  if (!isConfigured(cfg)) return;
  const ok = await cancelAsk(cfg, rec.ask_id, 'answered_locally');
  if (!ok) log('could not reach the hub to withdraw the phone prompt; it will expire on its own');
  dropPending(file);
}

/** Stop / SessionEnd: the session is over, withdraw everything it still has waiting. */
export async function runSessionEnd({ stdin, cfg }) {
  let input;
  try {
    input = JSON.parse(stdin || '{}');
  } catch {
    return;
  }
  if (!input || typeof input !== 'object' || !input.session_id) return;
  const pending = readPending(cfg, input.session_id);
  if (!pending.length || !isConfigured(cfg)) return;
  await Promise.all(pending.map(async ({ file, rec }) => {
    if (rec.ask_id) await cancelAsk(cfg, rec.ask_id, 'session_ended');
    dropPending(file);
  }));
}

// ───────────────────────── commands ─────────────────────────

const HELP = `approve — Unstick client (ask a human on their phone/watch; the agent carries on)

  approve ask --title T [--body B] [--command C | --detail D | --tool N] [--kind bash|patch|tool|other] [--cwd P]
              [--risk low|medium|high] [--ttl 300] [--thread S] [--json]
  approve ask --title T --choice "Red,Green,Blue" [--multi]       pick from options (or repeat --option LABEL)
  approve ask --title T --text [--max-len 200]                    free-text answer
  approve notify --title T [--body B] [--level info|warn|urgent]
  approve hook claude|claude-post|claude-stop|codex               harness hook adapters (always exit 0)
  approve off [--for 2h] | approve on                             step aside / come back (local, no network)
  approve away on [--for 2h] | approve away off                   away from the computer: push without the grace period
  approve status | approve doctor
  approve register --url URL [--device-name N] [--token T] [--force]   sign up on a hub and write the config file

ask exit codes: 0 approved/answered, 1 declined, 2 no answer (expired/cancelled/deferred), 3 error`;

const EXIT = { ok: 0, declined: 1, none: 2, error: 3 };

function parseOr(args, options) {
  return parseArgs({ args, options, allowPositionals: true }).values;
}

async function cmdAsk(cfg, rest) {
  requireConfigured(cfg);
  const v = parseOr(rest, {
    title: { type: 'string' }, body: { type: 'string' }, command: { type: 'string' }, detail: { type: 'string' }, kind: { type: 'string' },
    tool: { type: 'string' }, cwd: { type: 'string' }, risk: { type: 'string' }, ttl: { type: 'string' }, thread: { type: 'string' },
    choice: { type: 'string' }, option: { type: 'string', multiple: true }, multi: { type: 'boolean' }, text: { type: 'boolean' },
    'max-len': { type: 'string' }, json: { type: 'boolean' },
  });
  if (!v.title) throw new Error('--title is required');
  const labels = [...(v.choice ? v.choice.split(',').map((s) => s.trim()).filter(Boolean) : []), ...(v.option ?? [])];
  const type = v.text ? 'text' : labels.length ? 'choice' : 'approval';
  const ttl = intOr(v.ttl, cfg.ttl, 10, 86_400);
  const body = {
    type,
    source: 'api',
    title: v.title,
    body: v.body,
    risk: v.risk,
    thread: v.thread,
    ttl_sec: ttl,
    idempotency_key: `cli-${hex(12)}`,
    meta: { agent: agentLabel('cli', cfg) },
  };
  if (type === 'approval') {
    body.action = { kind: v.kind ?? 'other', tool: v.tool, command: v.command, cwd: v.cwd ?? process.cwd(), detail: v.detail ?? (!v.command && !v.tool ? v.title : undefined) };
  } else if (type === 'choice') {
    body.options = labels.map((label, i) => ({ id: `o${i + 1}`, label }));
    body.multi = v.multi === true;
  } else {
    body.text = { max_len: intOr(v['max-len'], 200, 1, 1000) };
  }

  const created = await call(cfg, 'POST', '/v1/asks', body, { retries: 2 });
  if (![200, 201].includes(created.status)) throw new Error(`hub rejected the question: ${errText(created)}`);
  let stopped = false;
  const id = created.body.id;
  if (!v.json && created.body.binding_code) console.error(`waiting for ${id} (check code ${created.body.binding_code}, ${ttl}s)…`);
  const handlers = SIGNALS.map((sig) => {
    const h = async () => {
      stopped = true;
      await cancelAsk(cfg, id, 'agent');
      process.exit(130);
    };
    process.once(sig, h);
    return [sig, h];
  });
  let r;
  try {
    r = created.body.status !== 'pending'
      ? { ask: created.body }
      : await awaitAsk(cfg, id, { deadlineMs: Date.parse(created.body.expires_at) + 5000, waiter: `cli-${process.pid}-${hex(3)}`, stopped: () => stopped, log: (m) => console.error(`approve: ${m}`) });
  } finally {
    for (const [sig, h] of handlers) process.removeListener(sig, h);
  }
  if (!r.ask) throw new Error(`lost contact with the hub (${r.gone}); the question may still be pending: ${id}`);
  const ask = r.ask;
  if (v.json) console.log(JSON.stringify(ask));
  if (ask.status !== 'answered' || !ask.answer || ask.answer.action === 'defer') {
    if (!v.json) console.log(ask.status === 'answered' ? 'deferred' : ask.status);
    return EXIT.none;
  }
  const a = ask.answer;
  if (a.action === 'decline') {
    if (!v.json) console.log(`declined${a.comment ? `: ${a.comment}` : ''}`);
    return EXIT.declined;
  }
  if (!v.json) {
    if (type === 'approval') console.log(`approved${a.comment ? `: ${a.comment}` : ''}`);
    else if (type === 'choice') for (const oid of a.option_ids ?? []) console.log(body.options.find((o) => o.id === oid)?.label ?? oid);
    else console.log(a.text ?? '');
  }
  return EXIT.ok;
}

async function cmdNotify(cfg, rest) {
  requireConfigured(cfg);
  const v = parseOr(rest, { title: { type: 'string' }, body: { type: 'string' }, level: { type: 'string' }, thread: { type: 'string' } });
  if (!v.title) throw new Error('--title is required');
  const r = await call(cfg, 'POST', '/v1/notify', { title: v.title, body: v.body, level: v.level ?? 'info', thread: v.thread, source: 'api', idempotency_key: `cli-${hex(12)}`, meta: { agent: agentLabel('cli', cfg) } }, { retries: 2 });
  if (![200, 201].includes(r.status)) throw new Error(`hub rejected the notification: ${errText(r)}`);
  console.log(r.body.id);
  return EXIT.ok;
}

async function cmdAway(cfg, rest) {
  requireConfigured(cfg);
  const which = rest[0];
  if (!['on', 'off'].includes(which)) throw new Error('usage: approve away on [--for 2h] | approve away off');
  const v = parseOr(rest.slice(1), { for: { type: 'string' } });
  const body = { away: which === 'on' };
  if (which === 'on' && v.for) body.for_sec = Math.round(parseDuration(v.for) / 1000);
  const r = await call(cfg, 'PUT', '/v1/presence', body, { retries: 1 });
  if (r.status !== 200) throw new Error(`hub said ${errText(r)}`);
  console.log(r.body.away ? `away: questions go to your phone immediately${r.body.away_until ? ` until ${r.body.away_until}` : ''}` : 'back at the computer: your phone is notified only after the grace period');
  return EXIT.ok;
}

async function cmdStatus(cfg) {
  requireConfigured(cfg);
  cfg.warnings.forEach((w) => console.error(`approve: warning: ${w}`));
  const r = await call(cfg, 'GET', '/v1/me', undefined, { retries: 1 });
  if (r.status !== 200) throw new Error(`hub said ${errText(r)}`);
  const m = r.body;
  console.log(`ok  ${cfg.url}  hub ${m.hub_id}  key "${m.key?.name}" (${m.key?.scope}${m.key?.paused ? ', PAUSED' : ''})`);
  console.log(`    account: ${m.paused ? 'PAUSED (hooks fall back to the local prompt)' : 'active'} · ${m.away ? 'away' : 'at the computer'} · local switch: ${isOff(cfg) ? 'OFF' : 'on'} · channels: ${(m.notifiers ?? []).join(', ') || 'none'}`);
  return EXIT.ok;
}

async function cmdDoctor(cfg, env) {
  const lines = [];
  let bad = 0;
  const ok = (m) => lines.push(`✓ ${m}`);
  const no = (m) => {
    bad++;
    lines.push(`✗ ${m}`);
  };
  const note = (m) => lines.push(`• ${m}`);

  const major = Number(process.versions.node.split('.')[0]);
  major >= 18 ? ok(`node ${process.versions.node}`) : no(`node ${process.versions.node} is too old (need >= 18)`);
  existsSync(cfg.configFile) ? ok(`config file ${cfg.configFile}`) : note(`no config file at ${cfg.configFile} (environment variables only)`);
  cfg.warnings.forEach((w) => no(w));
  if (!isConfigured(cfg)) {
    no('not configured: need url, hub_id and key (env APPROVAL_HUB_URL / APPROVAL_HUB_ID / APPROVAL_HUB_KEY, or the config file)');
  } else {
    if (/^http:\/\//.test(cfg.url) && !/^http:\/\/(localhost|127\.|\[::1\])/.test(cfg.url)) no('url is plain http to a remote host: your key would travel in clear text; use https');
    try {
      const cap = await call(cfg, 'GET', '/v1/capabilities', undefined, { auth: false, timeoutMs: 5000 });
      cap.status === 200 ? ok(`hub reachable (api ${cap.body.api}, sign-ups ${cap.body.registration})`) : no(`hub answered ${cap.status} on /v1/capabilities`);
      const me = await call(cfg, 'GET', '/v1/me', undefined, { timeoutMs: 5000 });
      if (me.status === 200) {
        ok(`credentials accepted: hub ${me.body.hub_id}, key "${me.body.key?.name}" (${me.body.key?.scope})`);
        if (me.body.paused) note('account is PAUSED on the hub: hooks fall back to the local prompt');
        if (me.body.key?.paused) no('this key is paused: asks are refused');
        if (!(me.body.notifiers ?? []).length) no('the hub has no push channel configured');
      } else no(`credentials rejected: ${errText(me)}`);
    } catch (e) {
      no(`cannot reach ${cfg.url}: ${e.message}`);
    }
  }
  isOff(cfg) ? note('local switch is OFF (`approve on` to re-enable)') : ok('local switch is on');

  const claude = join(cfg.home, '.claude', 'settings.json');
  if (existsSync(claude)) {
    const text = readFileSync(claude, 'utf8');
    const has = (needle) => text.includes(needle);
    const hasMain = /approve hook claude(?![-\w])/.test(text);
    hasMain ? ok('Claude Code: PermissionRequest hook found in ~/.claude/settings.json') : note('Claude Code: no `approve hook claude` in ~/.claude/settings.json (may be configured per project; see integrations/claude-code/settings.snippet.json)');
    if (/"Bash\(\s*(?:\S*\/)?approve[^"]*\)"/.test(text)) {
      note('⚠ ~/.claude/settings.json has an allow rule for the `approve` command. Agents could then run `approve` without asking you; remove it (the hooks do not need it).');
    }
    if (hasMain) {
      has('approve hook claude-post') || note('Claude Code: add the PostToolUse hook (`approve hook claude-post`) so answering locally withdraws the phone prompt');
      has('approve hook claude-stop') || note('Claude Code: add the Stop/SessionEnd hook (`approve hook claude-stop`) to withdraw leftovers when a session ends');
    }
  } else note('Claude Code: ~/.claude/settings.json not found');
  const codex = join(cfg.home, '.codex', 'config.toml');
  if (existsSync(codex) && readFileSync(codex, 'utf8').includes('approve hook codex')) {
    note('Codex: hook declared. Codex SILENTLY skips hooks you have not trusted — run /hooks in Codex and trust it (again after any change to the command)');
  } else note('Codex: no `approve hook codex` in ~/.codex/config.toml');
  note('In Claude Code auto mode, calls the classifier allows are never asked, so they never reach your phone — by design');

  console.log(lines.join('\n'));
  void env;
  return bad ? EXIT.error : EXIT.ok;
}

/** Environment variables an agent harness sets for the commands it runs. */
export const looksLikeAgent = (env) => Object.keys(env).some((k) => /^(CLAUDECODE$|CLAUDE_CODE_|CODEX_)/.test(k));

async function cmdRegister(cfg, rest, env) {
  const v = parseOr(rest, { url: { type: 'string' }, 'device-name': { type: 'string' }, token: { type: 'string' }, force: { type: 'boolean' }, 'agent-name': { type: 'string' }, 'show-device-credential': { type: 'boolean' } });
  // Sign-up creates an account and rewrites the config that every hook trusts. A prompt-injected agent that can run
  // this command could point the hooks at an account it controls and approve its own actions, so only a person at a
  // terminal may do it. (Scripts/CI can opt in explicitly.)
  const person = process.stdin.isTTY && process.stdout.isTTY && !looksLikeAgent(env);
  if (!person && env.APPROVAL_HUB_ALLOW_REGISTER !== '1') {
    throw new Error('`approve register` must be run by a person in a terminal, not by an agent or a script: it creates an account and rewrites the config your hooks trust (set APPROVAL_HUB_ALLOW_REGISTER=1 to override for CI)');
  }
  const url = (v.url ?? cfg.url).replace(/\/+$/, '');
  if (!url) throw new Error('--url is required');
  if (existsSync(cfg.configFile) && !v.force) throw new Error(`${cfg.configFile} already exists; use --force to replace it`);
  const probe = { ...cfg, url };
  const r = await call(probe, 'POST', '/v1/register', { device_name: v['device-name'] ?? hostname().split('.')[0] }, { auth: false, headers: v.token ? { 'x-register-token': v.token } : {} });
  if (r.status !== 201) throw new Error(`hub refused sign-up: ${errText(r)}`);
  mkdirSync(cfg.dir, { recursive: true, mode: 0o700 });
  const conf = { url, hub_id: r.body.hub_id, key: r.body.agent_key.secret, agent: v['agent-name'] ?? `claude-code@${hostname().split('.')[0]}`, ttl: 300 };
  writeFileSync(cfg.configFile, `${JSON.stringify(conf, null, 2)}\n`, { mode: 0o600 });
  chmodSync(cfg.configFile, 0o600);
  console.log(`signed up: hub ${r.body.hub_id}\nagent key saved to ${cfg.configFile} (mode 600). It can ask and notify, but never answer.`);
  if (v['show-device-credential']) {
    console.log(`\nDEVICE CREDENTIAL (shown once — this belongs on your phone, NOT on agent machines):\n${r.body.device.credential}`);
  } else {
    console.log('\nA device credential (the thing that can ANSWER questions) was created but not shown: it must never sit on a machine that runs agents. The app creates its own account; use --show-device-credential only for development.');
  }
  void env;
  return EXIT.ok;
}

/** Reads a hook payload. UTF-8 is decoded across chunk boundaries (a multibyte character can straddle two chunks). */
export async function readStdin(stream = process.stdin, timeoutMs = 10_000) {
  if (stream.isTTY) return '';
  stream.setEncoding?.('utf8');
  let timer;
  try {
    return await Promise.race([
      (async () => {
        let s = '';
        for await (const c of stream) s += c;
        return s;
      })(),
      new Promise((resolve) => {
        timer = setTimeout(() => resolve(''), timeoutMs);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

export async function main(argv, env = process.env, { stdin } = {}) {
  const [cmd, ...rest] = argv;
  if (!cmd || cmd === '-h' || cmd === '--help' || cmd === 'help') {
    console.log(HELP);
    return cmd ? 0 : 3;
  }
  if (cmd === '--version' || cmd === '-v') {
    console.log(VERSION);
    return 0;
  }

  // Hooks: never throw, never block, always exit 0 — the decision (or the absence of one) is in stdout.
  if (cmd === 'hook') {
    try {
      const which = rest[0];
      const cfg = loadConfig(env);
      const input = stdin ?? (await readStdin());
      if (which === 'claude' || which === 'codex') {
        const out = await runPermissionHook(which === 'claude' ? 'claude-code' : 'codex', { stdin: input, cfg, signals: true });
        if (out) process.stdout.write(out);
      } else if (which === 'claude-post') await runPostToolUse({ stdin: input, cfg });
      else if (which === 'claude-stop') await runSessionEnd({ stdin: input, cfg });
      else console.error('approve: usage: approve hook claude|claude-post|claude-stop|codex');
    } catch (e) {
      console.error(`approve: ${e.message}; stepping aside`);
    }
    return 0;
  }

  // Local-only switch: must work with no config and no network.
  if (cmd === 'off' || cmd === 'on') {
    const cfg = loadConfig(env);
    if (cmd === 'on') {
      rmSync(join(cfg.stateDir, 'off'), { force: true });
      console.log('on: questions the agent would ask you can reach your phone again');
      return 0;
    }
    const v = parseOr(rest, { for: { type: 'string' } });
    mkdirSync(cfg.stateDir, { recursive: true, mode: 0o700 });
    writeFileSync(join(cfg.stateDir, 'off'), v.for ? String(Date.now() + parseDuration(v.for)) : '0');
    console.log(v.for ? `off for ${v.for}: hooks step aside, you get the normal local prompts` : 'off until `approve on`: hooks step aside, you get the normal local prompts');
    return 0;
  }

  try {
    const cfg = loadConfig(env);
    if (cmd === 'ask') return await cmdAsk(cfg, rest);
    if (cmd === 'notify') return await cmdNotify(cfg, rest);
    if (cmd === 'away') return await cmdAway(cfg, rest);
    if (cmd === 'status') return await cmdStatus(cfg);
    if (cmd === 'doctor') return await cmdDoctor(cfg, env);
    if (cmd === 'register') return await cmdRegister(cfg, rest, env);
    console.error(HELP);
    return EXIT.error;
  } catch (e) {
    console.error(`approve: ${e.message}`);
    return EXIT.error;
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main(process.argv.slice(2)).then((code) => process.exit(code));
}

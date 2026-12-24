import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { PassThrough } from 'node:stream';
import { dirname, join } from 'node:path';
import { after, before, describe, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { closeAll, sleep, startHub, until } from '../../server/test/helpers.mjs';
import {
  actionFromTool, awaitAsk, buildAskFromHook, canonical, corrKey, decisionToHookOutput, declineMessage, isOff,
  loadConfig, looksLikeAgent, parseDuration, readStdin, runPermissionHook, runPostToolUse, runSessionEnd,
} from '../approve.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const CLI = join(HERE, '..', 'approve.mjs');
const ROOT = join(HERE, '..', '..');
const base = process.env.CLAUDE_JOB_DIR ? join(process.env.CLAUDE_JOB_DIR, 'tmp') : tmpdir();
mkdirSync(base, { recursive: true });

// ───────────────────────── harness ─────────────────────────

const children = new Set();
const outputs = []; // everything any CLI process printed: scanned for leaked credentials at the end
const secrets = new Set();

after(async () => {
  for (const c of children) c.kill('SIGKILL'); // only processes this file started
  await closeAll();
});

function spawnCli(args, { env = {}, input } = {}) {
  const child = spawn(process.execPath, [CLI, ...args], { env: { PATH: process.env.PATH, ...env } });
  children.add(child);
  let stdout = '';
  let stderr = '';
  child.stdout.on('data', (c) => (stdout += c));
  child.stderr.on('data', (c) => (stderr += c));
  const t0 = Date.now();
  const done = new Promise((resolve) => {
    child.on('close', (code, signal) => {
      children.delete(child);
      outputs.push(stdout, stderr);
      resolve({ code, signal, stdout, stderr, ms: Date.now() - t0 });
    });
  });
  if (input !== undefined) child.stdin.end(typeof input === 'string' ? input : JSON.stringify(input));
  else child.stdin.end();
  return { child, done, stderr: () => stderr };
}
const run = (args, opts) => spawnCli(args, opts).done;
/** Waits until the process has said (on stderr) that it is waiting — the line is printed right after its signal handlers are installed. */
const waiting = (proc) => until(() => /check code/.test(proc.stderr()), 5000);

/** Real payloads captured from Claude Code (paths scrubbed): the PermissionRequest and the PostToolUse of the same call. */
const evidence = readFileSync(join(HERE, 'fixtures', 'claude-code-hooks.jsonl'), 'utf8').split('\n').filter(Boolean).map((l) => JSON.parse(l).input).filter(Boolean);
const REAL_PERM = evidence.find((i) => i.hook_event_name === 'PermissionRequest');
const REAL_POST = evidence.find((i) => i.hook_event_name === 'PostToolUse');

const perm = (session, command, extra = {}) => ({ ...REAL_PERM, session_id: session, tool_input: { command, description: 'test' }, ...extra });
const post = (session, command) => ({ ...REAL_POST, session_id: session, tool_input: { command, description: 'test' } });

let nextSession = 0;
const sid = () => `sess-${process.pid}-${++nextSession}`;

async function tenant(hub, { reachable = true, env = {} } = {}) {
  const t = await hub.signup({ reachable });
  const home = mkdtempSync(join(base, 'unstick-home-'));
  secrets.add(t.agent.key);
  secrets.add(t.device);
  const cliEnv = {
    HOME: home,
    APPROVAL_HUB_URL: t.base ?? hub.base, // t.base: only set with HUB_BIN, for a tenant that lives on the second (no push channel) hub process
    APPROVAL_HUB_ID: t.hubId,
    APPROVAL_HUB_KEY: t.agent.key,
    APPROVAL_HUB_WAIT_SEC: '2',
    APPROVAL_HUB_GRACE_SEC: '0',
    APPROVAL_HUB_MAX_OUTAGE_SEC: '2',
    ...env,
  };
  const stateDir = join(home, '.local', 'state', 'approval-hub');
  return {
    ...t,
    home,
    env: cliEnv,
    stateDir,
    pendingFiles: () => (existsSync(join(stateDir, 'pending')) ? readdirSync(join(stateDir, 'pending')) : []),
    /** asks the AGENT still sees as pending (includes ones still inside the grace period) */
    agentPending: async () => (await hub.api('GET', '/v1/asks?status=pending', { agent: t.agent })).body.asks,
    /** asks the PHONE can see (pushed only) */
    phonePending: async () => (await hub.api('GET', '/v1/asks?status=pending', { device: t.device })).body.asks,
  };
}

const hookOf = (which, t, payload, extraEnv = {}) => spawnCli(['hook', which], { env: { ...t.env, ...extraEnv }, input: payload });
const waitPhone = async (t, n = 1) => {
  await until(async () => (await t.phonePending()).length >= n, 5000);
  return t.phonePending();
};
/** `approve register` insists on a person at a terminal; tests are scripts, so they opt in explicitly. */
const OPT_IN = { APPROVAL_HUB_ALLOW_REGISTER: '1' };
const decision = (stdout) => JSON.parse(stdout).hookSpecificOutput.decision;

// ───────────────────────── pure helpers ─────────────────────────

describe('real payloads + correlation', () => {
  test('the evidence fixtures are what the tests assume', () => {
    assert.ok(REAL_PERM && REAL_POST, 'claude-code-hooks.jsonl must hold a PermissionRequest and a PostToolUse');
    assert.equal(REAL_PERM.hook_event_name, 'PermissionRequest');
    assert.equal(REAL_POST.hook_event_name, 'PostToolUse');
  });

  test('a real PermissionRequest and the real PostToolUse of the same call get the same correlation key', () => {
    assert.equal(REAL_PERM.session_id, REAL_POST.session_id);
    assert.equal(corrKey(REAL_PERM), corrKey(REAL_POST));
  });

  test('the key ignores property order but not content, session or tool', () => {
    const a = { session_id: 's', tool_name: 'Bash', tool_input: { command: 'ls', description: 'd' } };
    assert.equal(corrKey(a), corrKey({ tool_name: 'Bash', tool_input: { description: 'd', command: 'ls' }, session_id: 's' }));
    assert.notEqual(corrKey(a), corrKey({ ...a, tool_input: { command: 'ls -a', description: 'd' } }));
    assert.notEqual(corrKey(a), corrKey({ ...a, session_id: 't' }));
    assert.notEqual(corrKey(a), corrKey({ ...a, tool_name: 'Write' }));
    assert.equal(canonical({ b: [1, { d: 1, c: 2 }], a: null }), '{"a":null,"b":[1,{"c":2,"d":1}]}');
  });

  test('buildAskFromHook: a mirrored approval, never a gate', () => {
    const cfg = { ttl: 300, agent: '', graceSec: undefined };
    const b = buildAskFromHook(REAL_PERM, { source: 'claude-code', cfg });
    assert.equal(b.type, 'approval');
    assert.equal(b.source, 'hook');
    assert.equal(b.thread, REAL_PERM.session_id);
    assert.equal(b.corr, corrKey(REAL_PERM));
    assert.equal(b.action.kind, 'bash');
    assert.equal(b.action.command, REAL_PERM.tool_input.command);
    assert.equal(b.ttl_sec, 300);
    assert.equal(b.max_total_sec, 330);
    assert.equal(b.require_delivery, true);
    assert.equal('push_after_sec' in b, false, 'the grace period is the hub default unless configured');
    assert.match(b.idempotency_key, /^hook-[0-9a-f]{24}$/);
    assert.notEqual(b.idempotency_key, buildAskFromHook(REAL_PERM, { source: 'claude-code', cfg }).idempotency_key, 'one key per invocation');
    assert.equal(buildAskFromHook(REAL_PERM, { source: 'codex', cfg: { ...cfg, graceSec: 0 } }).push_after_sec, 0);
  });

  test('actionFromTool covers Bash, apply_patch, edits and unknown tools', () => {
    assert.deepEqual(actionFromTool('Bash', { command: 'ls', description: 'x' }, '/w'), { kind: 'bash', tool: 'Bash', command: 'ls', cwd: '/w', detail: 'x' });
    const p = actionFromTool('apply_patch', { command: '*** Begin Patch\n*** Update File: a.txt\n*** Add File: b.txt\n*** End Patch' }, '/w');
    assert.equal(p.kind, 'patch');
    assert.equal(p.command, 'Update a.txt, Add b.txt');
    assert.equal(actionFromTool('Write', { file_path: '/w/x', content: 'hi' }, '/w').command, '/w/x');
    assert.equal(actionFromTool('WebFetch', { url: 'https://x' }, '/w').kind, 'tool');
    assert.equal(actionFromTool('Bash', {}, '/w').command, '');
  });
});

describe('decision → hook output (only an explicit human answer prints anything)', () => {
  const ans = (answer, status = 'answered') => ({ status, answer: answer && { human: true, ...answer } }); // the hub marks a person's answer human:true

  test('accept → allow, identical shape for Claude Code and Codex', () => {
    for (const source of ['claude-code', 'codex']) {
      assert.deepEqual(JSON.parse(decisionToHookOutput(ans({ action: 'accept' }), { source })), {
        hookSpecificOutput: { hookEventName: 'PermissionRequest', decision: { behavior: 'allow' } },
      });
    }
  });

  test('decline → deny with a message; `interrupt` only for Claude Code and only when the human chose stop', () => {
    for (const source of ['claude-code', 'codex']) {
      const d = decision(decisionToHookOutput(ans({ action: 'decline', stop: false }), { source }));
      assert.equal(d.behavior, 'deny');
      assert.match(d.message, /declined/);
      assert.equal('interrupt' in d, false);
    }
    assert.equal(decision(decisionToHookOutput(ans({ action: 'decline', stop: true }), { source: 'claude-code' })).interrupt, true);
    assert.equal('interrupt' in decision(decisionToHookOutput(ans({ action: 'decline', stop: true }), { source: 'codex' })), false, 'Codex rejects interrupt');
  });

  test('decline carries the reason preset and the person\'s own words', () => {
    const m = declineMessage({ reason: 'scope', comment: 'only touch\nthe staging  bucket, "please"' });
    assert.match(m, /scope is too broad/);
    assert.match(m, /The user said: "only touch the staging bucket, "please""/);
    assert.match(m, /Do not retry it unchanged/);
    assert.doesNotMatch(declineMessage({}), /Reason:|The user said/);
    assert.match(declineMessage({ reason: 'args' }), /arguments look wrong/);
    assert.match(declineMessage({ reason: 'env' }), /wrong environment/);
    assert.doesNotMatch(declineMessage({ reason: 'bogus' }), /Reason:/);
  });

  test('everything else prints NOTHING: defer, expired, cancelled, superseded, undeliverable, pending, junk', () => {
    for (const source of ['claude-code', 'codex']) {
      assert.equal(decisionToHookOutput(ans({ action: 'defer' }), { source }), '');
      for (const status of ['expired', 'cancelled', 'superseded', 'undeliverable', 'pending']) assert.equal(decisionToHookOutput({ status, answer: null }, { source }), '', status);
      assert.equal(decisionToHookOutput({ status: 'expired', answer: { action: 'accept' } }, { source }), '', 'an answer on a non-answered ask is never honoured');
      assert.equal(decisionToHookOutput(ans({ action: 'maybe' }), { source }), '');
      assert.equal(decisionToHookOutput(ans(null), { source }), '');
      assert.equal(decisionToHookOutput({ status: 'answered', type: 'notify', answer: { action: 'accept', human: false } }, { source }), '', 'a delivered notice is not a permission');
      assert.equal(decisionToHookOutput({ status: 'answered', type: 'choice', answer: { action: 'accept', human: true } }, { source }), '', 'only approvals can allow');
      assert.equal(decisionToHookOutput({ status: 'answered', type: 'approval', answer: { action: 'accept', human: false } }, { source }), '', 'a system transition is not a person');
      assert.equal(decisionToHookOutput({ status: 'answered', type: 'approval', answer: { action: 'accept' } }, { source }), '', 'an answer that does not positively say a person gave it is no opinion');
      assert.equal(decisionToHookOutput({ status: 'answered', type: 'approval', answer: { action: 'decline', human: 'yes' } }, { source }), '');
      assert.equal(decisionToHookOutput(null, { source }), '');
      assert.equal(decisionToHookOutput(undefined, { source }), '');
    }
  });

  test('D0 guard: no "deny on timeout / deny on error" option survives in the source', () => {
    const src = readFileSync(CLI, 'utf8');
    assert.doesNotMatch(src, /onTimeout|onError|ON_TIMEOUT|ON_ERROR/);
    const cfg = loadConfig({ HOME: mkdtempSync(join(base, 'unstick-cfg-')), APPROVAL_HUB_ON_TIMEOUT: 'deny', APPROVAL_HUB_ON_ERROR: 'deny' });
    assert.equal('onTimeout' in cfg || 'onError' in cfg, false);
  });
});

describe('config + local switch', () => {
  const home = () => mkdtempSync(join(base, 'unstick-cfg-'));

  test('env wins over file; file is read from XDG/HOME; defaults are sane', () => {
    const h = home();
    const dir = join(h, '.config', 'approval-hub');
    mkdirSync(dir, { recursive: true });
    const file = join(dir, 'config.json');
    writeFileSync(file, JSON.stringify({ url: 'https://file.example/', hub_id: 'FILE-ID', key: 'ahk_file', agent: 'file-agent', ttl: 120, grace_sec: 10 }), { mode: 0o600 });
    let c = loadConfig({ HOME: h });
    assert.deepEqual([c.url, c.hubId, c.key, c.agent, c.ttl, c.graceSec], ['https://file.example', 'FILE-ID', 'ahk_file', 'file-agent', 120, 10]);
    assert.deepEqual(c.warnings, []);
    c = loadConfig({ HOME: h, APPROVAL_HUB_URL: 'http://env.example', APPROVAL_HUB_TTL: '60', APPROVAL_HUB_GRACE_SEC: '0' });
    assert.deepEqual([c.url, c.ttl, c.graceSec, c.key], ['http://env.example', 60, 0, 'ahk_file']);
    c = loadConfig({ HOME: home() });
    assert.deepEqual([c.url, c.ttl, c.graceSec, c.waitSec, c.maxOutageSec], ['', 300, undefined, 45, 60]);
  });

  test('garbage numbers fall back to defaults; a loose file mode is flagged; unparsable JSON throws', () => {
    const h = home();
    const c = loadConfig({ HOME: h, APPROVAL_HUB_TTL: 'soon', APPROVAL_HUB_GRACE_SEC: '-5', APPROVAL_HUB_WAIT_SEC: '9999' });
    assert.deepEqual([c.ttl, c.graceSec, c.waitSec], [300, undefined, 45]);
    const dir = join(h, '.config', 'approval-hub');
    mkdirSync(dir, { recursive: true });
    const file = join(dir, 'config.json');
    writeFileSync(file, '{}');
    chmodSync(file, 0o644);
    assert.match(loadConfig({ HOME: h }).warnings[0], /chmod 600/);
    writeFileSync(file, '{nope');
    assert.throws(() => loadConfig({ HOME: h }), /cannot parse/);
  });

  test('the off switch: indefinite, timed, expiring on its own', () => {
    const cfg = loadConfig({ HOME: home() });
    assert.equal(isOff(cfg), false);
    mkdirSync(cfg.stateDir, { recursive: true });
    writeFileSync(join(cfg.stateDir, 'off'), '0');
    assert.equal(isOff(cfg), true);
    writeFileSync(join(cfg.stateDir, 'off'), String(Date.now() + 60_000));
    assert.equal(isOff(cfg), true);
    writeFileSync(join(cfg.stateDir, 'off'), String(Date.now() - 1));
    assert.equal(isOff(cfg), false);
    assert.equal(existsSync(join(cfg.stateDir, 'off')), false, 'expired switch is tidied up');
  });

  test('readStdin decodes UTF-8 across chunk boundaries (a split multibyte character must not become U+FFFD)', async () => {
    const text = `${'€'.repeat(30_000)}日本語🙂${'€'.repeat(10)}`;
    const bytes = Buffer.from(text);
    const stream = new PassThrough();
    // chunks of 7 bytes: guaranteed to cut through 3- and 4-byte characters
    for (let i = 0; i < bytes.length; i += 7) stream.write(bytes.subarray(i, i + 7));
    stream.end();
    const got = await readStdin(stream, 5000);
    assert.equal(got.length, text.length);
    assert.equal(got.includes('\uFFFD'), false);
    assert.equal(got, text);
    assert.equal(await readStdin(Object.assign(new PassThrough(), { isTTY: true })), '');
  });

  test('looksLikeAgent recognises harness environments', () => {
    assert.equal(looksLikeAgent({ CLAUDECODE: '1' }), true);
    assert.equal(looksLikeAgent({ CLAUDE_CODE_ENTRYPOINT: 'cli' }), true);
    assert.equal(looksLikeAgent({ CODEX_SANDBOX: 'seatbelt' }), true);
    assert.equal(looksLikeAgent({ HOME: '/x', PATH: '/bin' }), false);
  });

  test('parseDuration', () => {
    assert.equal(parseDuration('30m'), 1_800_000);
    assert.equal(parseDuration('2h'), 7_200_000);
    assert.equal(parseDuration('1d'), 86_400_000);
    assert.equal(parseDuration('45'), 2_700_000);
    assert.throws(() => parseDuration('soon'), /--for expects/);
  });
});

describe('awaitAsk (stubbed hub)', () => {
  const reply = (status, body, headers = {}) => ({ status, headers: new Headers(headers), text: async () => JSON.stringify(body) });
  const cfgWith = (fetch, extra = {}) => ({ url: 'http://hub.invalid', hubId: 'H', key: 'ahk_x', waitSec: 1, maxOutageSec: 1, fetch, ...extra });
  const opts = { deadlineMs: Date.now() + 60_000, waiter: 'w' };

  test('keeps polling while pending, returns the settled ask', async () => {
    let n = 0;
    const r = await awaitAsk(cfgWith(async () => reply(200, ++n < 3 ? { status: 'pending' } : { status: 'answered', answer: { action: 'accept' } })), 'ask_1', opts);
    assert.equal(r.ask.status, 'answered');
    assert.equal(n, 3);
  });

  test('rides out a short outage, gives up on a long one (and never throws)', async () => {
    let n = 0;
    const flaky = async () => {
      if (++n <= 2) throw new Error('ECONNRESET');
      return reply(200, { status: 'cancelled' });
    };
    assert.equal((await awaitAsk(cfgWith(flaky, { maxOutageSec: 5 }), 'ask_1', opts)).ask.status, 'cancelled');
    const dead = await awaitAsk(cfgWith(async () => { throw new Error('ECONNREFUSED'); }), 'ask_1', opts);
    assert.equal(dead.gone, 'outage');
    const fiveHundred = await awaitAsk(cfgWith(async () => reply(503, {})), 'ask_1', opts);
    assert.equal(fiveHundred.gone, 'outage');
  });

  test('auth, scope, not-found and waiter conflicts end the wait immediately', async () => {
    for (const status of [401, 403, 404, 409]) {
      const logs = [];
      const r = await awaitAsk(cfgWith(async () => reply(status, { error: { code: 'x', message: 'no' } })), 'ask_1', { ...opts, log: (m) => logs.push(m) });
      assert.equal(r.gone, `http_${status}`);
      assert.match(logs[0], new RegExp(String(status)));
    }
  });

  test('429 is honoured (Retry-After), then polling resumes', async () => {
    let n = 0;
    const t0 = Date.now();
    const r = await awaitAsk(cfgWith(async () => (++n === 1 ? reply(429, { error: { code: 'slow_down' } }, { 'retry-after': '1' }) : reply(200, { status: 'expired' }))), 'ask_1', opts);
    assert.equal(r.ask.status, 'expired');
    assert.ok(Date.now() - t0 >= 900);
  });

  test('a local deadline ends the wait', async () => {
    const r = await awaitAsk(cfgWith(async () => reply(200, { status: 'pending' })), 'ask_1', { deadlineMs: Date.now() - 1, waiter: 'w' });
    assert.equal(r.gone, 'deadline');
  });
});

describe('PostToolUse / SessionEnd bookkeeping (stubbed hub)', () => {
  test('no pending files → no fetch at all', async () => {
    const h = mkdtempSync(join(base, 'unstick-zero-'));
    let calls = 0;
    const cfg = { ...loadConfig({ HOME: h, APPROVAL_HUB_URL: 'http://hub.invalid', APPROVAL_HUB_ID: 'H', APPROVAL_HUB_KEY: 'ahk_x' }), fetch: async () => { calls++; throw new Error('should not be called'); } };
    await runPostToolUse({ stdin: JSON.stringify(post('nobody', 'ls')), cfg });
    await runSessionEnd({ stdin: JSON.stringify({ session_id: 'nobody', hook_event_name: 'Stop' }), cfg });
    await runPostToolUse({ stdin: 'not json', cfg });
    await runSessionEnd({ stdin: '{}', cfg });
    assert.equal(calls, 0);
  });

  test('a PostToolUse that beats the create response leaves a marker for the hook to act on', async () => {
    const h = mkdtempSync(join(base, 'unstick-zero-'));
    const cfg = loadConfig({ HOME: h, APPROVAL_HUB_URL: 'http://hub.invalid', APPROVAL_HUB_ID: 'H', APPROVAL_HUB_KEY: 'ahk_x' });
    const dir = join(cfg.stateDir, 'pending');
    mkdirSync(dir, { recursive: true });
    const session = 'racy';
    const file = join(dir, `${session}.${corrKey(perm(session, 'ls')).slice(0, 12)}.aaaa.json`);
    writeFileSync(file, JSON.stringify({ v: 1, session, corr: corrKey(perm(session, 'ls')), ask_id: null, created: Date.now(), deadline: Date.now() + 1e6 }));
    await runPostToolUse({ stdin: JSON.stringify(post(session, 'ls')), cfg: { ...cfg, fetch: async () => { throw new Error('no network expected'); } } });
    assert.equal(existsSync(`${file}.done`), true);
  });
  test('the same call pending twice: PostToolUse withdraws the NEWEST (the one on screen), leaves the older', async () => {
    const h = mkdtempSync(join(base, 'unstick-zero-'));
    const posts = [];
    const stub = async (url, init) => {
      posts.push(`${init.method} ${url}`);
      return { status: 200, headers: new Headers(), text: async () => '{}' };
    };
    const cfg = { ...loadConfig({ HOME: h, APPROVAL_HUB_URL: 'http://hub.invalid', APPROVAL_HUB_ID: 'H', APPROVAL_HUB_KEY: 'ahk_x' }), fetch: stub };
    const dir = join(cfg.stateDir, 'pending');
    mkdirSync(dir, { recursive: true });
    const session = 'dup';
    const corr = corrKey(perm(session, 'ls'));
    const old = join(dir, `${session}.${corr.slice(0, 12)}.1111.json`);
    const fresh = join(dir, `${session}.${corr.slice(0, 12)}.2222.json`);
    writeFileSync(old, JSON.stringify({ v: 1, session, corr, ask_id: 'ask_OLD', created: 1000, deadline: Date.now() + 1e6 }));
    writeFileSync(fresh, JSON.stringify({ v: 1, session, corr, ask_id: 'ask_NEW', created: 2000, deadline: Date.now() + 1e6 }));
    await runPostToolUse({ stdin: JSON.stringify(post(session, 'ls')), cfg });
    assert.deepEqual(posts, ['POST http://hub.invalid/v1/asks/ask_NEW/cancel']);
    assert.equal(existsSync(fresh), false);
    assert.equal(existsSync(old), true);
    posts.length = 0;
    await runSessionEnd({ stdin: JSON.stringify({ session_id: session, hook_event_name: 'SessionEnd' }), cfg });
    assert.deepEqual(posts, ['POST http://hub.invalid/v1/asks/ask_OLD/cancel']);
    assert.equal(existsSync(old), false);
  });
});

// ───────────────────────── integration: the real CLI against a real hub ─────────────────────────

describe('hook claude / codex — answers from the phone', () => {
  let hub;
  before(async () => {
    hub = await startHub({ realTime: true });
  });

  test('accept on the phone → {allow}; pending file is gone; the ask carries what the phone needs', async () => {
    const t = await tenant(hub);
    const session = sid();
    const h = hookOf('claude', t, perm(session, 'npm test'));
    const [ask] = await waitPhone(t);
    assert.equal(ask.title, 'Bash: npm test');
    assert.equal(ask.thread, session);
    assert.equal(ask.action.command, 'npm test');
    assert.equal(ask.origin.source_claimed, 'hook');
    assert.match(ask.body, /claude-code@/);
    assert.equal(t.pendingFiles().filter((f) => f.endsWith('.json')).length, 1);
    assert.equal((await t.answer(ask.id)).status, 200);
    const r = await h.done;
    assert.equal(r.code, 0);
    assert.deepEqual(JSON.parse(r.stdout), { hookSpecificOutput: { hookEventName: 'PermissionRequest', decision: { behavior: 'allow' } } });
    assert.deepEqual(t.pendingFiles(), []);
    assert.match(r.stderr, /check code [A-Z0-9]{2}/);
  });

  test('decline with reason + comment → deny carrying the person\'s words; no interrupt', async () => {
    const t = await tenant(hub);
    const h = hookOf('claude', t, perm(sid(), 'terraform apply'));
    const [ask] = await waitPhone(t);
    assert.equal((await t.answer(ask.id, { action: 'decline', reason: 'env', comment: 'that is prod!' })).status, 200);
    const r = await h.done;
    const d = decision(r.stdout);
    assert.equal(d.behavior, 'deny');
    assert.match(d.message, /wrong environment/);
    assert.match(d.message, /that is prod!/);
    assert.equal('interrupt' in d, false);
  });

  test('decline-and-stop → interrupt for Claude Code, not for Codex', async () => {
    const t = await tenant(hub);
    for (const [which, expectInterrupt] of [['claude', true], ['codex', false]]) {
      const h = hookOf(which, t, perm(sid(), `echo ${which}`));
      const [ask] = await waitPhone(t);
      assert.equal((await t.answer(ask.id, { action: 'decline', stop: true })).status, 200);
      const d = decision((await h.done).stdout);
      assert.equal(d.behavior, 'deny');
      assert.equal(d.interrupt === true, expectInterrupt, which);
    }
  });

  test('"decide later" (defer) → nothing printed, local prompt stands', async () => {
    const t = await tenant(hub);
    const h = hookOf('claude', t, perm(sid(), 'make deploy'));
    const [ask] = await waitPhone(t);
    assert.equal((await t.answer(ask.id, { action: 'defer' })).status, 200);
    const r = await h.done;
    assert.equal(r.stdout, '');
    assert.equal(r.code, 0);
  });

  test('no answer within the ttl → expired → nothing printed (never a deny on timeout)', async () => {
    const t = await tenant(hub, { env: { APPROVAL_HUB_TTL: '10' } });
    const h = hookOf('claude', t, perm(sid(), 'sleep 1000'));
    const [ask] = await waitPhone(t);
    const r = await h.done; // ~10 s
    assert.equal(r.stdout, '');
    assert.equal(r.code, 0);
    assert.equal((await t.view(ask.id)).body.status, 'expired');
    assert.deepEqual(t.pendingFiles(), []);
  });

  test('two identical concurrent calls each get their own question; a local answer withdraws only the newest', async () => {
    const t = await tenant(hub);
    const payload = perm(sid(), 'npm run build');
    const older = hookOf('claude', t, payload);
    await waitPhone(t, 1);
    const newer = hookOf('claude', t, payload);
    const asks = await waitPhone(t, 2);
    assert.equal(asks.length, 2, 'one question per call: the hook never merges calls (idempotency key per invocation)');
    await run(['hook', 'claude-post'], { env: t.env, input: post(payload.session_id, 'npm run build') });
    const r = await newer.done;
    assert.equal(r.stdout, '');
    assert.equal(r.code, 0);
    const [left] = await t.phonePending();
    assert.ok(left, 'the older question is still waiting on the phone');
    assert.equal((await t.answer(left.id)).status, 200);
    assert.equal(decision((await older.done).stdout).behavior, 'allow');
  });

  test('a hook payload for another event, junk stdin, or an unknown subcommand: silent, exit 0, nothing created', async () => {
    const t = await tenant(hub);
    for (const input of [post(sid(), 'ls'), 'not json at all', '', '[]', 'null', '{}', '{"tool_name": 42}']) {
      const r = await run(['hook', 'claude'], { env: t.env, input });
      assert.equal(r.stdout, '', JSON.stringify(input).slice(0, 40));
      assert.equal(r.code, 0);
    }
    const r = await run(['hook', 'bogus'], { env: t.env, input: perm(sid(), 'ls') });
    assert.equal(r.code, 0);
    assert.equal(r.stdout, '');
    assert.equal((await t.agentPending()).length, 0);
  });
});

describe('hook — every failure falls back to the local prompt (prints nothing, exits 0, fast)', () => {
  let hub;
  before(async () => {
    hub = await startHub({ realTime: true });
  });

  const silent = (r, why) => {
    assert.equal(r.stdout, '', why);
    assert.equal(r.code, 0, why);
    assert.equal(r.signal, null, why);
  };

  test('not configured at all', async () => {
    const r = await run(['hook', 'claude'], { env: { HOME: mkdtempSync(join(base, 'unstick-empty-')) }, input: perm(sid(), 'ls') });
    silent(r, 'unconfigured');
    assert.match(r.stderr, /not configured/);
  });

  test("the hub's own MCP tools are exempt (A16): no question, no pending file, no network", async () => {
    const t = await tenant(hub);
    const before = (await t.phonePending()).length;
    for (const tool_name of ['mcp__unstick__ask_human', 'mcp__approval-hub__ask_human', 'mcp__unstick__notify']) {
      const r = await run(['hook', 'claude'], { env: t.env, input: perm(sid(), 'ignored', { tool_name, tool_input: { question: 'ok?' } }) });
      silent(r, tool_name);
    }
    assert.deepEqual(t.pendingFiles(), []);
    assert.equal((await t.phonePending()).length, before, 'nothing was sent to the hub');
    // look-alikes are NOT exempt: only the hub's own server prefix is
    const other = hookOf('claude', t, perm(sid(), 'ignored', { tool_name: 'mcp__unstick-evil__run', tool_input: { x: 1 } }));
    const [ask] = await waitPhone(t);
    assert.match(ask.title + JSON.stringify(ask.action), /unstick-evil/);
    assert.equal((await t.answer(ask.id, { action: 'decline', option_id: 'deny' })).status, 200);
    await other.done;
  });

  test('hub unreachable (nothing listening)', async () => {
    const t = await tenant(hub, { env: { APPROVAL_HUB_URL: 'http://127.0.0.1:9' } });
    const r = await run(['hook', 'claude'], { env: t.env, input: perm(sid(), 'ls') });
    silent(r, 'refused');
    assert.ok(r.ms < 5000, `fell back quickly (${r.ms} ms)`);
    assert.deepEqual(t.pendingFiles(), []);
  });

  test('wrong key (401) and wrong hub id', async () => {
    const t = await tenant(hub);
    silent(await run(['hook', 'claude'], { env: { ...t.env, APPROVAL_HUB_KEY: 'ahk_wrong' }, input: perm(sid(), 'ls') }), '401');
    silent(await run(['hook', 'claude'], { env: { ...t.env, APPROVAL_HUB_ID: 'AAAA-AAAA-AAA' }, input: perm(sid(), 'ls') }), 'bad hub');
    assert.deepEqual(t.pendingFiles(), []);
  });

  test('account paused (409) and key paused (403)', async () => {
    const t = await tenant(hub);
    assert.equal((await hub.api('POST', '/v1/pause', { device: t.device, body: { paused: true } })).status, 200);
    const r1 = await run(['hook', 'claude'], { env: t.env, input: perm(sid(), 'ls') });
    silent(r1, 'account paused');
    assert.match(r1.stderr, /paused/);
    await hub.api('POST', '/v1/pause', { device: t.device, body: { paused: false } });
    await hub.api('POST', `/v1/keys/${t.keyId}/pause`, { device: t.device, body: { paused: true } });
    silent(await run(['hook', 'claude'], { env: t.env, input: perm(sid(), 'ls') }), 'key paused');
    assert.equal((await t.agentPending()).length, 0);
  });

  test('revoked key (401)', async () => {
    const t = await tenant(hub);
    const k = await hub.api('POST', '/v1/keys', { device: t.device, body: { name: 'second' } });
    secrets.add(k.body.secret);
    await hub.api('DELETE', `/v1/keys/${k.body.id}`, { device: t.device });
    silent(await run(['hook', 'claude'], { env: { ...t.env, APPROVAL_HUB_KEY: k.body.secret }, input: perm(sid(), 'ls') }), 'revoked');
  });

  test('rate limited (429)', async () => {
    const t = await tenant(hub);
    const k = await hub.api('POST', '/v1/keys', { device: t.device, body: { name: 'slow', rate_per_min: 1 } });
    secrets.add(k.body.secret);
    const env = { ...t.env, APPROVAL_HUB_KEY: k.body.secret };
    const first = hookOf('claude', { ...t, env }, perm(sid(), 'echo one'));
    const [ask] = await waitPhone(t);
    const r = await run(['hook', 'claude'], { env, input: perm(sid(), 'echo two') });
    silent(r, '429');
    assert.match(r.stderr, /429/);
    assert.equal((await t.answer(ask.id)).status, 200);
    assert.equal(decision((await first.done).stdout).behavior, 'allow', 'the limited key still delivers what it did send');
  });

  test('no reachable device → fail fast, and nothing is left pending on the hub', async () => {
    const t = await tenant(hub, { reachable: false });
    const r = await run(['hook', 'claude'], { env: t.env, input: perm(sid(), 'ls') });
    silent(r, 'undeliverable');
    assert.match(r.stderr, /424|undeliverable/);
    assert.equal((await t.agentPending()).length, 0);
  });

  test('`approve off` → hooks step aside with zero network, `approve on` brings them back', async () => {
    const t = await tenant(hub, { env: { APPROVAL_HUB_URL: 'http://127.0.0.1:9' } }); // dead URL proves no network is attempted
    const off = await run(['off'], { env: t.env });
    assert.equal(off.code, 0);
    const r = await run(['hook', 'claude'], { env: t.env, input: perm(sid(), 'ls') });
    silent(r, 'off');
    assert.equal(r.stderr, '', 'off is quiet: no connection error, because nothing was tried');
    const live = await tenant(hub);
    await run(['off', '--for', '1h'], { env: live.env });
    silent(await run(['hook', 'claude'], { env: live.env, input: perm(sid(), 'ls') }), 'off --for');
    assert.equal((await live.agentPending()).length, 0);
    await run(['on'], { env: live.env });
    const h = hookOf('claude', live, perm(sid(), 'ls'));
    await waitPhone(live);
    await waiting(h);
    h.child.kill('SIGTERM');
    await h.done;
  });

  test('an unparsable config file never blocks the agent', async () => {
    const h = mkdtempSync(join(base, 'unstick-badcfg-'));
    mkdirSync(join(h, '.config', 'approval-hub'), { recursive: true });
    writeFileSync(join(h, '.config', 'approval-hub', 'config.json'), '{oops');
    const r = await run(['hook', 'claude'], { env: { HOME: h }, input: perm(sid(), 'ls') });
    silent(r, 'bad config');
    assert.match(r.stderr, /cannot parse/);
  });

  test('hub killed mid-wait → the hook gives up quietly after the outage window', async () => {
    const hub2 = await startHub({ realTime: true });
    const t = await tenant(hub2);
    const h = hookOf('claude', t, perm(sid(), 'sleep 60'));
    await waitPhone(t);
    await hub2.close();
    const r = await h.done;
    silent(r, 'hub died');
    assert.ok(r.ms < 20_000, `gave up in ${r.ms} ms`);
    assert.deepEqual(t.pendingFiles(), []);
  });
});

describe('local answer wins: PostToolUse / Stop / SIGTERM withdraw the phone\'s copy', () => {
  let hub;
  before(async () => {
    hub = await startHub({ realTime: true });
  });

  test('real payload pair: PostToolUse cancels the ask (answered_locally); the orphaned hook exits by itself, silently', async () => {
    const t = await tenant(hub);
    const h = hookOf('claude', t, REAL_PERM);
    const [ask] = await waitPhone(t);
    const p = await run(['hook', 'claude-post'], { env: t.env, input: REAL_POST });
    assert.equal(p.code, 0);
    assert.equal(p.stdout, '');
    const r = await h.done;
    assert.equal(r.stdout, '');
    assert.equal(r.code, 0);
    const v = (await t.view(ask.id)).body;
    assert.equal(v.status, 'cancelled');
    assert.equal(v.status_reason, 'answered_locally');
    assert.deepEqual(t.pendingFiles(), []);
    // ...and a late tap on the phone cannot resurrect it
    assert.equal((await t.answer(ask.id)).status, 409);
  });

  test('PostToolUse for a different command leaves the question alone', async () => {
    const t = await tenant(hub);
    const session = sid();
    const h = hookOf('claude', t, perm(session, 'git push'));
    const [ask] = await waitPhone(t);
    await run(['hook', 'claude-post'], { env: t.env, input: post(session, 'git status') });
    await run(['hook', 'claude-post'], { env: t.env, input: post(sid(), 'git push') }); // other session
    assert.equal((await t.view(ask.id)).body.status, 'pending');
    assert.equal((await t.answer(ask.id)).status, 200);
    assert.equal(decision((await h.done).stdout).behavior, 'allow');
  });

  test('Stop / SessionEnd withdraw every question of that session (and only that session)', async () => {
    const t = await tenant(hub);
    const mine = sid();
    const other = sid();
    const hs = [hookOf('claude', t, perm(mine, 'echo a')), hookOf('claude', t, perm(mine, 'echo b')), hookOf('claude', t, perm(other, 'echo c'))];
    const asks = await waitPhone(t, 3);
    const r = await run(['hook', 'claude-stop'], { env: t.env, input: { session_id: mine, hook_event_name: 'SessionEnd', reason: 'exit' } });
    assert.equal(r.code, 0);
    assert.equal(r.stdout, '');
    const byThread = (th) => asks.filter((a) => a.thread === th);
    for (const a of byThread(mine)) {
      const v = (await t.view(a.id)).body;
      assert.deepEqual([v.status, v.status_reason], ['cancelled', 'session_ended']);
    }
    assert.equal((await t.view(byThread(other)[0].id)).body.status, 'pending');
    await hs[0].done;
    await hs[1].done;
    await t.answer(byThread(other)[0].id);
    assert.equal(decision((await hs[2].done).stdout).behavior, 'allow');
  });

  test('SIGTERM (the harness killing the hook after a local deny) → ask cancelled answered_locally, silent exit 0', async () => {
    const t = await tenant(hub);
    const h = hookOf('claude', t, perm(sid(), 'rm -rf build'));
    const [ask] = await waitPhone(t);
    await waiting(h);
    h.child.kill('SIGTERM');
    const r = await h.done;
    assert.equal(r.code, 0);
    assert.equal(r.stdout, '');
    const v = (await t.view(ask.id)).body;
    assert.deepEqual([v.status, v.status_reason], ['cancelled', 'answered_locally']);
    assert.deepEqual(t.pendingFiles(), []);
  });

  test('SIGINT → cancelled with reason agent', async () => {
    const t = await tenant(hub);
    const h = hookOf('codex', t, perm(sid(), 'echo hi'));
    const [ask] = await waitPhone(t);
    await waiting(h); // the ask is visible on the hub a moment before the CLI has its response and has installed its handlers
    h.child.kill('SIGINT');
    await h.done;
    const v = (await t.view(ask.id)).body;
    assert.deepEqual([v.status, v.status_reason], ['cancelled', 'agent']);
  });

  test('SIGKILL (no chance to clean up) → the hub notices by itself via the lease (agent_gone)', async () => {
    const t = await tenant(hub);
    const h = hookOf('claude', t, perm(sid(), 'echo hi'));
    const [ask] = await waitPhone(t);
    h.child.kill('SIGKILL');
    await h.done;
    // the real lease is 60 s; here we only prove the question is still pending (not silently lost) until then
    assert.equal((await t.view(ask.id)).body.status, 'pending');
    await t.cancel(ask.id, { reason: 'agent_gone' });
  });

  test('answered locally during the grace period → it never reaches the phone at all', async () => {
    const t = await tenant(hub, { env: { APPROVAL_HUB_GRACE_SEC: '2' } });
    const session = sid();
    const h = hookOf('claude', t, perm(session, 'echo quick'));
    await until(async () => (await t.agentPending()).length === 1, 5000);
    const [mine] = await t.agentPending();
    assert.equal((await t.phonePending()).length, 0, 'nothing on the phone during the grace period');
    await run(['hook', 'claude-post'], { env: t.env, input: post(session, 'echo quick') });
    await h.done;
    await sleep(2600); // past the moment the push would have gone out
    // By ask id, not by user: a hub running as a separate process (HUB_BIN) does not say whom a push was for, and this tenant has exactly one ask.
    assert.equal(hub.channel.calls.filter((c) => c.id === mine.id).length, 0, 'no push was ever sent');
    assert.equal((await t.phonePending()).length, 0);
  });

  test('unanswered past the grace period → it does reach the phone', async () => {
    const t = await tenant(hub, { env: { APPROVAL_HUB_GRACE_SEC: '1' } });
    const h = hookOf('claude', t, perm(sid(), 'echo slow'));
    const [ask] = await waitPhone(t);
    await until(() => hub.channel.of('requested', ask.id).length >= 1); // with HUB_BIN the push is seen through the hub's log: a moment later
    assert.equal(hub.channel.of('requested', ask.id).length, 1);
    await t.answer(ask.id);
    await h.done;
  });
});

describe('approve ask / notify / away / status / doctor / register', () => {
  let hub;
  before(async () => {
    hub = await startHub({ realTime: true });
  });

  test('ask (approval): approve → exit 0; decline → exit 1 with the comment; defer → exit 2', async () => {
    const t = await tenant(hub);
    const a = spawnCli(['ask', '--title', 'Ship it?', '--command', 'make release'], { env: t.env });
    let [ask] = await waitPhone(t);
    assert.equal(ask.title, 'Ship it?');
    assert.equal(ask.origin.source_claimed, 'api');
    await t.answer(ask.id, { action: 'accept', option_id: 'allow', comment: 'go' });
    let r = await a.done;
    assert.equal(r.code, 0);
    assert.equal(r.stdout.trim(), 'approved: go');

    const b = spawnCli(['ask', '--title', 'Delete prod?', '--detail', 'drop database'], { env: t.env });
    [ask] = await waitPhone(t);
    await t.answer(ask.id, { action: 'decline', comment: 'nope' });
    r = await b.done;
    assert.equal(r.code, 1);
    assert.equal(r.stdout.trim(), 'declined: nope');

    const c = spawnCli(['ask', '--title', 'Later?', '--detail', 'x'], { env: t.env });
    [ask] = await waitPhone(t);
    await t.answer(ask.id, { action: 'defer' });
    r = await c.done;
    assert.equal(r.code, 2);
    assert.equal(r.stdout.trim(), 'deferred');
  });

  test('ask --choice prints the chosen label(s); --multi works; --text prints the text; --json prints the ask', async () => {
    const t = await tenant(hub);
    let a = spawnCli(['ask', '--title', 'Colour?', '--choice', 'Red, Green ,Blue'], { env: t.env });
    let [ask] = await waitPhone(t);
    assert.deepEqual(ask.options.map((o) => o.label), ['Red', 'Green', 'Blue']);
    await t.answer(ask.id, { action: 'accept', option_id: 'o2' });
    let r = await a.done;
    assert.equal(r.code, 0);
    assert.equal(r.stdout.trim(), 'Green');

    a = spawnCli(['ask', '--title', 'Which?', '--option', 'A', '--option', 'B', '--option', 'C', '--multi'], { env: t.env });
    [ask] = await waitPhone(t);
    await t.answer(ask.id, { action: 'accept', option_ids: ['o1', 'o3'] });
    r = await a.done;
    assert.deepEqual(r.stdout.trim().split('\n'), ['A', 'C']);

    a = spawnCli(['ask', '--title', 'Ticket id?', '--text', '--max-len', '20'], { env: t.env });
    [ask] = await waitPhone(t);
    await t.answer(ask.id, { action: 'accept', text: 'ENG-1234' });
    r = await a.done;
    assert.equal(r.stdout.trim(), 'ENG-1234');

    a = spawnCli(['ask', '--title', 'json?', '--detail', 'x', '--json'], { env: t.env });
    [ask] = await waitPhone(t);
    await t.answer(ask.id);
    r = await a.done;
    assert.equal(JSON.parse(r.stdout).status, 'answered');
    assert.equal(JSON.parse(r.stdout).answer.action, 'accept');
  });

  test('ask errors are errors (exit 3, explained) — unlike hooks, a script asked a question and needs to know', async () => {
    const t = await tenant(hub);
    let r = await run(['ask', '--title', 'x', '--detail', 'y'], { env: { ...t.env, APPROVAL_HUB_KEY: 'ahk_wrong' } });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /401/);
    r = await run(['ask', '--detail', 'no title'], { env: t.env });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /--title is required/);
    r = await run(['ask', '--title', 'x', '--choice', 'a,a-label-that-is-way-too-long'], { env: t.env });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /label/);
    r = await run(['ask', '--title', 'x'], { env: { HOME: t.home } });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /not configured/);
  });

  test('ask: Ctrl-C withdraws the question from the phone', async () => {
    const t = await tenant(hub);
    const a = spawnCli(['ask', '--title', 'Hold on', '--detail', 'x'], { env: t.env });
    const [ask] = await waitPhone(t);
    await waiting(a);
    a.child.kill('SIGINT');
    const r = await a.done;
    assert.equal(r.code, 130);
    assert.equal((await t.view(ask.id)).body.status, 'cancelled');
  });

  test('notify delivers a one-way notice; notify-only keys cannot ask', async () => {
    const t = await tenant(hub);
    const k = await hub.api('POST', '/v1/keys', { device: t.device, body: { name: 'ci', scope: 'notify_only' } });
    secrets.add(k.body.secret);
    const env = { ...t.env, APPROVAL_HUB_KEY: k.body.secret };
    const n = await run(['notify', '--title', 'Build finished', '--body', 'all green', '--level', 'warn'], { env });
    assert.equal(n.code, 0);
    assert.match(n.stdout.trim(), /^ask_[0-9A-Z]{26}$/);
    const seen = (await t.view(n.stdout.trim())).body; // notices settle as soon as they are delivered, so not in the pending list
    assert.equal(seen.type, 'notify');
    assert.equal(seen.risk, 'medium');
    assert.equal(seen.title, 'Build finished');
    const ask = await run(['ask', '--title', 'x', '--detail', 'y'], { env });
    assert.equal(ask.code, 3);
    assert.match(ask.stderr, /403|notify/);
  });

  test('away on/off flips presence on the hub; `status` shows it', async () => {
    const t = await tenant(hub);
    let r = await run(['away', 'on', '--for', '2h'], { env: t.env });
    assert.equal(r.code, 0);
    assert.match(r.stdout, /away/);
    assert.equal((await hub.api('GET', '/v1/me', { device: t.device })).body.away, true);
    r = await run(['status'], { env: t.env });
    assert.equal(r.code, 0);
    assert.match(r.stdout, /away/);
    assert.match(r.stdout, /hub [0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{3}/);
    r = await run(['away', 'off'], { env: t.env });
    assert.equal(r.code, 0);
    assert.equal((await hub.api('GET', '/v1/me', { device: t.device })).body.away, false);
    r = await run(['away', 'maybe'], { env: t.env });
    assert.equal(r.code, 3);
    r = await run(['away', 'on', '--for', 'forever'], { env: t.env });
    assert.equal(r.code, 3);
  });

  test('away mode → hook asks reach the phone with no grace period at all', async () => {
    const t = await tenant(hub, { env: { APPROVAL_HUB_GRACE_SEC: '' } }); // CLI sends no override: hub default (30 s) would apply
    await run(['away', 'on'], { env: t.env });
    const h = hookOf('claude', t, perm(sid(), 'echo away'));
    const [ask] = await waitPhone(t);
    await t.answer(ask.id);
    assert.equal(decision((await h.done).stdout).behavior, 'allow');
  });

  test('doctor: healthy setup passes and reads (never writes) the harness configs; a bad key fails it', async () => {
    const t = await tenant(hub);
    mkdirSync(join(t.home, '.claude'), { recursive: true });
    mkdirSync(join(t.home, '.codex'), { recursive: true });
    writeFileSync(join(t.home, '.claude', 'settings.json'), readFileSync(join(ROOT, 'integrations', 'claude-code', 'settings.snippet.json')));
    writeFileSync(join(t.home, '.codex', 'config.toml'), readFileSync(join(ROOT, 'integrations', 'codex', 'config.snippet.toml')));
    const before = [statSync(join(t.home, '.claude', 'settings.json')).mtimeMs, statSync(join(t.home, '.codex', 'config.toml')).mtimeMs];
    let r = await run(['doctor'], { env: t.env });
    assert.equal(r.code, 0, r.stdout);
    assert.match(r.stdout, /✓ hub reachable/);
    assert.match(r.stdout, /✓ credentials accepted/);
    assert.match(r.stdout, /✓ Claude Code: PermissionRequest hook found/);
    assert.doesNotMatch(r.stdout, /add the PostToolUse hook|add the Stop\/SessionEnd hook/, 'the shipped snippet is complete');
    assert.match(r.stdout, /Codex: hook declared.*\/hooks/);
    assert.match(r.stdout, /auto mode/);
    assert.deepEqual([statSync(join(t.home, '.claude', 'settings.json')).mtimeMs, statSync(join(t.home, '.codex', 'config.toml')).mtimeMs], before);

    r = await run(['doctor'], { env: { ...t.env, APPROVAL_HUB_KEY: 'ahk_wrong' } });
    assert.equal(r.code, 3);
    assert.match(r.stdout, /✗ credentials rejected/);
    r = await run(['doctor'], { env: { HOME: mkdtempSync(join(base, 'unstick-empty-')) } });
    assert.equal(r.code, 3);
    assert.match(r.stdout, /✗ not configured/);
  });

  test('doctor flags a half-installed Claude config (PermissionRequest only)', async () => {
    const t = await tenant(hub);
    mkdirSync(join(t.home, '.claude'), { recursive: true });
    writeFileSync(join(t.home, '.claude', 'settings.json'), JSON.stringify({ hooks: { PermissionRequest: [{ matcher: '*', hooks: [{ type: 'command', command: 'approve hook claude' }] }] } }));
    const r = await run(['doctor'], { env: t.env });
    assert.match(r.stdout, /add the PostToolUse hook/);
    assert.match(r.stdout, /add the Stop\/SessionEnd hook/);
  });

  test('doctor warns when an allow rule would let agents run `approve` without asking', async () => {
    const t = await tenant(hub);
    mkdirSync(join(t.home, '.claude'), { recursive: true });
    writeFileSync(join(t.home, '.claude', 'settings.json'), JSON.stringify({ permissions: { allow: ['Bash(approve:*)'] }, hooks: { PermissionRequest: [{ hooks: [{ type: 'command', command: 'approve hook claude' }] }] } }));
    const r = await run(['doctor'], { env: t.env });
    assert.match(r.stdout, /⚠.*allow rule for the `approve` command/);
    writeFileSync(join(t.home, '.claude', 'settings.json'), JSON.stringify({ permissions: { allow: ['Bash(git status:*)'] } }));
    assert.doesNotMatch((await run(['doctor'], { env: t.env })).stdout, /allow rule for the `approve`/);
  });

  test('register: signs up, writes a 0600 config, keeps the device credential OUT of it, refuses to overwrite', async () => {
    const home = mkdtempSync(join(base, 'unstick-reg-'));
    const env = { HOME: home };
    let r = await run(['register', '--url', hub.base, '--agent-name', 'claude-code@testbox', '--show-device-credential'], { env: { ...env, ...OPT_IN } });
    assert.equal(r.code, 0, r.stderr);
    const file = join(home, '.config', 'approval-hub', 'config.json');
    assert.equal(statSync(file).mode & 0o777, 0o600);
    const conf = JSON.parse(readFileSync(file, 'utf8'));
    assert.equal(conf.url, hub.base);
    assert.equal(conf.agent, 'claude-code@testbox');
    assert.match(conf.key, /^ahk_/);
    secrets.add(conf.key);
    const cred = /(dvc_\S+)/.exec(r.stdout)?.[1];
    assert.ok(cred, 'device credential printed once');
    secrets.add(cred);
    assert.equal(readFileSync(file, 'utf8').includes(cred), false, 'the phone\'s credential is never written next to the agent key');
    assert.equal(r.stdout.includes(conf.key), false, 'the agent key is saved, not echoed');
    assert.equal((await hub.api('GET', '/v1/me', { device: cred })).status, 200);

    r = await run(['status'], { env });
    assert.equal(r.code, 0, r.stderr);
    assert.match(r.stdout, /^ok /);
    r = await run(['register', '--url', hub.base], { env: { ...env, ...OPT_IN } });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /--force/);
    r = await run(['register', '--url', hub.base, '--force'], { env: { ...env, ...OPT_IN } });
    assert.equal(r.code, 0);
  });

  test('register is for a person at a terminal: refused for agents and non-interactive callers, never prints the device credential by default', async () => {
    const home = mkdtempSync(join(base, 'unstick-reg-'));
    const file = join(home, '.config', 'approval-hub', 'config.json');
    // no terminal (as when an agent runs it through a shell tool) → refused, nothing created
    let r = await run(['register', '--url', hub.base], { env: { HOME: home } });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /must be run by a person/);
    assert.equal(existsSync(file), false);
    // an agent environment is refused even with the CI opt-in missing, and even when the opt-in is present it is a deliberate act
    r = await run(['register', '--url', hub.base], { env: { HOME: home, CLAUDECODE: '1' } });
    assert.equal(r.code, 3);
    assert.equal(existsSync(file), false);
    const before = (await hub.api('GET', '/v1/capabilities')).status;
    assert.equal(before, 200);
    // opted in: works, but the credential that can ANSWER is not printed unless asked for
    r = await run(['register', '--url', hub.base], { env: { HOME: home, ...OPT_IN } });
    assert.equal(r.code, 0, r.stderr);
    assert.doesNotMatch(r.stdout, /dvc_/);
    assert.match(r.stdout, /not shown/);
    assert.equal(existsSync(file), true);
    secrets.add(JSON.parse(readFileSync(file, 'utf8')).key);
  });

  test('register respects a closed hub', async () => {
    const closed = await startHub({ realTime: true, env: { HUB_REGISTRATION: 'closed' } });
    const r = await run(['register', '--url', closed.base], { env: { HOME: mkdtempSync(join(base, 'unstick-reg-')), ...OPT_IN } });
    assert.equal(r.code, 3);
    assert.match(r.stderr, /registration_closed|closed/);
  });
});

describe('hygiene', () => {
  test('no credential ever appeared on any CLI process\'s stdout or stderr (except the one-time register printout)', () => {
    assert.ok(outputs.length > 20, 'the integration tests ran');
    for (const s of secrets) {
      const leaks = outputs.filter((o) => o.includes(s));
      // `register` prints the device credential once on purpose; nothing else may print any secret.
      const allowed = s.startsWith('dvc_') ? 1 : 0;
      assert.ok(leaks.length <= allowed, `secret ${s.slice(0, 8)}… leaked into ${leaks.length} outputs`);
    }
  });

  test('--help and --version work with no config', async () => {
    const env = { HOME: mkdtempSync(join(base, 'unstick-empty-')) };
    assert.equal((await run(['--version'], { env })).stdout.trim(), '0.2.0');
    const h = await run(['--help'], { env });
    assert.equal(h.code, 0);
    assert.match(h.stdout, /approve hook claude/);
    assert.equal((await run(['frobnicate'], { env })).code, 3);
  });
});

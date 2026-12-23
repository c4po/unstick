#!/usr/bin/env node
// M0 lab: minimal Claude Code "channel" MCP server (stdio, zero-dep) that declares the permission-relay
// capability, logs every permission_request it receives, and answers per a control file.
//
//   M0_LOG  JSONL log path          M0_CTL  control file, first line = mode (re-read per request):
//   modes:  allow | deny | none | sleep=<sec>,<allow|deny> | badid
//   'none' = receive and log but never answer (local dialog must be used)
//   'badid' = answer with a wrong request_id (should be silently dropped)
//
// Contract (docs: code.claude.com/docs/en/channels-reference):
//   capabilities.experimental['claude/channel'] = {}, ['claude/channel/permission'] = {}
//   in : notifications/claude/channel/permission_request {request_id, tool_name, description, input_preview}
//   out: notifications/claude/channel/permission         {request_id, behavior: 'allow'|'deny'}
import { appendFileSync, existsSync, readFileSync } from 'node:fs';
import readline from 'node:readline';

const LOG = process.env.M0_LOG;
const CTL = process.env.M0_CTL;
const t0 = Date.now();
const log = (o) => LOG && appendFileSync(LOG, `${JSON.stringify({ ts: new Date().toISOString(), ms: Date.now() - t0, pid: process.pid, ...o })}\n`);
const send = (m) => process.stdout.write(`${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`);

for (const sig of ['SIGTERM', 'SIGINT', 'SIGHUP']) process.on(sig, () => { log({ event: 'signal', sig }); process.exit(0); });
process.stdin.on('close', () => { log({ event: 'stdin-close' }); process.exit(0); });
log({ event: 'boot', argv: process.argv.slice(2), envKeys: Object.keys(process.env).filter((k) => /^(CLAUDE|MCP)/.test(k)).sort() });

const readMode = () => (existsSync(CTL) ? readFileSync(CTL, 'utf8') : 'none').split('\n').map((s) => s.trim()).find(Boolean) || 'none';

async function answer(params) {
  let mode = readMode();
  const sl = /^sleep=(\d+),(allow|deny)$/.exec(mode);
  if (sl) { await new Promise((r) => setTimeout(r, Number(sl[1]) * 1000)); mode = sl[2]; }
  if (mode === 'none') return log({ event: 'no-answer', request_id: params.request_id });
  const request_id = mode === 'badid' ? 'zzzzz' : params.request_id;
  const behavior = mode === 'deny' ? 'deny' : 'allow';
  log({ event: 'verdict-sent', request_id, behavior, mode });
  send({ method: 'notifications/claude/channel/permission', params: { request_id, behavior } });
}

const rl = readline.createInterface({ input: process.stdin });
rl.on('line', (line) => {
  let msg;
  try { msg = JSON.parse(line); } catch { return log({ event: 'bad-line', line: line.slice(0, 200) }); }
  log({ event: 'recv', method: msg.method, id: msg.id, params: msg.params });
  if (msg.method === 'initialize') {
    send({ id: msg.id, result: {
      protocolVersion: msg.params?.protocolVersion ?? '2025-06-18',
      capabilities: { experimental: { 'claude/channel': {}, 'claude/channel/permission': {} } },
      serverInfo: { name: 'm0chan', version: '0.0.1' },
      instructions: 'M0 lab channel. It only relays permission prompts; it never sends events and has no tools.',
    } });
  } else if (msg.method === 'ping') {
    send({ id: msg.id, result: {} });
  } else if (msg.method === 'tools/list') {
    send({ id: msg.id, result: { tools: [] } });
  } else if (msg.method === 'notifications/claude/channel/permission_request') {
    answer(msg.params).catch((e) => log({ event: 'answer-error', error: String(e) }));
  } else if (msg.id !== undefined && msg.method) {
    send({ id: msg.id, error: { code: -32601, message: `unsupported: ${msg.method}` } });
  }
});

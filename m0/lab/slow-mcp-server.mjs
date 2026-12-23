#!/usr/bin/env node
// M0 lab: a tiny MCP server (stdio, newline-delimited JSON-RPC) whose tools take a long time,
// to measure how Claude Code / Codex treat long-running tool calls.
//
//   tool `slow_ask`  { seconds, progress_every? }  sleeps, optionally sending notifications/progress
//   tool `echo`      { text }
//
//   M0_LOG  JSONL log path.   Logs every inbound message (incl. whether a progressToken was sent),
//   cancellation notices and signals, so we can see exactly what the client did.
import { appendFileSync } from 'node:fs';
import readline from 'node:readline';

const LOG = process.env.M0_LOG;
const t0 = Date.now();
const log = (o) => LOG && appendFileSync(LOG, `${JSON.stringify({ ts: new Date().toISOString(), ms: Date.now() - t0, pid: process.pid, ...o })}\n`);
const send = (m) => process.stdout.write(`${JSON.stringify({ jsonrpc: '2.0', ...m })}\n`);

for (const sig of ['SIGTERM', 'SIGINT', 'SIGHUP']) {
  process.on(sig, () => { log({ event: 'signal', sig }); process.exit(0); });
}
process.stdin.on('close', () => { log({ event: 'stdin-close' }); process.exit(0); });

const TOOLS = [
  { name: 'slow_ask', description: 'Pretend to ask a human; blocks for `seconds` seconds, then returns.',
    inputSchema: { type: 'object', properties: { seconds: { type: 'number' }, progress_every: { type: 'number' } }, required: ['seconds'] } },
  { name: 'echo', description: 'Echo text back immediately.',
    inputSchema: { type: 'object', properties: { text: { type: 'string' } }, required: ['text'] } },
];

const rl = readline.createInterface({ input: process.stdin });
rl.on('line', async (line) => {
  let msg;
  try { msg = JSON.parse(line); } catch { return log({ event: 'bad-line', line: line.slice(0, 200) }); }
  log({ event: 'recv', method: msg.method, id: msg.id, params: msg.method === 'tools/call' ? msg.params : undefined, meta: msg.params?._meta });

  if (msg.method === 'initialize') {
    send({ id: msg.id, result: {
      protocolVersion: msg.params?.protocolVersion ?? '2025-06-18',
      capabilities: { tools: {} },
      serverInfo: { name: 'm0-slow', version: '0.0.1' },
    } });
  } else if (msg.method === 'tools/list') {
    send({ id: msg.id, result: { tools: TOOLS } });
  } else if (msg.method === 'tools/call') {
    const { name, arguments: args = {} } = msg.params;
    if (name === 'echo') return send({ id: msg.id, result: { content: [{ type: 'text', text: `echo: ${args.text}` }] } });
    const secs = Number(args.seconds ?? 1);
    const every = Number(args.progress_every ?? 0);
    const token = msg.params?._meta?.progressToken;
    const start = Date.now();
    let tick;
    if (every > 0 && token !== undefined) {
      tick = setInterval(() => {
        const elapsed = Math.round((Date.now() - start) / 1000);
        log({ event: 'progress-sent', elapsed });
        send({ method: 'notifications/progress', params: { progressToken: token, progress: elapsed, total: secs, message: `waiting ${elapsed}s` } });
      }, every * 1000);
    } else if (every > 0) {
      log({ event: 'no-progress-token', note: 'client did not send _meta.progressToken; cannot send progress' });
    }
    setTimeout(() => {
      clearInterval(tick);
      log({ event: 'call-finished', seconds: secs });
      send({ id: msg.id, result: { content: [{ type: 'text', text: `M0: slept ${secs}s and finished normally` }] } });
    }, secs * 1000);
  } else if (msg.method === 'ping') {
    send({ id: msg.id, result: {} });
  } else if (msg.id !== undefined) {
    send({ id: msg.id, error: { code: -32601, message: `unsupported: ${msg.method}` } });
  }
});

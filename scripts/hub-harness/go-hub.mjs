// Runs the compiled Go hub as a separate process on a fresh Postgres schema, for the tests that talk to it over HTTP: the CLI tests
// (cli/test) and the iOS contract and UI tests (ios/scripts). helpers.mjs builds the `startHub()` the CLI tests use on top of this.
//
// Which binary: $HUB_BIN (a compiled `unstick-hub`); when it is not set and the Go toolchain is installed, the hub and the test-schema
// helper are built from hub/ into a fixed directory under the system temp directory.
//
// Node has no Postgres driver and this repository has no dependencies, so the schema is made and dropped by the small Go helper
// `hub/cmd/unstick-testdb` (a test tool, never part of a production image). It is found, in this order, at
//   $UNSTICK_TESTDB_BIN · next to the hub binary · `go run ./cmd/unstick-testdb` from hub/ (needs the Go toolchain).
// The database server is $UNSTICK_TEST_DATABASE_URL (default: the local development Postgres, see hub/scripts/dev-db.sh).
import { execFile, execFileSync, spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HUB_DIR = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'hub');
const BUILD_DIR = join(tmpdir(), 'unstick-hub-test-bin');
const DEFAULT_DB = 'postgres://unstick@127.0.0.1:54017/unstick_test?sslmode=disable';

let built = '';
/** The hub binary the tests run: $HUB_BIN, or one built from hub/ (once per process). */
export function hubBin() {
  if (process.env.HUB_BIN) return resolve(process.env.HUB_BIN);
  if (!built) {
    try {
      execFileSync('go', ['build', '-o', `${BUILD_DIR}/`, './cmd/unstick-hub', './cmd/unstick-testdb'], { cwd: HUB_DIR, stdio: ['ignore', 'inherit', 'inherit'] });
    } catch (e) {
      throw new Error(`HUB_BIN (the path of a compiled unstick-hub) is not set and building the hub with Go failed: ${e.message}`);
    }
    built = join(BUILD_DIR, 'unstick-hub');
  }
  return built;
}

function testdbCommand() {
  const explicit = process.env.UNSTICK_TESTDB_BIN;
  if (explicit) return { cmd: explicit, args: [], cwd: undefined };
  const sibling = join(dirname(hubBin()), 'unstick-testdb');
  if (existsSync(sibling)) return { cmd: sibling, args: [], cwd: undefined };
  return { cmd: 'go', args: ['run', './cmd/unstick-testdb'], cwd: HUB_DIR };
}

function testdb(args) {
  const { cmd, args: pre, cwd } = testdbCommand();
  const env = { PATH: process.env.PATH, HOME: process.env.HOME, GOCACHE: process.env.GOCACHE, GOPATH: process.env.GOPATH, UNSTICK_TEST_DATABASE_URL: process.env.UNSTICK_TEST_DATABASE_URL ?? DEFAULT_DB };
  for (const k of Object.keys(env)) if (env[k] === undefined) delete env[k];
  return new Promise((resolve, reject) => {
    execFile(cmd, [...pre, ...args], { cwd, env, timeout: 120_000 }, (err, stdout, stderr) => {
      if (err) reject(new Error(`unstick-testdb ${args[0]} failed: ${String(stderr || err.message).trim()}`));
      else resolve(stdout.trim());
    });
  });
}

/** A fresh, empty schema; resolves to a connection URL whose search_path selects it. */
export const createSchema = () => testdb(['create']);
/** Drops what createSchema made (takes the URL or the schema name). Safe to repeat. */
export const dropSchema = (urlOrName) => testdb(['drop', urlOrName]);

const live = new Set();
/** Stops every process this module started (for scripts that want one cleanup hook). */
export const stopAllGoHubs = () => Promise.all([...live].map((h) => h.stop()));

/**
 * Starts the Go hub on a free port (PORT=0; the port is read from its start-up log line) on a new schema and waits for /healthz.
 * `env` is added to the hub's environment, which otherwise holds only PATH, the database URL and HUB_LOG_NOTIFIER=1 (the log
 * channel then counts as a reachable push channel). Resolves to { base, port, logs, onLog, stop }: `logs` is every JSON log line
 * the hub printed so far (parsed), `onLog(fn)` subscribes to the lines to come, `stop()` ends the process and drops the schema.
 */
export async function startGoHub({ bin = hubBin(), env = {}, startupMs = 20_000 } = {}) {
  bin = resolve(bin);
  if (!existsSync(bin)) throw new Error(`startGoHub: HUB_BIN does not exist: ${bin}`);
  const databaseUrl = await createSchema();
  const logs = [];
  const listeners = new Set();
  let raw = '';
  let exited = null;
  const childEnv = { PATH: process.env.PATH, HUB_DATABASE_URL: databaseUrl, PORT: '0', HUB_LOG_NOTIFIER: '1', ...env };
  const child = spawn(bin, [], { env: childEnv, stdio: ['ignore', 'pipe', 'pipe'] });
  const closed = new Promise((resolve) => child.on('close', (code, signal) => { exited = { code, signal }; resolve(exited); }));
  let stderr = '';
  child.stderr.on('data', (c) => (stderr += c));
  let buf = '';
  child.stdout.on('data', (c) => {
    raw += c;
    buf += c;
    let i;
    while ((i = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, i);
      buf = buf.slice(i + 1);
      let o;
      try { o = JSON.parse(line); } catch { o = { msg: line }; }
      logs.push(o);
      for (const fn of listeners) fn(o);
    }
  });

  const handle = {
    base: '', port: 0, logs, process: child, env: childEnv, databaseUrl,
    onLog: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
    stop: async () => {
      if (!live.has(handle)) return; // idempotent
      live.delete(handle);
      if (!exited) {
        child.kill('SIGTERM'); // graceful: the hub wakes its long-polls and closes its pool; only the process this module started
        const t = setTimeout(() => child.kill('SIGKILL'), 10_000);
        await closed;
        clearTimeout(t);
      }
      await dropSchema(databaseUrl);
    },
  };
  live.add(handle);

  try {
    const deadline = Date.now() + startupMs;
    while (!handle.port) {
      const l = logs.find((o) => o.msg === 'unstick hub listening');
      if (l) handle.port = l.port;
      else if (exited) throw new Error(`the hub exited during start-up (${JSON.stringify(exited)}):\n${raw}${stderr}`);
      else if (Date.now() > deadline) throw new Error(`the hub did not start within ${startupMs} ms:\n${raw}${stderr}`);
      else await new Promise((r) => setTimeout(r, 20));
    }
    handle.base = `http://127.0.0.1:${handle.port}`;
    for (;;) {
      try {
        if ((await fetch(`${handle.base}/healthz`)).ok) break;
      } catch { /* not listening yet */ }
      if (exited) throw new Error(`the hub exited during start-up (${JSON.stringify(exited)}):\n${raw}${stderr}`);
      if (Date.now() > deadline) throw new Error(`/healthz did not answer within ${startupMs} ms`);
      await new Promise((r) => setTimeout(r, 20));
    }
  } catch (e) {
    await handle.stop().catch(() => {});
    throw e;
  }
  return handle;
}

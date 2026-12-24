// The hub the iOS contract and UI tests talk to, started as a separate process.
//   default           the Node hub in server/ (in-memory database)
//   HUB_BIN=<path>    that compiled Go `unstick-hub`, on a fresh Postgres schema (UNSTICK_TEST_DATABASE_URL, see server/test/go-hub.mjs)
// Long asks and leases, so a slow simulator cannot make the asks the tests rely on expire.
import { spawn } from 'node:child_process';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const serverDir = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'server');
const TIMING = { HUB_DEFAULT_TTL: '3600', HUB_LEASE_SEC: '3600' };

/** Resolves to { base, stop } — `stop()` ends the process this function started (and drops its schema), and must be awaited. */
export async function bootHub() {
  if (process.env.HUB_BIN) {
    const { startGoHub } = await import(pathToFileURL(join(serverDir, 'test', 'go-hub.mjs')).href);
    const h = await startGoHub({ env: TIMING });
    console.log(`hub: Go binary ${process.env.HUB_BIN} on ${h.base}`);
    return { base: h.base, stop: () => h.stop() };
  }
  const hub = spawn(process.execPath, ['src/index.mjs'], { cwd: serverDir, env: { PATH: process.env.PATH, PORT: '0', HUB_DB: ':memory:', ...TIMING } });
  let hubLog = '';
  const port = await new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error(`hub did not start:\n${hubLog}`)), 10_000);
    hub.stdout.on('data', (c) => {
      hubLog += c;
      const m = /"port":(\d+)/.exec(hubLog);
      if (m) { clearTimeout(t); resolve(Number(m[1])); }
    });
    hub.stderr.on('data', (c) => (hubLog += c));
  });
  return { base: `http://127.0.0.1:${port}`, stop: async () => { hub.kill('SIGTERM'); } }; // the hub this function started
}

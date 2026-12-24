// The hub the iOS contract and UI tests talk to: the compiled Go `unstick-hub` as a separate process on a fresh Postgres schema.
// Which binary and which database: HUB_BIN and UNSTICK_TEST_DATABASE_URL, see scripts/hub-harness/go-hub.mjs (without HUB_BIN the hub
// is built from hub/ when Go is installed; hub/scripts/dev-db.sh start gives a local Postgres).
// Long asks and leases, so a slow simulator cannot make the asks the tests rely on expire.
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const harness = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'scripts', 'hub-harness', 'go-hub.mjs');
const TIMING = { HUB_DEFAULT_TTL: '3600', HUB_LEASE_SEC: '3600' };

/** Resolves to { base, stop } — `stop()` ends the process this function started (and drops its schema), and must be awaited. */
export async function bootHub() {
  const { startGoHub, hubBin } = await import(pathToFileURL(harness).href);
  const h = await startGoHub({ env: TIMING });
  console.log(`hub: ${hubBin()} on ${h.base}`);
  return { base: h.base, stop: () => h.stop() };
}

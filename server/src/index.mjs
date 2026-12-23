import { mkdirSync } from 'node:fs';
import { dirname } from 'node:path';
import { createHub } from './app.mjs';
import { loadConfig } from './config.mjs';
import { openDb } from './db.mjs';

const cfg = loadConfig();
if (cfg.dbPath !== ':memory:') mkdirSync(dirname(cfg.dbPath), { recursive: true });
const db = openDb(cfg.dbPath);
const hub = createHub({ cfg, db });

const addr = await hub.listen();
console.log(
  JSON.stringify({
    msg: 'unstick hub listening',
    port: addr.port,
    notifiers: hub.notifier.channels,
    publicUrl: cfg.publicUrl || null,
    registration: cfg.registration,
    graceSec: cfg.graceSec,
  }),
);
if (!cfg.apns && !cfg.ntfy) {
  console.warn('WARNING: no push channel configured (APNs/ntfy) — asks will be logged only; require_delivery asks will be refused.');
}
if (cfg.registration === 'open' && !cfg.registerToken) {
  console.warn('NOTE: sign-up is open without HUB_REGISTER_TOKEN. Fine on localhost; before exposing this server set HUB_REGISTER_TOKEN or HUB_REGISTRATION=closed (App Attest arrives with the iOS app in M2).');
}

for (const sig of ['SIGTERM', 'SIGINT']) {
  process.on(sig, async () => {
    console.log(`${sig}: shutting down`);
    await hub.close();
    db.close();
    process.exit(0);
  });
}

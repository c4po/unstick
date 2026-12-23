#!/usr/bin/env node
// Operator tool: works directly on the database (stop nothing — SQLite WAL allows it alongside a running hub).
//
//   node src/admin.mjs create-user [--key-name NAME]   sign up a user from the command line (prints secrets ONCE)
//   node src/admin.mjs list-users
//   node src/admin.mjs set-ntfy HUB_ID new|TOPIC|none   transitional text channel for one user (`new` generates a 128-bit topic)
//   node src/admin.mjs delete-user HUB_ID               remove a user and everything they own
//
// Uses HUB_DB like the server does.

import { Accounts } from './accounts.mjs';
import { loadConfig } from './config.mjs';
import { openDb } from './db.mjs';
import { Store } from './store.mjs';
import { formatHubId, iso } from './util.mjs';

const cfg = loadConfig();
const db = openDb(cfg.dbPath);
const store = new Store(db, { cfg });
const accounts = new Accounts(db, { store, cfg });
const [cmd, ...args] = process.argv.slice(2);

try {
  if (cmd === 'create-user') {
    const i = args.indexOf('--key-name');
    const out = accounts.register({ keyName: i >= 0 ? args[i + 1] : 'default' });
    console.log(
      JSON.stringify(
        { hub_id: out.hub_id, agent_key: out.key.secret, device_credential: out.device.credential, note: 'secrets are shown once' },
        null,
        2,
      ),
    );
  } else if (cmd === 'list-users') {
    for (const u of accounts.listUsers()) {
      console.log(`${formatHubId(u.hub_id)}  created ${iso(u.created_at)}  pending ${store.pendingCounts(u.id)}  ${u.paused ? 'PAUSED ' : ''}${u.ntfy_topic ? 'ntfy ' : ''}`);
    }
  } else if (cmd === 'set-ntfy') {
    const u = accounts.userByHubId(args[0]);
    if (!u) throw new Error('no such hub id');
    if (args[1] === 'new') console.log(accounts.generateNtfyTopic(u.id));
    else {
      accounts.setNtfyTopic(u.id, args[1] === 'none' ? null : args[1]);
      console.log('ok');
    }
  } else if (cmd === 'delete-user') {
    const u = accounts.userByHubId(args[0]);
    if (!u) throw new Error('no such hub id');
    accounts.deleteUser(u);
    console.log('deleted');
  } else {
    console.error('usage: admin.mjs create-user|list-users|set-ntfy|delete-user');
    process.exitCode = 2;
  }
} catch (e) {
  console.error(`admin: ${e.message}`);
  process.exitCode = 1;
}
db.close();

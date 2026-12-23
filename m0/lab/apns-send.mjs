#!/usr/bin/env node
// M0 lab: send ONE test push through APNs (token auth, HTTP/2, zero deps) to the lab app. Needs a PAID developer account.
//
//   node apns-send.mjs --key AuthKey_XXXX.p8 --key-id XXXXXXXXXX --team-id YYYYYYYYYY \
//        --topic lab.approvalhub.m0lab --token <device token shown in the lab app> [--prod] \
//        [--title "Deploy?"] [--body "Build 4711"] [--category m0.two] \
//        [--actions "approve:Approve,deny:Deny"]   # dynamic actions, handled by the NSE (T8); implies --mutable
//        [--mutable] [--time-sensitive] [--collapse-id abc] [--priority 10]
//
// Prints the APNs status/apns-id so you can compare with what the Watch/iPhone actually showed.
// The .p8 is read from the path you give; it is never logged.
import http2 from 'node:http2';
import crypto from 'node:crypto';
import { readFileSync } from 'node:fs';

const args = Object.fromEntries(process.argv.slice(2).reduce((acc, a, i, arr) => {
  if (a.startsWith('--')) acc.push([a.slice(2), arr[i + 1] && !arr[i + 1].startsWith('--') ? arr[i + 1] : true]);
  return acc;
}, []));
for (const k of ['key', 'key-id', 'team-id', 'topic', 'token']) if (!args[k]) { console.error(`missing --${k}`); process.exit(2); }

const b64u = (b) => Buffer.from(b).toString('base64url');
const jwt = (() => {
  const head = b64u(JSON.stringify({ alg: 'ES256', kid: args['key-id'] }));
  const claims = b64u(JSON.stringify({ iss: args['team-id'], iat: Math.floor(Date.now() / 1000) }));
  const sig = crypto.sign('sha256', Buffer.from(`${head}.${claims}`), { key: readFileSync(args.key), dsaEncoding: 'ieee-p1363' });
  return `${head}.${claims}.${b64u(sig)}`;
})();

const aps = { alert: { title: args.title ?? 'M0 push test', body: args.body ?? `sent ${new Date().toLocaleTimeString()}` }, sound: 'default' };
if (args.category) aps.category = args.category;
if (args.mutable || args.actions) aps['mutable-content'] = 1;
if (args['time-sensitive']) aps['interruption-level'] = 'time-sensitive';
const payload = { aps };
if (args.actions) payload.m0_actions = String(args.actions).split(',');

const host = args.prod ? 'https://api.push.apple.com' : 'https://api.sandbox.push.apple.com';
const client = http2.connect(host);
client.on('error', (e) => { console.error('connect error', e.message); process.exit(1); });
const headers = {
  ':method': 'POST', ':path': `/3/device/${args.token}`, authorization: `bearer ${jwt}`,
  'apns-topic': args.topic, 'apns-push-type': 'alert', 'apns-priority': String(args.priority ?? 10),
};
if (args['collapse-id']) headers['apns-collapse-id'] = String(args['collapse-id']);
const req = client.request(headers);
let status; let body = ''; let apnsId;
req.on('response', (h) => { status = h[':status']; apnsId = h['apns-id']; });
req.on('data', (c) => { body += c; });
req.on('end', () => {
  console.log(`${host} -> ${status} apns-id=${apnsId} ${body}`);
  console.log('payload sent:', JSON.stringify(payload));
  client.close();
  process.exit(status === 200 ? 0 : 1);
});
req.end(JSON.stringify(payload));

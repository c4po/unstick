#!/usr/bin/env node
// M0 lab: tiny LAN HTTP server that logs every POST with a receive timestamp, for test T9
// ("how long from tapping an action on the Watch until the server hears about it?").
// Compare the app's `t_ms` (time it posted) with the receive time printed here.
//   node echo-server.mjs [port=8099]        then set the app's endpoint to http://<your-mac-LAN-ip>:8099/act
import http from 'node:http';
import os from 'node:os';

const port = Number(process.argv[2] ?? 8099);
http.createServer((req, res) => {
  let body = '';
  req.on('data', (c) => { body += c; });
  req.on('end', () => {
    const now = Date.now();
    let j; try { j = JSON.parse(body); } catch { j = null; }
    const lag = j?.t_ms ? ` app->server ${now - j.t_ms} ms` : '';
    console.log(`${new Date(now).toISOString()} ${req.method} ${req.url} from ${req.socket.remoteAddress} ${body}${lag}`);
    res.writeHead(200, { 'content-type': 'application/json' }).end('{"ok":true}');
  });
}).listen(port, '0.0.0.0', () => {
  const ips = Object.values(os.networkInterfaces()).flat().filter((i) => i && i.family === 'IPv4' && !i.internal).map((i) => i.address);
  console.log(`echo-server listening on :${port}  ->  try http://${ips[0] ?? '<your-ip>'}:${port}/act`);
});

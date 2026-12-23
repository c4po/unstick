import crypto from 'node:crypto';
import http2 from 'node:http2';
import { renderAsk, renderResolved, strings } from '../render.mjs';

const HOSTS = { production: 'https://api.push.apple.com', sandbox: 'https://api.sandbox.push.apple.com' };
const DEAD_REASONS = new Set(['Unregistered', 'BadDeviceToken', 'DeviceTokenNotForTopic']);
const b64u = (b) => Buffer.from(b).toString('base64url');

/**
 * Direct APNs HTTP/2 client (token-based auth, .p8 key). No dependencies.
 *
 * Push targets always come from the DATABASE, per user — never from the request (F7).
 * Notification categories the iOS app registers:
 *   APPROVAL / APPROVAL_HIGH  -> approve + deny (HIGH: open the app, no inline approve)
 *   ASK_OPEN                  -> "open to answer" for choice/text/notify
 * A resolved ask is pushed again with the SAME apns-collapse-id, which makes iOS (and the paired
 * Watch) replace the old alert in place instead of leaving it behind.
 * (M2 replaces the body with a minimal wake-up payload + NSE fetch; see DESIGN F12/E1.)
 */
export class ApnsNotifier {
  name = 'apns';

  constructor({ key, keyId, teamId, topic, hostOverride, lang = 'zh', accounts, log = () => {}, now = Date.now }) {
    this.key = crypto.createPrivateKey(key);
    Object.assign(this, { keyId, teamId, topic, hostOverride, lang, accounts, log, now });
    this.sessions = new Map();
    this.cached = null;
  }

  reachable(userId) {
    return this.accounts.pushTargets(userId).length > 0;
  }

  jwt() {
    const iat = Math.floor(this.now() / 1000);
    // Apple rejects tokens older than 60 min and throttles refreshes faster than 20 min.
    if (this.cached && iat - this.cached.iat < 45 * 60) return this.cached.token;
    const head = b64u(JSON.stringify({ alg: 'ES256', kid: this.keyId }));
    const claims = b64u(JSON.stringify({ iss: this.teamId, iat }));
    const sig = crypto.sign('sha256', Buffer.from(`${head}.${claims}`), { key: this.key, dsaEncoding: 'ieee-p1363' });
    this.cached = { iat, token: `${head}.${claims}.${b64u(sig)}` };
    return this.cached.token;
  }

  session(device) {
    const host = this.hostOverride ?? HOSTS[device.apns_env];
    let s = this.sessions.get(host);
    if (s && !s.closed && !s.destroyed) return s;
    s = http2.connect(host);
    const drop = () => {
      if (this.sessions.get(host) === s) this.sessions.delete(host);
    };
    s.on('error', drop);
    s.on('close', drop);
    s.on('goaway', drop);
    s.unref();
    this.sessions.set(host, s);
    return s;
  }

  post(device, payload, { pushType = 'alert', priority = 10, collapseId, expiresAtSec } = {}) {
    return new Promise((resolve, reject) => {
      let stream;
      try {
        stream = this.session(device).request({
          ':method': 'POST',
          ':path': `/3/device/${device.apns_token}`,
          authorization: `bearer ${this.jwt()}`,
          'apns-topic': this.topic,
          'apns-push-type': pushType,
          'apns-priority': String(priority),
          ...(collapseId ? { 'apns-collapse-id': collapseId.slice(0, 64) } : {}),
          ...(expiresAtSec ? { 'apns-expiration': String(expiresAtSec) } : {}),
          'content-type': 'application/json',
        });
      } catch (e) {
        return reject(e);
      }
      let status = 0;
      let body = '';
      stream.setTimeout(10_000, () => stream.close(http2.constants.NGHTTP2_CANCEL));
      stream.on('response', (h) => (status = h[':status']));
      stream.on('data', (c) => (body += c));
      stream.on('error', reject);
      stream.on('close', () => {
        let reason;
        try {
          reason = JSON.parse(body || '{}').reason;
        } catch {
          /* ignore */
        }
        resolve({ status, reason });
      });
      stream.end(JSON.stringify(payload));
    });
  }

  async fanout(userId, payload, opts) {
    const devices = this.accounts.pushTargets(userId);
    if (!devices.length) return { sent: 0, failed: 0, skipped: true, error: 'no reachable devices' };
    let sent = 0;
    let failed = 0;
    let error;
    await Promise.all(
      devices.map(async (d) => {
        try {
          const { status, reason } = await this.post(d, payload, opts);
          if (status === 200) sent++;
          else {
            failed++;
            error = `APNs ${status} ${reason ?? ''}`.trim();
            this.log({ msg: 'apns reject', status, reason, device: d.id });
            if (status === 410 || DEAD_REASONS.has(reason)) this.accounts.markUnreachable(d.apns_token); // F9
          }
        } catch (e) {
          failed++;
          error = e.message;
          this.log({ msg: 'apns error', error: e.message });
        }
      }),
    );
    return { sent, failed, error };
  }

  requestPayload(ask, { reminder }) {
    const r = renderAsk(ask, this.lang, { reminder });
    // A high-risk approval can only be denied from the notification, so say where to approve it.
    const body = ask.type === 'approval' && ask.risk === 'high' ? `${r.body}\n${strings(this.lang).highHint}` : r.body;
    return {
      aps: {
        alert: { title: r.title, subtitle: r.subtitle, body },
        sound: reminder ? undefined : 'default',
        // low: one-tap approve/deny anywhere (lock screen, Watch); medium: approving needs the phone unlocked (authFloor 'unlock');
        // high: Deny only (always safe); approving means opening the app (Face ID there). The app registers all four categories.
        category: ask.type === 'approval' ? (ask.risk === 'high' ? 'APPROVAL_HIGH' : ask.risk === 'medium' ? 'APPROVAL_UNLOCK' : 'APPROVAL') : 'ASK_OPEN',
        'thread-id': ask.thread ?? ask.origin?.key_name ?? 'asks',
        // Only high-risk asks may break through Focus (5.1); everything else stays a normal alert.
        'interruption-level': ask.risk === 'high' ? 'time-sensitive' : 'active',
        'relevance-score': ask.risk === 'high' ? 1 : 0.7,
      },
      hub: { v: 1, id: ask.id, type: ask.type, nonce: ask.nonce, risk: ask.risk, code: ask.binding_code, expires_at: ask.expires_at },
    };
  }

  requested(ask, { userId, reminder = false } = {}) {
    return this.fanout(userId, this.requestPayload(ask, { reminder }), {
      collapseId: ask.id,
      expiresAtSec: Math.floor(Date.parse(ask.expires_at) / 1000),
    });
  }

  reminded(ask, ctx) {
    return this.requested(ask, { ...ctx, reminder: true });
  }

  resolved(ask, { userId }) {
    const r = renderResolved(ask, this.lang);
    const payload = {
      aps: {
        alert: { title: r.title, body: r.body },
        'thread-id': ask.thread ?? ask.origin?.key_name ?? 'asks',
        // Quiet replacement of the original alert: no sound, doesn't light up the screen.
        'interruption-level': 'passive',
      },
      hub: { v: 1, id: ask.id, status: ask.status, status_reason: ask.status_reason, resolved: true },
    };
    return this.fanout(userId, payload, { collapseId: ask.id });
  }

  close() {
    for (const s of this.sessions.values()) s.close();
    this.sessions.clear();
  }
}

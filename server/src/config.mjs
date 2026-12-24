import { readFileSync } from 'node:fs';
import { RISKS } from './util.mjs';

const int = (v, d) => (v === undefined || v === '' ? d : Number.parseInt(v, 10));

function readKey(env) {
  if (env.APNS_KEY_P8) {
    const v = env.APNS_KEY_P8.trim();
    // Accept raw PEM or base64(PEM) — multi-line env vars are awkward on most PaaS.
    return v.startsWith('-----BEGIN') ? v : Buffer.from(v, 'base64').toString('utf8');
  }
  if (env.APNS_KEY_PATH) return readFileSync(env.APNS_KEY_PATH, 'utf8');
  return null;
}

export function loadConfig(env = process.env) {
  const cfg = {
    port: int(env.PORT, 8080),
    dbPath: env.HUB_DB || './data/hub.db',
    publicUrl: (env.HUB_PUBLIC_URL || '').replace(/\/$/, ''),
    lang: env.HUB_LANG === 'en' ? 'en' : 'zh',
    // What goes through Apple in a push. `minimal` (default, DESIGN F12/E1): a generic alert + the ask id; the app's
    // notification extension fetches the real text from THIS server. `full`: title/command in the push itself.
    pushContent: env.HUB_PUSH_CONTENT === 'full' ? 'full' : 'minimal',

    // ask lifetime
    defaultTtlSec: int(env.HUB_DEFAULT_TTL, 300),
    maxTtlSec: int(env.HUB_MAX_TTL, 86_400), // A9: TTL ceiling 24 h
    graceSec: int(env.HUB_GRACE_SEC, 30), // 5.6: how long a hook-mirrored prompt waits before reaching the phone
    leaseSec: int(env.HUB_LEASE_SEC, 60), // agent liveness: no read for this long and nobody waiting => agent_gone
    pollIntervalSec: int(env.HUB_POLL_INTERVAL, 5),
    remindSec: int(env.HUB_REMIND_SEC, 45),

    // fairness / abuse (A6, F11)
    ratePerMin: int(env.HUB_RATE_PER_MIN, 60),
    dailyQuota: int(env.HUB_DAILY_QUOTA, 2000),
    maxPendingPerKey: int(env.HUB_MAX_PENDING_PER_KEY, 50),
    maxPendingPerUser: int(env.HUB_MAX_PENDING_PER_USER, 200),
    maxKeysPerUser: int(env.HUB_MAX_KEYS, 20),
    maxWaitersPerUser: int(env.HUB_MAX_WAITERS, 20),
    authFailPerMin: int(env.HUB_AUTH_FAIL_PER_MIN, 60), // per source address, checked before verifying
    authFailPerHub: int(env.HUB_AUTH_FAIL_PER_HUB, 30), // per hub_id, applied after verifying (cannot lock a real user out)

    // sign-up (F1). App Attest arrives with the iOS app (M2); until then: rate limit + optional shared token + off switch.
    registration: env.HUB_REGISTRATION === 'closed' ? 'closed' : 'open',
    registerToken: env.HUB_REGISTER_TOKEN || null,
    registerPerHour: int(env.HUB_REGISTER_PER_HOUR, 20),
    testRequestsPerHour: int(env.HUB_TEST_REQUESTS_PER_HOUR, 30), // the app's "send a test request" button, per account
    trustProxy: env.HUB_TRUST_PROXY === '1', // set when the hub sits behind exactly ONE proxy you run (Fly, nginx…), else all clients share one rate-limit address

    linkMaxRisk: env.HUB_LINK_MAX_RISK || 'medium',
    secret: env.HUB_SECRET || null,
    logNotifier: env.HUB_LOG_NOTIFIER === '1',
    sweepMs: 1000,
    apns: null,
    ntfy: null,
  };
  if (!RISKS.includes(cfg.linkMaxRisk)) throw new Error('HUB_LINK_MAX_RISK must be low|medium|high');
  if (cfg.maxTtlSec < 10 || cfg.graceSec < 0 || cfg.leaseSec < 5) throw new Error('invalid ttl/grace/lease configuration');

  const key = readKey(env);
  if (key || env.APNS_KEY_ID || env.APNS_TEAM_ID || env.APNS_TOPIC) {
    for (const k of ['APNS_KEY_ID', 'APNS_TEAM_ID', 'APNS_TOPIC']) {
      if (!env[k]) throw new Error(`APNs is partly configured: ${k} is missing`);
    }
    if (!key) throw new Error('APNs is partly configured: set APNS_KEY_P8 or APNS_KEY_PATH');
    cfg.apns = {
      key,
      keyId: env.APNS_KEY_ID,
      teamId: env.APNS_TEAM_ID,
      topic: env.APNS_TOPIC,
      hostOverride: env.APNS_HOST_OVERRIDE || undefined, // tests only (points at a local h2c mock)
    };
  }
  // Transitional text channel. Topics are per user (users.ntfy_topic); the server only knows where ntfy lives.
  if (env.NTFY_URL || env.NTFY_ENABLED === '1') {
    if (!cfg.publicUrl) throw new Error('ntfy needs HUB_PUBLIC_URL (action buttons call back to the hub)');
    cfg.ntfy = { url: env.NTFY_URL || 'https://ntfy.sh', token: env.NTFY_TOKEN || undefined };
  }
  return cfg;
}

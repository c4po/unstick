import { ApnsNotifier } from './apns.mjs';
import { NtfyNotifier } from './ntfy.mjs';

/** Dev/test channel: prints what would have been pushed. Counts as "reachable" only when explicitly enabled. */
class LogNotifier {
  name = 'log';
  constructor(log, reachable) {
    this.log = log;
    this._reachable = reachable;
  }
  reachable() {
    return this._reachable;
  }
  requested(ask) {
    this.log({ msg: 'notify', risk: ask.risk, type: ask.type, id: ask.id });
    return { sent: 0, failed: 0, note: 'log only' };
  }
  reminded(ask) {
    this.log({ msg: 'remind', id: ask.id });
    return { sent: 0, failed: 0 };
  }
}

const withTimeout = (p, ms) =>
  Promise.race([Promise.resolve(p), new Promise((_, rej) => setTimeout(() => rej(new Error('notify timeout')), ms).unref())]);

/**
 * Fans out to every configured channel for ONE user. A failing channel never blocks another channel,
 * and nothing here can fail an ask (the worst outcome of a push problem is "no push").
 */
export function createNotifier({ cfg, store, accounts, sign, log, fetch, now = Date.now, extra = [] }) {
  const channels = [...extra]; // `extra`: injected channels (tests)
  if (cfg.apns) channels.push(new ApnsNotifier({ ...cfg.apns, lang: cfg.lang, pushContent: cfg.pushContent, accounts, log, now }));
  if (cfg.ntfy) {
    channels.push(new NtfyNotifier({ ...cfg.ntfy, publicUrl: cfg.publicUrl, sign, linkMaxRisk: cfg.linkMaxRisk, lang: cfg.lang, store, fetch, log }));
  }
  if (!channels.length || cfg.logNotifier) channels.push(new LogNotifier(log, cfg.logNotifier));

  async function run(method, ask, userId) {
    const results = await Promise.all(
      channels.map(async (ch) => {
        if (typeof ch[method] !== 'function') return { name: ch.name, sent: 0, failed: 0 };
        try {
          return { name: ch.name, ...(await withTimeout(ch[method](ask, { userId }), 4000)) };
        } catch (e) {
          log({ msg: 'notify failed', channel: ch.name, method, error: e.message });
          return { name: ch.name, sent: 0, failed: 1, error: e.message };
        }
      }),
    );
    const sent = results.reduce((n, r) => n + (r.sent || 0), 0);
    const failed = results.reduce((n, r) => n + (r.failed || 0), 0);
    store.audit(userId, ask.id, `notify_${method}`, 'system', { sent, failed, channels: results.map((r) => ({ name: r.name, sent: r.sent, failed: r.failed, error: r.error })) });
    return { sent, failed, channels: results };
  }

  return {
    channels: channels.map((c) => c.name),
    /** Is there ANY channel that could reach this user right now? (require_delivery, F9) */
    reachable: (userId) => channels.some((c) => c.reachable?.(userId)),
    deliver: (ask, userId) => run('requested', ask, userId),
    remind: (ask, userId) => run('reminded', ask, userId),
    resolved: (ask, userId) => run('resolved', ask, userId),
    close: () => channels.forEach((c) => c.close?.()),
  };
}

import { riskRank } from '../util.mjs';
import { renderAsk, strings } from '../render.mjs';

/**
 * Transitional TEXT channel that works before the iOS app exists: ntfy.sh or a self-hosted ntfy.
 * The topic is per user (users.ntfy_topic) and acts as a password — use a long random one.
 *
 * What is and is not promised (DESIGN C8 / F16): the notification text is reliable; whether ntfy's
 * iOS action buttons work is UNPROVEN, so every message also carries the one-time links in plain text.
 * Link decisions are capped at HUB_LINK_MAX_RISK (default medium); high risk is text-only ("open the app").
 */
export class NtfyNotifier {
  name = 'ntfy';

  constructor({ url, token, publicUrl, sign, linkMaxRisk, lang = 'zh', store, fetch = globalThis.fetch, log = () => {} }) {
    Object.assign(this, { url: url.replace(/\/$/, ''), token, publicUrl, sign, linkMaxRisk, lang, store, fetch, log });
  }

  topic(userId) {
    return this.store.user(userId)?.ntfy_topic ?? null;
  }

  reachable(userId) {
    return !!this.topic(userId);
  }

  links(ask) {
    if (ask.type !== 'approval' || riskRank(ask.risk) > riskRank(this.linkMaxRisk)) return [];
    return (ask.options ?? [])
      .filter((o) => o.effect)
      .map((o) => ({ option: o, url: `${this.publicUrl}/d/${ask.id}/${encodeURIComponent(o.id)}?s=${this.sign(ask.id, o.id, ask.nonce)}` }));
  }

  async requested(ask, { userId, reminder = false } = {}) {
    const topic = this.topic(userId);
    if (!topic) return { sent: 0, failed: 0, skipped: true };
    const t = strings(this.lang);
    const r = renderAsk(ask, this.lang, { reminder });
    const links = this.links(ask);
    const note = ask.type === 'approval' && !links.length ? `\n⚠️ ${t.risk.high}: ${this.lang === 'zh' ? '请在 App 中处理' : 'open the app'}` : '';
    const textLinks = links.length ? `\n${links.map((l) => `${l.option.label}: ${l.url}`).join('\n')}` : '';
    const body = {
      topic,
      title: r.title,
      message: `${r.subtitle}\n${r.body}${note}${textLinks}`,
      priority: ask.risk === 'high' ? 5 : 4,
      tags: [ask.risk === 'high' ? 'rotating_light' : 'hourglass'],
      actions: links.map((l) => ({ action: 'http', label: l.option.label, url: l.url, method: 'POST', clear: true })),
    };
    const res = await this.fetch(this.url, {
      method: 'POST',
      headers: { 'content-type': 'application/json', ...(this.token ? { authorization: `Bearer ${this.token}` } : {}) },
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const err = `ntfy ${res.status}`;
      this.log({ msg: 'ntfy reject', error: err });
      return { sent: 0, failed: 1, error: err };
    }
    return { sent: 1, failed: 0 };
  }

  reminded(ask, ctx) {
    return this.requested(ask, { ...ctx, reminder: true });
  }
}

import { strings } from './render.mjs';

/**
 * The tiny web page behind a one-time decision link (ntfy channel, C8 / F16).
 *
 * Opening a link must never decide anything — mail scanners, link previews and prefetchers all GET URLs — so the link opens
 * THIS page (GET, no side effects) which shows what is being approved, and only the button on it (POST) answers.
 * Everything shown comes from the already redacted/cleaned display fields and is HTML-escaped; the page loads nothing
 * external and its CSP forbids scripts altogether.
 */

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

export const HTML_HEADERS = {
  'content-type': 'text/html; charset=utf-8',
  'cache-control': 'no-store',
  'x-content-type-options': 'nosniff',
  'x-frame-options': 'DENY',
  'referrer-policy': 'no-referrer',
  'content-security-policy': "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
};

const TEXT = {
  zh: {
    pressToDecide: '点下面的按钮才会生效，只有你本人应该点它。',
    code: '核对码',
    expires: '有效期至',
    nothing: '什么都没有发生。',
    answered: '这个请求已经处理过了。',
    needsApp: '这个请求风险较高，只能在 App 里处理。',
    invalid: '链接无效或已失效。',
    done: { accept: '已批准 ✓', decline: '已拒绝 ✗' },
    back: '可以关闭这个页面了。',
    expired: '这个请求已过期，agent 已回到本地提示。',
  },
  en: {
    pressToDecide: 'Nothing happens until you press the button. Only you should press it.',
    code: 'Check code',
    expires: 'Valid until',
    nothing: 'Nothing was done.',
    answered: 'This request has already been handled.',
    needsApp: 'This request is high risk and can only be answered in the app.',
    invalid: 'This link is invalid or no longer valid.',
    done: { accept: 'Approved ✓', decline: 'Declined ✗' },
    back: 'You can close this page.',
    expired: 'This request expired; the agent went back to its local prompt.',
  },
};
export const pageText = (lang) => TEXT[lang === 'en' ? 'en' : 'zh'];

const CSS = 'body{font:16px/1.45 -apple-system,system-ui,sans-serif;margin:0;padding:20px;background:#f2f2f7;color:#111}main{max-width:34rem;margin:0 auto;background:#fff;border-radius:14px;padding:18px}h1{font-size:1.15rem;margin:0 0 6px}pre{background:#f2f2f7;border-radius:8px;padding:10px;white-space:pre-wrap;word-break:break-word;font-size:.85rem}.meta{color:#555;font-size:.85rem}button{font:600 1.05rem system-ui;width:100%;padding:14px;border:0;border-radius:12px;margin-top:14px;color:#fff;background:#0a84ff}button.deny{background:#d70015}.high{color:#d70015;font-weight:600}';

function shell(lang, title, inner) {
  return `<!doctype html><html lang="${lang === 'en' ? 'en' : 'zh'}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex"><title>${esc(title)}</title><style>${CSS}</style></head><body><main>${inner}</main></body></html>`;
}

/** A page that only tells the person something (invalid link, already handled, needs the app, result). */
export function messagePage(lang, heading, detail) {
  const t = pageText(lang);
  return shell(lang, heading, `<h1>${esc(heading)}</h1><p>${esc(detail ?? '')}</p><p class="meta">${esc(t.back)}</p>`);
}

/** The confirmation page: what will be approved/declined, and the one button that does it. `a` is the hydrated ask. */
export function confirmPage({ a, option, lang, postPath, expiresAt }) {
  const t = pageText(lang);
  const s = strings(lang);
  const act = a.action ?? {};
  const lines = [act.tool && `${act.tool}`, act.command, act.cwd && `cwd: ${act.cwd}`, act.detail].filter(Boolean).join('\n');
  const deny = option.effect === 'deny';
  // Approval options are always the fixed allow/deny pair, stored with Chinese default labels, so label by effect in the hub's language.
  const label = deny ? s.deny : s.approve;
  return shell(
    lang,
    a.title,
    `<h1>${esc(a.title)}</h1>
<p class="meta${a.risk === 'high' ? ' high' : ''}">${esc(s.icon[a.risk] ?? '')} ${esc(s.risk[a.risk] ?? a.risk)}${a.binding_code ? ` · ${esc(t.code)} <b>${esc(a.binding_code)}</b>` : ''}${expiresAt ? ` · ${esc(t.expires)} ${esc(expiresAt)}` : ''}</p>
${lines ? `<pre>${esc(lines)}</pre>` : ''}
<form method="post" action="${esc(postPath)}"><button${deny ? ' class="deny"' : ''} type="submit">${esc(label)}</button></form>
<p class="meta">${esc(t.pressToDecide)}</p>`,
  );
}

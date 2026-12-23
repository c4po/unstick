/**
 * Text safety for everything a human is about to read on a phone or a watch (A5, E2, 7.2).
 *
 *  - redact(): common secret formats are replaced BEFORE display/logging. The payload hash is
 *    still computed on the original, so "what you saw" and "what runs" stay bound together.
 *  - clean(): strips control characters, bidi overrides and zero-width characters (the "Trojan
 *    Source" family), normalises newlines, truncates and says how much was cut.
 *  - flags(): cheap warnings (mixed-script look-alikes, hidden characters that were removed).
 */

const SECRET_PATTERNS = [
  [/-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)/g, '[redacted private key]'],
  [/\bahk_[A-Za-z0-9_-]{20,}/g, 'ahk_[redacted]'],
  [/\bdvc_[A-Za-z0-9_-]{20,}/g, 'dvc_[redacted]'],
  [/\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/g, 'AKIA[redacted]'],
  [/\bgh[pousr]_[A-Za-z0-9]{30,}\b/g, 'gh_[redacted]'],
  [/\bgithub_pat_[A-Za-z0-9_]{30,}\b/g, 'github_pat_[redacted]'],
  [/\bsk-[A-Za-z0-9_-]{20,}\b/g, 'sk-[redacted]'],
  [/\bxox[abprs]-[A-Za-z0-9-]{10,}\b/g, 'xox-[redacted]'],
  [/\bAIza[0-9A-Za-z_-]{30,}\b/g, 'AIza[redacted]'],
  [/\bya29\.[0-9A-Za-z_-]{20,}\b/g, 'ya29.[redacted]'],
  [/\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b/g, '[redacted jwt]'],
  [/(\bBearer\s+)[A-Za-z0-9._~+/=-]{16,}/gi, '$1[redacted]'],
  [/(\bAuthorization:\s*(?:Basic|Bearer|Token)\s+)\S+/gi, '$1[redacted]'],
  // scheme://user:password@host
  [/(\b[a-z][a-z0-9+.-]*:\/\/[^\s/:@]+:)[^\s/@]+(@)/gi, '$1[redacted]$2'],
  // KEY=value / --password value / "password": "value" for names that look secret
  [
    /(\b[A-Za-z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|apikey|private[_-]?key|credential)[A-Za-z0-9_.-]*["']?\s*[=:]\s*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s"'&;]{4,})/gi,
    '$1[redacted]',
  ],
  [/(--(?:password|passwd|token|secret|api-key)(?:=|\s+))("[^"\n]+"|'[^'\n]+'|\S+)/gi, '$1[redacted]'],
];

export function redact(text) {
  if (typeof text !== 'string' || !text) return text;
  let out = text;
  for (const [re, rep] of SECRET_PATTERNS) out = out.replace(re, rep);
  return out;
}

// C0/C1 controls except \n and \t; bidi embeddings/overrides/isolates; zero-width and invisible formatters; BOM.
const HIDDEN = /[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\u061C\u200B-\u200F\u202A-\u202E\u2060-\u206F\u180E\uFEFF\uFFF9-\uFFFB]/g;

/**
 * @returns {{text: string, truncated: number, hidden: number}}
 * `truncated` = number of characters that were cut, so the UI can say "还有 N 字符".
 */
export function clean(input, max) {
  let s = typeof input === 'string' ? input : '';
  s = s.replace(/\r\n?/g, '\n');
  const before = s.length;
  s = s.replace(HIDDEN, '');
  const hidden = before - s.length;
  let truncated = 0;
  if (Array.from(s).length > max) {
    const chars = Array.from(s);
    truncated = chars.length - max;
    s = `${chars.slice(0, max).join('')}…`;
  }
  return { text: s, truncated, hidden };
}

/** Letters from scripts that are classic Latin look-alikes. */
const LOOKALIKE = /[\u0370-\u03FF\u0400-\u04FF\u0530-\u058F\u13A0-\u13FF\uFF00-\uFFEF]/;
const LATIN = /[A-Za-z]/;

/** Warnings for the human to see next to the text (never blocks anything). */
export function flags(original, cleaned) {
  const out = [];
  if (cleaned.hidden > 0) out.push('hidden_characters_removed');
  if (cleaned.truncated > 0) out.push('truncated');
  if (typeof original === 'string' && LOOKALIKE.test(original) && LATIN.test(original)) out.push('mixed_script');
  return out;
}

/** redact → clean, in that order, with the flags that matter. */
export function safeText(input, max) {
  if (input == null || input === '') return { text: undefined, flags: [] };
  const c = clean(redact(String(input)), max);
  return { text: c.text, flags: flags(String(input), c), truncated: c.truncated };
}

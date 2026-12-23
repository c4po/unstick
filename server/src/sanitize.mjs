/**
 * Text safety for everything a human is about to read on a phone or a watch (A5, E2, 7.2).
 *
 *  - redact(): common secret formats are replaced BEFORE display/logging. The payload hash is
 *    still computed on the original, so "what you saw" and "what runs" stay bound together.
 *  - clean(): strips control characters, bidi overrides and zero-width characters (the "Trojan
 *    Source" family), normalises newlines, truncates and says how much was cut.
 *  - flags(): cheap warnings (mixed-script look-alikes, hidden characters that were removed).
 *
 * Everything here runs on the hub's single event loop over attacker-controlled text, so every pattern must be
 * LINEAR: no unbounded prefix before a keyword, no unbounded runs that a later failure can re-scan. Bounded
 * quantifiers ({0,40}) instead of `*` wherever a prefix/suffix is optional. safeText also caps its input first.
 * Order matters: hidden characters are stripped BEFORE redaction, so "ghp_AAAA<zero-width>AAAA" cannot dodge a pattern.
 */

const SECRET_PATTERNS = [
  [/-----BEGIN [A-Z ]{0,30}PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]{0,30}PRIVATE KEY-----|$)/g, '[redacted private key]'],
  [/\bahk_[A-Za-z0-9_-]{20,}/g, 'ahk_[redacted]'],
  [/\bdvc_[A-Za-z0-9_-]{20,}/g, 'dvc_[redacted]'],
  [/\b(?:AKIA|ASIA)[0-9A-Z]{16}\b/g, 'AKIA[redacted]'],
  [/\bgh[pousr]_[A-Za-z0-9]{30,}\b/g, 'gh_[redacted]'],
  [/\bgithub_pat_[A-Za-z0-9_]{30,}\b/g, 'github_pat_[redacted]'],
  [/\bglpat-[A-Za-z0-9_-]{16,}/g, 'glpat-[redacted]'],
  [/\bnpm_[A-Za-z0-9]{30,}\b/g, 'npm_[redacted]'],
  [/\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{16,}\b/g, 'stripe_[redacted]'],
  [/\bsk-[A-Za-z0-9_-]{20,}\b/g, 'sk-[redacted]'],
  [/\bxox[abprs]-[A-Za-z0-9-]{10,}\b/g, 'xox-[redacted]'],
  [/\bAIza[0-9A-Za-z_-]{30,}\b/g, 'AIza[redacted]'],
  [/\bya29\.[0-9A-Za-z_-]{20,}\b/g, 'ya29.[redacted]'],
  [/\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b/g, '[redacted jwt]'],
  [/(\bBearer\s+)[A-Za-z0-9._~+/=-]{16,}/gi, '$1[redacted]'],
  [/(\bAuthorization:\s*(?:Basic|Bearer|Token)\s+)\S+/gi, '$1[redacted]'],
  // scheme://user:password@host — anchored on "://" so there is no unbounded prefix to re-scan
  [/(:\/\/[^\s/:@]{1,200}:)[^\s/@]{1,500}(@)/g, '$1[redacted]$2'],
  // KEY=value / "password": "value" for names that look secret. The keyword is the anchor; only a SHORT suffix
  // (AWS_SECRET_ACCESS_KEY, api_key_id, …) may sit between it and the separator.
  [
    /((?:password|passwd|secret|token|api[_-]?key|apikey|private[_-]?key|credential)[A-Za-z0-9_.-]{0,40}["']?\s*[=:]\s*)("[^"\n]{4,}"|'[^'\n]{4,}'|[^\s"'&;]{4,})/gi,
    '$1[redacted]',
  ],
  [/(--(?:password|passwd|token|secret|api-key)(?:=|\s+))("[^"\n]+"|'[^'\n]+'|\S+)/gi, '$1[redacted]'],
  // credentials given on a command line: curl -u user:pw · sshpass -p pw · mysql -ppw
  [/(\s(?:-u|--user)(?:=|\s+)[^\s:]{1,100}:)\S+/g, '$1[redacted]'],
  [/(\bsshpass\s+-p\s*)("[^"\n]+"|'[^'\n]+'|\S+)/gi, '$1[redacted]'],
  [/(\bmysql(?:dump|admin)?\b[^\n]{0,200}?\s-p)(?!\s)\S+/gi, '$1[redacted]'],
];

export function redact(text) {
  if (typeof text !== 'string' || !text) return text;
  let out = text;
  for (const [re, rep] of SECRET_PATTERNS) out = out.replace(re, rep);
  return out;
}

// C0/C1 controls except \n and \t; soft hyphen; combining grapheme joiner; bidi embeddings/overrides/isolates; fillers
// (Hangul/Khmer/braille blank); zero-width and invisible formatters; variation selectors (not U+FE0F, which emoji
// need); Unicode "tag" characters (invisible text smuggling); BOM.
const HIDDEN = /[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F-\u009F\u00AD\u034F\u061C\u115F\u1160\u17B4\u17B5\u180B-\u180E\u200B-\u200F\u202A-\u202E\u2060-\u206F\u2800\u3164\uFE00-\uFE0E\uFEFF\uFFA0\uFFF9-\uFFFB\u{E0000}-\u{E007F}\u{E0100}-\u{E01EF}]/gu;

/** Normalise newlines and drop hidden characters. Linear. */
export function strip(input) {
  const s = (typeof input === 'string' ? input : '').replace(/\r\n?/g, '\n');
  const text = s.replace(HIDDEN, '');
  return { text, hidden: s.length - text.length };
}

function truncate(s, max) {
  const chars = Array.from(s);
  if (chars.length <= max) return { text: s, truncated: 0 };
  return { text: `${chars.slice(0, max).join('')}…`, truncated: chars.length - max };
}

/**
 * @returns {{text: string, truncated: number, hidden: number}}
 * `truncated` = number of characters that were cut, so the UI can say "还有 N 字符".
 */
export function clean(input, max) {
  const st = strip(input);
  const t = truncate(st.text, max);
  return { text: t.text, truncated: t.truncated, hidden: st.hidden };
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

/**
 * strip → redact → truncate. The input is capped first (4× the display limit): redaction and hashing run on the hub's
 * single event loop, and nothing beyond the cap could ever be shown anyway.
 */
export function safeText(input, max) {
  if (input == null || input === '') return { text: undefined, flags: [] };
  const raw = String(input);
  const cap = max * 4 + 64;
  const capped = raw.length > cap ? raw.slice(0, cap) : raw;
  const st = strip(capped);
  const red = redact(st.text);
  const t = truncate(red, max);
  let { text, truncated } = t;
  if (raw.length > cap) {
    truncated += raw.length - cap;
    if (!text.endsWith('…')) text += '…';
  }
  const c = { text, truncated, hidden: st.hidden };
  return { text, flags: flags(raw.slice(0, cap), c), truncated };
}

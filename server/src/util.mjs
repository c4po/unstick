import { createHash, createHmac, randomBytes, randomInt, timingSafeEqual } from 'node:crypto';

export const sha256 = (s) => createHash('sha256').update(s).digest('hex');
export const hmac = (key, s) => createHmac('sha256', key).update(s).digest('base64url');

export function safeEqual(a, b) {
  const A = Buffer.from(String(a));
  const B = Buffer.from(String(b));
  return A.length === B.length && timingSafeEqual(A, B);
}

// ───────────────────────── identifiers ─────────────────────────

/** Crockford base32: no I, L, O, U — nothing that is easy to misread when typed from a phone screen. */
const B32 = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

export function base32(buf) {
  let bits = 0;
  let value = 0;
  let out = '';
  for (const byte of buf) {
    value = (value << 8) | byte;
    bits += 8;
    while (bits >= 5) {
      out += B32[(value >>> (bits - 5)) & 31];
      bits -= 5;
    }
  }
  if (bits > 0) out += B32[(value << (5 - bits)) & 31];
  return out;
}

/** `ask_` + 128 random bits (26 base32 chars). Never time-based (CIBA wants >=128 bits of entropy). */
export const newAskId = () => `ask_${base32(randomBytes(16))}`;
export const newId = (prefix) => `${prefix}_${base32(randomBytes(12))}`;
export const newNonce = () => randomBytes(16).toString('base64url');

const checkChar = (body) => {
  let sum = 0;
  for (let i = 0; i < body.length; i++) sum += B32.indexOf(body[i]) * (i + 1);
  return B32[sum % 32];
};

/** 10 random base32 chars (50 bits, routing only — NOT a secret) + 1 check char. Stored without dashes. */
export function newHubId() {
  const body = base32(randomBytes(7)).slice(0, 10);
  return body + checkChar(body);
}

export const formatHubId = (id) => `${id.slice(0, 4)}-${id.slice(4, 8)}-${id.slice(8)}`;

/** Accepts what a human types: lower case, dashes/spaces, O/o for 0, I/i/l/L for 1. Returns null if malformed. */
export function normalizeHubId(input) {
  if (typeof input !== 'string') return null;
  const s = input
    .toUpperCase()
    .replace(/[\s-]/g, '')
    .replace(/O/g, '0')
    .replace(/[IL]/g, '1');
  if (!/^[0-9A-HJKMNP-TV-Z]{11}$/.test(s)) return null;
  return checkChar(s.slice(0, 10)) === s[10] ? s : null;
}

export const newAgentKey = () => `ahk_${randomBytes(32).toString('base64url')}`;
export const newDeviceCredential = () => `dvc_${randomBytes(32).toString('base64url')}`;

const BINDING_ALPHABET = '23456789ABCDEFGHJKMNPQRSTUVWXYZ'; // no 0/1/I/O/L
/** Short code shown on the phone AND on the agent side so concurrent asks can't be mixed up (A13). */
export function newBindingCode(taken = new Set(), len = 2) {
  for (let i = 0; i < 200; i++) {
    let c = '';
    for (let j = 0; j < len; j++) c += BINDING_ALPHABET[randomInt(BINDING_ALPHABET.length)];
    if (!taken.has(c)) return c;
  }
  return newBindingCode(taken, len + 1);
}

// ───────────────────────── hashing ─────────────────────────

/** Deterministic JSON: object keys sorted, undefined/null dropped. */
export function canonical(v) {
  if (v === null || v === undefined) return 'null';
  if (Array.isArray(v)) return `[${v.map(canonical).join(',')}]`;
  if (typeof v === 'object') {
    const keys = Object.keys(v)
      .filter((k) => v[k] !== undefined && v[k] !== null)
      .sort();
    return `{${keys.map((k) => `${JSON.stringify(k)}:${canonical(v[k])}`).join(',')}}`;
  }
  return JSON.stringify(v);
}

/** The hash an approval is bound to (computed on the ORIGINAL action, before any redaction). */
export function payloadHash(action) {
  const { kind, tool, command, cwd, detail } = action;
  return `sha256:${sha256(canonical({ kind, tool, command, cwd, detail }))}`;
}

// ───────────────────────── errors, risk, time ─────────────────────────

export class HubError extends Error {
  constructor(status, code, message, extra) {
    super(message || code);
    this.status = status;
    this.code = code;
    if (extra) this.extra = extra;
  }
}

export const RISKS = ['low', 'medium', 'high'];
export const riskRank = (r) => RISKS.indexOf(r);
export const maxRisk = (...rs) => rs.reduce((a, b) => (riskRank(b) > riskRank(a) ? b : a), 'low');

export const iso = (ms) => (ms == null ? null : new Date(ms).toISOString());
export const parseJson = (s, fallback = null) => {
  if (s == null) return fallback;
  try {
    return JSON.parse(s);
  } catch {
    return fallback;
  }
};

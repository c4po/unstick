import vm from 'node:vm';
import { classify } from './classify.mjs';
import { safeText } from './sanitize.mjs';
import { HubError, RISKS, maxRisk, payloadHash } from './util.mjs';

const TYPES = ['approval', 'choice', 'text', 'notify'];
const SOURCES = ['hook', 'mcp', 'api'];
const KINDS = ['bash', 'patch', 'tool', 'other'];
const EFFECTS = ['allow', 'deny'];
const STYLES = ['primary', 'neutral', 'destructive'];
const AUTHS = ['none', 'unlock', 'biometric', 'app_only'];
const AUTH_RANK = (a) => AUTHS.indexOf(a);

export const LIMITS = {
  title: 200, body: 4000, command: 8000, detail: 8000, cwd: 500, tool: 200, label: 12, description: 120,
  idem: 128, thread: 128, challenge: 128, corr: 128, optionId: 40, comment: 500, meta: 2000,
  options: 10, textMax: 1000, pattern: 200,
};

const bad = (msg) => new HubError(400, 'invalid_request', msg);
const isObj = (v) => v && typeof v === 'object' && !Array.isArray(v);
const cps = (s) => Array.from(s).length;

function plain(v, name, max, { required = false } = {}) {
  if (v === undefined || v === null || v === '') {
    if (required) throw bad(`${name} is required`);
    return undefined;
  }
  if (typeof v !== 'string') throw bad(`${name} must be a string`);
  return v.length > max ? v.slice(0, max) : v;
}

function int(v, name, { min, max, dflt }) {
  if (v === undefined || v === null) return dflt;
  if (!Number.isInteger(v) || v < min || v > max) throw bad(`${name} must be an integer in ${min}..${max}`);
  return v;
}

/** Floor for how hard the phone makes it to say "yes". Agents can only raise it (3.2). */
export function authFloor(risk, effect) {
  if (effect === 'deny') return 'none';
  return risk === 'high' ? 'app_only' : risk === 'medium' ? 'unlock' : 'none';
}

function defaultApprovalOptions() {
  return [
    { id: 'allow', label: '批准', effect: 'allow', scope: 'once', style: 'primary' },
    { id: 'deny', label: '拒绝', effect: 'deny', style: 'destructive' },
  ];
}

function normalizeOptions(raw, type, risk) {
  if (!Array.isArray(raw)) throw bad('options must be an array');
  if (raw.length > LIMITS.options) throw bad(`at most ${LIMITS.options} options`);
  const seen = new Set();
  return raw.map((o, i) => {
    if (!isObj(o)) throw bad(`options[${i}] must be an object`);
    const id = plain(o.id, `options[${i}].id`, LIMITS.optionId, { required: true });
    if (!/^[\w.-]+$/.test(id)) throw bad(`options[${i}].id may only contain letters, digits, _ . -`);
    if (seen.has(id)) throw bad(`duplicate option id "${id}"`);
    seen.add(id);
    const labelRaw = plain(o.label, `options[${i}].label`, 200, { required: true });
    const label = safeText(labelRaw, 200).text;
    if (cps(label) > LIMITS.label) throw bad(`options[${i}].label is longer than ${LIMITS.label} characters (Watch-friendly labels)`);
    const out = { id, label };
    const desc = plain(o.description, `options[${i}].description`, 500);
    if (desc) out.description = safeText(desc, LIMITS.description).text;
    if (type === 'approval') {
      // Unknown effect must never read as "allow".
      const effect = o.effect === undefined ? undefined : String(o.effect);
      if (!EFFECTS.includes(effect)) throw bad(`options[${i}].effect must be allow|deny`);
      out.effect = effect;
      if (effect === 'allow') out.scope = 'once'; // v1: allow-once only (C1)
      if (effect === 'deny' && o.stop === true) out.stop = true;
    }
    if (o.style !== undefined) {
      if (!STYLES.includes(o.style)) throw bad(`options[${i}].style must be one of ${STYLES}`);
      out.style = o.style;
    }
    const floor = authFloor(risk, out.effect);
    let auth = floor;
    if (o.auth !== undefined) {
      if (!AUTHS.includes(o.auth)) throw bad(`options[${i}].auth must be one of ${AUTHS}`);
      if (AUTH_RANK(o.auth) > AUTH_RANK(floor)) auth = o.auth; // raise only, never lower
    }
    out.auth = auth;
    return out;
  });
}

function normalizeAction(a) {
  if (!isObj(a)) throw bad('action is required for approval');
  const kind = a.kind ?? 'other';
  if (!KINDS.includes(kind)) throw bad(`action.kind must be one of ${KINDS}`);
  const raw = {
    kind,
    tool: plain(a.tool, 'action.tool', 10_000),
    command: plain(a.command, 'action.command', 1_000_000),
    cwd: plain(a.cwd, 'action.cwd', 10_000),
    detail: plain(a.detail, 'action.detail', 1_000_000),
  };
  if (!raw.command && !raw.detail && !raw.tool) throw bad('action needs at least one of command|detail|tool');
  const show = {};
  const flags = new Set();
  for (const [k, max] of [['tool', LIMITS.tool], ['command', LIMITS.command], ['cwd', LIMITS.cwd], ['detail', LIMITS.detail]]) {
    const t = safeText(raw[k], max);
    if (t.text !== undefined) show[k] = t.text;
    t.flags.forEach((f) => flags.add(`${k}:${f}`));
  }
  return { raw, display: { kind, ...show }, flags: [...flags] };
}


/**
 * Runs a caller-supplied regular expression with a HARD time limit, in a throwaway context.
 * Returns true / false, or null when it did not finish in time (catastrophic backtracking).
 * A tenant controls both the pattern (when asking) and, through their own device, the text (when answering),
 * so a pattern must never be evaluated inline on the hub's event loop.
 */
export function patternMatch(pattern, text, timeoutMs = 25) {
  try {
    return !!vm.runInNewContext('new RegExp(p, "u").test(t)', { p: pattern, t: text }, { timeout: timeoutMs });
  } catch (e) {
    return e?.code === 'ERR_SCRIPT_EXECUTION_TIMEOUT' ? null : false;
  }
}

/** Inputs that make backtracking engines suffer; a pattern that cannot digest them quickly is refused at creation. */
function adversarialProbes(n) {
  const half = Math.max(1, n >> 1);
  return ['a'.repeat(n), '0'.repeat(n), 'ab'.repeat(half), 'a '.repeat(half), ' '.repeat(n), 'x'.repeat(n)].map((s) => `${s}!`);
}

function normalizeTextSpec(t) {
  const spec = isObj(t) ? t : {};
  const out = {
    max_len: int(spec.max_len, 'text.max_len', { min: 1, max: LIMITS.textMax, dflt: 200 }),
    min_len: int(spec.min_len, 'text.min_len', { min: 0, max: LIMITS.textMax, dflt: 0 }),
  };
  if (out.min_len > out.max_len) throw bad('text.min_len must be <= text.max_len');
  if (spec.pattern !== undefined) {
    const p = plain(spec.pattern, 'text.pattern', LIMITS.pattern);
    // Cheap ReDoS guard: nested quantifiers like (a+)+ are refused. Inputs are also capped at max_len.
    if (/\([^)]*[+*][^)]*\)[+*{]/.test(p)) throw bad('text.pattern is too complex');
    try {
      new RegExp(p, 'u');
    } catch {
      throw bad('text.pattern is not a valid regular expression');
    }
    // The textual guard above only catches the obvious shapes — (a|aa)+ and friends slip through — so also run the
    // pattern against hostile inputs under a hard timeout and refuse anything that does not finish quickly.
    for (const probe of adversarialProbes(Math.min(out.max_len, 200))) {
      if (patternMatch(p, probe, 10) === null) throw bad('text.pattern is too complex');
    }
    out.pattern = p;
  }
  return out;
}

/**
 * Turns the wire body into what the store persists. Everything a human will read goes through
 * safeText (redact + strip hidden chars + truncate); the payload hash is computed on the original.
 * @param {{type?: string}} body
 * @param {{defaultTtlSec:number, maxTtlSec:number, graceSec:number}} cfg
 */
export function validateAsk(body, cfg, { forceType } = {}) {
  if (!isObj(body)) throw bad('JSON object body required');
  const type = forceType ?? body.type ?? 'approval';
  if (!TYPES.includes(type)) throw bad(`type must be one of ${TYPES}`);

  const flags = new Set();
  const title = safeText(plain(body.title, 'title', 50_000, { required: true }), LIMITS.title);
  title.flags.forEach((f) => flags.add(`title:${f}`));
  const bodyText = safeText(plain(body.body, 'body', 100_000), LIMITS.body);
  bodyText.flags.forEach((f) => flags.add(`body:${f}`));

  const source = body.source ?? 'api';
  if (!SOURCES.includes(source)) throw bad(`source must be one of ${SOURCES}`);

  const claimed = body.risk ?? undefined;
  if (claimed !== undefined && !RISKS.includes(claimed)) throw bad(`risk must be one of ${RISKS}`);

  let action;
  let hash;
  let risk = claimed ?? 'low';
  if (type === 'approval') {
    const a = normalizeAction(body.action);
    action = a.display;
    a.flags.forEach((f) => flags.add(f));
    hash = payloadHash(a.raw);
    if (body.payload_hash !== undefined && body.payload_hash !== hash) {
      throw new HubError(400, 'payload_hash_mismatch', `payload_hash does not match action (expected ${hash})`);
    }
    risk = maxRisk(risk, classify(a.raw));
  } else if (body.action !== undefined) {
    throw bad(`action is only valid for approval (got type=${type})`);
  }

  let options;
  let spec;
  if (type === 'approval') {
    options = normalizeOptions(body.options ?? defaultApprovalOptions(), type, risk);
    if (!options.some((o) => o.effect === 'allow') || !options.some((o) => o.effect === 'deny')) {
      throw bad('approval needs at least one allow and one deny option');
    }
  } else if (type === 'choice') {
    if (!Array.isArray(body.options) || body.options.length < 2) throw bad('choice needs 2..10 options');
    options = normalizeOptions(body.options, type, risk);
    const multi = body.multi === true;
    spec = { multi };
    if (multi) {
      spec.min = int(body.min, 'min', { min: 0, max: options.length, dflt: 1 });
      spec.max = int(body.max, 'max', { min: 1, max: options.length, dflt: options.length });
      if (spec.min > spec.max) throw bad('min must be <= max');
    }
  } else if (type === 'text') {
    spec = { text: normalizeTextSpec(body.text) };
  } else {
    // notify: optionally an "ack" button
    if (body.options !== undefined) options = normalizeOptions(body.options, type, risk);
    if (body.require_ack === true && !options) options = [{ id: 'ack', label: '知道了', style: 'primary', auth: 'none' }];
  }

  const ttl = int(body.ttl_sec, 'ttl_sec', { min: 10, max: cfg.maxTtlSec, dflt: Math.min(cfg.defaultTtlSec, cfg.maxTtlSec) });
  const maxTotal = int(body.max_total_sec, 'max_total_sec', { min: 10, max: cfg.maxTtlSec + 3600, dflt: ttl + 30 });

  let meta;
  if (body.meta !== undefined) {
    if (!isObj(body.meta)) throw bad('meta must be an object');
    const s = JSON.stringify(body.meta);
    if (s.length > LIMITS.meta) throw bad(`meta is larger than ${LIMITS.meta} bytes`);
    meta = body.meta;
  }

  const mode = body.mode ?? 'wait';
  if (!['wait', 'async'].includes(mode)) throw bad('mode must be wait|async');

  const replaces = plain(body.replaces, 'replaces', 64);
  if (replaces && !/^ask_[0-9A-Z]{26}$/.test(replaces)) throw bad('replaces must be an ask id');

  return {
    type,
    source,
    title: title.text,
    body: bodyText.text,
    risk,
    action,
    payloadHash: hash,
    options,
    spec,
    allowComment: body.allow_comment === true || type === 'approval',
    thread: plain(body.thread, 'thread', LIMITS.thread),
    replaces,
    idemKey: plain(body.idempotency_key, 'idempotency_key', LIMITS.idem),
    corr: plain(body.corr, 'corr', LIMITS.corr),
    challenge: plain(body.challenge, 'challenge', LIMITS.challenge),
    meta,
    flags: [...flags],
    mode,
    requireDelivery: body.require_delivery === true,
    ttlSec: ttl,
    maxTotalSec: Math.max(maxTotal, ttl),
    pushAfterSec: body.push_after_sec === undefined ? undefined : int(body.push_after_sec, 'push_after_sec', { min: 0, max: 600 }),
  };
}

/**
 * Validates a human's answer against the ask it belongs to and returns the stored answer shape.
 * Throws 400 for answers that do not fit (the phone shows the message and lets the user retry).
 */
export function validateAnswer(ask, body) {
  if (!isObj(body)) throw bad('JSON object body required');
  const action = body.action;
  if (!['accept', 'decline', 'defer'].includes(action)) throw bad('action must be accept|decline|defer');
  const comment = body.comment === undefined || body.comment === null ? undefined : safeText(plain(body.comment, 'comment', 10_000), LIMITS.comment).text;
  if (comment && !ask.allow_comment && ask.type !== 'approval') throw bad('this question does not take a comment');
  const base = { action, comment: comment || null, option_ids: [], text: null, reason: null, stop: false };

  if (action === 'defer') return base;

  const options = ask.options ?? [];
  if (action === 'decline') {
    if (ask.type !== 'approval') throw bad('only approvals can be declined; use defer to postpone');
    if (body.reason !== undefined && !['scope', 'args', 'env'].includes(body.reason)) throw bad('reason must be scope|args|env');
    const deny = options.find((o) => o.id === body.option_id && o.effect === 'deny') ?? options.find((o) => o.effect === 'deny');
    return { ...base, option_ids: deny ? [deny.id] : [], reason: body.reason ?? null, stop: body.stop === true || deny?.stop === true };
  }

  // accept
  if (ask.type === 'approval') {
    const id = body.option_id ?? body.option_ids?.[0];
    const opt = options.find((o) => o.id === id && o.effect === 'allow');
    if (!opt) throw bad('accept needs option_id of an option with effect=allow');
    return { ...base, option_ids: [opt.id] };
  }
  if (ask.type === 'choice') {
    const ids = Array.isArray(body.option_ids) ? body.option_ids : body.option_id ? [body.option_id] : [];
    if (new Set(ids).size !== ids.length) throw bad('option_ids has duplicates');
    for (const id of ids) if (!options.some((o) => o.id === id)) throw bad(`unknown option "${id}"`);
    const { multi, min, max } = ask.spec ?? {};
    if (!multi && ids.length !== 1) throw bad('choose exactly one option');
    if (multi && (ids.length < min || ids.length > max)) throw bad(`choose between ${min} and ${max} options`);
    return { ...base, option_ids: ids };
  }
  if (ask.type === 'text') {
    const spec = ask.spec?.text ?? {};
    const t = typeof body.text === 'string' ? body.text.normalize('NFC') : null;
    if (t === null) throw bad('text is required');
    const n = cps(t);
    if (n < (spec.min_len ?? 0)) throw bad(`text is shorter than ${spec.min_len}`);
    if (n > (spec.max_len ?? 200)) throw bad(`text is longer than ${spec.max_len}`);
    if (spec.pattern && patternMatch(spec.pattern, t, 50) !== true) throw bad('text does not match the required format'); // a timeout counts as no match
    return { ...base, text: t };
  }
  // notify: ack
  return { ...base, option_ids: options[0] ? [options[0].id] : [] };
}

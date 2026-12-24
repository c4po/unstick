#!/usr/bin/env node
// Localization check for the app (English + Simplified Chinese).
//   node ios/scripts/check-l10n.mjs [derived-data-dir]
//
// The Chinese text in the Swift code IS the String Catalog key (App/Localizable.xcstrings); English is the translation, and
// English is also the fallback language. This script keeps that honest:
//   1. both catalogs are well formed, every entry has an English and a Chinese text, the format specifiers (%@, %lld) match the key,
//      and no English text contains Chinese characters;
//   2. every Chinese string literal in App/ and Shared/ is a catalog key. A literal that is not one is a string SwiftUI or
//      String(localized:) will never translate (for example `error = "…"`), so it would stay Chinese in the English app;
//   3. with the derived-data folder of a build (SWIFT_EMIT_LOC_STRINGS is on for the app target), the catalog has exactly the keys
//      the compiler extracted, with the specifiers the compiler chose, so there are no stale or mistyped entries.
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const iosDir = join(dirname(fileURLToPath(import.meta.url)), '..');
const CJK = /[\u3400-\u9fff]/;
const problems = [];
const bad = (msg) => problems.push(msg);

// ───────────── 1. the catalogs ─────────────
const SPEC = /%(?:\d+\$)?(?:@|lld|ld|d|f|lf|u|llu)/g;
const specs = (s) => (s.match(SPEC) ?? []).map((x) => x.replace(/^%\d+\$/, '%')).sort().join(' ');
const norm = (s) => s.replace(SPEC, '%');

function checkCatalog(file, { table }) {
  const catalog = JSON.parse(readFileSync(join(iosDir, file), 'utf8'));
  const keys = new Set();
  for (const [key, entry] of Object.entries(catalog.strings)) {
    keys.add(key);
    if (entry.shouldTranslate === false) continue;
    const loc = entry.localizations ?? {};
    for (const lang of ['en', 'zh-Hans']) {
      const l = loc[lang];
      if (!l) { bad(`${file}: "${key}" has no ${lang} text`); continue; }
      const units = l.stringUnit ? [['', l.stringUnit]] : Object.entries(l.variations?.plural ?? {}).map(([c, v]) => [c, v.stringUnit]);
      if (units.length === 0) bad(`${file}: "${key}" (${lang}) has neither a text nor plural forms`);
      if (l.variations && lang === 'en' && !['one', 'other'].every((c) => l.variations.plural?.[c])) bad(`${file}: "${key}" needs "one" and "other" in English`);
      for (const [form, u] of units) {
        const where = `${file}: "${key}" (${lang}${form ? `, ${form}` : ''})`;
        if (!u || u.state !== 'translated' || typeof u.value !== 'string' || u.value === '') { bad(`${where} is not translated`); continue; }
        if (lang === 'en' && CJK.test(u.value)) bad(`${where} contains Chinese characters`);
        if (table === 'Localizable' && specs(u.value) !== specs(key) && !(form === 'one' && specs(u.value) === '')) bad(`${where}: format specifiers differ from the key (${specs(key) || 'none'} vs ${specs(u.value) || 'none'})`);
      }
    }
  }
  return keys;
}
const appKeys = checkCatalog('App/Localizable.xcstrings', { table: 'Localizable' });
checkCatalog('App/InfoPlist.xcstrings', { table: 'InfoPlist' });

// ───────────── 2. Chinese literals in the sources ─────────────
/** String literals of a Swift file: [{text, line}], interpolations replaced by "%" (the compiler's key has %@ / %lld there). */
function literals(src) {
  const out = [];
  let line = 1;
  const at = (i) => src[i];
  function skipComment(i) {
    if (at(i) === '/' && at(i + 1) === '/') { while (i < src.length && at(i) !== '\n') i++; return i; }
    if (at(i) === '/' && at(i + 1) === '*') {
      let depth = 1; i += 2;
      while (i < src.length && depth > 0) {
        if (at(i) === '/' && at(i + 1) === '*') { depth++; i += 2; } else if (at(i) === '*' && at(i + 1) === '/') { depth--; i += 2; } else { if (at(i) === '\n') line++; i++; }
      }
      return i;
    }
    return -1;
  }
  /** Reads the literal starting at i (on a quote); returns [text, indexAfter]. */
  function readString(i, collect) {
    const multi = src.startsWith('"""', i);
    const startLine = line;
    i += multi ? 3 : 1;
    let text = '';
    for (;;) {
      if (i >= src.length) throw new Error(`unterminated string literal starting on line ${startLine}`);
      const c = at(i);
      if (multi ? src.startsWith('"""', i) : c === '"') { i += multi ? 3 : 1; break; }
      if (c === '\n') { if (!multi) throw new Error(`newline in a string literal on line ${line}`); line++; text += c; i++; continue; }
      if (c === '\\') {
        const d = at(i + 1);
        if (d === '(') {                       // interpolation: skip to the matching ")", literals inside are collected too
          i += 2; let depth = 1;
          while (i < src.length && depth > 0) {
            const e = at(i);
            if (e === '"') { const [, j] = readString(i, collect); i = j; continue; }
            const k = skipComment(i); if (k >= 0) { i = k; continue; }
            if (e === '\n') line++;
            if (e === '(') depth++; else if (e === ')') depth--;
            i++;
          }
          text += '%';
          continue;
        }
        if (d === '\n') { line++; i += 2; continue; }        // line continuation in a multi-line literal
        const map = { n: '\n', t: '\t', r: '\r', '0': '\0', '\\': '\\', '"': '"', "'": "'" };
        if (d === 'u' && at(i + 2) === '{') { const j = src.indexOf('}', i); text += String.fromCodePoint(parseInt(src.slice(i + 3, j), 16)); i = j + 1; continue; }
        text += map[d] ?? d; i += 2; continue;
      }
      text += c; i++;
    }
    if (multi) {                                // drop the first newline and the indentation of the closing delimiter
      const lines = text.split('\n'); lines.shift();
      const indent = /^[ \t]*/.exec(lines[lines.length - 1])[0];
      lines.pop();
      text = lines.map((l) => (l.startsWith(indent) ? l.slice(indent.length) : l)).join('\n');
    }
    if (collect) out.push({ text, line: startLine });
    return [text, i];
  }
  for (let i = 0; i < src.length;) {
    const k = skipComment(i); if (k >= 0) { i = k; continue; }
    if (at(i) === '\n') { line++; i++; continue; }
    if (at(i) === '"') { const [, j] = readString(i, true); i = j; continue; }
    i++;
  }
  return out;
}

function swiftFiles(dir) {
  return readdirSync(dir).flatMap((n) => {
    const p = join(dir, n);
    return statSync(p).isDirectory() ? swiftFiles(p) : n.endsWith('.swift') ? [p] : [];
  });
}
// NotificationRenderer's Chinese table is not a catalog string: it is chosen by the device language, in the app and the extension alike.
const NOT_CATALOG = new Set(['Shared/NotificationRenderer.swift']);
const normKeys = new Set([...appKeys].map(norm));
let literalCount = 0;
for (const dir of ['App', 'Shared']) {
  for (const file of swiftFiles(join(iosDir, dir))) {
    const rel = relative(iosDir, file);
    if (NOT_CATALOG.has(rel)) continue;
    let found;
    try { found = literals(readFileSync(file, 'utf8')); } catch (e) { bad(`${rel}: ${e.message}`); continue; }
    for (const { text, line } of found) {
      if (!CJK.test(text)) continue;
      literalCount++;
      if (!normKeys.has(norm(text))) bad(`${rel}:${line}: Chinese literal "${text.replace(/\n/g, '\\n')}" is not a localized string (use Text/Label/Button with a literal, or String(localized:), and add it to App/Localizable.xcstrings)`);
    }
  }
}

// ───────────── 3. the compiler's own list ─────────────
const derived = process.argv[2];
let extractedCount = null;
if (derived) {
  const files = [];
  (function walk(d) {
    for (const n of readdirSync(d)) {
      const p = join(d, n);
      if (statSync(p).isDirectory()) walk(p);
      else if (n.endsWith('.stringsdata') && /\/Unstick\.build\//.test(p) && !/ExtractedAppShortcutsMetadata/.test(n)) files.push(p);
    }
  })(derived);
  if (files.length === 0) bad(`no .stringsdata under ${derived}: build the Unstick target first (SWIFT_EMIT_LOC_STRINGS is on in project.yml)`);
  const extracted = new Set();
  for (const f of files) for (const item of JSON.parse(readFileSync(f, 'utf8')).tables?.Localizable ?? []) extracted.add(item.key);
  extractedCount = extracted.size;
  for (const k of extracted) if (!appKeys.has(k)) bad(`the compiler extracts "${k.replace(/\n/g, '\\n')}" but App/Localizable.xcstrings has no such key (a wrong %@ / %lld, or a new string)`);
  for (const k of appKeys) if (!extracted.has(k)) bad(`App/Localizable.xcstrings has "${k.replace(/\n/g, '\\n')}" but no code uses it any more`);
}

if (problems.length) {
  console.error(`localization check FAILED (${problems.length}):`);
  for (const p of problems) console.error(`  - ${p}`);
  process.exit(1);
}
console.log(`localization ok: ${appKeys.size} catalog strings, ${literalCount} Chinese literals in the sources all localized${extractedCount === null ? '' : `, ${extractedCount} keys match the compiler's list`}`);

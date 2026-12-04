// The decision log's files (#1095, #3118). Each ADR is one file under
// src/content/decisions/, named by its number, and renders as its own page at
// /developer/architecture/decisions/adr-NNNN/ (a suffixed ADR-NNNN.2 at adr-NNNN-2/); the
// log page's index table is generated from the same files. One file per ADR
// means two PRs that each record a decision add two files and cannot conflict.
//
// A file is frontmatter plus a body. The frontmatter is a deliberately small
// line grammar rather than YAML, so the Go side (internal/docslint/fragments.go)
// reads it identically: one `key: value` per line, a value being a JSON string,
// a single-quoted string ('' escapes a quote), a JSON list of integers, or a
// bare word. Everything here except readDecisionDir is pure.
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { adrSlug } from './adr-paths.mjs';

export { adrPath, adrSlug, LOG_PATH, OLD_LOG_PATH, oldAnchorTarget } from './adr-paths.mjs';

/** @typedef {{ name: string, text: string }} DecisionSource */
/** @typedef {{ name: string, data: Record<string, string | number[]>, body: string }} Fragment */

const keyLine = /^([a-z][a-z_]*):(?: (.*))?$/;
// An issue or PR number: no leading zero, at most nine digits.
const intList = /^\[\s*(?:[1-9]\d{0,8}\s*(?:,\s*[1-9]\d{0,8}\s*)*)?\]$/;
// Characters a frontmatter line or value may not carry: a lone carriage return
// and the Unicode line separators (JS and Go disagree on whether `.` matches
// them), and in a decoded string any control character, which would split the
// heading a title renders into.
const lineBreakers = /[\r\u2028\u2029]/;
const controlChar = /[\u0000-\u001f\u007f\u2028\u2029]/;

/**
 * Parse one fragment file. Throws an Error naming the file on any malformed line.
 * @param {string} name the file name, used in messages
 * @param {string} text the file contents
 * @returns {Fragment}
 */
export function parseFragment(name, text) {
  const lines = text.replace(/\r\n/g, '\n').split('\n');
  if (lines[0] !== '---') throw new Error(`${name}: a fragment must open with a --- frontmatter fence`);
  const close = lines.indexOf('---', 1);
  if (close === -1) throw new Error(`${name}: the frontmatter fence never closes`);
  /** @type {Record<string, string | number[]>} */
  const data = {};
  for (let i = 1; i < close; i++) {
    const line = lines[i];
    if (lineBreakers.test(line)) throw new Error(`${name}: line ${i + 1} carries a control character`);
    if (line.trim() === '') continue;
    const m = keyLine.exec(line);
    if (!m) throw new Error(`${name}: line ${i + 1} is not a "key: value" line: ${line}`);
    const [, key, raw = ''] = m;
    if (key in data) throw new Error(`${name}: duplicate key "${key}"`);
    data[key] = parseValue(name, key, raw.trim());
  }
  const body = lines
    .slice(close + 1)
    .join('\n')
    .replace(/^\n+/, '')
    .replace(/\s+$/, '');
  if (body === '') throw new Error(`${name}: empty body`);
  return { name, data, body };
}

function parseValue(name, key, raw) {
  if (raw.startsWith('"')) {
    let v;
    try {
      v = JSON.parse(raw);
    } catch {
      throw new Error(`${name}: ${key} is not a valid double-quoted string: ${raw}`);
    }
    if (typeof v !== 'string') throw new Error(`${name}: ${key} is not a string`);
    if (controlChar.test(v)) throw new Error(`${name}: ${key} carries a control character`);
    return v;
  }
  if (raw.startsWith("'")) {
    if (raw.length < 2 || !raw.endsWith("'") || raw.slice(1, -1).replace(/''/g, '').includes("'")) {
      throw new Error(`${name}: ${key} is not a valid single-quoted string: ${raw}`);
    }
    return raw.slice(1, -1).replace(/''/g, "'");
  }
  if (raw.startsWith('[')) {
    // Digits only, so this reader and the Go one accept exactly the same lists.
    if (!intList.test(raw)) throw new Error(`${name}: ${key} must be a list of positive integers, like [12, 34]`);
    return raw
      .slice(1, -1)
      .split(',')
      .map((t) => t.trim())
      .filter((t) => t !== '')
      .map(Number);
  }
  return raw;
}

/**
 * Every .md file in dir, sorted by name.
 * @param {string} dir
 * @returns {DecisionSource[]}
 */
export function readDecisionDir(dir) {
  return readdirSync(dir)
    .filter((n) => n.endsWith('.md'))
    .sort(byName)
    .map((name) => ({ name, text: readFileSync(join(dir, name), 'utf8') }));
}

// Code-point order, so the log's order never depends on the build host's locale.
const byName = (a, b) => (a < b ? -1 : a > b ? 1 : 0);

const isoDate = /^\d{4}-\d{2}-\d{2}$/;

const bodyDirective = /^ {0,3}:{2,}[A-Za-z]/;
const fenceOpen = /^ {0,3}(`{3,}|~{3,})/;

/**
 * Refuse a directive line (::screenshot, ::walkthrough, ...) in a decision's
 * body. Those resolve against a docs page's own frontmatter, which a decision
 * has none of, so a decision may only show one inside a code fence.
 * @param {Fragment} f
 */
function checkNoDirectives(f) {
  let fence = '';
  for (const line of f.body.split('\n')) {
    const m = fenceOpen.exec(line);
    if (fence) {
      if (m && m[1][0] === fence[0] && m[1].length >= fence.length && line.trim() === m[1]) fence = '';
      continue;
    }
    if (m) {
      fence = m[1];
      continue;
    }
    if (bodyDirective.test(line)) {
      throw new Error(`${f.name}: a decision's body cannot carry a directive (${line.trim()}); show one inside a code fence`);
    }
  }
}

/**
 * @param {Fragment} f
 * @param {string[]} required
 * @param {string[]} optional
 */
function checkKeys(f, required, optional = []) {
  for (const key of Object.keys(f.data)) {
    if (!required.includes(key) && !optional.includes(key)) throw new Error(`${f.name}: unknown key "${key}"`);
  }
  for (const key of required) {
    const v = f.data[key];
    if (v === undefined || v === '') throw new Error(`${f.name}: needs ${key === 'refs' ? 'refs' : `a ${key}`} in its frontmatter`);
  }
  if (typeof f.data.date === 'string' && !isoDate.test(f.data.date)) {
    throw new Error(`${f.name}: date "${f.data.date}" is not YYYY-MM-DD`);
  }
}

// A decision is adr-<number>[.<suffix>]-<slug>.md. ADR-0001 to ADR-0163 are the
// closed legacy range, numbered in sequence (#1108); every later decision takes
// the number of the issue it was decided under, so two PRs never race for one,
// and a second decision on the same issue a suffix from 2 (ADR-NNNN.2). The
// number is written zero-padded to four digits, and only to four.
const adrName = /^adr-(\d{4,9})(?:\.([2-9]|[1-9]\d+))?-[a-z0-9][a-z0-9-]*\.md$/;

/** The highest number in the legacy, sequential range. */
export const LEGACY_ADR_MAX = 163;

/**
 * The decisions, parsed, checked and in number order (by value, a suffix
 * after its issue), each with the slug of its page. Two files holding one
 * number is refused by name, since they would claim one page.
 * @param {DecisionSource[]} sources
 */
export function parseDecisions(sources) {
  const byNumber = new Map();
  const out = sources.map(({ name, text }) => {
    const m = adrName.exec(name);
    const value = m ? Number(m[1]) : NaN;
    if (!m || m[1] !== String(value).padStart(4, '0')) {
      throw new Error(`${name}: a decision is named adr-NNNN-<slug>.md: its issue number (or a legacy number), zero-padded to four digits, a suffix from .2 for a second decision on one issue, and a lowercase slug`);
    }
    const suffix = m[2] ? Number(m[2]) : 1;
    const number = m[2] ? `${m[1]}.${m[2]}` : m[1];
    const f = parseFragment(name, text);
    checkKeys(f, ['title', 'date', 'status', 'summary'], ['refs']);
    checkNoDirectives(f);
    if (f.data.refs !== undefined && !Array.isArray(f.data.refs)) throw new Error(`${name}: refs must be a list, like [NNNN]`);
    if (value <= LEGACY_ADR_MAX && m[2]) throw new Error(`${name}: a legacy number takes no suffix`);
    if (value > LEGACY_ADR_MAX && !(f.data.refs ?? []).includes(value)) {
      throw new Error(`${name}: ADR-${m[1]} is numbered by its issue, so its refs must include ${value}`);
    }
    const taken = byNumber.get(number);
    if (taken && value <= LEGACY_ADR_MAX) {
      throw new Error(
        `ADR-${number} is taken by both ${taken} and ${name}: the legacy range is closed, so renumber the one ` +
          `that landed second under its issue with make adr-renumber FROM=${number} TO=<its issue number> ` +
          `FILE=<its file name>, and add the issue to its refs (see /record-decision)`,
      );
    }
    if (taken) {
      throw new Error(
        `ADR-${number} is taken by both ${taken} and ${name}: renumber the one that landed second with ` +
          `make adr-renumber FROM=${number} TO=${m[1]}.${suffix + 1} FILE=<its file name> (see /record-decision)`,
      );
    }
    byNumber.set(number, name);
    return { number, value, suffix, slug: adrSlug(number), ...f };
  });
  return out.sort((a, b) => a.value - b.value || a.suffix - b.suffix);
}

/**
 * A title's inline markdown reduced to its words, for the page's <title> and
 * heading: code spans, links and emphasis keep their text.
 * @param {string} md
 */
export function plainInline(md) {
  return md
    .replace(/`([^`]*)`/g, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/\*([^*]+)\*/g, '$1');
}

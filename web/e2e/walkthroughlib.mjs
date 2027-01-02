// @ts-check
// The pure core of the walkthrough recorder (#924): the script format, its
// strict validation, and the budget. Plain ESM so the recorder runs it with no
// build step; its types are the JSDoc below, checked by tsc (web/tsconfig.json
// checkJs) and read from here by the unit tests (web/src/walkthrough-script.test.ts).
//
// A walkthrough is web/e2e/walkthroughs/<id>.yaml:
//
//   title: Read a simulated component's status      # required
//   description: One sentence on what it shows.     # optional
//   steps:                                          # required, at least one
//     - goto: /simulation                           # a console path (under /web)
//       caption: The Simulation page lists ...      # required on every step
//     - click: '[data-testid="sim-row"] >> nth=0'   # a Playwright selector, or
//       caption: ...
//     - click: { role: button, name: Close }        # an accessible role and name
//       caption: ...
//     - click: '[data-testid="sim-row"]'           # held keys on a click:
//       modifiers: [Alt]                            # Alt, Shift, Control, Meta
//       caption: ...
//     - hover: { role: button, name: Latency }      # the pointer rests on it, no
//       caption: ...                                # click (a tooltip opens)
//     - type: { target: '#login-username', text: dev }
//     - select: { target: '#product', value: generic-display }
//                                                  # a <select>, or a searchable
//                                                  # picker (the option naming it)
//     - press: Escape
//     - back: true                                  # the browser's Back button
//       caption: ...
//     - reload: true                                # reload the page
//       caption: ...
//     - wait: { text: Hits, timeout: 10000 }        # a visible result: text, a
//       caption: ...                                # selector, or a role and name
//     - cli: { run: omniglass system list, shows: hq-mr65-1 }
//       caption: ...                                # a command in a terminal panel
//
// A cli step (#3360) runs its command with the lab's server and owner token
// (OMNIGLASS_SERVER, OMNIGLASS_TOKEN) and the repo's bin/ on PATH, types it into
// a terminal panel over the page, and shows what it printed (at most `lines`
// lines, default 12). It proves itself: the command must exit `exits` (default
// 0; a refusal a story shows exits non-zero) and print `shows`, so a story can
// end on one. It is how a story shows the CLI and the
// console in one video.
//
// A script may not end on an action (click, hover, type, select, press, back, reload):
// its last step
// is a wait for the result the action should produce, or nothing proves it.
//
// An optional `setup` makes what the scene needs that the walkthrough does not
// teach (#1197), through the API, off camera, before the title card, with the
// lab's owner token (OG_TOKEN). Each item is a create; one that already exists
// (409) counts as made, so a lab the walkthrough already ran on replays it:
//
//   setup:
//     - post: /components                           # an API path (under /api/v1)
//       body: { name: bay-2-display, product: boreal-edge-55, location: bay-2 }
//
// A scene that needs a fault and its recovery (#2425: an alarm raised and
// cleared before the camera rolls) also puts a state, waits until a read holds
// a text, and pauses while time passes, all off camera:
//
//     - patch: /correlation-rules/local/<name>      # a PATCH, any 2xx is done
//       body: { enabled: true }
//     - put: /components/<addr>/impairment          # a PUT, any 2xx is done
//     - patch: /correlation-rules/<ns>/<name>      # a PATCH, the same
//       body: { unplugged: true }
//     - until: { get: /components/<addr>/alarms, contains: raised_at, timeout: 120000 }
//     - pause: 60                                   # seconds, 1 to 300
//
// The probe replays every walkthrough on one stack, so two setups may not claim the
// same component or alarm when a step changes it (setupCollisions, #1404).
//
// An optional `ready` waits off camera, after the setup and before the title
// card, for a state the scene needs that only time makes (#1645: the server's
// first report window), so that wait never counts against the budget. It opens
// a console path and waits for a visible result, as a wait step does, with a
// longer ceiling (MAX_READY_MS):
//
//   ready:
//     goto: /platform
//     wait: { selector: '[data-testid=panel-row-x]', timeout: 120000 }
//
// An optional `lab` names what the walkthrough's lab runs beyond the dev fleet
// (#2362), a list drawn from LAB_NEEDS: sso is the identity provider, which
// walkthroughs.sh then has the lab run (lab run --sso, with single sign-on
// configured against it and its demo person linked). Its issuer is on the lab
// network, so only a script's lab runs it; the probe plays such a walkthrough
// in a context of its own, since it signs in as someone else:
//
//   lab: [sso]
//
// shaping is the machine's rather than the lab's: the walkthrough drops or
// delays a component's traffic, which needs the kernel's netem. The recorder
// stops before recording on a machine without it (awaitShaping, #4119).
//
// A wait names its result by a data-testid, an attribute or a role, not by copy
// that follows a count ("1 system needs attention" against "2 systems need
// attention"): the lab's alarms fire on their own clock, so the wording at the
// moment of the wait is not the script's to know (#2708). Such a wait is rejected.
//
// Every step also takes `hold` (extra milliseconds to linger after it, for a
// result worth reading) and `poster: true` (its still is the poster frame, at
// most one step; default the last). Unknown keys, unknown kinds, and a step with two kinds
// fail, naming the file and the step.

import { load } from 'js-yaml';
import { PREVIEW } from './walkthroughcore.mjs';

/** @typedef {'goto' | 'click' | 'hover' | 'type' | 'select' | 'press' | 'back' | 'reload' | 'wait' | 'cli'} Kind */
/**
 * A selector string, an accessible role and name, or (wait only) text or a
 * selector. `exact` applies to a name or text match only.
 * @typedef {string | { role: string, name?: string, exact?: boolean } | { text: string, exact?: boolean } | { selector: string }} Target
 */
/**
 * @typedef {object} Step
 * @property {number} n
 * @property {Kind} kind
 * @property {string} caption
 * @property {number} hold
 * @property {boolean} poster
 * @property {string} [path]
 * @property {string} [key]
 * @property {Target} [target]
 * @property {string} [text]
 * @property {string} [value]
 * @property {number} [timeout]
 * @property {('Alt' | 'Shift' | 'Control' | 'Meta')[]} [modifiers]
 * @property {string} [run]
 * @property {string} [shows]
 * @property {number} [lines]
 * @property {number} [exits]
 */
/** @typedef {{ method: 'POST' | 'PUT' | 'PATCH', path: string, body: Record<string, unknown> } | { method: 'UNTIL', path: string, contains: string, timeout: number } | { method: 'PAUSE', seconds: number }} SetupItem */
/** @typedef {{ path: string, target: Target, timeout: number }} Ready */
/** @typedef {'sso' | 'shaping'} LabNeed */
/** @typedef {{ title: string, description: string, lab: LabNeed[], setup: SetupItem[], ready: Ready | null, steps: Step[], poster: number }} Walkthrough */
/**
 * Where a step failed: waiting for its target to be visible, scrolling to it,
 * acting on it, loading a page, or taking its still; with that phase's timeout
 * (null where the phase has none).
 * @typedef {{ name: 'load' | 'visible' | 'scroll' | 'act' | 'still', timeoutMs: number | null }} Phase
 */

/** @type {Kind[]} */
export const KINDS = ['goto', 'click', 'hover', 'type', 'select', 'press', 'back', 'reload', 'wait', 'cli'];
// The most output lines a cli step shows.
export const MAX_CLI_LINES = 24;
// The kinds that do something; a script may not end on one.
/** @type {string[]} */
const ACTIONS = ['click', 'hover', 'type', 'select', 'press', 'back', 'reload'];
/** @type {string[]} */
const KIND_NAMES = KINDS;

// Reading time (#3360): how long a step's caption stays on screen at the least,
// so a person can read it before the next one replaces it. A beat to find the
// caption, then about 15 characters a second (a relaxed reading pace), never
// under READ_MIN_MS; a cli step adds time to read what the command printed, at
// a skim, capped so a long listing does not eat the budget. A step's `hold`
// adds to this.
export const READ_MIN_MS = 2_500;
const READ_BASE_MS = 1_200;
const READ_MS_PER_CHAR = 67;
const READ_OUTPUT_MS_PER_CHAR = 25;
export const READ_OUTPUT_MAX_MS = 8_000;

/** @param {string} caption @param {string} [output] @returns {number} */
export function readMs(caption, output = '') {
  const text = Math.max(READ_MIN_MS, READ_BASE_MS + READ_MS_PER_CHAR * String(caption).trim().length);
  const out = output ? Math.min(READ_OUTPUT_MAX_MS, READ_OUTPUT_MS_PER_CHAR * String(output).trim().length) : 0;
  return Math.round(text + out);
}

// How a step opens (#4074). A goto loads its page first and lets it settle, and
// only then puts the caption up: a page load replaces the document, so a caption
// drawn before it (on the title card, or on the page being left) is thrown away
// and drawn again, which the viewer sees as a blink. Every other step puts the
// caption up and gives a beat to read it before acting. The recorder passes what
// each beat does; this only orders them.
/**
 * @param {{ kind: string }} step
 * @param {{ caption: () => Promise<unknown>, read: () => Promise<unknown>, load: () => Promise<unknown>, settle: () => Promise<unknown> }} beats
 */
export async function openStep(step, { caption, read, load, settle }) {
  if (step.kind !== 'goto') {
    await caption();
    await read();
    return;
  }
  await load();
  await settle();
  await caption();
}

// How long the title card holds (#3360): long enough to read its title and
// description once, at a quicker pace than a caption (it is read at the start,
// with nothing else moving), never under TITLE_HOLD_MS.
const TITLE_MS_PER_CHAR = 45;
/** @param {string} text @returns {number} */
export function titleMs(text) {
  return Math.round(Math.max(TITLE_HOLD_MS, 600 + TITLE_MS_PER_CHAR * String(text).trim().length));
}

// The budget the architect ruled: under 120 seconds (ADR-3996, raised from the
// 60 of #884 once captions held for their reading time) and 10 MB of mp4.
export const MAX_SECONDS = 120;
// A PR's story (#3360) is one change shown to a reviewer, so it stays shorter:
// the architect ruled 90 seconds (OG_WALKTHROUGH_KIND=story).
export const STORY_MAX_SECONDS = 90;
export const MAX_BYTES = 10_000_000;
// The animated preview's ceiling (#937): it is what a PR comment and a docs page
// load inline, so it is held well under the mp4's.
export const MAX_PREVIEW_BYTES = 5_000_000;

// Where the preview starts (#937, #1271). The video runs from the moment the page
// opens, before the title card is painted (a blank or half-painted lead-in), and
// on a loaded runner it can lag the page by more than any fixed beat, so the
// start is chosen from the recording itself: the recorder notes when the card was
// painted, and the preview opens on the first frame at or after that whose
// brightest luma shows the card's text (previewStartFromLumas), looked for through
// the card's own hold (TITLE_HOLD_MS, the recorder's PACE.title).
export const TITLE_HOLD_MS = 2200;
// The brightest luma (0 to 255) the preview's opening frame must reach: the
// title card's text is near-white, while a blank or text-less frame (the
// ground and the teal rule) stays well under it.
export const PREVIEW_MIN_YMAX = 200;

export const DEFAULT_WAIT_MS = 10_000;
const MAX_WAIT_MS = 60_000;
const MAX_READY_MS = 180_000;
const MAX_HOLD_MS = 10_000;
const COMMON = ['caption', 'hold', 'poster'];
const MODIFIERS = ['Alt', 'Shift', 'Control', 'Meta'];
const TOP = ['title', 'description', 'lab', 'setup', 'ready', 'steps'];
// What a walkthrough's lab runs beyond the dev fleet (#2362), each a lab run
// flag a script's lab (walkthroughs.sh, probe.sh) always passes: sso is the
// identity provider (--sso), which only a script's lab runs, since its issuer
// is an address on the lab network a learner's browser does not reach.
export const LAB_NEEDS = ['sso', 'shaping'];

/**
 * @param {unknown} raw
 * @returns {[LabNeed[], string[]]}
 */
function validateLab(raw) {
  if (raw === undefined) return [[], []];
  if (!Array.isArray(raw) || raw.length === 0) return [[], [`lab must be a list drawn from ${LAB_NEEDS.join(', ')}`]];
  const problems = [];
  const seen = new Set();
  for (const v of raw) {
    if (typeof v !== 'string' || !LAB_NEEDS.includes(v)) problems.push(`lab: unknown need ${JSON.stringify(v)} (one of ${LAB_NEEDS.join(', ')})`);
    else if (seen.has(v)) problems.push(`lab: ${v} is listed twice`);
    seen.add(v);
  }
  return [/** @type {LabNeed[]} */ (problems.length ? [] : raw), problems];
}

/**
 * @param {unknown} v
 * @returns {v is Record<string, any>}
 */
const isObj = (v) => v !== null && typeof v === 'object' && !Array.isArray(v);
/**
 * @param {unknown} v
 * @returns {v is string}
 */
const isStr = (v) => typeof v === 'string' && v.trim() !== '';

// A target is a selector string, or { role, name, exact? }, or (for wait only)
// { text, exact? } / { selector }. Returns the problems, empty when valid.
/**
 * @param {unknown} t
 * @param {string} where
 * @param {boolean} allowText
 * @returns {string[]}
 */
function targetProblems(t, where, allowText) {
  if (isStr(t)) return [];
  if (!isObj(t)) return [`${where} must be a selector string or an object`];
  const keys = Object.keys(t);
  if ('role' in t) {
    const bad = keys.filter((k) => !['role', 'name', 'exact'].includes(k));
    const out = bad.map((k) => `${where} has unknown key "${k}"`);
    if (!isStr(t.role)) out.push(`${where}.role must be a non-empty string`);
    if ('name' in t && !isStr(t.name)) out.push(`${where}.name must be a non-empty string`);
    if ('exact' in t && typeof t.exact !== 'boolean') out.push(`${where}.exact must be true or false`);
    return out;
  }
  if (allowText && ('text' in t || 'selector' in t)) {
    const which = 'text' in t ? 'text' : 'selector';
    const known = which === 'text' ? ['text', 'exact'] : ['selector'];
    const out = keys.filter((k) => !known.includes(k)).map((k) => `${where} has unknown key "${k}"`);
    if (!isStr(t[which])) out.push(`${where}.${which} must be a non-empty string`);
    if ('exact' in t && typeof t.exact !== 'boolean') out.push(`${where}.exact must be true or false`);
    return out;
  }
  return [`${where} needs ${allowText ? 'text, selector, or role' : 'a selector string or role'}`];
}

// Copy whose wording follows a count: the attention phrase agrees its verb with
// how many things it counts ("1 system needs attention", "2 systems need
// attention"), so a wait on either form passes or fails with how many things the
// lab has flagged when the recording reaches it (#2708). A wait names the
// result by a testid, an attribute or a role instead. The phrase itself is
// web/src/lib/attention.ts; its test holds this pattern to every form it takes.
const COUNT_COPY = /\bneeds? attention\b/i;

/**
 * @param {string} s
 * @returns {boolean}
 */
export function countCopyIn(s) {
  return COUNT_COPY.test(s);
}

// The problem with a wait's target when it names count-dependent copy, else none.
/**
 * @param {unknown} target
 * @param {string} where
 * @returns {string[]}
 */
function countCopyProblems(target, where) {
  if (!isObj(target)) return [];
  const named = [target.text, target.selector, target.name].find((v) => typeof v === 'string' && countCopyIn(v));
  if (named === undefined) return [];
  const hit = /** @type {string} */ (named).match(COUNT_COPY)?.[0] ?? named;
  return [`${where} waits on copy that changes with a count ("${hit}"): wait on a data-testid, an attribute or a role, not on a number's wording`];
}

// Validates one step; returns [normalized step | null, problems].
/**
 * @param {unknown} raw
 * @param {number} n
 * @returns {[Step | null, string[]]}
 */
function validateStep(raw, n) {
  const at = `step ${n}`;
  if (!isObj(raw)) return [null, [`${at} must be a mapping`]];
  const kinds = Object.keys(raw).filter((k) => KIND_NAMES.includes(k));
  const unknown = Object.keys(raw).filter(
    (k) => !KIND_NAMES.includes(k) && !COMMON.includes(k) && !(k === 'modifiers' && kinds[0] === 'click'),
  );
  if (kinds.length === 0) {
    const named = unknown.length ? ` (unknown kind or key ${unknown.map((k) => `"${k}"`).join(', ')})` : '';
    return [null, [`${at} has no kind: one of ${KINDS.join(', ')}${named}`]];
  }
  if (kinds.length > 1) return [null, [`${at} has more than one kind: ${kinds.join(', ')}`]];
  const kind = /** @type {Kind} */ (kinds[0]);
  const where = `${at} (${kind})`;
  const problems = unknown.map((k) => `${where} has unknown key "${k}"`);
  if (!isStr(raw.caption)) problems.push(`${where} needs a caption`);
  if ('hold' in raw && !(Number.isInteger(raw.hold) && raw.hold >= 0 && raw.hold <= MAX_HOLD_MS)) {
    problems.push(`${where}: hold must be whole milliseconds, 0 to ${MAX_HOLD_MS}`);
  }
  if ('poster' in raw && raw.poster !== true) problems.push(`${where}: poster is true or absent`);
  const v = raw[kind];
  /** @type {Step} */
  const step = { n, kind, caption: raw.caption, hold: raw.hold ?? 0, poster: raw.poster === true };
  switch (kind) {
    case 'goto':
      if (!isStr(v) || !v.startsWith('/')) problems.push(`${where} must be a console path starting with "/"`);
      step.path = v;
      break;
    case 'click':
    case 'hover':
      problems.push(...targetProblems(v, where, false));
      step.target = v;
      if (kind === 'click' && 'modifiers' in raw) {
        const m = raw.modifiers;
        if (!Array.isArray(m) || m.length === 0 || !m.every((k) => MODIFIERS.includes(k))) {
          problems.push(`${where}: modifiers is a list of ${MODIFIERS.join(', ')}`);
        } else step.modifiers = m;
      }
      break;
    case 'back':
    case 'reload':
      if (v !== true) problems.push(`${where} is true`);
      break;
    case 'press':
      if (!isStr(v)) problems.push(`${where} must name a key (Enter, Escape, Tab, ...)`);
      step.key = v;
      break;
    case 'type':
    case 'select': {
      const field = kind === 'type' ? 'text' : 'value';
      if (!isObj(v)) {
        problems.push(`${where} must be { target, ${field} }`);
        break;
      }
      for (const k of Object.keys(v)) if (k !== 'target' && k !== field) problems.push(`${where} has unknown key "${k}"`);
      problems.push(...targetProblems(v.target, `${where} target`, false));
      if (typeof v[field] !== 'string') problems.push(`${where} needs ${field}`);
      step.target = v.target;
      step[field] = v[field];
      break;
    }
    case 'wait': {
      if (!isObj(v)) {
        problems.push(`${where} must be { text | selector | role, timeout? }`);
        break;
      }
      const { timeout, ...target } = v;
      if (timeout !== undefined && !(Number.isInteger(timeout) && timeout > 0 && timeout <= MAX_WAIT_MS)) {
        problems.push(`${where}: timeout must be whole milliseconds, 1 to ${MAX_WAIT_MS}`);
      }
      problems.push(...targetProblems(target, where, true), ...countCopyProblems(target, where));
      step.target = /** @type {Target} */ (target);
      step.timeout = timeout ?? DEFAULT_WAIT_MS;
      break;
    }
    case 'cli': {
      if (!isObj(v)) {
        problems.push(`${where} must be { run, shows, lines?, exits? }`);
        break;
      }
      for (const k of Object.keys(v)) if (!['run', 'shows', 'lines', 'exits'].includes(k)) problems.push(`${where} has unknown key "${k}"`);
      if (!isStr(v.run)) problems.push(`${where} needs run: the command it types`);
      if (!isStr(v.shows)) problems.push(`${where} needs shows: text its output must carry, the result it proves`);
      if (v.lines !== undefined && !(Number.isInteger(v.lines) && v.lines >= 1 && v.lines <= MAX_CLI_LINES)) {
        problems.push(`${where}: lines must be a whole number, 1 to ${MAX_CLI_LINES}`);
      }
      step.run = v.run;
      step.shows = v.shows;
      if (v.exits !== undefined && !(Number.isInteger(v.exits) && v.exits >= 0 && v.exits <= 255)) {
        problems.push(`${where}: exits must be the exit code it expects, 0 to 255`);
      }
      step.lines = v.lines ?? 12;
      step.exits = v.exits ?? 0;
      break;
    }
  }
  return [step, problems];
}

// MAX_UNTIL_MS is the longest a setup's until waits for its read to hold.
const MAX_UNTIL_MS = 300_000;

// Validates a walkthrough's setup; returns [normalized items, problems].
/**
 * @param {unknown} raw
 * @returns {[SetupItem[], string[]]}
 */
function validateSetup(raw) {
  if (raw === undefined) return [[], []];
  if (!Array.isArray(raw)) return [[], ['setup must be a list of { post, body }']];
  /** @type {SetupItem[]} */
  const items = [];
  /** @type {string[]} */
  const problems = [];
  raw.forEach((item, i) => {
    const at = `setup ${i + 1}`;
    if (!isObj(item)) {
      problems.push(`${at} must be a mapping`);
      return;
    }
    const unknown = Object.keys(item).filter((k) => !['post', 'put', 'patch', 'body', 'until', 'pause'].includes(k));
    problems.push(...unknown.map((k) => `${at} has unknown key "${k}"`));
    if ('until' in item) {
      const where = `${at} (until)`;
      const u = item.until;
      const before = problems.length;
      if (!isObj(u)) {
        problems.push(`${where} must be { get, contains, timeout? }`);
        return;
      }
      if (!isStr(u.get) || !u.get.startsWith('/')) problems.push(`${where} needs get: an API path starting with "/"`);
      if (!isStr(u.contains) || !u.contains) problems.push(`${where} needs contains: the text the read must hold`);
      const timeout = u.timeout ?? 120000;
      if (!(Number.isInteger(timeout) && timeout > 0 && timeout <= MAX_UNTIL_MS)) problems.push(`${where} timeout must be 1 to ${MAX_UNTIL_MS} ms`);
      if (problems.length === before) items.push({ method: 'UNTIL', path: /** @type {string} */ (u.get), contains: /** @type {string} */ (u.contains), timeout: /** @type {number} */ (timeout) });
      return;
    }
    if ('pause' in item) {
      if (!(Number.isInteger(item.pause) && /** @type {number} */ (item.pause) >= 1 && /** @type {number} */ (item.pause) <= 300)) problems.push(`${at} (pause) must be 1 to 300 seconds`);
      else items.push({ method: 'PAUSE', seconds: /** @type {number} */ (item.pause) });
      return;
    }
    const verb = 'put' in item ? 'put' : 'patch' in item ? 'patch' : 'post';
    if (!(verb in item)) {
      if (!unknown.length) problems.push(`${at} needs post: an API path`);
      return;
    }
    const where = `${at} (${verb})`;
    const before = problems.length;
    const target = item[verb];
    if (!isStr(target) || !target.startsWith('/')) problems.push(`${where} must be an API path starting with "/"`);
    if (!isObj(item.body)) problems.push(`${where} needs a body`);
    if (problems.length === before) items.push({ method: verb === 'put' ? 'PUT' : verb === 'patch' ? 'PATCH' : 'POST', path: /** @type {string} */ (target), body: /** @type {Record<string, unknown>} */ (item.body) });
  });
  return [items, problems];
}

// Validates a walkthrough's ready condition; returns [normalized | null, problems].
/**
 * @param {unknown} raw
 * @returns {[Ready | null, string[]]}
 */
function validateReady(raw) {
  if (raw === undefined) return [null, []];
  if (!isObj(raw)) return [null, ['ready must be { goto, wait }']];
  const problems = Object.keys(raw)
    .filter((k) => k !== 'goto' && k !== 'wait')
    .map((k) => `ready has unknown key "${k}"`);
  if (!isStr(raw.goto) || !raw.goto.startsWith('/')) problems.push('ready (goto) must be a console path starting with "/"');
  if (!('wait' in raw)) {
    problems.push('ready needs wait: a visible result, as a wait step names one');
    return [null, problems];
  }
  if (!isObj(raw.wait)) return [null, [...problems, 'ready (wait) must be { text | selector | role, timeout? }']];
  const { timeout, ...target } = raw.wait;
  if (timeout !== undefined && !(Number.isInteger(timeout) && timeout > 0 && timeout <= MAX_READY_MS)) {
    problems.push(`ready (wait): timeout must be whole milliseconds, 1 to ${MAX_READY_MS}`);
  }
  problems.push(...targetProblems(target, 'ready (wait)', true), ...countCopyProblems(target, 'ready (wait)'));
  return [{ path: raw.goto, target: /** @type {Target} */ (target), timeout: timeout ?? DEFAULT_WAIT_MS }, problems];
}

// Validates a parsed walkthrough document. Throws one Error listing every
// problem, each prefixed with the file; returns the normalized walkthrough.
/**
 * @param {unknown} doc
 * @param {string} file
 * @returns {Walkthrough}
 */
export function validateWalkthrough(doc, file) {
  const problems = [];
  if (!isObj(doc)) throw new Error(`${file}: a walkthrough is a mapping with title and steps`);
  for (const k of Object.keys(doc)) if (!TOP.includes(k)) problems.push(`unknown key "${k}"`);
  if (!isStr(doc.title)) problems.push('needs a title');
  if ('description' in doc && !isStr(doc.description)) problems.push('description must be a non-empty string');
  const [lab, labProblems] = validateLab(doc.lab);
  problems.push(...labProblems);
  const [setup, setupProblems] = validateSetup(doc.setup);
  problems.push(...setupProblems);
  const [ready, readyProblems] = validateReady(doc.ready);
  problems.push(...readyProblems);
  /** @type {Step[]} */
  const steps = [];
  if (!Array.isArray(doc.steps) || doc.steps.length === 0) {
    problems.push('needs steps: a list of at least one step');
  } else {
    doc.steps.forEach((raw, i) => {
      const [step, ps] = validateStep(raw, i + 1);
      problems.push(...ps);
      if (step) steps.push(step);
    });
  }
  const last = steps[steps.length - 1];
  if (last && last.n === doc.steps.length && ACTIONS.includes(last.kind)) {
    problems.push(`step ${last.n} (${last.kind}) is the last step: end on a wait for the result it should produce, or the walkthrough proves nothing`);
  }
  const posters = steps.filter((s) => s.poster).map((s) => s.n);
  if (posters.length > 1) problems.push(`only one step may be the poster (steps ${posters.join(', ')} are)`);
  if (problems.length) throw new Error(problems.map((p) => `${file}: ${p}`).join('\n'));
  return { title: doc.title, description: doc.description ?? '', lab, setup, ready, steps, poster: posters[0] ?? steps.length };
}

// Makes a walkthrough's setup through the API at base, with the owner token:
// each item in turn, an existing one (409) taken as made. Throws naming the
// item, the request and the answer. Shared by the recorder and the probe, so
// both stage the same scene.
/**
 * @param {SetupItem[]} setup
 * @param {{ base: string, token: string | undefined, fetch: (url: string, init: RequestInit) => Promise<Response>, sleep?: (ms: number) => Promise<void>, now?: () => number }} at
 */
export async function runSetup(setup, { base, token, fetch, sleep = (ms) => new Promise((r) => setTimeout(r, ms)), now = Date.now }) {
  if (!setup.length) return;
  if (!token) throw new Error('walkthrough setup needs the owner token in OG_TOKEN (run via make walkthroughs)');
  const auth = { Authorization: `Bearer ${token}` };
  for (const [i, item] of setup.entries()) {
    if (item.method === 'PAUSE') {
      await sleep(item.seconds * 1000);
      continue;
    }
    if (item.method === 'UNTIL') {
      const until = now() + item.timeout;
      for (;;) {
        const res = await fetch(`${base}/api/v1${item.path}`, { method: 'GET', headers: auth });
        if (res.ok && (await res.text()).includes(item.contains)) break;
        if (now() >= until) throw new Error(`walkthrough setup ${i + 1}: GET ${item.path} never held "${item.contains}" in ${Math.round(item.timeout / 1000)}s`);
        await sleep(2000);
      }
      continue;
    }
    const res = await fetch(`${base}/api/v1${item.path}`, {
      method: item.method,
      headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(item.body),
    });
    if (res.ok || (item.method === 'POST' && res.status === 409)) continue;
    const text = (await res.text().catch(() => '')).slice(0, 300);
    throw new Error(`walkthrough setup ${i + 1}: ${item.method} ${item.path} answered ${res.status}${text ? `: ${text}` : ''}`);
  }
}

// How long the recorder waits to see whether the lab's simulator can shape
// traffic.
const SHAPING_WAIT_MS = 30_000;

// Throws, saying why, on a machine that cannot shape traffic: the lab plants
// slow components, so its simulator has tried within seconds of coming up. Run
// before the setup, which lifts them. With nothing shaped to judge by, it goes
// on and the walkthrough's own waits decide.
/**
 * @param {{ base: string, token: string | undefined, fetch: (url: string, init: RequestInit) => Promise<Response>, sleep?: (ms: number) => Promise<void>, now?: () => number }} at
 */
export async function awaitShaping({ base, token, fetch, sleep = (ms) => new Promise((r) => setTimeout(r, ms)), now = Date.now }) {
  const until = now() + SHAPING_WAIT_MS;
  /** @param {{ impaired?: boolean, impairment?: Record<string, number> }} d */
  const shaped = (d) => d.impaired && ['latency_ms', 'jitter_ms', 'loss_pct', 'rate_kbit'].some((k) => (d.impairment?.[k] ?? 0) > 0);
  do {
    const res = await fetch(`${base}/api/v1/outposts/edge-hq/simulation`, { method: 'GET', headers: { Authorization: `Bearer ${token}` } });
    const body = res.ok ? await res.json() : undefined;
    const state = body?.impairments;
    if (state?.error?.includes('impair: shaping:')) {
      throw new Error(`this machine's kernel cannot shape network traffic (netem), which this walkthrough needs; record it on one that can. The simulator said: ${state.error}`);
    }
    // An unplug is a firewall rule and works without netem, so only a slowed or
    // lossy component reported applied shows that this machine can shape.
    if (body?.devices?.some(shaped)) return;
    await sleep(2000);
  } while (now() < until);
}

// The longest runSetup can take, in ms: each pause in full, each wait for a
// state up to its timeout, and a request budget for each write. An upper bound,
// not a forecast: a run that finds its state early spends less. The probe's
// test timeout is built on it (probeTimeout), since a setup that pauses for
// minutes (the timeline's display is unplugged for four) is time the test
// spends before its first step.
/**
 * @param {SetupItem[]} setup
 * @returns {number}
 */
export function setupBudget(setup) {
  const REQUEST_MS = 10_000;
  return setup.reduce((total, item) => total + (item.method === 'PAUSE' ? item.seconds * 1000 : item.method === 'UNTIL' ? item.timeout : REQUEST_MS), 0);
}

// How long the probe lets one walkthrough run before the runner kills it (#3077):
// its setup in full, its ready wait, every step's own wait (stepMs where a step
// names none), and a margin. A test killed mid-setup records nothing, and its
// setup keeps running after it, so the next walkthrough starts on a stack still
// being changed. The margin is for the page loads and the settle after each step.
/**
 * @param {{ setup: SetupItem[], ready: Ready | null, steps: { timeout?: number }[] }} w
 * @param {number} stepMs
 * @returns {number}
 */
export function probeTimeout(w, stepMs) {
  return 30_000 + setupBudget(w.setup) + (w.ready?.timeout ?? 0) + w.steps.reduce((t, s) => t + (s.timeout ?? stepMs), 0);
}

// What a setup item claims (#1404): a component it creates, or an alarm it
// raises on one (the component and the dedup key). Any other create claims
// nothing the lint can name.
/**
 * @param {SetupItem} item
 * @returns {{ key: string, what: string } | null}
 */
function setupClaim(item) {
  if (item.method !== 'POST') return null;
  const { path, body } = item;
  if (path === '/components' && isStr(body.name)) return { key: `component:${body.name}`, what: `component "${body.name}"` };
  const on = /^\/components\/([^/]+)\/alarms$/.exec(path)?.[1];
  if (on && isStr(body.dedup_key)) return { key: `alarm:${on}/${body.dedup_key}`, what: `alarm "${body.dedup_key}" on ${on}` };
  return null;
}

// The setup-isolation lint (#1404). The recorder gives every walkthrough a lab
// of its own, but the probe replays them all, in alphabetical order, on one
// stack, where an existing create (409) counts as made. So two walkthroughs
// whose setups claim the same component or alarm share it, and a step of one
// that changes it (any click, type, select or key press) is state the other
// meets: it passes recorded and fails probed. Returns one problem per claim
// shared by two or more walkthroughs when any of them acts, empty when none.
/**
 * @param {{ id: string, setup: SetupItem[], steps: Step[] }[]} walkthroughs
 * @returns {string[]}
 */
export function setupCollisions(walkthroughs) {
  /** @type {Map<string, { what: string, ids: string[] }>} */
  const claims = new Map();
  for (const w of walkthroughs) {
    for (const item of w.setup) {
      const claim = setupClaim(item);
      if (!claim) continue;
      const held = claims.get(claim.key) ?? { what: claim.what, ids: [] };
      if (!held.ids.includes(w.id)) held.ids.push(w.id);
      claims.set(claim.key, held);
    }
  }
  const changes = (/** @type {string} */ id) => walkthroughs.find((w) => w.id === id)?.steps.some((s) => ACTIONS.includes(s.kind)) ?? false;
  /** @type {string[]} */
  const problems = [];
  for (const { what, ids } of claims.values()) {
    const changing = ids.filter(changes);
    if (ids.length > 1 && changing.length) {
      problems.push(`walkthroughs ${ids.join(', ')} both set up ${what} and ${changing.join(', ')} ${changing.length > 1 ? 'change' : 'changes'} it: give each its own`);
    }
  }
  return problems;
}

// Parses and validates a walkthrough's YAML text; a syntax error names the file.
/**
 * @param {string} text
 * @param {string} file
 * @returns {Walkthrough}
 */
export function parseWalkthrough(text, file) {
  let doc;
  try {
    doc = load(text);
  } catch (e) {
    throw new Error(`${file}: not valid YAML: ${String(/** @type {Error} */ (e).message).split('\n')[0]}`);
  }
  return validateWalkthrough(doc, file);
}

// The Playwright locator a step's target names, shared by the recorder
// (walkthrough.mjs) and the probe's fast replay (probe.spec.ts), so the two
// can never read one script differently.
/**
 * @param {import('@playwright/test').Page} page
 * @param {any} t a step's target, as validateStep accepts it
 */
export function locate(page, t) {
  if (typeof t === 'string') return page.locator(t);
  if (t.role) return page.getByRole(t.role, { ...(t.name ? { name: t.name } : {}), ...(t.exact ? { exact: true } : {}) });
  if (t.text) return page.getByText(t.text, t.exact ? { exact: true } : undefined);
  return page.locator(t.selector);
}

// What a target names, for logs and failure messages.
/**
 * @param {Target} t
 * @returns {string}
 */
export function describeTarget(t) {
  if (typeof t === 'string') return `selector ${JSON.stringify(t)}`;
  if ('role' in t) return `${t.role}${t.name ? ` named ${JSON.stringify(t.name)}` : ''}`;
  if ('text' in t) return `text ${JSON.stringify(t.text)}`;
  return `selector ${JSON.stringify(t.selector)}`;
}

// What the step was doing when the phase failed.
/**
 * @param {Step} step
 * @param {Phase} phase
 * @returns {string}
 */
function describePhase(step, { name, timeoutMs }) {
  const waited = `waited ${(timeoutMs ?? 0) / 1000}s`;
  const target = step.target === undefined ? '' : describeTarget(step.target);
  switch (name) {
    case 'load':
      return `${waited} for the console path ${step.path} to load`;
    case 'visible':
      return `${waited} for ${target} to be visible`;
    case 'scroll':
      return `${waited} to scroll ${target} into view`;
    case 'still':
      return 'could not take its still';
    case 'act':
      switch (step.kind) {
        case 'back':
          return `${waited} to go back`;
        case 'reload':
          return `${waited} to reload`;
        case 'press':
          return `could not press the key ${step.key}`;
        case 'type':
          return `${waited} to type into ${target}`;
        case 'select':
          return `${waited} to select ${JSON.stringify(step.value)} in ${target}`;
        case 'hover':
          return `${waited} to hover over ${target}`;
        case 'cli':
          return 'ran the command';
        default:
          return `${waited} to click ${target}`;
      }
  }
}

// The failure line a broken step prints: the walkthrough, the step number and
// kind, the phase that failed, what it waited for and for how long, and the
// underlying reason.
/**
 * @param {string} id
 * @param {Step} step
 * @param {Phase} phase
 * @param {unknown} [reason]
 * @returns {string}
 */
export function stepFailure(id, step, phase, reason) {
  const first = String(reason ?? '').split('\n')[0].trim();
  return `walkthrough ${id}: step ${step.n} (${step.kind}) failed at ${phase.name}: ${describePhase(step, phase)}${first ? ` (${first})` : ''}`;
}

// What a failed cli step's command printed, which the failure line has no room
// for. A browser step's other lines are Playwright's call log, so none.
/** @param {Step} step @param {unknown} reason @returns {string} */
export function stepOutput(step, reason) {
  if (step.kind !== 'cli') return '';
  return String(reason ?? '').split('\n').slice(1).join('\n').trimEnd();
}

// The failure line a ready condition that never came prints: what it waited
// for, on which console path, for how long, and the underlying reason.
/**
 * @param {string} id
 * @param {Ready} ready
 * @param {unknown} [reason]
 * @returns {string}
 */
export function readyFailure(id, ready, reason) {
  const first = String(reason ?? '').split('\n')[0].trim();
  return `walkthrough ${id}: not ready: waited ${ready.timeout / 1000}s on ${ready.path} for ${describeTarget(ready.target)} to be visible${first ? ` (${first})` : ''}`;
}

/** @param {number} b */
const size = (b) => (b >= 10_000 ? `${(b / 1e6).toFixed(2)} MB` : `${b} bytes`);

// The limits the budget gate applies: the ruled ones (a story's shorter
// duration when OG_WALKTHROUGH_KIND is story), which the environment
// (OG_WALKTHROUGH_MAX_SECONDS / OG_WALKTHROUGH_MAX_BYTES /
// OG_WALKTHROUGH_MAX_PREVIEW_BYTES, for the recorder's own test) may lower but
// never raise. A value that is not a positive number is ignored.
/**
 * @param {Record<string, string | undefined>} env
 * @returns {{ maxSeconds: number, maxBytes: number, maxPreviewBytes: number }}
 */
export function budgetLimits(env) {
  /** @type {(v: string | undefined, max: number) => number} */
  const lower = (v, max) => {
    const n = v === undefined || v.trim() === '' ? NaN : Number(v);
    return Number.isFinite(n) && n > 0 ? Math.min(n, max) : max;
  };
  return {
    maxSeconds: lower(env.OG_WALKTHROUGH_MAX_SECONDS, env.OG_WALKTHROUGH_KIND === 'story' ? STORY_MAX_SECONDS : MAX_SECONDS),
    maxBytes: lower(env.OG_WALKTHROUGH_MAX_BYTES, MAX_BYTES),
    maxPreviewBytes: lower(env.OG_WALKTHROUGH_MAX_PREVIEW_BYTES, MAX_PREVIEW_BYTES),
  };
}

// The budget verdict for one recorded walkthrough, its mp4 and the animated
// preview encoded from it: empty when both fit, else one line per limit
// exceeded, naming which. A duration that is not a positive number (ffprobe
// printed nothing) was never measured, and fails; so does a preview that is
// missing or empty (previewBytes undefined or 0), since the PR comment and the
// docs lead with it.
/**
 * @param {string} id
 * @param {{ seconds: number, bytes: number, previewBytes: number | undefined }} measured
 * @param {{ maxSeconds?: number, maxBytes?: number, maxPreviewBytes?: number }} [limits]
 * @returns {string[]}
 */
export function budgetProblems(id, { seconds, bytes, previewBytes }, { maxSeconds = MAX_SECONDS, maxBytes = MAX_BYTES, maxPreviewBytes = MAX_PREVIEW_BYTES } = {}) {
  if (!(Number.isFinite(seconds) && seconds > 0)) return [`walkthrough ${id}: no duration measured (got ${seconds}): the recording could not be read`];
  const out = [];
  if (!(seconds < maxSeconds)) out.push(`walkthrough ${id}: over budget: duration ${seconds.toFixed(1)}s, the limit is under ${maxSeconds}s`);
  if (!(bytes < maxBytes)) {
    out.push(`walkthrough ${id}: over budget: size ${size(bytes)}, the limit is under ${size(maxBytes)}`);
  }
  if (!(typeof previewBytes === 'number' && previewBytes > 0)) {
    out.push(`walkthrough ${id}: no preview (${PREVIEW}) was encoded`);
  } else if (!(previewBytes < maxPreviewBytes)) {
    out.push(`walkthrough ${id}: over budget: preview ${size(previewBytes)}, the limit is under ${size(maxPreviewBytes)}`);
  }
  return out;
}

// The still for step n: step-01.png ... step-99.png.
/** @param {number} n */
export const stillName = (n) => `step-${String(n).padStart(2, '0')}.png`;

// A walkthrough's id names its script, its output directory and its mp4, so it
// is kept to lowercase letters, digits and hyphens. Null when valid.
/**
 * @param {string} id
 * @returns {string | null}
 */
export function idProblem(id) {
  return /^[a-z0-9-]+$/.test(id) ? null : `walkthrough id ${JSON.stringify(id)} must be lowercase letters, digits and hyphens`;
}

// Seconds into the video at which the title card was painted, measured from when
// the video started (both wall-clock ms, taken by the recorder): the earliest the
// preview may open.
/**
 * @param {number} videoStartMs
 * @param {number} paintedMs
 * @returns {number}
 */
export function paintSeconds(videoStartMs, paintedMs) {
  if (!Number.isFinite(videoStartMs) || !Number.isFinite(paintedMs)) throw new Error('the title card timing was not measured');
  if (paintedMs < videoStartMs) throw new Error('the title card painted before the video started');
  return Math.round(paintedMs - videoStartMs) / 1000;
}

/** @typedef {{ t: number, ymax: number }} LumaFrame */

// The frames of an ffmpeg `signalstats,metadata=mode=print:key=lavfi.signalstats.YMAX`
// listing: each `pts_time:` line is followed by its `lavfi.signalstats.YMAX=` line.
/**
 * @param {string} text
 * @returns {LumaFrame[]}
 */
export function parseLumas(text) {
  /** @type {LumaFrame[]} */
  const frames = [];
  let t = NaN;
  for (const line of text.split('\n')) {
    const at = /pts_time:(\S+)/.exec(line);
    if (at) t = Number(at[1]);
    const y = /^lavfi\.signalstats\.YMAX=(\S+)/.exec(line.trim());
    if (y) frames.push({ t, ymax: Number(y[1]) });
  }
  return frames;
}

// The window of the recording searched for the painted card: from the paint
// through the card's hold.
/**
 * @param {number} paint
 * @returns {{ from: number, to: number }}
 */
export const previewWindow = (paint) => ({ from: paint, to: paint + TITLE_HOLD_MS / 1000 });

// Where the preview starts: the first frame at or after the paint (a frame before
// it is the lead-in, bright or not) and within the card's hold whose brightest
// luma reaches PREVIEW_MIN_YMAX. Null when no frame in the window does: the card
// never painted.
/**
 * @param {number} paint seconds into the video the card was painted
 * @param {LumaFrame[]} frames
 * @returns {number | null}
 */
export function previewStartFromLumas(paint, frames) {
  const { from, to } = previewWindow(paint);
  const hit = frames.find((f) => f.t >= from && f.t <= to && f.ymax >= PREVIEW_MIN_YMAX);
  return hit ? hit.t : null;
}

// Null when previewStartFromLumas found a start, else why the card never painted:
// the window scanned and the brightest luma in it.
/**
 * @param {string} id
 * @param {number} paint
 * @param {LumaFrame[]} frames
 * @returns {string | null}
 */
export function previewScanProblem(id, paint, frames) {
  if (previewStartFromLumas(paint, frames) !== null) return null;
  const { from, to } = previewWindow(paint);
  const seen = frames.filter((f) => f.t >= from && f.t <= to && Number.isFinite(f.ymax));
  const window = `${from.toFixed(2)}s and ${to.toFixed(2)}s`;
  if (seen.length === 0) return `walkthrough ${id}: no frame to open the preview on between ${window} (the recording has none there)`;
  const brightest = Math.max(...seen.map((f) => f.ymax));
  return `walkthrough ${id}: the title card never painted between ${window} (brightest luma ${brightest} over ${seen.length} frames, the card's text reaches at least ${PREVIEW_MIN_YMAX})`;
}

// Null when the preview's opening frame shows the painted title card, judged
// by its brightest luma (ffmpeg signalstats YMAX), else why not.
/**
 * @param {string} id
 * @param {number} ymax
 * @returns {string | null}
 */
export function previewOpeningProblem(id, ymax) {
  if (!Number.isFinite(ymax)) return `walkthrough ${id}: the preview's opening frame could not be measured`;
  if (ymax >= PREVIEW_MIN_YMAX) return null;
  return `walkthrough ${id}: the preview opens on a blank frame (brightest luma ${ymax}, the title card's text reaches at least ${PREVIEW_MIN_YMAX})`;
}

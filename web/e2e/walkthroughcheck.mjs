// @ts-check
// The pure core of a folder check (#4345): walkthroughs.sh check plays every
// script in a folder, and this says which lab each one asks for, which scripts
// share a lab, and what the list at the end says. The shell half starts the
// labs and runs the recorder.
//
//   node e2e/walkthroughcheck.mjs plan <dir> [id...]   one line per script
//   node e2e/walkthroughcheck.mjs offset <HH:MM>       the clock offset, now
//   node e2e/walkthroughcheck.mjs report <results>     the list at the end
//
// A folder holds <id>/<id>.yaml, with any files the script reads beside it (the
// script sees them under /out) and an optional prep.sh that makes, off camera,
// what the script does not. A bare <id>.yaml works too. The folders fixtures/
// and out/ are not scripts.
//
// A script says which lab it needs in one comment line, so a recorder of any
// release still reads the script:
//
//   # lab-run: { flags: [--systems, 20], wait: 90, share: bar, clock: "13:00" }
//
//   flags  more `omniglass lab run` flags
//   wait   seconds from the lab being ready, or from prep.sh ending, to the play
//   share  scripts with the same name run on one lab, in id order; without it a
//          script gets a fresh lab of its own
//   clock  run the simulated world as if it were this UTC time of day
//
// The script's own `lab: [sso]` adds --sso (walkthroughlib.mjs).

import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';
import { load } from 'js-yaml';
import { idProblem } from './walkthroughlib.mjs';

/** @typedef {{ flags: string[], wait: number, share: string, clock: string }} LabRun */
/** @typedef {{ id: string, file: string, text: string }} Script */
/** @typedef {{ flags: string[], clock: string, scripts: (Script & { wait: number })[] }} Group */
/** @typedef {{ id: string, ok: boolean, why?: string, picture?: string }} Result */

const KEYS = ['flags', 'wait', 'share', 'clock'];
// What walkthroughs.sh sets on every lab; a script that changed one would take
// the lab out from under the check.
const OURS = ['--project', '--port', '--listen', '--ephemeral', '--ready-file', '--while-pid', '--image', '--keep', '--fresh', '--public'];
export const MAX_WAIT_S = 3600;
// Between the fields of a plan line: never in an id or a flag, and unlike a tab
// the shell's read keeps an empty field.
export const SEP = '\x1f';

/** @param {string} text @param {string} file @returns {LabRun} */
export function parseLabRun(text, file) {
  /** @param {string} why @returns {never} */
  const refuse = (why) => {
    throw new Error(`${file}: lab-run: ${why}`);
  };
  const lines = text.split('\n').filter((l) => /^#\s*lab-run:/.test(l));
  if (lines.length > 1) refuse('two lab-run lines');
  /** @type {LabRun} */
  const out = { flags: [], wait: 0, share: '', clock: '' };
  if (!lines.length) return out;
  const doc = /** @type {Record<string, unknown>} */ (load(lines[0].replace(/^#\s*lab-run:/, '')));
  if (typeof doc !== 'object' || doc === null || Array.isArray(doc)) refuse('must be a map, such as { wait: 90 }');
  for (const k of Object.keys(doc)) if (!KEYS.includes(k)) refuse(`unknown key "${k}" (one of ${KEYS.join(', ')})`);
  const { flags = [], wait = 0, share = '', clock = '' } = doc;
  if (!Array.isArray(flags)) refuse('flags must be a list');
  out.flags = /** @type {unknown[]} */ (flags).map(String);
  for (const f of out.flags) {
    if (!/^[A-Za-z0-9=._:-]+$/.test(f)) refuse(`flag ${JSON.stringify(f)}: letters, digits and = . _ : - only, no spaces`);
    const name = f.split('=')[0];
    if (OURS.includes(name)) refuse(`${name} is set by the check`);
  }
  if (!Number.isInteger(wait) || Number(wait) < 0 || Number(wait) > MAX_WAIT_S) refuse(`wait must be whole seconds, 0 to ${MAX_WAIT_S}`);
  out.wait = Number(wait);
  if (typeof share !== 'string' || (share && !/^[a-z0-9-]+$/.test(share))) refuse('share must be lowercase letters, digits and hyphens');
  out.share = String(share);
  if (typeof clock !== 'string' || (clock && !/^([01]\d|2[0-3]):[0-5]\d$/.test(clock))) refuse('clock must be a quoted time, such as "13:00"');
  out.clock = String(clock);
  if (out.clock && out.flags.some((f) => f.split('=')[0] === '--sim-clock-offset')) refuse('--sim-clock-offset is set by clock; give one of them');
  return out;
}

// The script's own lab needs that are flags. A script that does not load asks
// for none: the recorder says what is wrong with it when its turn comes.
/** @param {string} text @returns {string[]} */
function ownFlags(text) {
  try {
    const doc = /** @type {{ lab?: unknown }} */ (load(text));
    return Array.isArray(doc?.lab) && doc.lab.includes('sso') ? ['--sso'] : [];
  } catch {
    return [];
  }
}

/** @param {Script[]} scripts @returns {{ groups: Group[], refused: Result[] }} */
export function planCheck(scripts) {
  /** @type {Group[]} */
  const groups = [];
  /** @type {Result[]} */
  const refused = [];
  /** @type {Map<string, { group: Group, asks: string }>} */
  const shared = new Map();
  for (const s of [...scripts].sort((a, b) => (a.id < b.id ? -1 : 1))) {
    let need;
    try {
      need = parseLabRun(s.text, s.file);
    } catch (e) {
      refused.push({ id: s.id, ok: false, why: /** @type {Error} */ (e).message });
      continue;
    }
    const asks = JSON.stringify([need.flags, need.clock]);
    let at = need.share ? shared.get(need.share) : undefined;
    if (at && at.asks !== asks) {
      const why = `${s.id} shares the lab "${need.share}" with ${at.group.scripts[0].id} but asks for a different one`;
      refused.push({ id: s.id, ok: false, why });
      continue;
    }
    if (!at) {
      at = { group: { flags: [...need.flags], clock: need.clock, scripts: [] }, asks };
      groups.push(at.group);
      if (need.share) shared.set(need.share, at);
    }
    for (const f of ownFlags(s.text)) if (!at.group.flags.includes(f)) at.group.flags.push(f);
    at.group.scripts.push({ ...s, wait: need.wait });
  }
  return { groups, refused };
}

// How far to move the simulated clock so it reads that UTC time now.
/** @param {string} clock @param {Date} now @returns {string} */
export function clockOffset(clock, now) {
  const [h, m] = clock.split(':').map(Number);
  return `${h * 60 + m - (now.getUTCHours() * 60 + now.getUTCMinutes())}m`;
}

/** @param {Result[]} results @param {string} [folder] where the stills and logs are @returns {string} */
export function formatReport(results, folder) {
  const failed = results.filter((r) => !r.ok);
  const passed = `${results.length - failed.length} of ${results.length} passed.`;
  const lines = [failed.length ? `${passed} ${failed.length} failed:` : passed];
  for (const r of failed) {
    lines.push(`  FAIL ${r.id}: ${r.why}`);
    if (r.picture) lines.push(`       picture: ${r.picture}`);
  }
  if (folder) lines.push(`Stills and logs: ${folder}`);
  return lines.join('\n');
}

/** The scripts in a folder, or the named ones. @param {string} dir @param {string[]} ids @returns {Script[]} */
export function findScripts(dir, ids) {
  /** @type {Map<string, string>} */
  const found = new Map();
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.isDirectory()) {
      if (e.name === 'fixtures' || e.name === 'out' || e.name.startsWith('.')) continue;
      const file = join(dir, e.name, `${e.name}.yaml`);
      if (existsSync(file)) found.set(e.name, file);
      else if (readdirSync(join(dir, e.name)).some((f) => f.endsWith('.yaml'))) throw new Error(`${join(dir, e.name)}: no ${e.name}.yaml in it`);
    } else if (e.name.endsWith('.yaml')) {
      found.set(e.name.slice(0, -'.yaml'.length), join(dir, e.name));
    }
  }
  for (const id of ids) if (!found.has(id)) throw new Error(`no script ${id} in ${dir}`);
  const want = ids.length ? ids : [...found.keys()];
  if (!want.length) throw new Error(`no scripts in ${dir}`);
  return want.map((id) => {
    const bad = idProblem(id);
    if (bad) throw new Error(bad);
    const file = resolve(/** @type {string} */ (found.get(id)));
    return { id, file, text: readFileSync(file, 'utf8') };
  });
}

/** @param {string[]} argv */
function main([mode, ...args]) {
  if (mode === 'plan' && args.length) {
    const { groups, refused } = planCheck(findScripts(args[0], args.slice(1)));
    for (const r of refused) console.log(['refused', r.id, r.why].join(SEP));
    groups.forEach((g, i) => {
      for (const s of g.scripts) console.log(['run', i, g.clock, g.flags.join(' '), s.wait, s.id, s.file].join(SEP));
    });
  } else if (mode === 'offset' && args.length === 1) {
    console.log(clockOffset(args[0], new Date()));
  } else if (mode === 'report' && args.length === 1) {
    const results = readFileSync(args[0], 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((l) => {
        const [status, id, why, picture] = l.split(SEP);
        return { id, ok: status === 'ok', why, picture };
      });
    console.log(formatReport(results, dirname(resolve(args[0]))));
  } else {
    console.error('usage: node e2e/walkthroughcheck.mjs plan <dir> [id...] | offset <HH:MM> | report <results>');
    process.exit(2);
  }
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  try {
    main(process.argv.slice(2));
  } catch (e) {
    console.error(`walkthroughs: ${/** @type {Error} */ (e).message}`);
    process.exit(2);
  }
}

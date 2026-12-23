// @ts-check
// The pure core of agent-test (#3944, ADR-3944), the run that tries a pull
// request out in the sandbox: what it tries, what counts as a failure, what may
// be said in public, and the comment. No dependencies, so the jobs that hold a
// GitHub token run it without installing anything; agenttest.mjs is the command
// line. Everything a pull request, its app or the model wrote is text to these
// functions: it is quoted, cut and checked, and never decides what they do.
import { constants, createCipheriv, createDecipheriv, privateDecrypt, publicEncrypt, randomBytes } from 'node:crypto';
import { possibleDuplicates } from './explorerlib.mjs';

/** @typedef {{ line: string, n: number }} TryLine */
/** @typedef {{ path: string, smoke: string }} Route */
/** @typedef {{ number: number, title: string }} Issue */
/**
 * What the plan job read of the pull request, all of it untrusted text but the
 * numbers and commits.
 * @typedef {{ number: number, head: string, base: string, started: number, title: string, tries: string[], files: string[], changed: Route[], routes: Route[], issue: { number: number, title: string, body: string } | null, issues: Issue[] }} Facts
 */
/**
 * One script the agent wrote. `source` is where a mission came from, or `edge`
 * for a check past the happy path; `line` is the Try this line it answers.
 * @typedef {{ id: string, source: 'try' | 'ready' | 'agent' | 'edge', line?: number, title: string, user: string, phone: boolean, access: boolean, script: string }} Script
 */
/** @typedef {{ kind: string, text?: string, method?: string, url?: string, status?: number }} PageError */
/** @typedef {{ step: number, kind: string, phase: string, caption: string, text: string, detail?: string, path?: string, heading?: string, outline?: string }} Failure */
/** One play of a script, from walkthrough.mjs try. @typedef {{ ok: boolean, stills?: { n: number, name: string, caption?: string, printed?: string }[], failure?: Failure | null, errors?: PageError[], unplayed?: string }} Play */
/** @typedef {{ ruling: 'app' | 'script' | 'security', expected: string, happened: string }} Ruling */
/** @typedef {{ lens: string, severity: 'high' | 'medium' | 'low', screen: string, capture: string, problem: string, better: string }} Opinion */

export const MARKER = '<!-- agent-test -->';
export const MAX_MISSIONS = 3;
export const MAX_EDGES = 4;
export const MAX_OPINIONS = 5;
// The whole run's limit, from the label to the comment, and what is kept back
// of it for the job that posts.
export const RUN_LIMIT_MS = 45 * 60_000;
const POST_MS = 5 * 60_000;
export const MAX_STEPS = 20;
export const MAX_SETUP_MS = 90_000;
const MAX_TRY_LINES = 10;
const MAX_TRY_CHARS = 300;
// The routes tried well; the rest are only loaded.
export const MAX_ROUTES = 6;

/** The last result line of the agent's own stream, or undefined.
 * @param {string} stdout */
export function resultOf(stdout) {
  return stdout.split('\n').flatMap((l) => {
    try {
      const o = JSON.parse(l);
      return o?.type === 'result' ? [o] : [];
    } catch {
      return [];
    }
  }).at(-1);
}

/** Whether there is still time to start something that takes `needMs`.
 * @param {number} started @param {number} now @param {number} [needMs] */
export const timeLeft = (started, now, needMs = 0) => now + needMs < started + RUN_LIMIT_MS - POST_MS;

// ---- what to try ---------------------------------------------------------

/**
 * The PR body's `Try this` list: the bullets right under a line that says only
 * "Try this", as a heading, in bold or plain. Comments are not read, so the
 * template's own words never run.
 * @param {string} body @returns {string[]}
 */
export function tryThis(body) {
  const lines = String(body ?? '')
    .replace(/\r\n?/g, '\n')
    .replace(/<!--[\s\S]*?(?:-->|$)/g, '')
    .split('\n');
  const at = lines.findIndex((l) => /^\s*(?:#{1,6}\s*)?\**\s*try this\s*:?\s*\**\s*:?\s*$/i.test(l));
  if (at < 0) return [];
  /** @type {string[]} */
  const out = [];
  for (const l of lines.slice(at + 1)) {
    if (!l.trim()) continue;
    const m = /^\s*(?:[-*+]|\d+[.)])\s+(?:\[[ x]\]\s+)?(.+)$/i.exec(l);
    if (!m) break;
    out.push(oneLine(m[1]).slice(0, MAX_TRY_CHARS));
    if (out.length === MAX_TRY_LINES) break;
  }
  return out;
}

/** Whether a changed file reaches the app a person uses: not docs, not CI, not
 * tests and the tools that run them. @param {string} path */
export function reachesTheApp(path) {
  if (/(_test\.go|\.test\.tsx?|\.spec\.ts)$|(^|\/)testdata\//.test(path)) return false;
  if (/^internal\/(docslint|lab|labfootprint|evalbench)\//.test(path)) return false;
  return /^(internal|cmd|db|api|proto|web\/src|web\/public)\/|^web\/(index\.html|package\.json|pnpm-lock\.yaml|vite\.config\.ts)$|^(go\.mod|go\.sum|Dockerfile)$/.test(path);
}

/** The route manifest (web/src/lib/routemanifest.ts), read as text, never run.
 * @param {string} src @returns {(Route & { page: string })[]} */
export function readRoutes(src) {
  const unknown = /UNKNOWN_UUID\s*=\s*["']([0-9a-f-]+)["']/.exec(src)?.[1] ?? '';
  const out = [];
  for (const m of src.matchAll(/\{\s*path:\s*["'`]([^"'`]+)["'`][^\n}]*?page:\s*["'`](\w+)["'`][^\n]*?smoke:\s*["'`]([^"'`]+)["'`]/g)) {
    const smoke = m[3].replace('${UNKNOWN_UUID}', unknown);
    if (/^[/*][\w/:-]*$/.test(m[1]) && /^\/[\w/?=:-]*$/.test(smoke)) out.push({ path: m[1], page: m[2], smoke });
  }
  return out;
}

/**
 * The routes a change reaches, nearest first: a web file reaches a page that
 * imports it, however far down; an API file reaches the pages that import the
 * console file of the same name (internal/api/alarms.go and lib/alarms.ts).
 * @param {string[]} files changed paths
 * @param {string} imports `git grep` lines of web/src's imports, `path:line:text`
 * @param {(Route & { page: string })[]} routes
 * @returns {Route[]}
 */
export function changedRoutes(files, imports, routes) {
  /** @type {Map<string, Set<string>>} who imports each file, by path without its extension */
  const users = new Map();
  const bare = (/** @type {string} */ p) => p.replace(/\.(tsx?|mjs|css)$/, '').replace(/\/index$/, '');
  for (const line of imports.split('\n')) {
    const m = /^(?:[0-9a-f]+:)?(web\/src\/[^:]+):\d+:.*?["'](\.{1,2}\/[^"']+)["']/.exec(line);
    if (!m || /\.test\.tsx?$/.test(m[1])) continue;
    const to = bare(resolve(m[1], m[2]));
    if (!users.has(to)) users.set(to, new Set());
    users.get(to)?.add(bare(m[1]));
  }
  const nodes = new Set([...users.keys(), ...[...users.values()].flatMap((s) => [...s])]);
  const stem = (/** @type {string} */ p) => bare(p).split('/').pop()?.toLowerCase().replace(/[-_]|\.go$/g, '') ?? '';
  const start = new Set();
  for (const f of files.filter(reachesTheApp)) {
    if (f.startsWith('web/src/')) start.add(bare(f));
    else if (f.startsWith('internal/api/')) for (const n of nodes) if (stem(n) === stem(f)) start.add(n);
  }
  // The page registry and the entry import every page, so what reaches them
  // reaches nothing in particular.
  const hubs = new Set(['web/src/routes', 'web/src/main', 'web/src']);
  const far = new Map([...start].map((f) => [f, 0]));
  for (const [f, d] of far) for (const u of users.get(f) ?? []) if (!far.has(u) && !hubs.has(u)) far.set(u, d + 1);
  return routes
    .map((r) => ({ r, d: far.get(`web/src/pages/${r.page}`) }))
    .filter((x) => x.d !== undefined && x.r.path !== '/login' && x.r.path !== '*')
    .sort((a, b) => Number(a.d) - Number(b.d))
    .map(({ r }) => ({ path: r.path, smoke: r.smoke }));
}

/** @param {string} from @param {string} rel */
function resolve(from, rel) {
  const parts = from.split('/').slice(0, -1);
  for (const p of rel.split('/')) {
    if (p === '..') parts.pop();
    else if (p !== '.') parts.push(p);
  }
  return parts.join('/');
}

/**
 * The ready-made mission the change exercises most, or null. A sandbox seeds
 * the small corporate world only, so a mission for another is never picked.
 * @template {{ scenario: string, systems?: number, surfaces: string[] }} M
 * @param {M[]} missions @param {string[]} files @returns {M | null}
 */
export function readyMission(missions, files) {
  const app = files.filter(reachesTheApp);
  let best = null;
  let most = 0;
  for (const m of missions) {
    if (m.scenario !== 'corporate' || m.systems !== undefined) continue;
    const hits = app.filter((f) => m.surfaces.some((s) => f === s || f.startsWith(`${s}/`))).length;
    if (hits > most) [best, most] = [m, hits];
  }
  return best;
}

/** The writes an API takes, one line each: the path, and its fields with * on
 * the ones it must have. @param {any} spec an OpenAPI document @returns {string[]} */
export function apiShapes(spec) {
  const out = [];
  for (const [path, methods] of Object.entries(spec?.paths ?? {}))
    for (const method of ['post', 'put']) {
      const op = /** @type {any} */ (methods ?? {})[method];
      if (!op) continue;
      let body = op.requestBody?.content?.['application/json']?.schema ?? {};
      if (body.$ref) body = spec.components?.schemas?.[String(body.$ref).split('/').pop() ?? ''] ?? {};
      const fields = Object.keys(body.properties ?? {}).filter((f) => f !== '$schema').map((f) => (body.required?.includes(f) ? `${f}*` : f));
      out.push(`${method.toUpperCase()} ${path.replace(/^\/api\/v1/, '')} ${fields.join(', ')}`.trim());
    }
  return out;
}

/** The people the sandbox's world seeds, all with the password dev. */
export const PEOPLE = Object.freeze({
  operator: 'runs the whole fleet day to day; not an administrator',
  'tech-regional': 'a field technician, limited to one site',
  viewer: 'read only, sees the whole fleet',
  'viewer-hq': 'read only, sees one place',
  dev: 'the owner; only for a screen no one else may open',
});
const LIMITED = ['tech-regional', 'viewer', 'viewer-hq'];

// Words that mark a check, or a finding, as about who may do what or about a
// secret. Wide on purpose: what they catch by mistake still reaches the
// maintainers, only not in public.
const ACCESS = /permission|access|authori[sz]|unauthori[sz]|forbid|denied|not allowed|may not|must not|read.?only|\bviewer\b|\bscope|privilege|bypass|escalat|impersonat|secret|password|credential|(?<!unexpected )\btoken|api key|private key|leak|expos(e|ed|es|ing)\b|injection|\bxss\b|sign(ed|s)? ?in as|\b40[13]\b/i;

/** Whether text is about access or a secret, so what a check of it found is for
 * the maintainers alone. @param {...unknown} texts */
export const aboutAccess = (...texts) => texts.some((t) => ACCESS.test(String(t ?? '')));

/** The scripts in the order they are played on one copy.
 * @template {{ access: boolean }} S @param {S[]} scripts @returns {S[]} */
export const accessLast = (scripts) => [...scripts.filter((s) => !s.access), ...scripts.filter((s) => s.access)];

/**
 * The scripts to play, from what the model wrote. The order and the limits are
 * the workflow's: each Try this line first, then the ready-made mission, then
 * the agent's own, three in all; then the checks past the happy path.
 * @param {any} reply @param {{ tries: string[], ready: { id: string } | null }} facts
 * @returns {{ scripts: Script[], notReached: number[] }} notReached: Try this lines, from 1
 */
export function chooseScripts(reply, { tries, ready }) {
  const wrote = (Array.isArray(reply?.missions) ? reply.missions : []).filter((/** @type {any} */ m) => typeof m?.script === 'string');
  /** @type {any[]} */
  const chosen = [];
  /** @type {number[]} */
  const notReached = [];
  tries.forEach((_, i) => {
    const m = wrote.find((/** @type {any} */ w) => w.source === 'try' && w.line === i + 1);
    if (m && chosen.length < MAX_MISSIONS) chosen.push({ ...m, line: i + 1 });
    else notReached.push(i + 1);
  });
  if (ready) chosen.push(...wrote.filter((/** @type {any} */ w) => w.source === 'ready').slice(0, 1));
  chosen.push(...wrote.filter((/** @type {any} */ w) => w.source === 'agent'));
  const edges = (Array.isArray(reply?.edges) ? reply.edges : []).filter((/** @type {any} */ m) => typeof m?.script === 'string');
  const shape = (/** @type {any} */ m, /** @type {string} */ id, /** @type {any} */ source) => {
    const user = Object.hasOwn(PEOPLE, m.user) ? m.user : 'operator';
    const title = source === 'try' ? tries[m.line - 1] : oneLine(m.title).slice(0, 160);
    return {
      id, source, ...(source === 'try' ? { line: m.line } : {}), title, user, phone: m.phone === true, script: m.script,
      access: m.checks_access === true || LIMITED.includes(user) || aboutAccess(title, m.script),
    };
  };
  return {
    scripts: [
      ...chosen.slice(0, MAX_MISSIONS).map((m, i) => shape(m, `m${i + 1}`, m.source)),
      ...edges.slice(0, MAX_EDGES).map((/** @type {any} */ m, /** @type {number} */ i) => shape(m, `e${i + 1}`, 'edge')),
    ],
    notReached,
  };
}

// ---- what counts as a failure ----------------------------------------------

/** Text with what changes from one run to the next blanked.
 * @param {unknown} s */
const steady = (s) =>
  String(s ?? '')
    .replace(/\u001b\[[0-9;]*m/g, '')
    .replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/gi, ':id')
    .replace(/(?<![a-z\d])\d+/gi, '#')
    .replace(/\s+/g, ' ')
    .trim();

/** The names of what went wrong on a page. `all` counts every refused request
 * and console error, for a page that was only opened; without it, only what is
 * never right: a crash, or an answer of 500 or above.
 * @param {PageError[]} [errors] @param {boolean} [all] @returns {string[]} */
export function errorNames(errors, all = false) {
  const out = new Set();
  for (const e of errors ?? []) {
    if (e.kind === 'response' && (e.status ?? 0) >= (all ? 400 : 500)) out.add(`${e.method} ${steady(pathOf(e.url))} answered ${e.status}`);
    else if (e.kind === 'pageerror') out.add(`the page crashed: ${steady(e.text).slice(0, 200)}`);
    else if (all && e.kind === 'console' && !/^Failed to load resource/.test(e.text ?? '')) out.add(`console error: ${steady(e.text).slice(0, 200)}`);
  }
  return [...out].sort();
}

/** @param {string} [url] */
function pathOf(url) {
  try {
    return new URL(String(url)).pathname;
  } catch {
    return '';
  }
}

/** What a play came to: null when it worked, else the failure's names. Two
 * plays failed the same way when they share one.
 * @param {Play | undefined} play @returns {string[] | null} */
export function failureOf(play) {
  if (!play) return null;
  const f = play.failure;
  if (f) return [[f.step, f.kind, f.phase, steady(f.text.replace(/^walkthrough \S+ /, '').slice(0, 400)), steady(f.path), steady(f.heading)].join(' | ')];
  const names = errorNames(play.errors);
  return names.length ? names : null;
}

/** @param {string[] | null} a @param {string[] | null} b */
const same = (a, b) => (a ?? []).filter((x) => b?.includes(x));

/**
 * What one script came to. A failure counts only when it is the app's, happened
 * twice the same way on fresh sandboxes, and did not happen that way on the
 * commit the PR branched from.
 * @param {{ first?: Play, second?: Play, base?: Play, ruling?: Ruling['ruling'], compared: boolean }} run
 *   first and second are the plays of the script as it last stood; compared,
 *   whether the older commit could be tried at all
 * @returns {{ result: 'worked' | 'retry' | 'failed' | 'before' | 'unclear' | 'not-tested', names: string[], unchecked?: boolean }}
 */
export function outcome({ first, second, base, ruling, compared }) {
  if (!first) return { result: 'not-tested', names: [] };
  if (first.unplayed !== undefined) return { result: 'unclear', names: [] };
  const a = failureOf(first);
  if (!a) return { result: 'worked', names: [] };
  // A step that failed needs the agent's word that the app is at fault, not its
  // own script. A crash or a 500 is the app's whatever the script did.
  if (first.failure && ruling !== 'app' && ruling !== 'security') return { result: 'unclear', names: [] };
  if (!second || second.unplayed !== undefined) return { result: 'unclear', names: [] };
  const b = failureOf(second);
  if (!b) return { result: 'retry', names: [] };
  const twice = same(a, b);
  if (!twice.length) return { result: 'unclear', names: [] };
  if (!compared || !base || base.unplayed !== undefined) return { result: 'failed', names: twice, unchecked: true };
  const old = failureOf(base);
  const fresh = twice.filter((n) => !old?.includes(n));
  return fresh.length ? { result: 'failed', names: fresh } : { result: 'before', names: twice };
}

// ---- what may be said in public --------------------------------------------

/**
 * Splits a run into what the comment may say and what only the maintainers may
 * read. A check of access says only that it was made, whatever it found, so the
 * comment is the same for a pass and a bypass. Anything else that turns out to
 * be about access or a secret reads as "no clear result", which is also what an
 * ordinary muddle reads as.
 * @param {{ facts: Facts, scripts: Script[], notReached: number[], results: Record<string, ReturnType<typeof outcome> & { ruling?: Ruling, play?: Play, capture?: string }>, pages: { loaded: number, failed: { path: string, names: string[], result: string }[] }, opinions: Opinion[], cleared: string[], held: string[], whole: boolean }} run
 *   cleared: the captures every reader said show nothing private; held: the ones a
 *   reader said do
 */
export function split({ facts, scripts, notReached, results, pages, opinions, cleared, held, whole }) {
  /** @type {any[]} */
  const items = [];
  /** @type {any[]} */
  const secret = [];
  for (const s of scripts) {
    const r = results[s.id] ?? { result: 'not-tested', names: [] };
    const say = r.ruling;
    const full = { id: s.id, title: s.title, user: s.user, result: r.result, ruling: say?.ruling, names: r.names, expected: say?.expected, happened: say?.happened, seen: r.play?.failure?.detail, script: s.script };
    const item = { id: s.id, source: s.source, ...(s.line ? { line: s.line } : {}), title: s.title, user: s.user, phone: s.phone };
    if (s.access) {
      secret.push(full);
      // The model names its check after reading the diff, so the name alone can
      // give a finding away. A Try this line is the pull request's own words.
      const named = s.source === 'try' ? { title: s.title } : { title: 'A check of who may do what' };
      items.push({ ...item, ...named, user: 'not said', phone: false, result: r.result === 'not-tested' ? 'not-tested' : 'private' });
      continue;
    }
    const broke = r.result === 'failed' || r.result === 'before';
    const pictures = (r.play?.stills ?? []).map((p) => `${s.id}/${p.name}`).filter((p) => cleared.includes(p));
    const capture = pictures.at(-1);
    if (say?.ruling === 'security' || (r.result !== 'worked' && aboutAccess(say?.expected, say?.happened, r.play?.failure?.text, r.play?.failure?.detail, ...r.names)) || (r.play && !capture)) {
      secret.push(full);
      items.push({ ...item, result: 'unclear' });
      continue;
    }
    const title = say?.happened || r.names[0] || '';
    items.push({
      ...item, result: r.result, ...(capture ? { capture } : {}),
      ...(broke ? { names: r.names, unchecked: r.unchecked === true, expected: say?.expected, happened: title, steps: stepsOf(r.play), seen: oneLine(r.play?.failure?.text ?? r.names.join('; ')).replace(/^walkthrough \S+ /, ''), issues: maybe(title, facts.issues) } : {}),
    });
  }
  const failed = [];
  for (const p of pages.failed) {
    if (aboutAccess(p.path, ...p.names)) secret.push({ title: `opening ${p.path}`, result: p.result, names: p.names });
    else if (p.result === 'failed' || p.result === 'before') failed.push({ ...p, issues: maybe(`${p.path} ${p.names[0]}`, facts.issues) });
  }
  const rank = { high: 0, medium: 1, low: 2 };
  /** @type {Opinion[]} */
  const said = [];
  for (const o of [...opinions].sort((a, b) => rank[a.severity] - rank[b.severity])) {
    const access = scripts.some((s) => s.access && o.capture.startsWith(`${s.id}/`));
    if (access || aboutAccess(o.problem, o.better)) secret.push({ title: `opinion on ${o.screen}`, result: 'opinion', severity: o.severity, happened: o.problem });
    // A picture of a step that stopped is about the failure, not the design;
    // and two readers of one picture mostly say the same, so the first speaks.
    else if (!/-failed\.png$/.test(o.capture) && cleared.includes(o.capture) && said.length < MAX_OPINIONS && !said.some((x) => x.capture === o.capture && x.lens !== o.lens)) said.push(o);
  }
  for (const c of held) secret.push({ title: `the capture ${c}`, result: 'held', happened: 'A reader said this capture shows a secret, or someone seeing what they should not.' });
  const captures = [...new Set([...items.flatMap((i) => (i.capture ? [i.capture] : [])), ...said.map((o) => o.capture)])];
  return {
    open: { state: whole ? 'tested' : 'partly', head: facts.head, items, notReached: notReached.map((n) => ({ n, line: facts.tries[n - 1] })), pages: { loaded: pages.loaded, failed }, opinions: said, captures },
    // Only a failure is worth waking someone for; the rest is there to read.
    secret: { number: facts.number, head: facts.head, alarm: secret.some((s) => ['failed', 'before', 'held'].includes(s.result) || (s.ruling === 'security' && s.result !== 'retry') || s.severity === 'high'), found: secret },
  };
}

/** @param {Play} [play] */
const stepsOf = (play) => (play?.stills ?? []).map((s) => oneLine(s.caption)).filter(Boolean);

/** Open issues that may already be this. @param {string} title @param {Issue[]} issues */
const maybe = (title, issues) => possibleDuplicates(title, issues.map((i) => ({ ...i, body: '' }))).map((i) => i.number);

// ---- the sealed report -----------------------------------------------------

// Artifacts of a public repo are public, so what only the maintainers may read
// is encrypted to a key whose other half only the last job holds. It is one size
// whatever is in it, and there is one for every run.
const SEALED_BYTES = 96 * 1024;

/** A report too long for the one size keeps what the last job acts on, and as
 * much of the rest as fits. @param {any} report @param {string} publicKey PEM @returns {Buffer} */
export function seal(report, publicKey) {
  const all = JSON.stringify(report);
  const text = Buffer.from(Buffer.byteLength(all) > SEALED_BYTES ? JSON.stringify({ number: report.number, head: report.head, alarm: report.alarm, found: [], cut: all.slice(0, SEALED_BYTES / 6) }) : all);
  const plain = Buffer.alloc(SEALED_BYTES + 4);
  plain.writeUInt32BE(text.length);
  text.copy(plain, 4);
  const key = randomBytes(32);
  const iv = randomBytes(12);
  const c = createCipheriv('aes-256-gcm', key, iv);
  const body = Buffer.concat([c.update(plain), c.final()]);
  const wrapped = publicEncrypt({ key: publicKey, padding: constants.RSA_PKCS1_OAEP_PADDING, oaepHash: 'sha256' }, key);
  const size = Buffer.alloc(2);
  size.writeUInt16BE(wrapped.length);
  return Buffer.concat([size, wrapped, iv, c.getAuthTag(), body]);
}

/** @param {Buffer} sealed @param {string} privateKey PEM @returns {any} */
export function unseal(sealed, privateKey) {
  const at = 2 + sealed.readUInt16BE(0);
  const key = privateDecrypt({ key: privateKey, padding: constants.RSA_PKCS1_OAEP_PADDING, oaepHash: 'sha256' }, sealed.subarray(2, at));
  const d = createDecipheriv('aes-256-gcm', key, sealed.subarray(at, at + 12));
  d.setAuthTag(sealed.subarray(at + 12, at + 28));
  const plain = Buffer.concat([d.update(sealed.subarray(at + 28)), d.final()]);
  return JSON.parse(plain.subarray(4, 4 + plain.readUInt32BE(0)).toString());
}

/** The draft advisory a sealed report asks for, or null when nothing in it is a
 * failure. @param {any} secret @param {string} runUrl */
export function advisory(secret, runUrl) {
  if (!secret?.alarm) return null;
  const n = Number(secret.number);
  const text = (secret.found ?? [])
    .filter((/** @type {any} */ f) => f.result !== 'worked')
    .map((/** @type {any} */ f) => [`### ${plain(f.title)}`, `Result: ${plain(f.result)}. Signed in as: ${plain(f.user ?? 'the owner')}.`, f.expected && `Expected: ${plain(f.expected)}`, f.happened && `Happened: ${plain(f.happened)}`, f.names?.length && `Seen: ${plain(f.names.join('; '))}`, f.script && fenced(f.script)].filter(Boolean).join('\n\n'))
    .concat(secret.cut ? [`The report was too long to seal whole. It starts:\n\n${fenced(secret.cut)}`] : [])
    .join('\n\n');
  return {
    // Named by its commit, so a finding on a later push gets one of its own.
    summary: `agent-test: a possible security problem in pull request ${n} at ${String(secret.head).slice(0, 12)}`,
    description: `Found by agent-test on pull request ${n} at ${String(secret.head).slice(0, 40)} ([run](${runUrl})). An agent wrote this from what the pull request's own build showed, so check it before you act on it. Nothing about it was said in public.\n\n${text}`.slice(0, 60_000),
    severity: 'high',
    vulnerabilities: [{ package: { ecosystem: 'other', name: 'omniglass' } }],
  };
}

// ---- the comment -----------------------------------------------------------

/** @param {unknown} s */
export const oneLine = (s) =>
  String(s ?? '')
    .replace(/\u001b\[[0-9;]*m/g, '')
    .replace(/[\p{C}\u2028\u2029]+/gu, ' ')
    .replace(/\s+/g, ' ')
    .trim();

/** Untrusted text as plain words in a comment: one line, no markup, no link, no
 * mention (so it never starts agent-fix), nothing shaped like a secret.
 * @param {unknown} s @param {number} [max] */
export function plain(s, max = 400) {
  let t = oneLine(s)
    .replace(/(gh[pousr]_|github_pat_|sk-ant-|ogp_|xox[a-z]-|AKIA)[\w-]{6,}/g, '[hidden]')
    .replace(/eyJ[\w-]+\.[\w-]+\.[\w-]+/g, '[hidden]')
    .replace(/[\w+=]{40,}/g, '[hidden]');
  if (t.length > max) t = `${t.slice(0, max - 1)}…`;
  return t
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/[\\`*_{}[\]()#|~!]/g, '\\$&')
    .replace(/@/g, '@\u200b')
    .replace(/:\/\//g, ':\u200b//')
    .replace(/www\./gi, 'www\u200b.');
}

/** @param {string} text */
function fenced(text) {
  const ticks = '`'.repeat(Math.max(3, ...[...String(text).matchAll(/`+/g)].map((m) => m[0].length + 1)));
  return `${ticks}yaml\n${String(text)}\n${ticks}`;
}

export const WHY = Object.freeze({
  build: 'the build of this commit failed',
  old: 'this branch is older than the sandbox the test runs in. Merge main into it, then add the label again',
  lab: 'the app did not start in the sandbox',
  time: 'the run ran out of its 45 minutes',
  agent: 'the agent gave no usable answer',
  setup: 'the private report for security findings is not set up, and nothing is tried without it. The agents in CI guide says how',
  unknown: 'the run stopped before it finished',
});

const FROM = { try: 'Try this, line', ready: 'a ready-made mission', agent: 'the agent, from the diff', edge: 'past the happy path' };
const RESULT = {
  worked: '✅ worked',
  retry: '✅ worked on a second try',
  failed: '❌ broke',
  before: '➖ broken before this PR',
  unclear: '❔ no clear result',
  private: '🔒 checked',
  'not-tested': '⏳ not tested',
};

/**
 * The one comment.
 * @param {{ state: 'nothing' | 'not-tested' | 'tested' | 'partly', why?: keyof typeof WHY, head: string, tries?: string[], open?: ReturnType<typeof split>['open'] }} said
 * @param {{ repo: string, runUrl: string, evidence?: string }} at evidence: the commit that holds the captures
 */
export function comment(said, { repo, runUrl, evidence }) {
  const head = String(said.head).replace(/[^0-9a-f]/g, '');
  const sha = `\`${head.slice(0, 7)}\``;
  const run = `[run](${runUrl})`;
  const out = [MARKER];
  if (said.state === 'nothing') return [...out, `### agent-test: nothing to try in ${sha}`, '', `This PR changes only docs, tests or build files, so no app was started (${run}).`, ''].join('\n');
  const o = said.open;
  if (said.state === 'not-tested' || !o) {
    const why = WHY[said.why ?? 'unknown'] ?? WHY.unknown;
    out.push(`### agent-test: ${sha} was not tested`, '', `Nothing here is a pass: ${why} (${run}).`);
    if (said.tries?.length) out.push('', '**Not reached from Try this**', '', ...said.tries.map((t) => `- ${plain(t)}`));
    return [...out, ''].join('\n');
  }
  const broke = o.items.filter((i) => i.result === 'failed');
  const pages = o.pages.failed.filter((p) => p.result === 'failed');
  const n = broke.length + pages.length;
  const muddled = o.items.filter((i) => i.result === 'unclear' || i.result === 'not-tested').length;
  const img = (/** @type {string} */ capture, /** @type {string} */ alt) => (evidence ? `<img src="https://raw.githubusercontent.com/${repo}/${evidence}/${EVIDENCE_DIR}/${head.slice(0, 12)}/${captureName(capture)}" alt="${plain(alt, 120).replace(/"/g, '&quot;')}" width="640">` : '(the capture could not be stored)');
  const found = n === 0 ? 'nothing it tried is shown as broken' : n === 1 ? '1 thing broke' : `${n} things broke`;
  out.push(`### agent-test: ${found} in ${sha}`, '');
  if (said.state === 'partly') out.push('**The run stopped early.** What reads "not tested" was not tried.', '');
  out.push(`An agent used a copy of the app built from this commit (${run}). This blocks nothing. To have a finding fixed, a maintainer asks the agent for it in a comment.`, '');
  out.push('| | What was tried | Signed in as | From |', '| --- | --- | --- | --- |');
  for (const i of o.items) out.push(`| ${RESULT[/** @type {keyof typeof RESULT} */ (i.result)]} | ${plain(i.title, 160)}${i.phone ? ' (phone width)' : ''} | ${plain(i.user)} | ${FROM[/** @type {keyof typeof FROM} */ (i.source)]}${i.line ? ` ${i.line}` : ''} |`);
  out.push('');
  if (o.notReached.length) out.push('**Not reached from Try this**', '', ...o.notReached.map((t) => `- line ${t.n}: ${plain(t.line)}`), '');
  if (n) {
    out.push('#### What broke', '');
    for (const i of broke) {
      out.push(`**${plain(i.happened || i.title)}**`, '');
      if (i.steps.length) out.push(...i.steps.map((/** @type {string} */ s, /** @type {number} */ k) => `${k + 1}. ${plain(s)}${k === i.steps.length - 1 ? ' **(it stopped here)**' : ''}`), '');
      out.push(`- Expected: ${plain(i.expected || 'no error')}`, `- Happened: ${plain(i.happened)}`, `- Seen both times: ${plain(i.seen)}`);
      if (i.unchecked) out.push('- Not compared with the commit this PR branched from, so it may be older than this PR.');
      if (i.issues.length) out.push(`- May already be ${i.issues.map((/** @type {number} */ x) => `#${Number(x)}`).join(', ')}.`);
      out.push('', i.capture ? img(i.capture, i.title) : '', '');
    }
    for (const p of pages) out.push(`**Opening ${plain(p.path)} meets an error it did not before**`, '', ...p.names.map((x) => `- ${plain(x)}`), ...(p.issues.length ? [`- May already be ${p.issues.map((x) => `#${Number(x)}`).join(', ')}.`] : []), '');
  }
  out.push('#### How it looks and feels', '', 'Opinions, not failures.', '');
  if (!o.opinions.length) out.push('Looks good: nothing to raise. The captures below show it.', '');
  for (const p of o.opinions) out.push(`- **${plain(p.screen, 80)}:** ${plain(p.problem)} Better: ${plain(p.better)}`, '', `  ${img(p.capture, p.screen)}`, '');
  const shown = o.items.filter((i) => i.capture && i.result !== 'failed');
  if (shown.length) out.push('<details><summary>Captures of the rest</summary>', '', ...shown.flatMap((i) => [`${RESULT[/** @type {keyof typeof RESULT} */ (i.result)]} ${plain(i.title, 160)}`, '', img(i.capture, i.title), '']), '</details>', '');
  const old = [...o.items.filter((i) => i.result === 'before').map((i) => ({ what: i.happened || i.title, issues: i.issues })), ...o.pages.failed.filter((p) => p.result === 'before').map((p) => ({ what: `Opening ${p.path}: ${p.names[0]}`, issues: p.issues }))];
  if (old.length) out.push('<details><summary>Broken before this PR, so not its doing</summary>', '', ...old.map((x) => `- ${plain(x.what)}${x.issues.length ? ` (may be ${x.issues.map((/** @type {number} */ k) => `#${Number(k)}`).join(', ')})` : ''}`), '', '</details>', '');
  out.push(
    '<details><summary>How to read this</summary>', '',
    `- It opened ${o.pages.loaded} pages and looked for errors on each.`,
    '- "Broke" means it failed the same way twice, on two fresh copies, and not on the commit this PR branched from.',
    `- "No clear result" is not a pass${muddled ? '' : ' (there is none here)'}. The agent could not carry the step out, saw two different things, or has a picture it will not show.`,
    '- "Checked" is a check of who may do what. Its result never goes here, whether it passed or failed. Every run seals a private report, and maintainers get a draft security advisory when something in it needs one.',
    '- The app\'s own words, and the agent\'s, are quoted as they came. Check a finding before you act on it.',
    '', '</details>', '',
  );
  return out.join('\n').slice(0, 60_000);
}

export const EVIDENCE_DIR = 'agent-test';
/** A capture's name on the evidence ref: m1/step-02.png is m1-step-02.png.
 * @param {string} capture */
export const captureName = (capture) => capture.replace(/[^\w.-]+/g, '-');

/** Whether a file the try job handed over is a picture we would store, and
 * nothing else. @param {string} name @param {Buffer} bytes */
export const isCapture = (name, bytes) => /^[\w-]+\.png$/.test(name) && bytes.length < 4_000_000 && bytes.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]));

// ---- keeping keys out ------------------------------------------------------

/** The settings a process next to the pull request's code gets: enough to find
 * its tools, and none of the rest. @param {Record<string, string | undefined>} env */
export function bareEnv(env) {
  /** @type {Record<string, string>} */
  const out = {};
  for (const k of ['PATH', 'HOME', 'TMPDIR', 'LANG', 'DOCKER_HOST', 'XDG_RUNTIME_DIR', 'PLAYWRIGHT_BROWSERS_PATH']) if (env[k]) out[k] = String(env[k]);
  return out;
}

/** The names of settings that look like a key. A step that starts the sandbox or
 * opens its console refuses to run with one. @param {Record<string, string | undefined>} env */
export const keysIn = (env) => Object.keys(env).filter((k) => env[k] && /TOKEN|SECRET|API_KEY|PRIVATE_KEY|PASSWORD|CREDENTIAL/i.test(k)).sort();

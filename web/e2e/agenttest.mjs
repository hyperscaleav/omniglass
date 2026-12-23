// The command line of agent-test (#3944, ADR-3944): the steps of
// .github/workflows/agent-test.yml, each its own process so each gets only what
// it needs. The decisions are agenttestlib.mjs's.
//
//   agenttest.mjs facts                 the plan job: reduce what it fetched to facts.json
//   agenttest.mjs look | play | base    the try job, beside the pull request's code: load the
//                                       pages, play the scripts that are due, play the
//                                       failures on the older commit. No key may be set.
//   agenttest.mjs ask plan | review | opinions
//                                       the try job, beside the model's token: one call
//                                       with no tools, or two for the opinions
//   agenttest.mjs finish                split the run into the public part and the sealed one
//   agenttest.mjs comment               the post job: comment.md, and the captures to store
//   agenttest.mjs advisory              the private job: the draft advisory, or nothing
//   agenttest.mjs keys                  the private job: check the two sealing keys are a pair
//   agenttest.mjs unseal FILE KEY       a maintainer: read a run's sealed report
//
// Every step reads and writes the folder OG_AGENT_TEST_DIR. What a step prints
// is public, so it prints counts of what was done, never what was found.
import { spawn, spawnSync } from 'node:child_process';
import { appendFileSync, copyFileSync, existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  MAX_ROUTES, MAX_SETUP_MS, MAX_STEPS, advisory, aboutAccess, accessLast, apiShapes, bareEnv, captureName, changedRoutes, chooseScripts, comment, errorNames, failureOf, isCapture, keysIn, outcome, reachesTheApp, readRoutes, readyMission, resultOf, seal, split, timeLeft, tryThis, unseal,
} from './agenttestlib.mjs';

const ROOT = join(import.meta.dirname, '..', '..');
const DIR = process.env.OG_AGENT_TEST_DIR ?? '';
const at = (...p) => join(DIR, ...p);
const load = (name, none) => (existsSync(at(name)) ? JSON.parse(readFileSync(at(name), 'utf8')) : none);
const save = (name, value) => writeFileSync(at(name), JSON.stringify(value));
const SCRIPT_MS = 180_000;
const SANDBOX_MS = 150_000;
// How long a model call may take, and what playing keeps back for the last ones.
const ASK_MS = 5 * 60_000;
// Whether there is time to start something that takes needMs, and still ask for
// the opinions, without which no capture may be shown.
const mayPlay = (f, needMs) => timeLeft(f.started, Date.now(), needMs + ASK_MS);

// ---- the plan job ----------------------------------------------------------

// In: pr.json, files.txt, imports.txt, routes.ts, issue.json, issues.json, each
// as the plan job fetched it.
function facts() {
  const pr = load('pr.json');
  const text = (n) => (existsSync(at(n)) ? readFileSync(at(n), 'utf8') : '');
  const files = text('files.txt').split('\n').filter(Boolean);
  const routes = readRoutes(text('routes.ts'));
  save('facts.json', {
    number: pr.number, head: pr.head, base: pr.base, started: pr.started, title: pr.title, tries: tryThis(pr.body), files,
    changed: changedRoutes(files, text('imports.txt'), routes).slice(0, MAX_ROUTES),
    routes: routes.map(({ path, smoke }) => ({ path, smoke })), issue: load('issue.json', null), issues: load('issues.json', []),
  });
  // One word for the workflow: whether there is anything to try.
  console.log(files.some(reachesTheApp) ? 'try' : 'nothing');
}

// ---- beside the pull request's code ----------------------------------------

function refuseKeys() {
  const keys = keysIn(process.env);
  if (keys.length) throw new Error(`refusing to run beside the pull request's code with ${keys.join(', ')} set`);
}

// The image a sandbox takes the binary from, made here around the one file the
// build job handed over. The file is data until it is inside.
function imageOf(which) {
  const file = at('in', which, 'omniglass');
  if (!existsSync(file)) return null;
  const st = lstatSync(file);
  if (!st.isFile() || st.size > 400 << 20) throw new Error(`the ${which} build is not a plain file of a sane size`);
  const dir = mkdtempSync(join(tmpdir(), 'agent-test-image-'));
  copyFileSync(file, join(dir, 'omniglass'));
  writeFileSync(join(dir, 'Dockerfile'), 'FROM scratch\nCOPY --chmod=0755 omniglass /omniglass\n');
  const tag = `omniglass-agent-test:${which}-${process.pid}`;
  const r = spawnSync('docker', ['build', '-q', '--network', 'none', '-t', tag, dir], { env: { ...bareEnv(process.env), DOCKER_BUILDKIT: '1' }, encoding: 'utf8' });
  if (r.status !== 0) throw new Error('could not wrap the build in an image');
  return tag;
}

// Runs fn against a fresh sandbox of the head or the base, and always stops it.
// Null when it did not start.
async function withSandbox(which, fn) {
  const image = imageOf(which);
  if (!image) return null;
  const ready = join(mkdtempSync(join(tmpdir(), 'agent-test-')), 'ready.env');
  const bin = process.env.OG_AGENT_TEST_OMNIGLASS ?? join(ROOT, 'bin', 'omniglass');
  const child = spawn(bin, ['lab', 'sandbox', '--image', image, '--port', '0', '--ready-file', ready, '--ready-timeout', `${SANDBOX_MS / 1000}s`, '--while-pid', String(process.pid)], { env: bareEnv(process.env), stdio: 'ignore' });
  const ended = new Promise((r) => child.on('close', r).on('error', r));
  let gone = false;
  ended.then(() => (gone = true));
  try {
    while (!gone && !existsSync(ready)) await new Promise((r) => setTimeout(r, 500));
    if (gone) return null;
    const box = {};
    for (const l of readFileSync(ready, 'utf8').split('\n')) {
      const m = /^(LAB_\w+)='([^']*)'$/.exec(l);
      if (m) box[m[1]] = m[2];
    }
    // The page is the pull request's too, so the browser keeps its own sandbox.
    return await fn({ ...box, OG_CHROMIUM_SANDBOX: '1' });
  } finally {
    child.kill('SIGINT');
    const hard = setTimeout(() => child.kill('SIGKILL'), 30_000);
    await ended;
    clearTimeout(hard);
    spawnSync('docker', ['rmi', image], { env: bareEnv(process.env), stdio: 'ignore' });
  }
}

// A token for a person of the sandbox's own, made inside it.
function tokenFor(box, user) {
  if (user === box.LAB_USER) return box.LAB_TOKEN;
  const r = spawnSync('docker', ['exec', '--user', box.LAB_SANDBOX_USER, '--env', `OMNIGLASS_DSN=${box.LAB_DSN}`, box.LAB_SANDBOX, 'omniglass', 'token', user, '--description', 'agent-test'], { env: bareEnv(process.env), encoding: 'utf8', timeout: 30_000 });
  return /ogp_[\w-]+/.exec(r.stdout ?? '')?.[0] ?? '';
}

// One play of one script, as its person, by the walkthrough player.
async function playOne(box, s, dir) {
  mkdirSync(dir, { recursive: true });
  const token = tokenFor(box, s.user);
  if (!token) return { ok: false, unplayed: `no token could be made for ${s.user}`, dir };
  const file = join(dir, `${s.id}.yaml`);
  writeFileSync(file, s.script);
  const env = {
    ...bareEnv(process.env), LAB_SANDBOX: box.LAB_SANDBOX, LAB_SANDBOX_USER: box.LAB_SANDBOX_USER, OG_CHROMIUM_SANDBOX: box.OG_CHROMIUM_SANDBOX,
    OG_E2E_BASE: box.LAB_HOST_URL, OG_TOKEN: box.LAB_TOKEN, OG_CLI_TOKEN: token, OG_E2E_USER: s.user, OG_E2E_PASSWORD: box.LAB_PASSWORD, ...(s.phone ? { OG_E2E_VIEWPORT: '390x844' } : {}),
  };
  const child = spawn('node', ['e2e/walkthrough.mjs', 'try', file, dir], { cwd: join(ROOT, 'web'), env, stdio: 'ignore', detached: true });
  const timer = setTimeout(() => process.kill(-child.pid, 'SIGKILL'), SCRIPT_MS);
  await new Promise((r) => child.on('close', r));
  clearTimeout(timer);
  const said = join(dir, 'try.json');
  return existsSync(said) ? { ...JSON.parse(readFileSync(said, 'utf8')), dir } : { ok: false, unplayed: 'it did not finish in time', dir };
}

// Opens pages as the owner, one after the other, and says what each met.
async function openPages(box, pages, dir, shown = new Set()) {
  const { launchBrowser, signInState, captureErrors, gotoSettled, settleLayout } = await import('./drive.mjs');
  const { browserOptions, consoleFetch } = await import('./sandbox.mjs');
  mkdirSync(dir, { recursive: true });
  const base = box.LAB_HOST_URL;
  const view = { viewport: { width: 1320, height: 860 }, colorScheme: 'dark' };
  const browser = await launchBrowser(browserOptions(base, box));
  const out = [];
  try {
    const state = await signInState(browser, { base, user: box.LAB_USER, password: box.LAB_PASSWORD }, view);
    for (const r of pages) {
      const ctx = await browser.newContext({ ...view, storageState: state });
      try {
        const page = await ctx.newPage();
        const name = r.path.includes(':id') ? await sample(consoleFetch(box), box, r.path) : '';
        const errors = captureErrors(page);
        await gotoSettled(page, `${base}/web${name ? r.path.replace(':id', name) : r.smoke}`, { timeout: 15_000 }).catch(() => {});
        // An address made from an id nothing has is right to answer 404.
        const met = errors.filter((e) => name || !r.path.includes(':id') || e.status !== 404);
        const one = { path: r.path, names: errorNames(met, true) };
        // One picture of each screen: an old address may lead to one already seen.
        const screen = new URL(page.url()).pathname;
        if (shown.has(r.path) && !out.some((o) => o.screen === screen)) {
          one.screen = screen;
          await settleLayout(page).catch(() => {});
          one.capture = `look-${captureName(r.path)}.png`.replace(/-+/g, '-');
          await page.screenshot({ path: join(dir, one.capture) });
          one.outline = await page.locator('body').ariaSnapshot({ timeout: 5_000 }).catch(() => '');
        }
        out.push(one);
      } catch {
        out.push({ path: r.path, names: ['the page did not open'] });
      } finally {
        await ctx.close();
      }
    }
  } finally {
    await browser.close();
  }
  return out;
}

// What the copy holds and what its API takes, so a script can name things that
// are there.
async function world(box) {
  const { consoleFetch } = await import('./sandbox.mjs');
  const fetch = consoleFetch(box);
  const get = (path) => fetch(`${box.LAB_HOST_URL}/api/v1/${path}`, { headers: { Authorization: `Bearer ${box.LAB_TOKEN}` }, signal: AbortSignal.timeout(15_000) }).then((r) => (r.ok ? r.json() : null)).catch(() => null);
  const out = {};
  for (const [kind, by] of [['locations', 'location_type'], ['systems', 'location'], ['components', 'product'], ['products', 'component_type'], ['standards', ''], ['drivers', ''], ['outposts', ''], ['secrets', 'secret_type']]) {
    const rows = Object.values((await get(kind)) ?? {}).find(Array.isArray) ?? [];
    out[kind] = rows.map((r) => (by && r[by] ? `${r.name} (${r[by]})` : r.name)).join(', ').slice(0, 5_000);
  }
  return { holds: out, api: apiShapes(await get('openapi.json')) };
}

// The name of one thing a page like /components/:id can show.
async function sample(fetch, box, path) {
  const kind = path.split('/')[1];
  const res = await fetch(`${box.LAB_HOST_URL}/api/v1/${kind}`, { headers: { Authorization: `Bearer ${box.LAB_TOKEN}` }, signal: AbortSignal.timeout(10_000) }).catch(() => null);
  const body = res?.ok ? await res.json().catch(() => null) : null;
  const first = Object.values(body ?? {}).find(Array.isArray)?.[0];
  return /^[\w-]+$/.test(first?.name ?? '') ? first.name : '';
}

async function look() {
  refuseKeys();
  const f = load('facts.json');
  if (!mayPlay(f, SANDBOX_MS)) return stop('time');
  const pages = f.routes.filter((r) => r.path !== '/login');
  // Next to the changed screens, the ones closest to them in the console's own
  // order, to compare with.
  const changed = new Set(f.changed.map((r) => r.path));
  const siblings = f.changed.map((c) => pages[pages.findIndex((p) => p.path === c.path) + 1]).filter((p) => p && !changed.has(p.path) && !p.path.includes('*')).slice(0, 2);
  const shown = new Set([...changed, ...siblings.map((s) => s.path)]);
  const seen = await withSandbox('head', async (box) => {
    save('world.json', await world(box));
    return openPages(box, pages, at('look'), shown);
  });
  if (!seen) return stop('lab');
  save('look.json', { first: seen, siblings: siblings.map((s) => s.path), shown: seen.filter((s) => s.outline !== undefined) });
  console.log(`agent-test: opened ${seen.length} pages`);
}

// What a script may ask for, past what the format allows.
async function scriptProblem(s) {
  const { parseWalkthrough, setupBudget } = await import('./walkthroughlib.mjs');
  try {
    const w = parseWalkthrough(s.script, s.id);
    if (w.steps.length > MAX_STEPS) return `it has ${w.steps.length} steps, and ${MAX_STEPS} is the most`;
    if (setupBudget(w.setup) + (w.ready?.timeout ?? 0) > MAX_SETUP_MS) return `its setup may take longer than ${MAX_SETUP_MS / 1000} seconds`;
    if (w.lab.length) return 'the sandbox runs no lab needs';
    return '';
  } catch (e) {
    return String(e.message);
  }
}

// Plays what is due on a fresh sandbox: a script never played, then one whose
// failure is the app's and has been seen once. The pages that met an error are
// opened again with the second.
async function play() {
  refuseKeys();
  if (existsSync(at('stop.json'))) return;
  const f = load('facts.json');
  const { scripts } = load('scripts.json', { scripts: [] });
  const plays = load('plays.json', {});
  const rulings = load('rulings.json', {});
  const pages = load('look.json', { first: [] });
  // The checks of access go last: what one leaves behind on this copy must not
  // show in a picture the comment may carry.
  const due = accessLast(scripts).filter((s) => {
    const p = plays[s.id] ?? {};
    if (!p.first) return true;
    return !p.second && p.first.unplayed === undefined && failureOf(p.first) && (!p.first.failure || ['app', 'security'].includes(rulings[s.id]?.ruling));
  });
  const wrong = pages.second ? [] : f.routes.filter((r) => pages.first.some((p) => p.path === r.path && p.names.length));
  const round = load('round.json', 0) + 1;
  save('round.json', round);
  if (due.length || wrong.length) {
    if (!mayPlay(f, SANDBOX_MS)) return stop('time');
    const ran = await withSandbox('head', async (box) => {
      if (round > 1 && wrong.length) {
        pages.second = await openPages(box, wrong, at('look-again'));
        save('look.json', pages);
      }
      for (const s of due) {
        if (!mayPlay(f, SCRIPT_MS)) return stop('time');
        const bad = await scriptProblem(s);
        const p = (plays[s.id] ??= {});
        const got = bad ? { ok: false, unplayed: bad } : await playOne(box, s, at('plays', String(round), s.id));
        if (p.first) p.second = got;
        else p.first = got;
        save('plays.json', plays);
      }
      return true;
    });
    if (ran === null) return stop('lab');
  }
  console.log(`agent-test: round ${round} is done`);
}

// Plays what failed twice on the commit the pull request branched from.
async function base() {
  refuseKeys();
  const f = load('facts.json');
  const { scripts } = load('scripts.json', { scripts: [] });
  const plays = load('plays.json', {});
  const pages = load('look.json', { first: [] });
  const due = scripts.filter((s) => plays[s.id]?.second && failureOf(plays[s.id].second));
  const wrong = f.routes.filter((r) => pages.second?.some((p) => p.path === r.path && p.names.length));
  if ((due.length || wrong.length) && mayPlay(f, SANDBOX_MS)) {
    await withSandbox('base', async (box) => {
      if (wrong.length) pages.base = await openPages(box, wrong, at('look-base'));
      save('look.json', pages);
      for (const s of due) {
        if (!mayPlay(f, SCRIPT_MS)) break;
        plays[s.id].base = await playOne(box, s, at('plays', 'base', s.id));
        save('plays.json', plays);
      }
      return true;
    }).catch(() => null);
  }
  console.log('agent-test: the older commit is done');
}

// The run cannot go on, for one of WHY's reasons. What is done still counts.
function stop(why) {
  if (!existsSync(at('stop.json'))) save('stop.json', why);
  console.log('agent-test: stopping early');
  return undefined;
}

// ---- beside the model's token ----------------------------------------------

// One call. The model gets no tools, no settings, no memory of another call; its
// answer is refused when it carries the token this step holds.
async function call(name, { system, content }, schema) {
  const dir = mkdtempSync(join(tmpdir(), 'agent-test-ask-'));
  writeFileSync(join(dir, 'system.md'), system);
  const child = spawn('claude', [
    '-p', '--model', process.env.MODEL, '--max-turns', '4', '--tools', '', '--strict-mcp-config', '--setting-sources', '', '--no-session-persistence',
    '--system-prompt-file', join(dir, 'system.md'), '--input-format', 'stream-json', '--output-format', 'stream-json', '--verbose', '--json-schema', JSON.stringify(schema),
  ], { cwd: dir, stdio: ['pipe', 'pipe', 'ignore'], timeout: ASK_MS });
  let stdout = '';
  child.stdout.setEncoding('utf8').on('data', (d) => (stdout += d));
  child.stdin.on('error', () => {}).end(`${JSON.stringify({ type: 'user', message: { role: 'user', content } })}\n`);
  await new Promise((r) => child.on('close', r).on('error', r));
  const last = resultOf(stdout);
  appendFileSync(at('cost.jsonl'), `${JSON.stringify({ name, usd: last?.total_cost_usd ?? 0 })}\n`);
  const reply = last?.structured_output;
  const token = process.env.CLAUDE_CODE_OAUTH_TOKEN;
  const text = JSON.stringify(reply ?? null);
  if (!reply) console.log(`agent-test: no answer to ${name} (${/^[\w ]{1,60}$/.exec(last?.subtype ?? '')?.[0] ?? 'nothing came back'})`);
  if (!reply || (token && [token, Buffer.from(token).toString('base64')].some((t) => text.includes(t)))) return null;
  return reply;
}

async function ask(what) {
  const { planPrompt, reviewPrompt, lensPrompt, SCHEMAS } = await import('./agenttestprompts.mjs');
  const f = load('facts.json');
  if (existsSync(at('stop.json')) && what !== 'opinions') return;
  if (what === 'plan') {
    const { load: yaml } = await import('js-yaml');
    const ready = readyMission(yaml(readFileSync(join(ROOT, 'web/e2e/explorer/missions.yaml'), 'utf8')).missions, f.files);
    const reply = await call('plan', planPrompt(f, load('look.json'), load('world.json', {}), ready, readFileSync(at('diff.patch'), 'utf8')), SCHEMAS.plan);
    const chosen = chooseScripts(reply, { tries: f.tries, ready });
    if (!chosen.scripts.length) return stop('agent');
    save('scripts.json', chosen);
  } else if (what === 'review') {
    const chosen = load('scripts.json', { scripts: [] });
    const plays = load('plays.json', {});
    const rulings = load('rulings.json', {});
    const fixed = load('fixed.json', []);
    const failed = chosen.scripts
      .filter((s) => plays[s.id]?.first && !plays[s.id].second && !plays[s.id].first.ok && !rulings[s.id])
      .map((s) => {
        const p = plays[s.id].first;
        return { ...s, play: p, picture: p.failure && p.stills?.length ? join(p.dir, p.stills.at(-1).name) : undefined };
      });
    // One correction each: a script that is wrong twice has no clear result.
    if (failed.length) {
      const reply = await call('review', reviewPrompt(failed, load('world.json', {}), fixed.length === 0), SCHEMAS.review);
      for (const x of Array.isArray(reply?.rulings) ? reply.rulings : []) {
        const s = chosen.scripts.find((k) => k.id === x.id && failed.some((q) => q.id === k.id));
        if (!s) continue;
        rulings[s.id] = { ruling: x.ruling, expected: String(x.expected ?? ''), happened: String(x.happened ?? '') };
        if (x.ruling === 'script' && typeof x.fix === 'string' && x.fix.trim() && !fixed.includes(s.id)) {
          s.script = x.fix;
          s.access ||= aboutAccess(x.fix);
          fixed.push(s.id);
          delete plays[s.id];
          delete rulings[s.id];
        }
      }
      if (!fixed.length) fixed.push('');
      save('scripts.json', chosen);
      save('plays.json', plays);
      save('rulings.json', rulings);
      save('fixed.json', fixed);
    }
  } else if (what === 'opinions') {
    const { scripts } = load('scripts.json', { scripts: [] });
    const plays = load('plays.json', {});
    const pages = load('look.json', { shown: [], siblings: [] });
    const captures = [
      ...scripts.filter((s) => !s.access).flatMap((s) => {
        const p = plays[s.id]?.first;
        const still = p?.stills?.at(-1);
        return still ? [{ id: `${s.id}/${still.name}`, about: `the last step of "${s.title}", as ${s.user}${s.phone ? ', phone width' : ''}: ${still.caption}`, file: join(p.dir, still.name) }] : [];
      }),
      ...pages.shown.map((p) => ({ id: p.capture, about: `${pages.siblings.includes(p.path) ? 'sibling: ' : ''}${p.path} as it opens`, file: at('look', p.capture) })),
    ].filter((c) => existsSync(c.file));
    const said = captures.length ? await Promise.all(['design', 'ux'].map(async (lens) => ({ lens, reply: await call(lens, lensPrompt(lens, f, captures, readFileSync(at('diff.patch'), 'utf8')), SCHEMAS.lens) }))) : [];
    // A capture is public only when both readers opened it and neither held it back.
    const all = said.length > 0 && said.every((s) => s.reply);
    save('opinions.json', {
      cleared: all ? captures.map((c) => c.id).filter((id) => !said.some((s) => s.reply.private?.includes(id))) : [],
      held: captures.map((c) => c.id).filter((id) => said.some((s) => s.reply?.private?.includes(id))),
      opinions: said.flatMap((s) => (s.reply?.opinions ?? []).map((o) => ({ ...o, lens: s.lens }))).filter((o) => captures.some((c) => c.id === o.capture)),
    });
  }
  console.log(`agent-test: the agent answered (${what})`);
}

// ---- the end of the try job -----------------------------------------------

function finish() {
  const f = load('facts.json');
  const out = at('out');
  mkdirSync(out, { recursive: true });
  const { scripts, notReached } = load('scripts.json', { scripts: [], notReached: [] });
  const plays = load('plays.json', {});
  const rulings = load('rulings.json', {});
  const pages = load('look.json', { first: [] });
  const said = load('opinions.json', { cleared: [], held: [], opinions: [] });
  const why = load('stop.json', null);
  const compared = existsSync(at('in', 'base', 'omniglass'));
  let secret = { number: f?.number ?? 0, head: f?.head ?? '', alarm: false, found: [] };
  let open = { state: 'not-tested', why: why ?? 'unknown', head: f?.head ?? '', tries: f?.tries ?? [] };
  if (scripts.some((s) => plays[s.id]?.first)) {
    const results = Object.fromEntries(scripts.map((s) => {
      const p = plays[s.id] ?? {};
      return [s.id, { ...outcome({ ...p, ruling: rulings[s.id]?.ruling, compared }), ruling: rulings[s.id], play: p.first }];
    }));
    const failed = pages.first.filter((p) => p.names.length).flatMap((p) => {
      const again = pages.second?.find((x) => x.path === p.path)?.names ?? [];
      const old = pages.base?.find((x) => x.path === p.path)?.names;
      const twice = p.names.filter((n) => again.includes(n));
      // Without the older commit's word, an error on a page stays unsaid: it is
      // far more often old than new.
      if (!twice.length || !old) return [];
      const fresh = twice.filter((n) => !old.includes(n));
      return [{ path: p.path, names: fresh.length ? fresh : twice, result: fresh.length ? 'failed' : 'before' }];
    });
    const run = split({ facts: f, scripts, notReached, results, pages: { loaded: pages.first.length, failed }, opinions: said.opinions, cleared: said.cleared, held: said.held, whole: why === null });
    secret = run.secret;
    open = { state: run.open.state, head: f.head, open: run.open };
    for (const c of run.open.captures) {
      const [id, name] = c.split('/');
      copyFileSync(name ? join(plays[id].first.dir, name) : at('look', id), join(out, captureName(c)));
    }
  }
  writeFileSync(join(out, 'sealed.bin'), seal(secret, process.env.SEAL_PUBLIC_KEY));
  writeFileSync(join(out, 'open.json'), JSON.stringify(open));
  const calls = existsSync(at('cost.jsonl')) ? readFileSync(at('cost.jsonl'), 'utf8').trim().split('\n').map((l) => JSON.parse(l)) : [];
  const line = `agent-test: ${Math.round((Date.now() - (f?.started ?? Date.now())) / 60_000)} minutes, $${calls.reduce((t, c) => t + c.usd, 0).toFixed(2)}`;
  console.log(line);
  if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${line}\n`);
}

// ---- the jobs that post ----------------------------------------------------

// In: out/ from the try job when there is one. Out: comment.md, and store/ with
// the captures the comment shows. EVIDENCE is the commit that holds them.
function writeComment() {
  const { REPO: repo, RUN_URL: runUrl, EVIDENCE: evidence, HEAD_SHA: head, STATE: state } = process.env;
  const f = load('facts.json', { tries: [] });
  let said = { state: state === 'nothing' ? 'nothing' : 'not-tested', why: state, head, tries: f.tries };
  if (state === 'ran' && existsSync(at('out', 'open.json'))) {
    said = JSON.parse(readFileSync(at('out', 'open.json'), 'utf8'));
    const dir = at('store', 'agent-test', head.slice(0, 12));
    for (const name of (said.open?.captures ?? []).map(captureName)) {
      const from = at('out', name);
      if (!existsSync(from) || !lstatSync(from).isFile() || !isCapture(name, readFileSync(from))) continue;
      mkdirSync(dir, { recursive: true });
      copyFileSync(from, join(dir, name));
    }
  }
  writeFileSync(at('comment.md'), comment({ ...said, head }, { repo, runUrl, evidence: evidence || undefined }));
}

const [what, ...rest] = process.argv.slice(2);
const STEPS = {
  facts, look, play, base, finish, comment: writeComment, ask: () => ask(rest[0]),
  advisory: () => {
    const a = advisory(unseal(readFileSync(at('out', 'sealed.bin')), process.env.SEAL_PRIVATE_KEY), process.env.RUN_URL);
    if (a) save('advisory.json', a);
  },
  // Whether the two halves of the sealing key are a pair.
  keys: () => {
    if (unseal(seal('fits', process.env.SEAL_PUBLIC_KEY), process.env.SEAL_PRIVATE_KEY) !== 'fits') throw new Error('the sealing keys are not a pair');
  },
  unseal: () => console.log(JSON.stringify(unseal(readFileSync(rest[0]), readFileSync(rest[1], 'utf8')), null, 2)),
};
if (!Object.hasOwn(STEPS, what ?? '') || (what !== 'unseal' && !DIR)) {
  console.error('usage: OG_AGENT_TEST_DIR=<dir> node web/e2e/agenttest.mjs facts | look | play | base | ask plan|review|opinions | finish | comment | advisory | keys, or unseal <file> <private-key.pem>');
  process.exit(2);
}
try {
  await STEPS[what]();
  process.exit(0);
} catch (e) {
  // A step's error may quote the pull request's app, so only its kind is said.
  if (process.env.GITHUB_ACTIONS && what !== 'facts') console.error(`agent-test: the step ${what} stopped (${e?.name ?? 'Error'})`);
  else console.error(e);
  process.exit(1);
}

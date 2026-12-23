// The walkthrough recorder (#924). Run inside the Playwright container on the
// lab's network (web/e2e/walkthroughs.sh, via lab_pw):
//
//   node e2e/walkthrough.mjs record <file.yaml> <out-dir>
//       make the script's setup through the API (off camera), sign in, wait
//       for its ready condition (off camera too), play the
//       script against the real console with Playwright's
//       video capture on, and write <out-dir>/<id>.webm, a still per step
//       (step-NN.png), poster.png and walkthrough.json. A step whose expected
//       result never appears fails the run naming the step, keeping the stills
//       taken so far (and the failing frame as step-NN-failed.png).
//   node e2e/walkthrough.mjs try <file.yaml> <out-dir>
//       play the script for evidence, not for a viewer (#3944): no video, no
//       captions or cursor drawn on the page, and no reading time. Writes a clean
//       still per step and try.json: whether it reached its end, the step that
//       failed and why, the page it was on, and the errors the page met. Exits 0
//       when it reached its end, 1 when a step failed, 2 when it never played.
//       OG_E2E_VIEWPORT (WIDTHxHEIGHT) sizes the page, for a phone.
//   node e2e/walkthrough.mjs preview-start <id> <painted-file> <lumas-file>
//       choose where the animated preview opens (#1271): the first frame at or
//       after the title card's paint time (<painted-file>, seconds, written by
//       record) within the card's hold whose brightest luma reaches
//       PREVIEW_MIN_YMAX, from ffmpeg's per-frame signalstats listing
//       (<lumas-file>). Prints the start in seconds; a card that never painted
//       fails naming the window scanned and the brightest luma found.
//   node e2e/walkthrough.mjs budget <out-dir>/<id>.mp4 <seconds> <opening-ymax>
//       the budget gate on the converted mp4 and the animated preview encoded
//       beside it (preview.webp): within MAX_SECONDS, MAX_BYTES and
//       MAX_PREVIEW_BYTES (walkthroughlib.mjs), else fail naming which; a
//       duration ffprobe never measured, a missing preview, or one whose
//       opening frame (its brightest luma, <opening-ymax>) is not the painted
//       title card, fails too. A
//       pass adds a budget mark ({ seconds, bytes, previewBytes }) and the
//       preview's name to walkthrough.json, so a manifest without the mark
//       never passed. OG_WALKTHROUGH_MAX_SECONDS / OG_WALKTHROUGH_MAX_BYTES /
//       OG_WALKTHROUGH_MAX_PREVIEW_BYTES may lower the limits (never raise
//       them), for the recorder's own test only.
//
// What the viewer sees is drawn into the page by an init script, in a shadow
// root above everything (pointer-events none, so it never takes a click): a
// cursor that glides to each target before acting and ripples where it clicks
// (a hover rests there, the real pointer with it, and does not ripple),
// a highlight ring on the target, and a caption bar at the bottom carrying the
// step's caption. A title card (title and description) opens the video. The
// pace is a person's: a beat to read the caption, the glide, the action, a beat
// to see its result; typing is keyed at a readable speed.
//
// Env: OG_E2E_BASE, OG_E2E_USER, OG_E2E_PASSWORD, and OG_TOKEN for a script's
// setup (set by lab_pw). With LAB_SANDBOX, the console is a sandbox's
// (sandbox.mjs): record it with web/e2e/sandbox-record.sh.
import { chromium } from '@playwright/test';
import { copyFile, mkdir, readFile, readdir, rename, stat, unlink, writeFile } from 'node:fs/promises';
import { basename, dirname, join } from 'node:path';
import { CLI_TIMEOUT, browserOptions, consoleFetch, runCli } from './sandbox.mjs';
import { PREVIEW } from './walkthroughcore.mjs';
import { captureErrors, settle, signInState } from './drive.mjs';
import {
  budgetLimits,
  budgetProblems,
  TITLE_HOLD_MS,
  describeTarget,
  idProblem,
  locate,
  movePage,
  parseWalkthrough,
  readMs,
  titleMs,
  paintSeconds,
  parseLumas,
  previewOpeningProblem,
  previewScanProblem,
  previewStartFromLumas,
  runSetup,
  readyFailure,
  stepFailure,
  stillName,
} from './walkthroughlib.mjs';

const VIEWPORT = { width: 1320, height: 860 };
// The pace, in milliseconds.
const PACE = {
  title: TITLE_HOLD_MS, // the title card
  read: 700, // the caption shows before the cursor moves
  glide: 650, // the cursor's travel to a target
  settle: 250, // on the target, before acting
  after: 1000, // after an action, to see its result
  key: 110, // per typed character
  aside: 300, // the cursor stepping off a field it typed into
  load: 600, // after a navigation, for the page to settle
};
// The pace of a script played for evidence: a beat for a menu or a drawer to
// finish opening before the next key lands.
const QUICK = { read: 0, glide: 0, settle: 50, after: 300, key: 10, aside: 0, load: 300 };
const ACT_TIMEOUT = 10_000;
// A cli step (#3360): how fast its command is typed
// (per character, capped so a long command does not eat the budget).
const CLI_TYPE_MS = 35;
const CLI_TYPE_MAX_MS = 2_500;
// The scrim that dims the console while a cli step's panel is up (#3389): how
// dark it is (0 to 1) and how long it takes to fade in or out.
const DIM_ALPHA = 0.9;
const DIM_MS = 250;

async function budget(mp4, seconds, openingYmax) {
  const id = basename(mp4, '.mp4');
  const { size: bytes } = await stat(mp4);
  const previewBytes = await stat(join(dirname(mp4), PREVIEW)).then((s) => s.size, () => undefined);
  const limits = budgetLimits(process.env);
  const problems = budgetProblems(id, { seconds, bytes, previewBytes }, limits);
  const opening = previewOpeningProblem(id, openingYmax);
  if (opening) problems.push(opening);
  for (const p of problems) console.error(p);
  // The pass is recorded in the manifest, and only here: a manifest with no
  // budget mark never came from a recording that passed, so the docs copy
  // (docs/scripts/copy-walkthroughs.mjs) refuses it whatever failed.txt says.
  // A failure takes back a mark an earlier pass on the same files left.
  const manifest = join(dirname(mp4), 'walkthrough.json');
  const m = JSON.parse(await readFile(manifest, 'utf8'));
  if (problems.length) {
    if ('budget' in m || 'preview' in m) {
      delete m.budget;
      delete m.preview;
      await writeFile(manifest, JSON.stringify(m, null, 2) + '\n');
    }
    return 1;
  }
  m.preview = PREVIEW;
  m.budget = { seconds: Number(seconds.toFixed(1)), bytes, previewBytes };
  await writeFile(manifest, JSON.stringify(m, null, 2) + '\n');
  const mb = (b) => (b / 1e6).toFixed(2);
  console.log(
    `walkthrough ${id}: ${seconds.toFixed(1)}s, ${mb(bytes)} MB, preview ${mb(previewBytes)} MB ` +
      `(budget: under ${limits.maxSeconds}s, under ${mb(limits.maxBytes)} MB, preview under ${mb(limits.maxPreviewBytes)} MB)`,
  );
  return 0;
}

// The preview's start in seconds, printed, from the recorder's paint time and
// ffmpeg's per-frame luma listing; a card that never painted fails, naming why.
async function previewStart(id, paintedFile, lumasFile) {
  const paint = Number((await readFile(paintedFile, 'utf8')).trim());
  const frames = parseLumas(await readFile(lumasFile, 'utf8'));
  const problem = previewScanProblem(id, paint, frames);
  if (problem) {
    console.error(problem);
    return 1;
  }
  console.log(previewStartFromLumas(paint, frames));
  return 0;
}

async function record(file, out) {
  const id = basename(file, '.yaml');
  const bad = idProblem(id);
  if (bad) {
    console.error(bad);
    return 2;
  }
  // Cleared before anything can fail, so a refused script never leaves the
  // previous run's recording standing as though it were this one's.
  await mkdir(out, { recursive: true });
  await clearOutputs(out);
  let w;
  try {
    w = parseWalkthrough(await readFile(file, 'utf8'), file);
  } catch (e) {
    console.error(e.message);
    return 1;
  }
  const base = process.env.OG_E2E_BASE;
  const user = process.env.OG_E2E_USER;
  const password = process.env.OG_E2E_PASSWORD;
  if (!base || !user || !password) {
    console.error('walkthrough: set OG_E2E_BASE, OG_E2E_USER and OG_E2E_PASSWORD (run via make walkthroughs)');
    return 2;
  }

  try {
    await runSetup(w.setup, { base, token: process.env.OG_TOKEN, fetch: consoleFetch(process.env) });
  } catch (e) {
    console.error(`walkthrough ${id}: ${e.message}`);
    return 1;
  }

  const browser = await chromium.launch(browserOptions(base, process.env));
  try {
    // Sign in off camera, then record in a fresh context holding the session.
    const storageState = await signInState(browser, { base, user, password }, { viewport: VIEWPORT, colorScheme: 'dark' });
    if (w.ready) {
      const reason = await awaitReady(browser, base, storageState, w.ready);
      if (reason !== null) {
        console.error(readyFailure(id, w.ready, reason));
        return 1;
      }
    }
    const ctx = await browser.newContext({
      viewport: VIEWPORT,
      colorScheme: 'dark',
      storageState,
      recordVideo: { dir: out, size: VIEWPORT },
    });
    await ctx.addInitScript(OVERLAY);
    // The video starts with the page, before the title card is painted; the
    // preview opens on a frame of the painted card at or after this paint time
    // (previewStartFromLumas), so it never opens on the blank lead-in. Taken
    // before the page opens, so the paint time errs late.
    const videoStart = Date.now();
    const page = await ctx.newPage();
    const cursor = { x: VIEWPORT.width / 2, y: VIEWPORT.height / 2 };

    await page.setContent(await titleCard(w));
    const faces = await page.evaluate(async () => {
      const want = ['600 46px "IBM Plex Sans"', '400 21px "IBM Plex Sans"'];
      await Promise.all(want.map((f) => document.fonts.load(f).catch(() => {})));
      return want.filter((f) => !document.fonts.check(f));
    });
    if (faces.length) console.error(`walkthrough ${id}: the title card fell back from ${faces.join(', ')}`);
    // Two animation frames after the faces load, the card is on screen.
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
    const painted = paintSeconds(videoStart, Date.now());
    // A bar along the bottom (#3360): one segment for the title card and one
    // per step, the current one filling over its wait, so a viewer sees how
    // far along the video is and how long this part holds. The overlay is
    // installed again in every document, so the bar is redrawn from here.
    const bar = { index: 0, total: w.steps.length + 1, start: Date.now(), ms: 0 };
    const redraw = async () => {
      const gone = Date.now() - bar.start;
      await overlay(page, 'progress', { index: bar.index, total: bar.total, frac: bar.ms ? Math.min(1, gone / bar.ms) : 1, ms: Math.max(0, bar.ms - gone) });
    };
    // The card holds long enough to read its title and description (#3360).
    const cardMs = Math.max(PACE.title, titleMs(`${w.title} ${w.description ?? ''}`));
    await page.evaluate(OVERLAY);
    Object.assign(bar, { start: Date.now(), ms: cardMs });
    await redraw();
    await page.waitForTimeout(cardMs);

    let failure = null;
    const stills = [];
    for (const step of w.steps) {
      // The phase the step is in, kept current by play(), so a failure names
      // what was being waited on and that wait's own timeout.
      const phase = { name: 'act', timeoutMs: ACT_TIMEOUT };
      try {
        // The caption goes up as play() starts; it stays until a person has
        // had time to read it (readMs, #3360), and what a cli step printed.
        const shownAt = Date.now();
        Object.assign(bar, { index: step.n, start: shownAt, ms: readMs(step.caption) + step.hold });
        await redraw();
        const printed = await play(page, base, step, w.steps.length, cursor, phase, redraw);
        Object.assign(phase, { name: 'still', timeoutMs: null });
        await page.waitForTimeout(PACE.after);
        const name = stillName(step.n);
        await page.screenshot({ path: join(out, name) });
        stills.push(name);
        const left = Math.max(0, readMs(step.caption, printed ?? '') - (Date.now() - shownAt)) + step.hold;
        bar.ms = Date.now() - shownAt + left;
        await redraw();
        await page.waitForTimeout(left);
      } catch (e) {
        failure = stepFailure(id, step, phase, e?.message ?? e);
        await page.screenshot({ path: join(out, stillName(step.n).replace('.png', '-failed.png')) }).catch(() => {});
        break;
      }
    }
    await overlay(page, 'caption', null);
    const video = page.video();
    await ctx.close();
    const webm = join(out, `${id}.webm`);
    await rename(await video.path(), webm);

    if (failure) {
      console.error(failure);
      console.error(`walkthrough ${id}: kept ${stills.length} still(s) in ${out}`);
      return 1;
    }
    // The poster is the payoff the walkthrough builds to, with its caption:
    // the step marked poster: true, else the final state.
    await copyFile(join(out, stillName(w.poster)), join(out, 'poster.png'));
    await writeFile(
      join(out, 'walkthrough.json'),
      JSON.stringify(
        { id, title: w.title, description: w.description, steps: w.steps.map((s, i) => ({ n: s.n, kind: s.kind, caption: s.caption, still: stills[i] })), poster: stillName(w.poster) },
        null,
        2,
      ) + '\n',
    );
    // The earliest the preview may open, in seconds into the video: the lower
    // bound of the scan walkthroughs.sh makes for the frame to open on.
    await writeFile(join(out, 'card-painted.txt'), `${painted}\n`);
    console.log(`walkthrough ${id}: recorded ${w.steps.length} steps`);
    return 0;
  } finally {
    await browser.close();
  }
}

// Plays a script for its evidence alone: the same steps, through the same
// play(), on a page nothing is drawn on.
async function tryOut(file, out) {
  const id = basename(file, '.yaml');
  const { OG_E2E_BASE: base, OG_E2E_USER: user, OG_E2E_PASSWORD: password, OG_E2E_VIEWPORT: size } = process.env;
  if (!base || !user || !password) {
    console.error('walkthrough: set OG_E2E_BASE, OG_E2E_USER and OG_E2E_PASSWORD');
    return 2;
  }
  await mkdir(out, { recursive: true });
  await clearOutputs(out);
  Object.assign(PACE, QUICK);
  const [width, height] = (size ?? '').split('x').map(Number);
  const view = { viewport: width && height ? { width, height } : VIEWPORT, colorScheme: 'dark' };
  const browser = await chromium.launch(browserOptions(base, process.env));
  try {
    const w = parseWalkthrough(await readFile(file, 'utf8'), id);
    await runSetup(w.setup, { base, token: process.env.OG_TOKEN, fetch: consoleFetch(process.env) });
    const storageState = await signInState(browser, { base, user, password }, view);
    const reason = w.ready ? await awaitReady(browser, base, storageState, w.ready) : null;
    if (reason !== null) throw new Error(readyFailure(id, /** @type {any} */ (w.ready), reason));
    const page = await (await browser.newContext({ ...view, storageState })).newPage();
    const errors = captureErrors(page);
    const cursor = { x: view.viewport.width / 2, y: view.viewport.height / 2 };
    const said = { ok: true, stills: [], failure: null, errors };
    for (const step of w.steps) {
      const phase = { name: 'act', timeoutMs: ACT_TIMEOUT };
      const shot = async (name) => {
        await page.screenshot({ path: join(out, name) });
        said.stills.push({ n: step.n, name, caption: step.caption });
      };
      try {
        const printed = await play(page, base, step, w.steps.length, cursor, phase);
        await page.waitForTimeout(PACE.after);
        await settle(page, { timeout: 5_000 }).catch(() => {});
        Object.assign(phase, { name: 'still', timeoutMs: null });
        await shot(stillName(step.n));
        if (printed) said.stills.at(-1).printed = printed;
      } catch (e) {
        said.ok = false;
        said.failure = { step: step.n, kind: step.kind, phase: phase.name, caption: step.caption, text: stepFailure(id, step, phase, e?.message ?? e), detail: String(e?.message ?? e), ...(await whereItIs(page)) };
        await shot(stillName(step.n).replace('.png', '-failed.png')).catch(() => {});
        break;
      }
    }
    await writeFile(join(out, 'try.json'), JSON.stringify(said));
    return said.ok ? 0 : 1;
  } catch (e) {
    await writeFile(join(out, 'try.json'), JSON.stringify({ ok: false, unplayed: String(e?.message ?? e) }));
    return 2;
  } finally {
    await browser.close();
  }
}

// The page a step failed on: its path, its heading, and its outline as a screen
// reader has it, which is what a reader needs to see why.
async function whereItIs(page) {
  const heading = await page.getByRole('heading').first().innerText({ timeout: 1_000 }).catch(() => '');
  const outline = await page.locator('body').ariaSnapshot({ timeout: 3_000 }).catch(() => '');
  return { path: new URL(page.url()).pathname, heading, outline };
}

// The files a run writes, cleared first so a shorter script never leaves a
// previous run's stills behind. Only the recorder's own outputs are touched.
async function clearOutputs(out) {
  for (const f of await readdir(out)) {
    if (/^step-\d+(-failed)?\.png$|^poster\.png$|^preview\.webp$|^card-painted\.txt$|^try\.json$|^walkthrough\.json$|\.webm$|\.mp4$/.test(f)) await unlink(join(out, f));
  }
}

// The script's ready condition, waited for off camera (no video) in its own
// context, so a console that is still filling (a first report window) never
// spends the recording's budget. Null when it came, else why not.
async function awaitReady(browser, base, storageState, ready) {
  const ctx = await browser.newContext({ viewport: VIEWPORT, colorScheme: 'dark', storageState });
  try {
    const page = await ctx.newPage();
    await page.goto(`${base}/web${ready.path}`);
    await locate(page, ready.target).filter({ visible: true }).first().waitFor({ state: 'visible', timeout: ready.timeout });
    return null;
  } catch (e) {
    return e?.message ?? String(e);
  } finally {
    await ctx.close();
  }
}

// One step: the caption first, then the action with the cursor drawn to it.
// Each phase is recorded in `phase` (its name and timeout) before it starts.
async function play(page, base, step, total, cursor, phase, redraw = async () => {}) {
  const at = (name, timeoutMs) => Object.assign(phase, { name, timeoutMs });
  await overlay(page, 'ring', null);
  if (step.kind !== 'cli') {
    // Back on the console: close the panel and brighten the page before the
    // cursor moves, so the action happens on a bright page (#3389).
    await overlay(page, 'term', null);
    const wasDim = await overlay(page, 'dim', null);
    if (wasDim) await page.waitForTimeout(DIM_MS);
  }
  await overlay(page, 'caption', { text: step.caption, n: step.n, total });
  await page.waitForTimeout(PACE.read);
  switch (step.kind) {
    case 'cli': {
      // Run first, off camera, so a failure fails the step before anything is
      // typed; then type the command and show what it printed (#3360).
      at('act', CLI_TIMEOUT);
      const out = runCli(base, /** @type {string} */ (step.run));
      if (out.code !== step.exits) throw new Error(`the command exited ${out.code}, not ${step.exits}: ${step.run}\n${out.text}`);
      if (!out.text.includes(/** @type {string} */ (step.shows))) {
        throw new Error(`the command's output never showed "${step.shows}": ${step.run}\n${out.text}`);
      }
      const shown = out.text.replace(/\s+$/, '').split('\n').slice(0, step.lines);
      const typeMs = Math.min(CLI_TYPE_MAX_MS, String(step.run).length * CLI_TYPE_MS);
      await overlay(page, 'cursor', { ...cursor, ms: 0, hide: true });
      await overlay(page, 'dim', { alpha: DIM_ALPHA, ms: DIM_MS });
      await overlay(page, 'term', { cmd: step.run, out: shown, typeMs });
      await page.waitForTimeout(typeMs + PACE.load);
      return shown.join('\n');
    }
    case 'goto':
      at('load', ACT_TIMEOUT);
      await page.goto(`${base}/web${step.path}`, { waitUntil: 'load', timeout: ACT_TIMEOUT });
      await overlay(page, 'caption', { text: step.caption, n: step.n, total });
      await redraw();
      await overlay(page, 'cursor', { ...cursor, ms: 0 });
      await page.waitForTimeout(PACE.load);
      return;
    case 'press':
      at('act', null);
      await page.keyboard.press(step.key);
      return;
    case 'page':
      at('load', ACT_TIMEOUT);
      await movePage(page, step.move, ACT_TIMEOUT);
      await overlay(page, 'caption', { text: step.caption, n: step.n, total });
      await redraw();
      await page.waitForTimeout(PACE.load);
      return;
    case 'wait': {
      // Any visible match will do: a result can render in more than one place.
      const el = locate(page, step.target).filter({ visible: true }).first();
      at('visible', step.timeout);
      await el.waitFor({ state: 'visible', timeout: step.timeout });
      await clearOfCaption(el);
      await point(page, el, cursor);
      return;
    }
  }
  // click, hover, type, select: a single target (strict), visible, scrolled to,
  // glided to. The real pointer moves with the drawn one, so a hover is the
  // glide itself, held there: no ripple, since nothing is pressed.
  const el = locate(page, step.target);
  at('visible', ACT_TIMEOUT);
  await el.waitFor({ state: 'visible', timeout: ACT_TIMEOUT });
  at('scroll', ACT_TIMEOUT);
  await el.scrollIntoViewIfNeeded({ timeout: ACT_TIMEOUT });
  await clearOfCaption(el);
  const box = await el.boundingBox();
  if (!box) throw new Error(`${describeTarget(step.target)} has no box on screen`);
  const to = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  if (step.kind !== 'click' && step.kind !== 'hover') to.x = Math.min(box.x + 24, to.x);
  await overlay(page, 'ring', box);
  await overlay(page, 'cursor', { ...to, ms: PACE.glide });
  await page.mouse.move(to.x, to.y, { steps: 12 });
  await page.waitForTimeout(PACE.glide + PACE.settle);
  Object.assign(cursor, to);
  at('act', ACT_TIMEOUT);
  if (step.kind === 'hover') {
    await el.hover({ position: { x: to.x - box.x, y: to.y - box.y }, timeout: ACT_TIMEOUT });
    await overlay(page, 'ring', null);
    return;
  }
  await overlay(page, 'ripple', to);
  if (step.kind === 'click') {
    await el.click({ timeout: ACT_TIMEOUT, modifiers: step.modifiers });
  } else if (step.kind === 'type') {
    await el.click({ timeout: ACT_TIMEOUT });
    // Step off the field so the text being typed stays in view.
    Object.assign(cursor, { y: box.y + box.height + 18 });
    await overlay(page, 'cursor', { ...cursor, ms: PACE.aside });
    await page.waitForTimeout(PACE.aside);
    at('act', ACT_TIMEOUT + step.text.length * PACE.key);
    await el.pressSequentially(step.text, { delay: PACE.key, timeout: ACT_TIMEOUT + step.text.length * PACE.key });
  } else {
    await el.selectOption(step.value, { timeout: ACT_TIMEOUT });
  }
  await overlay(page, 'ring', null);
}

// The caption bar is fixed over the bottom of the viewport (.cap, 28px up, up
// to two lines), and a target scrolled only just into view can sit under it,
// hidden behind the very caption explaining it. Such a target is scrolled to
// the middle of the view, through whichever container scrolls it; one already
// clear of the bar does not move.
const CAPTION_CLEARANCE = 160;
async function clearOfCaption(el) {
  const box = await el.boundingBox();
  if (box && box.y + box.height > VIEWPORT.height - CAPTION_CLEARANCE) {
    await el.evaluate((e) => e.scrollIntoView({ block: 'center' }));
  }
}

// A result a wait found: ringed, and the cursor glides to its right edge (the
// overlay cursor only, so nothing hovers), pointing at it without covering it
// or resting on a control the viewer might think was used.
async function point(page, el, cursor) {
  const box = await el.boundingBox();
  if (!box) return;
  await overlay(page, 'ring', box);
  // The part of the result on screen: a tall one runs past the viewport.
  const top = Math.max(box.y, 0);
  const bottom = Math.min(box.y + box.height, VIEWPORT.height);
  Object.assign(cursor, { x: Math.min(box.x + box.width, VIEWPORT.width) - 20, y: (top + bottom) / 2 });
  await overlay(page, 'cursor', { ...cursor, ms: PACE.glide });
  await page.waitForTimeout(PACE.glide);
}

// Drives the in-page overlay. A navigation can race it, so a missed call is
// re-sent once the new document's overlay exists.
async function overlay(page, what, arg) {
  for (let i = 0; i < 2; i++) {
    try {
      return await page.evaluate(([w, a]) => window.__walkthrough?.[w](a), [what, arg]);
    } catch {
      await page.waitForLoadState('domcontentloaded').catch(() => {});
    }
  }
}

const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' })[c]);

// The title card: its own document on the console's dark ground, in the
// console's typeface, embedded from the vendored faces (web/public/fonts) so
// the card needs nothing from the network. Run from web/, as the container is.
async function titleCard(w) {
  const face = async (weight) => {
    const b64 = (await readFile(`public/fonts/ibm-plex-sans-latin-${weight}.woff2`)).toString('base64');
    return `@font-face{font-family:"IBM Plex Sans";font-weight:${weight};font-display:block;src:url(data:font/woff2;base64,${b64}) format("woff2")}`;
  };
  return `<!doctype html><html><head><style>
  ${await face(400)}${await face(600)}
  html,body{margin:0;height:100%;background:#080c16;color:#e6edf6;font-family:"IBM Plex Sans",ui-sans-serif,system-ui,sans-serif}
  .c{height:100%;display:flex;flex-direction:column;justify-content:center;padding:0 120px;box-sizing:border-box}
  .e{color:#21cab9;font-size:15px;font-weight:600;letter-spacing:.16em;text-transform:uppercase;margin-bottom:22px}
  h1{font-size:46px;line-height:1.15;font-weight:600;margin:0 0 20px;max-width:960px}
  p{font-size:21px;line-height:1.5;color:#a9b4c4;margin:0;max-width:880px}
  .r{width:72px;height:4px;background:#21cab9;border-radius:2px;margin-top:36px}
  </style></head><body><div class="c"><div class="e">Omniglass walkthrough</div><h1>${esc(w.title)}</h1>${
    w.description ? `<p>${esc(w.description)}</p>` : ''
  }<div class="r"></div></div></body></html>`;
}

// The overlay, installed in every document the recording loads. It lives in a
// shadow root on <html> (outside <body>, which the app owns), so the console's
// styles never reach it and it never reaches them.
const OVERLAY = () => {
  // Installed once per document: setContent (the title card) replaces the
  // document but keeps the window, so a leftover handle alone is not enough.
  if (window.__walkthrough && document.querySelector('[data-walkthrough-overlay]')) return;
  const install = () => {
    const host = document.createElement('div');
    host.setAttribute('data-walkthrough-overlay', '');
    host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647';
    const root = host.attachShadow({ mode: 'open' });
    root.innerHTML = `<style>
      *{box-sizing:border-box}
      .cur{position:fixed;left:0;top:0;width:26px;height:26px;margin:-13px 0 0 -13px;border-radius:50%;
        background:rgba(255,255,255,.92);border:3px solid #080c16;box-shadow:0 0 0 2px #21cab9,0 4px 14px rgba(0,0,0,.55);
        opacity:0;transition-property:transform;transition-timing-function:cubic-bezier(.4,0,.2,1)}
      .rip{position:fixed;width:26px;height:26px;margin:-13px 0 0 -13px;border-radius:50%;border:3px solid #21cab9;
        animation:rip .7s ease-out forwards}
      @keyframes rip{from{transform:scale(1);opacity:1}to{transform:scale(3.4);opacity:0}}
      .ring{position:fixed;border:2px solid #21cab9;border-radius:8px;box-shadow:0 0 0 4px rgba(33,202,185,.22);
        opacity:0;transition:opacity .2s}
      .cap{position:fixed;left:50%;bottom:28px;transform:translateX(-50%);max-width:1080px;min-width:360px;
        display:flex;align-items:center;gap:16px;padding:14px 22px;border-radius:12px;
        background:rgba(4,7,14,.9);border:1px solid rgba(33,202,185,.45);box-shadow:0 8px 28px rgba(0,0,0,.5);
        color:#f2f6fb;font:500 20px/1.4 "IBM Plex Sans",ui-sans-serif,system-ui,sans-serif;
        opacity:0;transition:opacity .25s}
      .n{flex:none;color:#21cab9;font:600 14px/1 "JetBrains Mono",ui-monospace,monospace;letter-spacing:.04em}
      .scrim{position:fixed;inset:0;border:0;outline:0;background-color:rgba(0,0,0,0);transition-property:background-color;transition-timing-function:ease-out}
      .term{position:fixed;left:50%;top:56px;transform:translateX(-50%);width:min(1100px,calc(100vw - 80px));
        max-height:calc(100vh - 200px);overflow:hidden;padding:16px 20px;border-radius:12px;
        background:rgba(8,12,22,.96);border:1px solid rgba(33,202,185,.45);box-shadow:0 12px 40px rgba(0,0,0,.6);
        color:#d8e1ee;font:400 16px/1.5 "JetBrains Mono",ui-monospace,monospace;white-space:pre-wrap;overflow-wrap:anywhere;
        opacity:0;transition:opacity .25s}
.bar{position:fixed;left:0;right:0;bottom:0;height:6px;display:flex;gap:3px;padding:0 3px;opacity:.95}
      .bar .seg{flex:1;height:100%;background:rgba(255,255,255,.14);border-radius:3px;overflow:hidden}
      .bar .fill{height:100%;width:0;background:#21cab9}
      .term .p{color:#21cab9}
      .term .o{color:#aab6c8}
    </style><div class="scrim"></div><div class="ring"></div><div class="term"><span class="p">$ </span><span class="c"></span><div class="o"></div></div><div class="cap"><span class="n"></span><span class="t"></span></div><div class="bar"></div><div class="cur"></div>`;
    document.documentElement.appendChild(host);
    const cur = root.querySelector('.cur');
    cur.style.transform = `translate(${innerWidth / 2}px,${innerHeight / 2}px)`;
    const ring = root.querySelector('.ring');
    const cap = root.querySelector('.cap');
    window.__walkthrough = {
      cursor({ x, y, ms, hide }) {
        cur.style.transitionDuration = `${ms}ms`;
        cur.style.transform = `translate(${x}px,${y}px)`;
        cur.style.opacity = hide ? '0' : '1';
      },
      progress({ index, total, frac, ms }) {
        const bar = root.querySelector('.bar');
        while (bar.children.length < total) {
          const seg = document.createElement('div');
          seg.className = 'seg';
          seg.appendChild(document.createElement('div')).className = 'fill';
          bar.appendChild(seg);
        }
        [...bar.children].forEach((seg, i) => {
          const fill = seg.firstChild;
          fill.style.transition = 'none';
          fill.style.width = i < index ? '100%' : i > index ? '0%' : `${frac * 100}%`;
        });
        const cur = bar.children[index]?.firstChild;
        if (cur && ms > 0) {
          void cur.offsetWidth; // apply the start width before the transition
          cur.style.transition = `width ${ms}ms linear`;
          cur.style.width = '100%';
        }
      },
      // Dims the page under the panel and the caption; null brightens it and
      // says whether it was dim.
      dim(d) {
        const scrim = root.querySelector('.scrim');
        const was = scrim.style.backgroundColor !== '' && !scrim.style.backgroundColor.endsWith(', 0)');
        if (d) scrim.style.transitionDuration = `${d.ms}ms`;
        scrim.style.backgroundColor = `rgba(0,0,0,${d ? d.alpha : 0})`;
        return was;
      },
      term(t) {
        const term = root.querySelector('.term');
        clearInterval(window.__walkthroughTyping);
        if (!t) {
          term.style.opacity = '0';
          return;
        }
        const c = term.querySelector('.c');
        const o = term.querySelector('.o');
        c.textContent = '';
        o.textContent = '';
        term.style.opacity = '1';
        const chars = [...t.cmd];
        const every = chars.length ? Math.max(1, t.typeMs / chars.length) : 1;
        let i = 0;
        window.__walkthroughTyping = setInterval(() => {
          c.textContent = chars.slice(0, ++i).join('');
          if (i >= chars.length) {
            clearInterval(window.__walkthroughTyping);
            o.textContent = '\n' + t.out.join('\n');
          }
        }, every);
      },
      ripple({ x, y }) {
        const r = document.createElement('div');
        r.className = 'rip';
        r.style.left = `${x}px`;
        r.style.top = `${y}px`;
        root.appendChild(r);
        setTimeout(() => r.remove(), 800);
      },
      ring(box) {
        if (!box) {
          ring.style.opacity = '0';
          return;
        }
        const pad = 4;
        Object.assign(ring.style, { left: `${box.x - pad}px`, top: `${box.y - pad}px`, width: `${box.width + 2 * pad}px`, height: `${box.height + 2 * pad}px`, opacity: '1' });
      },
      caption(c) {
        if (!c) {
          cap.style.opacity = '0';
          return;
        }
        cap.querySelector('.n').textContent = `${c.n}/${c.total}`;
        cap.querySelector('.t').textContent = c.text;
        cap.style.opacity = '1';
      },
    };
  };
  if (document.documentElement) install();
  else document.addEventListener('DOMContentLoaded', install, { once: true });
};

// Dispatch last: the definitions above (OVERLAY, a const) must exist first.
const [mode, ...args] = process.argv.slice(2);
if (mode === 'record' && args.length === 2) {
  process.exit(await record(args[0], args[1]));
} else if (mode === 'try' && args.length === 2) {
  process.exit(await tryOut(args[0], args[1]));
} else if (mode === 'budget' && args.length === 3) {
  process.exit(await budget(args[0], Number(args[1]), Number(args[2])));
} else if (mode === 'preview-start' && args.length === 3) {
  process.exit(await previewStart(args[0], args[1], args[2]));
} else {
  console.error('usage: node e2e/walkthrough.mjs record <file.yaml> <out-dir> | try <file.yaml> <out-dir> | preview-start <id> <painted-file> <lumas-file> | budget <file.mp4> <seconds> <opening-ymax>');
  process.exit(2);
}

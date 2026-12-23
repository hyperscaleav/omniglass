// The shared driver for anything that drives the console with Playwright (#3948):
// the e2e specs, the capture scripts and an agent trying out a change. It
// collects what each of them used to copy (signing in, recording what the
// console complained about) and the few traps the sweep of 2026-12-22 met
// (#3892 to #3941). The skill that teaches it is .claude/skills/drive-console.
// Plain ESM so the .mjs scripts run it without a build step. Waiting for a page
// is settle.mjs's job, re-exported here so one import is enough. It imports no
// package at the top, so a machine without them gets a plain message.
import { existsSync } from 'node:fs';

export { gotoSettled, settle, settleLayout } from './settle.mjs';

/**
 * Launches Chromium (#3963): the one Playwright installed, else the one the
 * OG_CHROMIUM_PATH variable names (a preinstalled browser of another revision).
 * With neither, or with no web packages, it prints one line saying what to do
 * and exits: it is for scripts, and a stack trace there helps nobody.
 * @param {import('@playwright/test').LaunchOptions} [options]
 * @returns {Promise<import('@playwright/test').Browser>}
 */
export async function launchBrowser(options = {}) {
  let chromium;
  try {
    ({ chromium } = await import('@playwright/test'));
  } catch (e) {
    if (e?.code !== 'ERR_MODULE_NOT_FOUND') throw e;
    stop('the web packages are not installed: run `pnpm install` in web/');
  }
  try {
    return await chromium.launch(options);
  } catch (e) {
    if (!e?.message?.includes("Executable doesn't exist")) throw e;
  }
  const named = process.env.OG_CHROMIUM_PATH;
  if (!named) stop('no browser to launch: run `pnpm exec playwright install chromium` in web/, or set OG_CHROMIUM_PATH to a Chromium executable');
  if (!existsSync(named)) stop(`no browser to launch: OG_CHROMIUM_PATH names no file: ${named}`);
  return chromium.launch({ ...options, executablePath: named });
}

/** @param {string} line @returns {never} */
function stop(line) {
  console.error(line);
  process.exit(1);
}

/**
 * Signs a page in through the real login form. The user and password come from
 * OG_E2E_USER and OG_E2E_PASSWORD (what `make test-e2e` and probe.sh set), else
 * the lab's owner, dev/dev. Pass `base` when the page's context has no baseURL.
 * The lab also seeds `viewer` and `viewer-hq`, read-only, password dev, in its
 * default world (not in the empty scenario).
 * @param {import('@playwright/test').Page} page
 * @param {{ user?: string, password?: string, base?: string }} [who]
 */
export async function signIn(page, { user, password, base = '' } = {}) {
  await page.goto(`${base}/web/login`);
  await page.locator('#login-username').fill(user ?? process.env.OG_E2E_USER ?? 'dev');
  await page.locator('#login-password').fill(password ?? process.env.OG_E2E_PASSWORD ?? 'dev');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await page.waitForURL((u) => !u.pathname.endsWith('/login'));
}

/**
 * Signs in on a context of its own and hands back its storage state, for a
 * recorder that plays each script in a fresh context started from it.
 * @param {import('@playwright/test').Browser} browser
 * @param {{ user?: string, password?: string, base?: string }} who
 * @param {import('@playwright/test').BrowserContextOptions} [contextOptions]
 */
export async function signInState(browser, who, contextOptions = {}) {
  const ctx = await browser.newContext(contextOptions);
  try {
    await signIn(await ctx.newPage(), who);
    return await ctx.storageState();
  } finally {
    await ctx.close();
  }
}

/**
 * Hands every console error, page error and API response a page sees to `emit`
 * as one plain event: { kind: 'console' | 'pageerror', text } or
 * { kind: 'response', method, url, status, ms } (status 0 when it never
 * connected). This is the probe's recorder (digestlib.mjs documents the shapes);
 * the probe adds the surface it is on. A `miss` page (a route opened with an id
 * that does not exist, as routes.spec.ts does) is expected to 404, so its 404s
 * and the browser's resource-load line for them are left out.
 * @param {import('@playwright/test').Page} page
 * @param {(event: { kind: string, [k: string]: unknown }) => void} emit
 * @param {{ miss?: boolean }} [opts]
 */
export function watchPage(page, emit, { miss = false } = {}) {
  page.on('pageerror', (e) => emit({ kind: 'pageerror', text: e.message }));
  page.on('console', (m) => {
    if (m.type() !== 'error') return;
    if (miss && m.text().startsWith('Failed to load resource') && m.text().includes('404')) return;
    emit({ kind: 'console', text: m.text() });
  });
  page.on('requestfinished', async (req) => {
    if (!req.url().includes('/api/')) return;
    const res = await req.response().catch(() => null);
    if (miss && res?.status() === 404) return;
    const t = req.timing();
    emit({ kind: 'response', method: req.method(), url: req.url(), status: res?.status() ?? 0, ms: t.responseEnd >= 0 ? Math.round(t.responseEnd) : undefined });
  });
  page.on('requestfailed', (req) => {
    if (req.url().includes('/api/')) emit({ kind: 'response', method: req.method(), url: req.url(), status: 0 });
  });
}

/**
 * Starts recording what is wrong on a page and returns the list, which grows as
 * it happens: console errors, uncaught page errors, and API responses of 400 or
 * above. A clean page leaves it empty. Call it before the
 * navigation; read it after the page settles.
 * @param {import('@playwright/test').Page} page
 * @returns {{ kind: string, text?: string, method?: string, url?: string, status?: number, ms?: number }[]}
 */
export function captureErrors(page) {
  const seen = [];
  watchPage(page, (e) => {
    // A request cut off by the next navigation also comes as status 0; that is
    // not a fault (the digest ignores it too). A connection that truly fails
    // shows as a console error, so it is not lost.
    if (e.kind !== 'response' || (e.status ?? 0) >= 400) seen.push(e);
  });
  return seen;
}

/**
 * Chooses one option of a segmented control. The control is a radio group whose
 * radios sit invisibly over their labels, so the click goes to the radio, found
 * by its label: no `force` needed, and none should be used, since it would also
 * hide a real "this control is covered" bug. `scope` is the control (its
 * data-testid, or the dialog holding it).
 * @param {import('@playwright/test').Locator} scope
 * @param {string} label the option's visible label, matched whole
 * @param {{ timeout?: number }} [opts]
 */
export async function chooseSegment(scope, label, { timeout } = {}) {
  const radio = scope.getByRole('radio', { name: label, exact: true });
  try {
    await radio.check({ timeout });
  } catch (e) {
    if ((await radio.count().catch(() => 1)) > 0) throw e; // it is there, so the cause is something else (disabled, covered)
    const names = await scope.getByRole('radio').evaluateAll((els) => els.map((el) => el.labels?.[0]?.textContent?.trim() || el.getAttribute('aria-label') || el.getAttribute('value') || '?')).catch(() => []);
    throw new Error(`no segment "${label}" to choose in ${scope}; the radios found there: ${names.length ? names.join(', ') : 'none'}\n${e.message}`);
  }
}

/**
 * Sets a page's action timeout, near 5 s so a miss costs seconds, not the 30 s
 * default. Navigation keeps its long wait.
 * @param {import('@playwright/test').Page} page
 * @param {number} [ms]
 */
export function shortTimeouts(page, ms = 5_000) {
  page.setDefaultTimeout(ms);
  page.setDefaultNavigationTimeout(30_000);
}

/**
 * Clicks, and when the click times out says whether the target was disabled,
 * the usual cause (look for an empty required field). Any other failure is
 * passed on unchanged.
 * @param {import('@playwright/test').Locator} locator
 * @param {{ timeout?: number }} [opts]
 */
export async function clickChecked(locator, { timeout } = {}) {
  try {
    await locator.click({ timeout });
  } catch (e) {
    if (e?.name === 'TimeoutError' && (await locator.isDisabled({ timeout: 500 }).catch(() => false))) {
      throw new Error(`${locator} was disabled, so the click waited for it. Check for an empty required field.\n${e.message}`);
    }
    throw e;
  }
}

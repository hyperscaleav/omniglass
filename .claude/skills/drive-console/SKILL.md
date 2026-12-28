---
name: drive-console
description: "Use when you drive the Omniglass console with Playwright, in a spec, a capture script or by hand to try out a change: how to start a lab and sign in as the owner or a read-only person, the shared helper (web/e2e/drive.mjs) that signs in, waits for a page to settle, records console errors and refused requests, and chooses a segmented-control option, and the traps that cost earlier drivers time (a page that never goes idle, a control that ignores its label, a click that waits on a disabled button)."
---

# Drive the console

One helper, [web/e2e/drive.mjs](../../../web/e2e/drive.mjs), so every driver signs in, waits and
records the same way. It builds on `settle.mjs` and the probe's recorder; it does not replace
them. The console is dark theme only, so there is no theme to switch.

## Get a browser

On a fresh machine, in `web/`:

```bash
pnpm install --frozen-lockfile
pnpm exec playwright install chromium
```

If the machine already has a Chromium and you cannot or would rather not download one, name its
executable instead: `export OG_CHROMIUM_PATH=/path/to/chrome`. `shot.mjs` and `launchBrowser`
use it only when the browser Playwright installed is missing. With neither, they say so in one
line. The e2e specs (`playwright test`) do not read it.

## Start a lab

`make SHARED_TAG=0` builds `bin/omniglass` and a private image (it never overwrites `omniglass:dev`,
which other sessions share). Then pick the lab for the job:

- By hand: `./bin/omniglass lab run --port 0` prints the console address and login. Add
  `--image omniglass:dev-<build id>` on a shared host.
- A held lab for an explorer, with a token and a digest: `bash web/e2e/probe.sh hold` (the
  `/explore` skill runs it).
- From a script that is part of the repo: `. web/e2e/lib/lab.sh`, then `lab_init`, `lab_up`, `lab_pw`.

Sign in as `dev` / `dev` (the owner). The default world also seeds `viewer` (read-only, sees
every component) and `viewer-hq` (read-only, one place); both use password `dev`. The `empty`
scenario seeds neither. Check what a read-only person sees as well as the owner: the denied
faces are a separate surface.

## The helper

```js
import { launchBrowser, signIn, gotoSettled, settle, settleLayout, captureErrors, chooseSegment, shortTimeouts, clickChecked } from './drive.mjs';
const browser = await launchBrowser();                // see Get a browser
const page = await browser.newPage();
shortTimeouts(page);                                  // actions give up after 5 s, not 30
await signIn(page, { user: 'viewer', password: 'dev', base: 'http://127.0.0.1:8080' });
const seen = captureErrors(page);                     // start after sign-in (see below)
await gotoSettled(page, '/web/alarms');
await chooseSegment(page.getByTestId('alarm-state'), 'Cleared');
await clickChecked(page.getByRole('button', { name: 'Create' }));  // says so if it was disabled
await settle(page);                                   // after an action
await settleLayout(page);                             // before a screenshot
// seen: console errors, page errors, API responses of 400 or above. [] on a clean page.
```

`signIn` defaults to `OG_E2E_USER` and `OG_E2E_PASSWORD`, else `dev`/`dev`; leave out `base` in a
Playwright spec (its `baseURL` applies). `signInState(browser, who, contextOptions)` gives a
recorder the signed-in storage state. `watchPage(page, emit)` is the probe's recorder with a
callback, for a driver that wants every API response.

## Traps

Each was checked against the console at the time this was written.

- **Never `networkidle` on a live page.** A page bound to live data (a system's page) holds a
  `/views:watch` stream open, so it never comes; many other pages do reach it, which hides the
  problem. Always `gotoSettled` and `settle`, and never a fixed sleep.
- **A spec that routes requests imports `test` from `./lib/test`.** A routed read still in flight
  when a test ends fails the run with every test passed. The shared `test` waits for it, so a
  test that holds a request unanswered on purpose aborts or answers it before it ends.
- **A segmented control is radios, not buttons.** The radio sits invisibly over its label, so
  clicking the label's text waits until it times out. Click the radio by its name,
  which needs no `force`: `chooseSegment` does that. Avoid `force: true` elsewhere; it can hide a
  real "this control is covered" bug.
- **A click that times out is usually a disabled button.** Look for an empty required field.
  `clickChecked` says so. A missing target gives the plain timeout instead.
- **Start `captureErrors` after sign-in.** The login page asks who you are and gets a 401, which is
  correct and would otherwise be the first "error".
- **A list filter may wait for Enter.** Explore narrows as you type; others may not (#3892, open).
  Press Enter and read the list before you say a filter does nothing.
- **Expression editors are CodeMirror.** Click `.cm-content`, then type with `page.keyboard`.
- **`/locations`, `/systems` and `/components` redirect to `/explore`.** Get ids for detail pages
  from the API (`/api/v1/components`, and so on). Every route is in `web/src/lib/routemanifest.ts`.
- **Scope locators and use exact names.** "Test" matches more than one thing; look inside
  `[role=dialog]` or the open drawer, and use `getByRole(..., { exact: true })`.

## Where the rest lives

`/explore` runs a lab and files what it finds. `/assess-ui` captures the state matrix and grades it.
`web/e2e/probe.sh replay` replays a walkthrough script against a held lab. `web/e2e/shot.mjs` takes
one screenshot. Keep this skill to driving; do not copy those here.

import { test, expect, chromium } from "@playwright/test";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

// Which browser the helpers launch (#3963): the one Playwright installed, else
// the one OG_CHROMIUM_PATH names, else one line saying what to do. Each case
// runs the real shot.mjs as a person would, so no case needs a lab.
const here = fileURLToPath(new URL(".", import.meta.url));
const installed = existsSync(chromium.executablePath());
let dir: string;

test.beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), "og-browser-"));
});
test.afterEach(() => {
  rmSync(dir, { recursive: true, force: true });
});

function shot(env: Record<string, string>, script = join(here, "shot.mjs")) {
  const out = join(dir, "out.png");
  const base = { ...process.env };
  delete base.OG_CHROMIUM_PATH;
  const run = spawnSync("node", [script, "data:text/html,hi", out], { env: { ...base, ...env }, encoding: "utf8", timeout: 25_000 });
  return { status: run.status, stderr: run.stderr.trim(), wrote: existsSync(out) };
}

// An empty browsers folder is a machine where Playwright installed none.
const noneInstalled = () => ({ PLAYWRIGHT_BROWSERS_PATH: dir });

function expectOneLine(run: ReturnType<typeof shot>, want: RegExp) {
  expect(run.status).toBe(1);
  expect(run.stderr).toMatch(want);
  expect(run.stderr.split("\n")).toHaveLength(1);
  expect(run.wrote).toBe(false);
}

test("launches the browser Playwright installed", () => {
  test.skip(!installed, "no matching browser on this machine");
  expect(shot({ OG_CHROMIUM_PATH: join(dir, "never-used") })).toMatchObject({ status: 0, wrote: true });
});

test("with none installed, launches the one OG_CHROMIUM_PATH names", () => {
  const named = process.env.OG_CHROMIUM_PATH ?? chromium.executablePath();
  test.skip(!existsSync(named), "no browser to name: set OG_CHROMIUM_PATH");
  expect(shot({ ...noneInstalled(), OG_CHROMIUM_PATH: named })).toMatchObject({ status: 0, wrote: true });
});

test("with neither, says what to do in one line", () => {
  expectOneLine(shot(noneInstalled()), /pnpm exec playwright install chromium.*OG_CHROMIUM_PATH/);
});

test("says so when OG_CHROMIUM_PATH names no file", () => {
  expectOneLine(shot({ ...noneInstalled(), OG_CHROMIUM_PATH: join(dir, "nope") }), /OG_CHROMIUM_PATH.*nope/);
});

test("with no web packages installed, says to run pnpm install", () => {
  for (const f of ["shot.mjs", "drive.mjs", "settle.mjs", "shotviewport.mjs"]) copyFileSync(join(here, f), join(dir, f));
  expectOneLine(shot({}, join(dir, "shot.mjs")), /pnpm install/);
});

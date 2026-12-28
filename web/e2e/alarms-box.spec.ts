import { type Page, type Request } from "@playwright/test";
import { test, expect } from "./lib/test";

// The system page's Alarms box fits what it holds (ADR-3203, reversing #2568):
// nothing while nothing is alarming, every alarm in full up to four, a scroll
// past that, one line each where there is room (#3671). Measured in a real browser, since jsdom has no layout. The alarm
// count is set on the system's own health read (the same real console, only the
// count varies), so the check does not depend on the lab's fault timing. Skips
// without the e2e login (make test-e2e); fails on a lab with no system carrying
// two open alarms (the default lab's training scene has one).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

type Json = Record<string, unknown>;

// setAlarms makes a system health read carry exactly n distinct alarms: the
// first n of its own in document order, and past those, copies of its first
// list's first alarm under new ids, beside it. None says what caused it, so each
// is a row of its own; caused makes every one after the first caused by it.
function setAlarms(body: Json, n: number, caused = false): Json {
  const keep = new Set<string>();
  const lists: Json[][] = [];
  JSON.stringify(body, (k, v) => {
    if (k === "alarms" && Array.isArray(v)) lists.push(v as Json[]);
    return v;
  });
  for (const list of lists) for (const a of list) if (keep.size < n) keep.add(String(a.id));
  for (const list of lists) list.splice(0, list.length, ...list.filter((a) => keep.has(String(a.id))));
  const first = lists.find((l) => l.length > 0);
  for (let i = keep.size; first && i < n; i++) first.push({ ...first[0], id: `copy-${i}` });
  const all = lists.flat();
  for (const a of all) {
    delete a.caused;
    delete a.root_alarm;
    if (caused && a !== all[0]) Object.assign(a, { caused: true, root_alarm: { id: all[0].id, component: "", component_id: "", message: all[0].message, raised_at: all[0].raised_at } });
  }
  return body;
}

// The API requests the page has open, without the live stream (a fetch that
// stays open for the page's life), and a count of the ones that have finished.
// The page's sections load from a dozen reads; the At a glance cards land above
// the Components section and push it down by their height, and on a loaded
// runner they can land after the layout has looked still for a while (#3376).
function trackApi(page: Page) {
  const open = new Set<Request>();
  let done = 0;
  const api = (r: Request) => r.url().includes("/api/v1/") && !(r.headers()["accept"] ?? "").includes("text/event-stream");
  page.on("request", (r) => {
    if (api(r)) open.add(r);
  });
  const end = (r: Request) => {
    if (open.delete(r)) done++;
  };
  page.on("requestfinished", end);
  page.on("requestfailed", end);
  return { open: () => open.size, done: () => done };
}

async function measure(page: Page, path: string, n: number, caused = false) {
  await page.route(/\/api\/v1\/systems\/[^/?]+\/health(\?.*)?$/, async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: setAlarms(await res.json(), n, caused) });
  });
  const api = trackApi(page);
  await page.goto(path);
  await expect(page.getByTestId("overview-tab")).toBeVisible();
  if (n > 0) await expect(page.getByTestId("alarms-box")).toBeVisible();
  else await expect(page.getByTestId("alarms-box")).toHaveCount(0);
  // Settled is a condition, not a delay: no API read in flight, none finished
  // while measuring, and the layout unchanged for a run of consecutive frames.
  // A read that lands, or a shift that lands late (the alarm opening, the map
  // sizing), starts the measurement again, so it is waited for, never slept past.
  let layout: Awaited<ReturnType<typeof stillLayout>>;
  for (;;) {
    await expect.poll(() => api.open(), { message: "the page's API reads never finished", timeout: 30_000 }).toBe(0);
    const before = api.done();
    layout = await stillLayout(page);
    if (api.open() === 0 && api.done() === before) break;
  }
  await page.unroute(/\/api\/v1\/systems\/[^/?]+\/health(\?.*)?$/);
  return layout;
}

// stillLayout resolves with the page's measures once they have been unchanged
// for 45 consecutive frames.
async function stillLayout(page: Page) {
  return page.evaluate(
    () =>
      new Promise<{ box: number; listHeight: number; listContent: number; rows: number; rowHeight: number; scrollWidth: number; vw: number }>((resolve) => {
        const sample = () => {
          const box = document.querySelector('[data-testid="alarms-box"]');
          const list = document.querySelector('[data-testid="alarms-box-list"]');
          return {
            box: Math.round(box?.getBoundingClientRect().height ?? 0),
            listHeight: list?.clientHeight ?? 0,
            listContent: list?.scrollHeight ?? 0,
            rows: document.querySelectorAll('[data-testid="alarm-row"]').length,
            rowHeight: Math.max(0, ...[...document.querySelectorAll('[data-testid="alarm-row"]')].map((r) => Math.round(r.getBoundingClientRect().height))),
            scrollWidth: document.documentElement.scrollWidth,
            vw: innerWidth,
          };
        };
        let prev = JSON.stringify(sample());
        let still = 0;
        const frame = () => {
          const now = JSON.stringify(sample());
          still = now === prev ? still + 1 : 0;
          prev = now;
          if (still >= 45) resolve(JSON.parse(now));
          else requestAnimationFrame(frame);
        };
        requestAnimationFrame(frame);
      }),
  );
}

for (const [label, viewport] of [["desktop", { width: 1320, height: 860 }], ["phone", { width: 390, height: 844 }]] as const) {
  test.describe(`the system page, ${label}`, () => {
    test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

    test("the Alarms box fits its alarms, and scrolls past four @simulator", async ({ page }) => {
      // The training scene's faults open their alarms only after their sustain,
      // about half a minute into the lab's life (#3050), so the wait for two open
      // alarms below (up to 90 s) must fit in the test's own budget, which the
      // 30 s default does not.
      test.setTimeout(150_000);
      await page.setViewportSize(viewport);
      // The rail collapsed, so the phone width measures the page itself; the
      // expanded rail's squeeze is the shell's own, #1879's.
      await page.addInitScript(() => localStorage.setItem("og-collapsed", "1"));
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      // The system with the most open alarms, so one and two can both be shown. The
      // default lab (`omniglass lab run`, the training scene) puts two faults in the
      // Hall (the DSP unplugged, the amplifier slow), so one system carries two open
      // alarms once their sustain has passed: poll for it, and fail, not skip, if a
      // lab with the world never gets there, so the layout is never silently unguarded.
      // Runs on the world lab (@simulator); the empty install has no systems.
      test.skip(!process.env.OG_E2E_SIMULATOR, "set OG_E2E_SIMULATOR (the world lab's pass)");
      const mostAlarms = async () => {
        const list = await (await page.request.get("/api/v1/systems?limit=100")).json();
        let best: { id: string; alarms: number } | undefined;
        for (const s of list.systems) {
          const h = await (await page.request.get(`/api/v1/systems/${s.id}/health`)).json();
          const ids = new Set<string>();
          JSON.stringify(h, (k, v) => (k === "alarms" && Array.isArray(v) ? (v.forEach((a: Json) => ids.add(String(a.id))), v) : v));
          if (!best || ids.size > best.alarms) best = { id: s.id, alarms: ids.size };
        }
        return best;
      };
      await expect.poll(async () => (await mostAlarms())?.alarms ?? 0, {
        message: "the lab has no system with at least 2 open alarms; it must carry the training scene",
        timeout: 90_000,
      }).toBeGreaterThanOrEqual(2);
      const target = (await mostAlarms())!;
      const path = `/web/systems/${target.id}`;

      const quiet = await measure(page, path, 0);
      const one = await measure(page, path, 1);
      const four = await measure(page, path, 4);
      const eight = await measure(page, path, 8);

      for (const s of [quiet, one, four, eight]) expect(s.scrollWidth).toBe(s.vw);
      expect([quiet.rows, one.rows, four.rows, eight.rows]).toEqual([0, 1, 4, 8]);
      // One line where there is room, two on a phone, however long the message.
      for (const s of [one, four, eight]) expect(s.rowHeight).toBeLessThanOrEqual(label === "phone" ? 60 : 32);
      // No box, and no room held, for alarms that are not there.
      expect(quiet.box).toBe(0);
      expect(one.box).toBeLessThan(four.box);
      // Up to four, nothing is hidden.
      expect(one.listContent).toBe(one.listHeight);
      expect(four.listContent).toBe(four.listHeight);
      // Past four the list scrolls, and takes about the room four do.
      expect(eight.listContent).toBeGreaterThan(eight.listHeight);
      expect(eight.box).toBeLessThanOrEqual(four.box * 1.2);

      // Eight alarms with one cause are one row, and opening it shows them all.
      await page.route(/\/api\/v1\/systems\/[^/?]+\/health(\?.*)?$/, async (route) => {
        const res = await route.fetch();
        await route.fulfill({ response: res, json: setAlarms(await res.json(), 8, true) });
      });
      await page.goto(path);
      const box = page.getByTestId("alarms-box");
      await expect(box.getByTestId("alarm-row")).toHaveCount(1);
      await box.getByRole("button", { name: "caused 7 alarms" }).click();
      await expect(box.getByTestId("alarm-row")).toHaveCount(8);
      const list = await page.getByTestId("alarms-box-list").evaluate((el) => [el.scrollHeight, el.clientHeight]);
      expect(list[0]).toBe(list[1]);
      await page.unroute(/\/api\/v1\/systems\/[^/?]+\/health(\?.*)?$/);
    });
  });
}

import { test, expect, type Page, type Request } from "@playwright/test";

// The system page holds still when an alarm opens (#2568): the Why slot is sized
// by layout, so the Components section and the map keep their y and height
// whether the system is quiet or carries one, two or three alarms. Measured in a
// real browser, since jsdom has no layout. The alarm count is set by trimming the
// system's own health read (the same real console, only the count varies), so
// the check does not depend on the lab's fault timing. Skips without the e2e
// login (make test-e2e); fails on a lab with no system carrying two open alarms
// (the default lab's training scene has one).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

type Json = Record<string, unknown>;

// trimAlarms keeps the first n distinct alarms (in document order) in every
// alarms array of a system health read, so the page shows exactly n.
function trimAlarms(body: Json, n: number): Json {
  const keep = new Set<string>();
  const collect = (o: unknown): void => {
    if (Array.isArray(o)) o.forEach(collect);
    else if (o && typeof o === "object") {
      for (const [k, v] of Object.entries(o as Json)) {
        if (k === "alarms" && Array.isArray(v)) {
          for (const a of v) if (keep.size < n) keep.add(String((a as Json).id));
        } else collect(v);
      }
    }
  };
  collect(body);
  const prune = (o: unknown): void => {
    if (Array.isArray(o)) o.forEach(prune);
    else if (o && typeof o === "object") {
      const rec = o as Json;
      for (const [k, v] of Object.entries(rec)) {
        if (k === "alarms" && Array.isArray(v)) rec[k] = v.filter((a) => keep.has(String((a as Json).id)));
        prune(rec[k]);
      }
    }
  };
  prune(body);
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

async function measure(page: Page, path: string, n: number) {
  await page.route(/\/api\/v1\/systems\/[^/?]+\/health(\?.*)?$/, async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: trimAlarms(await res.json(), n) });
  });
  const api = trackApi(page);
  await page.goto(path);
  await expect(page.getByTestId("overview-tab")).toBeVisible();
  if (n > 0) await expect(page.getByTestId("alarm-strip")).toBeVisible();
  else await expect(page.getByTestId("alarm-strip-clear")).toBeVisible();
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
      new Promise<{ components: number | null; map: number | null; mapHeight: number | null; why: number | null; scrollWidth: number; vw: number }>((resolve) => {
        const top = (el: Element | null) => (el ? Math.round(el.getBoundingClientRect().top + scrollY) : null);
        const h = (el: Element | null) => (el ? Math.round(el.getBoundingClientRect().height) : null);
        const sample = () => {
          const components = [...document.querySelectorAll("h2, h3, span, div")].find((e) => e.children.length === 0 && e.textContent?.trim() === "Components");
          const map = document.querySelector('[data-testid="system-map"]');
          const why = document.querySelector('[data-testid="alarm-strip"], [data-testid="alarm-strip-clear"]');
          return { components: top(components ?? null), map: top(map), mapHeight: h(map), why: h(why), scrollWidth: document.documentElement.scrollWidth, vw: innerWidth };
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

    test("the Components section and the map keep their place as alarms open @simulator", async ({ page }) => {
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
      const two = await measure(page, path, 2);

      for (const s of [quiet, one, two]) {
        expect(s.scrollWidth).toBe(s.vw);
        expect(s.components).toBe(quiet.components);
        expect(s.map).toBe(quiet.map);
        expect(s.mapHeight).toBe(quiet.mapHeight);
        expect(s.why).toBe(quiet.why);
      }
    });
  });
}

import { test, expect, devices } from "@playwright/test";

// On a phone the location path keeps its last crumb and its menu button fully
// inside the bar (#2592). Measured in a real browser (jsdom has no layout).
// Skips without the e2e login (make test-e2e).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("the location path on a phone", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  for (const kind of ["components", "systems", "locations"] as const) {
    test(`a ${kind} page keeps its last crumb and menu inside the bar`, async ({ browser }) => {
      const ctx = await browser.newContext({ ...devices["iPhone 13"] });
      const page = await ctx.newPage();
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      // The run's lab starts empty, so the test makes a path long enough to
      // fold: four places deep, with a system or a component in the innermost.
      const stamp = `${kind}-${Date.now()}`;
      const made: { path: string; id: string }[] = [];
      const make = async (path: string, data: Record<string, string>) => {
        const res = await page.request.post(`/api/v1/${path}`, { data });
        expect(res.ok(), `create ${data.name}: ${res.status()}`).toBeTruthy();
        const { id } = (await res.json()) as { id: string };
        made.unshift({ path, id });
        return id;
      };
      try {
        let place = await make("locations", { name: `e2e-trail-${stamp}`, location_type: "campus" });
        for (const type of ["building", "floor", "room"]) {
          place = await make("locations", { name: `e2e-trail-${type}-${stamp}`, location_type: type, parent: place });
        }
        const id =
          kind === "systems" ? await make("systems", { name: `e2e-trail-sys-${stamp}`, location: place })
          : kind === "components" ? await make("components", { name: `e2e-trail-comp-${stamp}`, product: "generic-device", location: place })
          : place;
        await page.goto(`/web/${kind}/${id}`);
        const nav = page.getByTestId("breadcrumb");
        // The path is only the Explore link until the fleet view answers, and on
        // a phone it folds once the full path is in.
        const menu = page.getByRole("button", { name: "Show hidden path" });
        await expect(menu).toBeVisible();
        const navBox = (await nav.boundingBox())!;
        const menuBox = (await menu.boundingBox())!;
        const last = (await nav.getByRole("link").last().boundingBox())!;
        expect(menuBox.x).toBeGreaterThanOrEqual(navBox.x);
        expect(menuBox.x + menuBox.width).toBeLessThanOrEqual(navBox.x + navBox.width + 0.5);
        expect(last.width).toBeGreaterThan(20);
        expect(last.x + last.width).toBeLessThanOrEqual(navBox.x + navBox.width + 0.5);
      } finally {
        for (const { path, id } of made) await page.request.delete(`/api/v1/${path}/${id}`);
        await ctx.close();
      }
    });
  }
});

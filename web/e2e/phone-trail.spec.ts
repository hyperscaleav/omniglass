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
      // A slow runner answers the fleet view late, and the path fills in only then.
      // Hold the answer back so every run behaves like the slow one.
      await page.route("**/views/fleet", async (route) => {
        await new Promise((r) => setTimeout(r, 1000));
        await route.continue();
      });
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      // A row whose path is long enough to fold: the first with a "Show hidden path" menu.
      const list = await (await ctx.request.get(`/api/v1/${kind}?limit=200`)).json();
      // The list read keys its rows by the collection name and each row by `id`;
      // a change to that shape fails here instead of opening a wrong address.
      expect(Array.isArray(list[kind]), `GET /api/v1/${kind} lists its rows under "${kind}"`).toBe(true);
      let found = false;
      for (const item of list[kind]) {
        expect(typeof item.id, `a ${kind} row has an id`).toBe("string");
        await page.goto(`/web/${kind}/${item.id}`);
        const nav = page.getByTestId("breadcrumb");
        await expect(nav).toBeVisible();
        // The path is only the Explore link until the fleet view answers (the page
        // shows a skeleton till then), and on a phone it folds once the full path
        // is in. Count the menu only after the page has its data.
        await expect(page.getByTestId("detail-pending")).toHaveCount(0);
        const menu = page.getByRole("button", { name: "Show hidden path" });
        if ((await menu.count()) === 0) continue;
        found = true;
        const navBox = (await nav.boundingBox())!;
        const menuBox = (await menu.boundingBox())!;
        const links = nav.getByRole("link");
        const last = (await links.last().boundingBox())!;
        expect(menuBox.x).toBeGreaterThanOrEqual(navBox.x);
        expect(menuBox.x + menuBox.width).toBeLessThanOrEqual(navBox.x + navBox.width + 0.5);
        expect(last.width).toBeGreaterThan(20);
        expect(last.x + last.width).toBeLessThanOrEqual(navBox.x + navBox.width + 0.5);
        break;
      }
      await ctx.close();
      // Systems and locations always nest in the seeded fleet, so the fold case
      // must run for them; a component fleet can be all shallow, where the rule
      // itself is pinned in breadcrumb.test.ts.
      if (kind === "components") test.skip(!found, "no seeded component row has a path long enough to fold");
      else expect(found, `a seeded ${kind} row has a path long enough to fold`).toBe(true);
    });
  }
});

import { test, expect, devices } from "@playwright/test";

// A component's tabs stay on one line at every width (#4036), with the time range
// beside them. On a phone they scroll sideways and the active one is in view.
// Measured in a real browser (jsdom has no layout). Skips without the e2e login
// (make test-e2e).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("a component's tab rail", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  for (const view of [
    { name: "a phone", context: { ...devices["iPhone 13"] }, scrolls: true },
    { name: "a desktop", context: { viewport: { width: 1280, height: 900 } }, scrolls: false },
  ]) {
    test(`is one line with the active tab in view on ${view.name}`, async ({ browser }) => {
      const ctx = await browser.newContext(view.context);
      const page = await ctx.newPage();
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      const made = await page.request.post("/api/v1/components", { data: { name: `e2e-rail-${Date.now()}`, product: "generic-device" } });
      expect(made.ok()).toBeTruthy();
      await page.goto(`/web/components/${(await made.json()).id}?tab=relationships`);

      const rail = page.getByTestId("tab-rail");
      const list = rail.getByRole("tablist");
      const inView = async (name: string) => {
        const outer = (await list.boundingBox())!;
        const tab = (await list.getByRole("tab", { name }).boundingBox())!;
        expect(tab.x).toBeGreaterThanOrEqual(outer.x - 0.5);
        expect(tab.x + tab.width).toBeLessThanOrEqual(outer.x + outer.width + 0.5);
      };
      await expect(list.getByRole("tab", { name: "Relationships" })).toHaveAttribute("aria-selected", "true");
      await expect.poll(() => list.evaluate((el) => el.scrollWidth > el.clientWidth)).toBe(view.scrolls);
      await inView("Relationships");
      // One line: every tab at one height, and the time range beside them.
      const tops = await list.getByRole("tab").evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().top)));
      expect(new Set(tops).size).toBe(1);
      const tab = (await list.getByRole("tab", { name: "Relationships" }).boundingBox())!;
      const range = (await page.getByTestId("time-range-trigger").boundingBox())!;
      expect(range.y).toBeLessThan(tab.y + tab.height);
      expect(range.y + range.height).toBeGreaterThan(tab.y);
      // The page itself never scrolls sideways.
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true);
      await list.getByRole("tab", { name: "Overview" }).click();
      await expect(list.getByRole("tab", { name: "Overview" })).toHaveAttribute("aria-selected", "true");
      await inView("Overview");
      await ctx.close();
    });
  }
});

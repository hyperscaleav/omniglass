import { test, expect, devices } from "@playwright/test";

// On a phone the Relationships card keeps its heading and its Add relationship
// button inside it, with the form open too (#3668); on a desktop the button is on
// the heading's line.
// Measured in a real browser (jsdom has no layout). Skips without the e2e login
// (make test-e2e).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("a component's Relationships card", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  for (const view of [
    { name: "a phone", context: { ...devices["iPhone 13"] }, oneLine: false },
    { name: "a desktop", context: { viewport: { width: 1280, height: 900 } }, oneLine: true },
  ]) {
    test(`keeps its heading and button inside the card on ${view.name}`, async ({ browser }) => {
      const ctx = await browser.newContext(view.context);
      const page = await ctx.newPage();
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      // The run's lab starts with no components, so the test makes its own.
      const made = await page.request.post("/api/v1/components", { data: { name: `e2e-dep-${Date.now()}`, product: "generic-device" } });
      expect(made.ok()).toBeTruthy();
      const id = (await made.json()).id as string;
      // With something it relies on, the tab draws the card (#4036).
      const up = await page.request.post("/api/v1/components", { data: { name: `e2e-dep-up-${Date.now()}`, product: "generic-device" } });
      expect(up.ok()).toBeTruthy();
      expect((await page.request.post(`/api/v1/components/${id}/dependencies`, { data: { upstream: (await up.json()).id, kind: "path" } })).ok()).toBeTruthy();
      await page.goto(`/web/components/${id}?tab=relationships`);

      const add = page.getByRole("button", { name: "Add relationship" });
      await expect(add).toBeVisible();
      const card = page.getByTestId("relationships");
      const heading = card.getByText("Relationships", { exact: true });
      const inside = async () => {
        const box = (await card.boundingBox())!;
        for (const el of [heading, add]) {
          const b = (await el.boundingBox())!;
          expect(b.x).toBeGreaterThanOrEqual(box.x);
          expect(b.x + b.width).toBeLessThanOrEqual(box.x + box.width + 0.5);
        }
      };
      await inside();
      // How the two are joined is in sight without scrolling the table.
      const how = (await card.getByText("path through", { exact: true }).boundingBox())!;
      const box = (await card.boundingBox())!;
      expect(how.x + how.width).toBeLessThanOrEqual(box.x + box.width);
      if (view.oneLine) {
        const h = (await heading.boundingBox())!;
        const b = (await add.boundingBox())!;
        expect(Math.abs(h.y + h.height / 2 - (b.y + b.height / 2))).toBeLessThan(4);
      }
      // With the form open the same heading stands over it.
      await add.click();
      await expect(page.getByTestId("relationship-form")).toBeVisible();
      await inside();
      await ctx.close();
    });
  }
});

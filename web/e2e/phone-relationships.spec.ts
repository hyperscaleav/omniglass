import { test, expect, devices } from "@playwright/test";

// On a phone the Relationships heading keeps its count and its Add upstream
// button inside the card (#3668, #3634); on a desktop they stay on the heading's
// line. Measured in a real browser (jsdom has no layout). Skips without the e2e
// login (make test-e2e).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("a component's Relationships heading", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  for (const view of [
    { name: "a phone", context: { ...devices["iPhone 13"] }, oneLine: false },
    { name: "a desktop", context: { viewport: { width: 1280, height: 900 } }, oneLine: true },
  ]) {
    test(`keeps its count and button inside the card on ${view.name}`, async ({ browser }) => {
      const ctx = await browser.newContext(view.context);
      const page = await ctx.newPage();
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      // The run's lab starts with no components, so the test makes its own: a
      // display with a PDU feeding it, so the heading has a count to hold.
      const stamp = Date.now();
      const made = async (name: string) => {
        const r = await page.request.post("/api/v1/components", { data: { name, product: "generic-device" } });
        expect(r.ok()).toBeTruthy();
        return (await r.json()).id as string;
      };
      const display = await made(`e2e-rel-display-${stamp}`);
      const pdu = await made(`e2e-rel-pdu-${stamp}`);
      const related = await page.request.post("/api/v1/relationships", {
        data: { type: "power", upstream: pdu, upstream_instance: "3", downstream: display, downstream_kind: "component" },
      });
      expect(related.ok()).toBeTruthy();
      await page.goto(`/web/components/${display}`);

      const add = page.getByRole("button", { name: "Add upstream" });
      await expect(add).toBeVisible();
      const card = page.getByTestId("relationships");
      const heading = card.getByText("Relationships", { exact: true });
      const count = card.getByText(/\d+ upstream · \d+ downstream/);
      const inside = async () => {
        const box = (await card.boundingBox())!;
        for (const el of [heading, count, add]) {
          const b = (await el.boundingBox())!;
          expect(b.x).toBeGreaterThanOrEqual(box.x);
          expect(b.x + b.width).toBeLessThanOrEqual(box.x + box.width + 0.5);
        }
      };
      await inside();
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

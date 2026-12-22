import { test, expect, type Page } from "@playwright/test";

// A tip opens beside or below what it explains, never over it (#3408). On the
// event rule blade the (i) beside "Last evaluated" used to open above itself and
// cover its own label and the Origin and Status rows. This reads the real
// layout: the open tip's box must not overlap the label of the fact it explains,
// or the (i) itself.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

async function signIn(page: Page) {
  await page.goto("/web/login");
  await page.locator("#login-username").fill(USER as string);
  await page.locator("#login-password").fill(PASSWORD as string);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL((url) => !url.pathname.endsWith("/login"));
}

type Box = { x: number; y: number; width: number; height: number };
const overlaps = (a: Box, b: Box) => a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;

test.describe("tip placement", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  test("a fact's tip on the rule blade does not cover its own label or the facts above", async ({ page }) => {
    await signIn(page);
    await page.goto("/web/event-rules?open=builtin%2Fdisk-nearly-full");
    const blade = page.locator("aside[data-blade]", { hasText: "Disk nearly full" });
    await expect(blade).toBeVisible();

    for (const fact of ["Last evaluated", "Status", "Severity", "Origin"]) {
      const label = blade.getByText(fact, { exact: true }).first();
      const cell = label.locator("xpath=..");
      const trigger = cell.getByRole("button", { name: /^More about/ }).first();
      // Every one of these facts carries a tip: a missing (i) fails here, so the
      // check never passes by skipping what it was meant to measure.
      await expect(trigger, `${fact}: no (i) beside its label`).toBeVisible();
      await trigger.hover();
      const tip = page.getByRole("tooltip");
      await expect(tip).toBeVisible();
      const tipBox = (await tip.boundingBox()) as Box;
      const labelBox = (await label.boundingBox()) as Box;
      const triggerBox = (await trigger.boundingBox()) as Box;
      expect(overlaps(tipBox, labelBox), `${fact}: tip covers its label`).toBe(false);
      expect(overlaps(tipBox, triggerBox), `${fact}: tip covers its (i)`).toBe(false);
      await page.mouse.move(0, 0);
      await expect(tip).toBeHidden();
    }
  });
});

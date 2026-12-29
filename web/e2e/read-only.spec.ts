import { test, expect } from "./lib/test";
import { gotoSettled, settle, signIn } from "./drive.mjs";

// A View as session is read-only (#4252): a button that would change something is
// grey and says why, under the pointer and under the focus. The hover needs a real
// browser: the stylesheet turns pointer events off for a grey button unless ours
// turns them back on, which no jsdom test can see. Its people and alarms are the
// default world's, so make test-e2e runs it on its second lab.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("a read-only session", { tag: "@simulator" }, () => {
  test.skip(!process.env.OG_E2E_SIMULATOR, "needs the default world (run via `make test-e2e`)");
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  test("View as greys a changing button and says why, until it is stopped", async ({ page }) => {
    const writes: string[] = [];
    // The open hint: the last one may still be fading out.
    const tip = page.locator("[role=tooltip][data-expanded]");
    await signIn(page);
    await gotoSettled(page, "/web/users");
    await page.getByRole("row").filter({ hasText: "operator" }).first().click();
    await settle(page);
    await page.getByRole("button", { name: "More actions" }).last().click();
    // It loads the console fresh at Home, as Stop does: be there before going on.
    const home = () => page.waitForURL((u) => /^\/web\/?$/.test(u.pathname), { waitUntil: "load" });
    await Promise.all([home(), page.getByRole("button", { name: "View as", exact: true }).click()]);
    await expect(page.getByTestId("impersonation-banner")).toBeVisible();

    await gotoSettled(page, "/web/alarms");
    page.on("request", (r) => {
      if (r.method() !== "GET" && !r.url().includes("/views")) writes.push(`${r.method()} ${r.url()}`);
    });
    const ack = page.getByRole("button", { name: /^Acknowledge / }).first();
    const reason = "Read-only while you view as Operator";
    await expect(ack).toHaveAttribute("aria-disabled", "true");
    await expect(ack).toHaveAccessibleDescription(reason);

    const at = (await ack.boundingBox())!;
    const before = page.url();
    await page.mouse.move(at.x + at.width / 2, at.y + at.height / 2, { steps: 3 });
    await expect(tip).toContainText(reason);
    await page.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
    expect(page.url()).toBe(before);
    await page.mouse.move(0, 0);
    await expect(tip).toHaveCount(0);
    // Away and back by the keyboard: it is still a tab stop.
    await page.keyboard.press("Tab");
    await page.keyboard.press("Shift+Tab");
    await expect(ack).toBeFocused();
    await expect(tip).toContainText(reason);
    await page.keyboard.press("Enter");
    expect(writes).toEqual([]);

    // Stop always works: coming up past the bell, whose hint opens over it, as well.
    const stop = page.getByRole("button", { name: "Stop", exact: true });
    const [bell, end] = [(await page.getByRole("link", { name: /^Inbox/ }).boundingBox())!, (await stop.boundingBox())!];
    await page.mouse.move(bell.x + bell.width / 2, bell.y + bell.height / 2, { steps: 3 });
    await expect(tip).toContainText("Inbox");
    await page.mouse.move(end.x + end.width / 2, end.y + end.height / 2, { steps: 12 });
    await Promise.all([home(), page.mouse.click(end.x + end.width / 2, end.y + end.height / 2)]);
    await expect(page.getByTestId("impersonation-banner")).toHaveCount(0);
    await gotoSettled(page, "/web/alarms");
    await expect(ack).not.toHaveAttribute("aria-disabled");
  });
});

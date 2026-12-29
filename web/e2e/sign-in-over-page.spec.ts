import type { Page } from "@playwright/test";
import { test, expect } from "./lib/test";
import { gotoSettled, signIn } from "./drive.mjs";

// A session that ends while somebody is typing asks them to sign in over the
// page (#4194, ADR-4194). The component tests hold the rules; this holds what only
// a real browser does: which of two open dialogs a screen reader is given, where
// the focus goes, and whether a page's own "leave?" question stops a fresh load.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("a session that ends over a half-filled form", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  // Opens New vendor, types a name, ends the session and presses Create.
  async function endWhileTyping(page: Page, name: string, at: { here?: boolean } = {}) {
    if (!at.here) {
      await signIn(page, { user: USER, password: PASSWORD });
      await gotoSettled(page, "/web/vendors");
    }
    await page.getByRole("button", { name: "New vendor" }).click();
    const form = page.getByRole("dialog", { name: "New vendor" });
    await form.locator("input").first().fill(name);
    const out = await page.evaluate(async () => (await fetch("/api/v1/auth/logout", { method: "POST" })).status);
    expect(out).toBe(204);
    await form.getByRole("button", { name: /^Create/ }).click();
    const box = page.getByTestId("sign-in-box");
    await expect(box).toBeVisible();
    return { form, box };
  }
  async function signInOver(page: Page, user: string, password: string) {
    await page.locator("#login-username").fill(user);
    await page.locator("#login-password").fill(password);
    await page.keyboard.press("Enter");
  }

  test("the same person signs in over it and saves", async ({ page }) => {
    const name = `Over the page ${Date.now()}`;
    const { form, box } = await endWhileTyping(page, name);
    await expect(page.locator("#login-username")).toBeFocused();
    await expect(page.locator("#root")).toHaveAttribute("inert", "");
    expect(await box.evaluate((el) => !!el.closest("[inert], [aria-hidden='true']"))).toBe(false);
    for (let i = 0; i < 8; i++) await page.keyboard.press("Tab");
    expect(await box.evaluate((el) => el.contains(document.activeElement))).toBe(true);
    await page.keyboard.press("Escape");
    await expect(box).toBeVisible();

    await signInOver(page, USER!, PASSWORD!);
    await expect(box).toHaveCount(0);
    expect(new URL(page.url()).pathname).toBe("/web/vendors");
    await expect(form.locator("input").first()).toHaveValue(name);
    await expect(form.getByRole("alert")).toContainText("this was not saved. Try again.");
    const made = page.waitForResponse((r) => r.request().method() === "POST" && r.url().endsWith("/api/v1/vendors"));
    await form.getByRole("button", { name: /^Create/ }).click();
    expect((await made).ok()).toBe(true);
    await expect(form).toHaveCount(0);
    const { namespace, id } = (await (await made).json()) as { namespace: string; id: string };
    expect((await page.request.delete(`/api/v1/vendors/${namespace}/${id}`)).ok()).toBe(true);
  });

  test("Back under the box leaves the page and the typing in place", async ({ page }) => {
    await signIn(page, { user: USER, password: PASSWORD });
    await gotoSettled(page, "/web/products");
    await page.getByRole("link", { name: /^Vendors/ }).first().click();
    await page.waitForURL((u) => u.pathname === "/web/vendors");
    const { form, box } = await endWhileTyping(page, "Still here", { here: true });
    // Further back is another page load, which only the browser can ask about. Stay.
    let asked = 0;
    page.on("dialog", (d) => {
      asked++;
      void d.dismiss();
    });
    await page.evaluate(() => history.back());
    await expect.poll(() => new URL(page.url()).pathname).toBe("/web/vendors");
    expect(asked).toBe(0);
    await page.evaluate(() => {
      history.back();
      history.back();
      history.back();
    });
    await expect.poll(() => asked).toBeGreaterThan(0);
    await expect.poll(() => new URL(page.url()).pathname).toBe("/web/vendors");
    await expect(box).toBeVisible();
    await expect(page.getByText("Discard your unsaved changes?")).toHaveCount(0);
    await signInOver(page, USER!, PASSWORD!);
    await expect(box).toHaveCount(0);
    expect(new URL(page.url()).pathname).toBe("/web/vendors");
    await expect(form.locator("input").first()).toHaveValue("Still here");
  });

  test("a sign-out stops the other tab, and signing in again there gives it back", async ({ page, context }) => {
    await signIn(page, { user: USER, password: PASSWORD });
    await gotoSettled(page, "/web/vendors");
    await page.getByRole("button", { name: "New vendor" }).click();
    const form = page.getByRole("dialog", { name: "New vendor" });
    await form.locator("input").first().fill("In the first tab");
    const box = page.getByTestId("sign-in-box");
    const tab = await context.newPage();
    await gotoSettled(tab, "/web/vendors");
    // Nothing the first tab asks from here on may go out, so no refusal tells it.
    const sent: string[] = [];
    let out = false;
    page.on("request", (r) => {
      if (out && r.url().includes("/api/v1/") && !r.url().includes("/auth/")) sent.push(r.url());
    });
    await tab.getByRole("button", { name: "Sign out" }).click();
    await tab.waitForURL((u) => u.pathname.endsWith("/login"));
    await expect(box).toBeVisible();
    out = true;
    // The answer that says who signed in is lost: the first tab stays stopped.
    await tab.route("**/api/v1/auth/me", (r) => r.abort());
    await signInOver(tab, USER!, PASSWORD!);
    await expect(tab.getByRole("alert")).toContainText("could not be reached");
    await expect(box).toBeVisible();
    expect(sent).toEqual([]);
    await tab.unroute("**/api/v1/auth/me");
    out = false;
    await signInOver(tab, USER!, PASSWORD!);
    await expect(box).toHaveCount(0);
    await expect(form.locator("input").first()).toHaveValue("In the first tab");
  });

  test("somebody else gets the page fresh, and no question stops it", async ({ page, browser, baseURL }) => {
    const other = `e2e-other-${Date.now()}`;
    const password = "Other-pass-4194-xyz";
    const t0 = Date.now();
    const log: string[] = [];
    const note = (m: string) => log.push(`${Date.now() - t0}ms ${m}`);
    page.on("request", (r) => r.url().includes("/api/") && note(`> ${r.method()} ${r.url()}`));
    page.on("response", (r) => r.url().includes("/api/") && note(`< ${r.status()} ${r.url()}`));
    page.on("requestfailed", (r) => note(`x ${r.url()} ${r.failure()?.errorText}`));
    page.on("console", (m) => note(`console ${m.type()} ${m.text()}`));
    page.on("pageerror", (e) => note(`pageerror ${e.message}`));
    page.on("framenavigated", (f) => f === page.mainFrame() && note(`navigated ${f.url()}`));
    page.on("load", () => note("load"));
    const dog = setTimeout(async () => {
      const state = await page
        .evaluate(() => ({
          url: location.href,
          ready: document.readyState,
          focus: document.activeElement?.outerHTML.slice(0, 200),
          inputs: [...document.querySelectorAll<HTMLInputElement>("input")].map((i) => `${i.id}=${i.value} disabled=${i.disabled}`),
          body: document.body.innerText.slice(0, 1500),
        }))
        .catch((e) => String(e));
      console.log(`DIAG STUCK\n${log.join("\n")}\n${JSON.stringify(state, null, 1)}`);
    }, 20_000);
    note("start");
    const admin = await browser.newContext({ baseURL });
    const desk = await admin.newPage();
    await signIn(desk, { user: USER, password: PASSWORD });
    const made = await desk.request.post("/api/v1/users", { data: { username: other, label: "E2E Other", password } });
    expect(made.ok()).toBeTruthy();
    const id = ((await made.json()) as { id: string }).id;
    try {
      note("user made");
      const { form } = await endWhileTyping(page, "Not for them");
      note("box up");
      let asked = 0;
      page.on("dialog", (d) => {
        asked++;
        void d.accept();
      });
      await page.evaluate(() => window.addEventListener("beforeunload", (e) => e.preventDefault()));
      const saves: string[] = [];
      page.on("request", (r) => {
        if (r.url().endsWith("/api/v1/vendors") && r.method() === "POST") saves.push(r.url());
      });
      const loaded = page.waitForEvent("load");
      await signInOver(page, other, password);
      note("entered");
      await loaded;
      note("loaded");
      await expect(form).toHaveCount(0);
      expect(asked).toBe(0);
      expect(saves).toEqual([]);
    } finally {
      clearTimeout(dog);
      await desk.request.delete(`/api/v1/users/${id}`);
      await admin.close();
    }
  });

  test("a person who signs out goes to the sign-in page, with no box", async ({ page }) => {
    await signIn(page, { user: USER, password: PASSWORD });
    await gotoSettled(page, "/web/vendors");
    await page.getByRole("button", { name: "Sign out" }).click();
    await page.waitForURL((u) => u.pathname.endsWith("/login"));
    await expect(page.getByTestId("sign-in-box")).toHaveCount(0);
  });
});

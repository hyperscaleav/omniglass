import type { BrowserContext, Page } from "@playwright/test";
import { test, expect } from "./lib/test";
import { gotoSettled, signIn } from "./drive.mjs";

// What one tab does to the others (#4254): a sign-in that gets no answer must
// not stop them, and a tab whose typing is lost to View as or Act as says so.
// The component tests hold the rules; this holds what only a real browser does:
// tabs that share storage, and an event that reaches them after the write.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("what one tab does to the others", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  // A tab of the signed-in browser with a half-filled New vendor form.
  async function typing(page: Page, name: string) {
    await gotoSettled(page, "/web/vendors");
    await page.getByRole("button", { name: "New vendor" }).click();
    const form = page.getByRole("dialog", { name: "New vendor" });
    await form.locator("input").first().fill(name);
    return form.locator("input").first();
  }
  // A sign-in page that was open before anybody signed in.
  async function oldSignInPage(context: BrowserContext) {
    const tab = await context.newPage();
    await tab.goto("/web/login");
    await expect(tab.locator("#login-username")).toBeVisible();
    return tab;
  }
  async function submit(tab: Page) {
    await tab.locator("#login-username").fill(USER!);
    await tab.locator("#login-password").fill(PASSWORD!);
    await tab.getByRole("button", { name: "Sign in", exact: true }).click();
  }

  const unreachable = [
    ["the server cannot be reached", async (tab: Page) => tab.context().setOffline(true)],
    ["the server answers 503", async (tab: Page) => tab.route("**/api/v1/auth/login", (r) => r.fulfill({ status: 503, body: "<html>down</html>", contentType: "text/html" }))],
    ["the answer never arrives", async (tab: Page) => tab.route("**/api/v1/auth/login", (r) => r.abort("connectionreset"))],
  ] as const;
  for (const [why, cut] of unreachable) {
    test(`a sign-in where ${why} does not stop the other tabs, tried twice`, async ({ page, context }) => {
      const old = await oldSignInPage(context);
      await signIn(page, { user: USER, password: PASSWORD });
      const field = await typing(page, "Kept in tab A");
      const third = await context.newPage();
      const other = await typing(third, "Kept in tab C");
      await cut(old);
      for (let i = 0; i < 2; i++) {
        await submit(old);
        await expect(old.getByRole("alert")).toContainText("could not be reached");
      }
      for (const tab of [page, third]) await expect(tab.getByTestId("sign-in-box")).toHaveCount(0);
      await expect(field).toHaveValue("Kept in tab A");
      await expect(other).toHaveValue("Kept in tab C");
      await context.setOffline(false);
    });
  }

  test("a wrong password does not stop the other tab either", async ({ page, context }) => {
    const old = await oldSignInPage(context);
    await signIn(page, { user: USER, password: PASSWORD });
    const field = await typing(page, "Still mine");
    await old.locator("#login-username").fill(USER!);
    await old.locator("#login-password").fill("not the password");
    await old.getByRole("button", { name: "Sign in", exact: true }).click();
    await expect(old.getByRole("alert")).toContainText("Invalid username or password");
    await expect(page.getByTestId("sign-in-box")).toHaveCount(0);
    await expect(field).toHaveValue("Still mine");
  });

  // Tab A is signed in by a stored token alone, so losing it ends the session.
  for (const [why, cut] of [
    ["is refused", async (_tab: Page) => {}],
    ["gets no answer", async (tab: Page) => tab.route("**/api/v1/auth/me", (r) => r.abort("connectionreset"))],
  ] as const) {
    test(`a token sign-in that ${why} leaves a tab signed in by a token alone`, async ({ page, context, browser, baseURL }) => {
      const minting = await browser.newContext({ baseURL });
      const owner = await minting.newPage();
      await signIn(owner, { user: USER, password: PASSWORD });
      const made = await owner.request.post("/api/v1/auth/me/tokens", { data: { description: "e2e other tabs", ttl_days: 1 } });
      expect(made.ok()).toBeTruthy();
      const { token } = (await made.json()) as { token: string };
      await minting.close();
      const useToken = async (tab: Page, value: string) => {
        await tab.getByRole("button", { name: "Use a bearer token instead" }).click();
        await tab.locator("#login-token").fill(value);
        await tab.getByRole("button", { name: "Sign in", exact: true }).click();
      };
      const old = await oldSignInPage(context);
      await page.goto("/web/login");
      await useToken(page, token);
      await page.waitForURL((u) => !u.pathname.endsWith("/login"));
      const field = await typing(page, "Kept by its token");
      await cut(old);
      await useToken(old, "ogp_not_a_token");
      await expect(old.getByRole("alert")).toBeVisible();
      await expect(page.getByTestId("sign-in-box")).toHaveCount(0);
      await expect(field).toHaveValue("Kept by its token");
      expect(await page.evaluate(() => localStorage.getItem("og-token"))).toBe(token);
    });
  }

  test("a slow sign-in that fails in two tabs at once gives the first tab back", async ({ page, context }) => {
    const olds = [await oldSignInPage(context), await oldSignInPage(context)];
    await signIn(page, { user: USER, password: PASSWORD });
    const field = await typing(page, "Waited it out");
    const fail: (() => Promise<void>)[] = [];
    for (const old of olds) {
      await old.route("**/api/v1/auth/login", (r) => void fail.push(() => r.abort("connectionreset")));
      await submit(old);
    }
    await expect.poll(() => fail.length).toBe(2);
    await fail[0]!();
    await expect(olds[0]!.getByRole("alert")).toContainText("could not be reached");
    // One is still out, so the first tab still waits.
    await expect(page.getByTestId("sign-in-box")).toBeVisible();
    await fail[1]!();
    await expect(page.getByTestId("sign-in-box")).toHaveCount(0);
    await expect(field).toHaveValue("Waited it out");
  });

  test("somebody else signing in still reaches the other tabs, and no tab says Act as", async ({ page, context }) => {
    const old = await oldSignInPage(context);
    await signIn(page, { user: USER, password: PASSWORD });
    const name = `e2e-else-${Date.now()}`;
    const password = "Other-pass-4254-xyz";
    const made = await page.request.post("/api/v1/users", { data: { username: name, label: "E2E Else", password } });
    expect(made.ok()).toBeTruthy();
    const id = ((await made.json()) as { id: string }).id;
    try {
      await typing(page, "Not for them");
      const loaded = page.waitForEvent("load");
      await old.locator("#login-username").fill(name);
      await old.locator("#login-password").fill(password);
      await old.getByRole("button", { name: "Sign in", exact: true }).click();
      await loaded;
      await expect(page.getByRole("dialog", { name: "New vendor" })).toHaveCount(0);
      await expect(page.getByText("Another tab started")).toHaveCount(0);
    } finally {
      await signIn(old, { user: USER, password: PASSWORD });
      await old.request.delete(`/api/v1/users/${id}`);
    }
  });

  test("Act as, Stop and Sign out that get no answer leave the other tab alone", async ({ page, context }) => {
    await signIn(page, { user: USER, password: PASSWORD });
    const name = `e2e-cut-${Date.now()}`;
    const made = await page.request.post("/api/v1/users", { data: { username: name, label: "E2E Cut", password: "Other-pass-4254-xyz" } });
    expect(made.ok()).toBeTruthy();
    const id = ((await made.json()) as { id: string }).id;
    try {
      const field = await typing(page, "Nothing happened");
      const admin = await context.newPage();
      await gotoSettled(admin, `/web/users?open=${id}`);
      let loads = 0;
      page.on("load", () => loads++);
      for (const path of ["**:impersonate", "**/auth/logout"]) await admin.route(path, (r) => r.abort("connectionreset"));
      await admin.getByRole("button", { name: "More actions" }).click();
      await admin.getByRole("button", { name: "Act as", exact: true }).click();
      await expect(admin.getByText("Act as did not start")).toBeVisible();
      await gotoSettled(admin, "/web/vendors");
      await admin.getByRole("button", { name: "Sign out" }).click();
      await expect(admin.getByText("Sign-out did not finish")).toBeVisible();
      await expect(page.getByTestId("sign-in-box")).toHaveCount(0);
      await expect(field).toHaveValue("Nothing happened");
      expect(loads).toBe(0);
    } finally {
      await page.request.delete(`/api/v1/users/${id}`);
    }
  });

  test("a sign-out still reaches every tab", async ({ page, context }) => {
    await signIn(page, { user: USER, password: PASSWORD });
    await typing(page, "Stays under the box");
    const second = await context.newPage();
    await gotoSettled(second, "/web/products");
    const third = await context.newPage();
    await gotoSettled(third, "/web/vendors");
    await third.getByRole("button", { name: "Sign out" }).click();
    await third.waitForURL((u) => u.pathname.endsWith("/login"));
    for (const tab of [page, second]) await expect(tab.getByTestId("sign-in-box")).toBeVisible();
  });

  // Another tab starts and stops View as and Act as on somebody.
  for (const mode of ["Act as", "View as"] as const) {
    test(`${mode} in another tab: the tab with typing says so, the others say nothing`, async ({ page, context }) => {
      await signIn(page, { user: USER, password: PASSWORD });
      const name = `e2e-${mode.replace(" ", "-").toLowerCase()}-${Date.now()}`;
      const made = await page.request.post("/api/v1/users", { data: { username: name, label: "E2E Target", password: "Other-pass-4254-xyz" } });
      expect(made.ok()).toBeTruthy();
      const id = ((await made.json()) as { id: string }).id;
      try {
        await typing(page, "Lost in tab A");
        const quiet = await context.newPage();
        await gotoSettled(quiet, "/web/vendors");
        const admin = await context.newPage();
        await gotoSettled(admin, `/web/users?open=${id}`);
        const reloaded = [page.waitForEvent("load"), quiet.waitForEvent("load")];
        await admin.getByRole("button", { name: "More actions" }).click();
        await admin.getByRole("button", { name: mode, exact: true }).click();
        await Promise.all(reloaded);
        const said = `Another tab started ${mode}, so what you typed here was not saved.`;
        await expect(page.getByText(said)).toBeVisible();
        await expect(quiet.getByRole("button", { name: "Stop", exact: true })).toBeVisible();
        await expect(quiet.getByText(said)).toHaveCount(0);
        // Once: a refresh does not say it again.
        await page.reload();
        await expect(page.getByRole("button", { name: "Stop", exact: true })).toBeVisible();
        await expect(page.getByText(said)).toHaveCount(0);
        // Stopping reaches both, and says nothing about typing.
        const back = [page.waitForEvent("load"), quiet.waitForEvent("load")];
        await admin.getByRole("button", { name: "Stop", exact: true }).click();
        await Promise.all(back);
        await expect(page.getByRole("button", { name: "Stop", exact: true })).toHaveCount(0);
        await expect(page.getByText(said)).toHaveCount(0);
      } finally {
        await page.request.delete(`/api/v1/users/${id}`);
      }
    });
  }
});

import { test, expect, type Locator } from "@playwright/test";
import { signIn } from "./drive.mjs";
import { gotoSettled } from "./settle.mjs";

// A correlation rule written in the console groups the next alarm it fits
// (#3759). Tagged @simulator: a simulated power conditioner feeds a video bar,
// and unplugging both raises the two alarms. The shipped rule that would group
// them is switched off first, so the rule written here is the one that does.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;
const SIMULATOR = process.env.OG_E2E_SIMULATOR;

const FEED = "hq-divisible-conference-1-power-1";
const FED = "hq-divisible-conference-1-video-bar-1";
const SHIPPED = "upstream-power-lost";
const LINK_NAME = "e2e-linked";
const LINK_LABEL = "E2E linked";
const NAME = "e2e-power-feed";
const LABEL = "E2E power feed";

// The switch's own input sits under the control a person clicks.
const knob = (input: Locator) => input.locator("xpath=following-sibling::*[1]");

test.describe("correlation rules @simulator", () => {
  test.skip(!USER || !PASSWORD || !SIMULATOR, "needs the seeded lab (run via `make test-e2e`)");

  test("write a rule, preview it, turn it on, and the next alarm is grouped", async ({ page }) => {
    test.setTimeout(420_000);
    await signIn(page);
    const api = async (method: string, path: string, data?: unknown) => {
      const r = await page.request.fetch(`/api/v1${path}`, { method, data, headers: { "sec-fetch-site": "same-origin" } });
      expect(r.ok(), `${method} ${path}: ${r.status()} ${await r.text()}`).toBeTruthy();
      return r.status() === 204 ? undefined : r.json();
    };
    const plug = async (component: string, unplugged: boolean) => {
      const now = await api("GET", `/components/${component}/impairment`);
      const { $schema: _schema, ...fields } = now.impairment ?? now;
      await api("PUT", `/components/${component}/impairment`, { ...fields, unplugged });
    };
    const openAlarm = async () =>
      ((await api("GET", `/components/${FED}/alarms`)).alarms as { id: string; message: string; cleared_at?: string; caused?: boolean; cause?: { rule?: string }; related?: { rule: string }[] }[]).find(
        (a) => !a.cleared_at && a.message === "Reachability lost",
      );

    // Start as a fresh lab does, whatever an earlier run left.
    const restore = async () => {
      await plug(FED, false);
      await plug(FEED, false);
      const rules = (await api("GET", "/correlation-rules")).correlation_rules as { name: string; enabled: boolean }[];
      for (const name of [NAME, LINK_NAME]) if (rules.some((r) => r.name === name)) await api("DELETE", `/correlation-rules/local/${name}`);
      if (!rules.find((r) => r.name === SHIPPED)?.enabled) await api("PATCH", `/correlation-rules/builtin/${SHIPPED}`, { enabled: true });
    };
    await restore();

    try {
      await gotoSettled(page, "/web/correlation-rules");
      await knob(page.getByRole("switch", { name: "Upstream power lost on" })).click();
      const off = page.getByRole("alertdialog");
      await expect(off.getByTestId("correlation-preview")).toBeVisible();
      await off.getByRole("button", { name: "Turn off" }).click();
      await expect(off).toBeHidden();

      // The two boxes: the events upstream, the connection, the events
      // downstream. The sentence says the rule back before it is saved.
      const add = async (box: "upstream" | "downstream", event = "Reachability lost") => {
        await form.getByRole("combobox", { name: `Add an event to the ${box} box` }).fill(event);
        await page.getByRole("option", { name: new RegExp(`^${event}`) }).click();
      };
      const form = page.getByRole("dialog").filter({ hasText: "Related to" });
      await page.getByRole("button", { name: "New correlation rule" }).click();
      // The type comes first, and the expression field offers its words on a click.
      await form.getByRole("radio", { name: "Caused by" }).check();
      await form.getByRole("textbox", { name: "Expression" }).click();
      await expect(page.getByRole("option", { name: /^related_event\.product/ })).toBeVisible();
      await page.keyboard.press("Escape");
      await expect(page.getByRole("listbox")).toBeHidden();
      await expect(form).toBeVisible();
      // The example the empty field shows passes both checks.
      const expression = form.getByRole("textbox", { name: "Expression" });
      await expression.fill('event.value["battery-charge"] < 0.1');
      await expect(form.getByRole("list", { name: "Checks" })).toHaveText("It compilesIt returns true or false");
      await expression.fill("");
      await expression.blur();
      await add("upstream");
      await add("upstream", "Lamp out");
      await add("downstream");
      await add("downstream", "Lamp out");
      await form.getByRole("checkbox", { name: "AC power", exact: true }).check();
      await expect(form.getByTestId("correlation-sentence")).toHaveText(
        "Reachability lost or Lamp out on a power source is the root alarm. Reachability lost or Lamp out on a device it powers is grouped under it, when they are within 10 minutes.",
      );
      await form.getByLabel("Label", { exact: true }).fill(LABEL);
      await form.getByLabel("Name", { exact: true }).fill(NAME);
      await form.getByRole("button", { name: "Preview on your alarms" }).click();
      await expect(form.getByTestId("correlation-preview")).toBeVisible();
      await form.getByRole("button", { name: "Create rule" }).click();

      // A rule just made opens beside the list, off.
      const on = page.locator("aside[data-blade]").getByRole("switch", { name: `${LABEL} on` });
      await expect(on).not.toBeChecked();
      await knob(on).click();
      const turnOn = page.getByRole("alertdialog");
      await expect(turnOn.getByTestId("correlation-preview")).toBeVisible();
      await turnOn.getByRole("button", { name: "Turn on" }).click();
      await expect(turnOn).toBeHidden();

      await plug(FEED, true);
      // A Related to rule for the same two alarms: it links them and groups nothing.
      await gotoSettled(page, "/web/correlation-rules");
      await page.getByRole("button", { name: "New correlation rule" }).click();
      await form.getByRole("radio", { name: "Related to" }).check();
      await add("upstream");
      await add("downstream");
      await form.getByRole("checkbox", { name: "Same system" }).check();
      await form.getByLabel("Label", { exact: true }).fill(LINK_LABEL);
      await form.getByLabel("Name", { exact: true }).fill(LINK_NAME);
      await form.getByRole("button", { name: "Create rule" }).click();
      const linkOn = page.locator("aside[data-blade]").getByRole("switch", { name: `${LINK_LABEL} on` });
      await knob(linkOn).click();
      const confirm = page.getByRole("alertdialog");
      await expect(confirm.getByTestId("links-only")).toBeVisible();
      await confirm.getByRole("button", { name: "Turn on" }).click();
      await expect(confirm).toBeHidden();

      await plug(FED, true);
      await expect
        .poll(async () => (await openAlarm())?.cause?.rule, { timeout: 300_000, message: "the video bar alarm is grouped by the new rule", intervals: [3_000] })
        .toBe(NAME);

      await gotoSettled(page, "/web/alarms");
      const alarm = (await openAlarm())!;
      await gotoSettled(page, `/web/alarms?open=${alarm.id}`);
      await expect(page.getByTestId("alarm-rule")).toContainText(LABEL);
      // The links are made on the server's next pass.
      await expect
        .poll(async () => (await openAlarm())?.related?.map((r) => r.rule), { timeout: 60_000, intervals: [2_000] })
        .toContain(LINK_NAME);
      await gotoSettled(page, `/web/alarms?open=${alarm.id}`);
      await expect(page.getByTestId("related")).toContainText(`through ${LINK_LABEL}`);
    } finally {
      await restore();
    }
  });
});

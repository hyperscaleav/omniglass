import { test, expect } from "@playwright/test";
import { signIn } from "./drive.mjs";

// The calc rule form's Key field shows all of its words (#3915). Measured in a
// real browser, since jsdom has no layout: an input clips what does not fit and
// says nothing.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

for (const [label, viewport] of [["desktop", { width: 1440, height: 900 }], ["phone", { width: 390, height: 844 }]] as const) {
  test(`the calc rule form's Key field fits its placeholder, ${label}`, async ({ page }) => {
    test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");
    await page.setViewportSize(viewport);
    await signIn(page, { user: USER as string, password: PASSWORD as string });
    await page.goto("/web/calc-rules");
    await page.getByRole("button", { name: "New rule" }).click();
    const key = page.getByRole("combobox", { name: "Input 1 key", exact: true });
    await expect(key).toBeVisible();
    // What the field says before a key is chosen, against the room its padding
    // leaves for it (a select's padding holds its arrow).
    const [says, words, room] = await key.evaluate((el: HTMLInputElement | HTMLSelectElement) => {
      const text = el instanceof HTMLSelectElement ? el.options[el.selectedIndex].text : el.placeholder;
      const style = getComputedStyle(el);
      const pen = document.createElement("canvas").getContext("2d")!;
      pen.font = style.font;
      return [text, pen.measureText(text).width, el.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)] as const;
    });
    expect(says, "the field says what to do").not.toBe("");
    expect(words, `"${says}" is wider than the field`).toBeLessThanOrEqual(room);
  });
}

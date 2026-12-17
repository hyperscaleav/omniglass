import { chromium } from "@playwright/test";
const base = process.env.LAB_HOST_URL;
const out = process.env.OUT;
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1280, height: 1100 } });
await page.goto(base + "/web/login");
await page.locator("#login-username").fill("dev");
await page.locator("#login-password").fill("dev");
await page.locator("#login-password").press("Enter");
await page.waitForURL((url) => !url.pathname.endsWith("/login"));
for (const [name, path] of [["codec-missing", "/components/01a284d5-a070-7133-b61c-eda52d87c36c"], ["platform-missing", "/components/01a284d5-a093-7acf-98cb-5eaea0faa75c"]]) {
  await page.goto(base + "/web" + path);
  await page.getByTestId("relationships").waitFor({ timeout: 30000 });
  await page.waitForTimeout(1500);
  await page.getByTestId("relationships").scrollIntoViewIfNeeded();
  await page.screenshot({ path: `${out}/${name}-page.png`, fullPage: true });
  await page.getByTestId("relationships").screenshot({ path: `${out}/${name}-panel.png` });
}
await browser.close();

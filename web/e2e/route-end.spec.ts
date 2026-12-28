import { createServer } from "node:http";
import { readFileSync, readdirSync } from "node:fs";
import type { AddressInfo } from "node:net";
import { fileURLToPath } from "node:url";
import { test, expect } from "./lib/test";

// A page can ask for a routed read again as its test ends. A callback still
// waiting in route.fetch() then threw "Test ended" outside any test, and the run
// failed with every test passed (#4121). Needs no lab: the server is its own.
test("a routed read still open when the test ends does not fail the run", async ({ page }) => {
  let asked = () => {};
  const reached = new Promise<void>((resolve) => (asked = resolve));
  const server = createServer((req, res) => {
    if (req.url !== "/slow") return res.writeHead(200, { "content-type": "text/html" }).end("<p>page</p>");
    asked();
    setTimeout(() => res.end("done"), 500);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  server.unref();
  await page.route("**/slow", async (route) => route.fulfill({ response: await route.fetch() }));
  await page.goto(`http://127.0.0.1:${(server.address() as AddressInfo).port}/`);
  await page.evaluate(() => void fetch("/slow"));
  // The test ends here, with the server holding the answer back.
  await reached;
});

// The wait lives in one shared test, so a spec that routes must take it.
test("every spec that routes requests uses the shared test", () => {
  const dir = fileURLToPath(new URL(".", import.meta.url));
  const missed = readdirSync(dir)
    .filter((f) => f.endsWith(".spec.ts"))
    .filter((f) => {
      const src = readFileSync(dir + f, "utf8");
      return /\.route(FromHAR|WebSocket)?\(/.test(src) && !/import \{[^}]*\btest\b[^}]*\} from "\.\/lib\/test"/.test(src);
    });
  expect(missed).toEqual([]);
});

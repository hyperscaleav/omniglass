import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { chromium, expect, test, type LaunchOptions } from "@playwright/test";
import { browserOptions } from "./sandbox.mjs";

// The browser that opens a sandbox's console (#3945) runs that console's
// scripts, which are the unapproved build's. This is what they could reach with
// it: a page at one address tries another port of this machine by every way a
// page has. The plain browser is the control, so a way that never works here
// proves nothing.

const listen = async (seen: string[], page = "") => {
  const s: Server = createServer((req, res) => {
    seen.push(req.url ?? "");
    res.setHeader("content-type", "text/html");
    res.end(page);
  });
  s.on("upgrade", (req, socket) => {
    seen.push(req.url ?? "");
    socket.destroy();
  });
  await new Promise<void>((r) => s.listen(0, "127.0.0.1", r));
  return { s, url: `http://127.0.0.1:${(s.address() as AddressInfo).port}` };
};

const tries = async (launch: LaunchOptions, console_: string, other: string) => {
  const browser = await chromium.launch(launch);
  try {
    const page = await browser.newPage();
    const status = await page.goto(`${console_}/web`).then((r) => r?.status());
    await page.evaluate(async (to) => {
      const quiet = (p: Promise<unknown>) => p.catch(() => undefined);
      await quiet(fetch(`${to}/fetch`, { mode: "no-cors" }));
      await quiet(new Promise((r) => Object.assign(new Image(), { onload: r, onerror: r, src: `${to}/img` })));
      await quiet(new Promise((r) => { const w = new WebSocket(`${to.replace("http", "ws")}/ws`); w.onclose = r; }));
      navigator.sendBeacon(`${to}/beacon`);
      const f = document.createElement("iframe");
      f.src = `${to}/frame`;
      document.body.append(f);
      await new Promise((r) => setTimeout(r, 1000));
    }, other);
    await page.goto(`${other}/navigate`).catch(() => undefined);
    return status;
  } finally {
    await browser.close();
  }
};

test("a sandbox's console reaches nothing but itself from the browser that opens it", async () => {
  const hits: string[] = [];
  const other = await listen(hits);
  const own = await listen([], "<body>the console</body>");
  try {
    await tries({}, own.url, other.url);
    expect(new Set(hits)).toEqual(new Set(["/fetch", "/img", "/ws", "/beacon", "/frame", "/navigate"]));
    hits.length = 0;
    const status = await tries(browserOptions(own.url, { LAB_SANDBOX: "box" }), own.url, other.url);
    expect(status, "the console itself still answers").toBe(200);
    expect(hits).toEqual([]);
  } finally {
    other.s.close();
    own.s.close();
  }
});

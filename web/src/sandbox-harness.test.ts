import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { describe, expect, it } from "vitest";
import { browserOptions, cliCommand, consoleFetch } from "../e2e/sandbox.mjs";

// A sandbox (#3945) holds a build nobody has approved, so what a walkthrough
// runs for it runs in the container. Driven for real by the lab's integration
// test (sandbox_integration_test.go) and web/e2e/sandbox-browser.spec.ts.
const sandbox = { PATH: "/bin", OG_TOKEN: "t0ken", LAB_SANDBOX: "box", LAB_SANDBOX_USER: "65532:65532" };

describe("a cli step's command", () => {
  it("runs in the sandbox as its unprivileged user, one argument no shell here reads", () => {
    const run = "omniglass system list; $(touch /tmp/here)";
    const c = cliCommand("http://127.0.0.1:1", run, sandbox);
    expect(c.file).toBe("docker");
    expect(c.args.slice(0, 3)).toEqual(["exec", "--user", "65532:65532"]);
    expect(c.args.at(-1)).toBe(`exec 2>&1\n${run}`);
    // The token goes by name, never on a command line.
    expect(c.args.join(" ")).not.toContain("t0ken");
    expect(c.env.OMNIGLASS_TOKEN).toBe("t0ken");
  });

  it("is refused rather than run as root when the ready file is half read", () => {
    expect(() => cliCommand("http://x", "id", { ...sandbox, LAB_SANDBOX_USER: undefined })).toThrow("LAB_SANDBOX_USER");
  });

  it("runs here, against the lab, for any other lab", () => {
    const c = cliCommand("http://server:8080", "omniglass system list", { PATH: "/bin", OG_TOKEN: "t0ken" });
    expect(c.file).toBe("sh");
    expect(c.args).toEqual(["-c", "exec 2>&1\nomniglass system list"]);
    expect(c.env).toMatchObject({ OMNIGLASS_SERVER: "http://server:8080", OMNIGLASS_TOKEN: "t0ken", NO_COLOR: "1" });
    expect(c.env.PATH).toMatch(/bin:\/bin$/);
  });
});

describe("a script's setup", () => {
  it("is not sent on to another address by a sandbox's console", async () => {
    const hits: string[] = [];
    const s = createServer((req, res) => {
      hits.push(req.url ?? "");
      if (req.url === "/api") res.writeHead(307, { location: "/only-this-machine" });
      res.end();
    });
    await new Promise<void>((r) => s.listen(0, "127.0.0.1", r));
    const at = `http://127.0.0.1:${(s.address() as AddressInfo).port}/api`;
    try {
      await consoleFetch({})(at);
      expect(hits).toEqual(["/api", "/only-this-machine"]);
      hits.length = 0;
      await expect(consoleFetch(sandbox)(at)).rejects.toThrow();
      expect(hits).toEqual(["/api"]);
    } finally {
      s.close();
    }
  });
});

describe("the browser", () => {
  it("is held to the console's own address for a sandbox, and as it was for any other lab", () => {
    expect(browserOptions("http://127.0.0.1:4321", sandbox).proxy?.bypass).toBe("<-loopback>,127.0.0.1:4321");
    expect(browserOptions("http://server:8080", {})).toEqual({});
    // agent-test asks for the browser's own sandbox too (#3944).
    expect(browserOptions("http://127.0.0.1:4321", { ...sandbox, OG_CHROMIUM_SANDBOX: "1" }).chromiumSandbox).toBe(true);
    expect(browserOptions("http://127.0.0.1:4321", sandbox).chromiumSandbox).toBeUndefined();
  });
});

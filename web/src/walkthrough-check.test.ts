import { describe, it, expect } from "vitest";
import { cliCommand } from "../e2e/sandbox.mjs";
import {
  clockOffset,
  formatReport,
  parseLabRun,
  planCheck,
} from "../e2e/walkthroughcheck.mjs";

// A folder check (#4345): which lab each script asks for, which scripts share
// one, and the list printed at the end. The half that needs a lab is proven by
// make test-walkthroughs.
const F = "a/a.yaml";
const script = (id: string, head = "", lab: string[] = []) => ({
  id,
  file: `${id}/${id}.yaml`,
  text: `${head}\ntitle: T\n${lab.length ? `lab: [${lab.join(", ")}]\n` : ""}steps: []\n`,
});

describe("lab-run line", () => {
  it("asks for a plain lab when the script says nothing", () => {
    expect(parseLabRun("title: T\n", F)).toEqual({ flags: [], wait: 0, share: "", clock: "" });
  });

  it("reads flags, wait, share and clock", () => {
    const line = '# lab-run: { flags: [--systems, 20], wait: 90, share: bar, clock: "13:00" }';
    expect(parseLabRun(`# about\n${line}\ntitle: T\n`, F)).toEqual({ flags: ["--systems", "20"], wait: 90, share: "bar", clock: "13:00" });
  });

  it.each([
    ["an unknown key", "{ flag: [] }", /unknown key "flag"/],
    ["a flag the check sets itself", "{ flags: [--port, 1] }", /--port is set by the check/],
    ["a flag with a value joined to it that the check sets", "{ flags: [--project=x] }", /--project is set by the check/],
    ["a flag with a space", '{ flags: ["--scene a"] }', /no spaces/],
    ["a long wait", "{ wait: 7200 }", /wait must be/],
    ["a bad clock", '{ clock: "25:00" }', /clock must be/],
    ["clock beside the offset it sets", '{ clock: "13:00", flags: [--sim-clock-offset, 1h] }', /set by clock/],
    ["a bad share name", "{ share: A B }", /share must be/],
    ["not a map", "[1]", /must be a map/],
  ])("refuses %s, naming the file", (_, value, want) => {
    expect(() => parseLabRun(`# lab-run: ${value}\n`, F)).toThrow(want);
    expect(() => parseLabRun(`# lab-run: ${value}\n`, F)).toThrow(F);
  });

  it("refuses two lines", () => {
    expect(() => parseLabRun("# lab-run: {}\n# lab-run: {}\n", F)).toThrow(/two lab-run lines/);
  });
});

describe("plan", () => {
  const ids = (p: ReturnType<typeof planCheck>) => p.groups.map((g) => g.scripts.map((s) => s.id));

  it("gives each script a lab of its own unless it shares one", () => {
    const plan = planCheck([script("c"), script("a", "# lab-run: { share: s }"), script("b"), script("d", "# lab-run: { share: s }")]);
    expect(ids(plan)).toEqual([["a", "d"], ["b"], ["c"]]);
    expect(plan.refused).toEqual([]);
  });

  it("asks a shared lab for every need its scripts have", () => {
    const plan = planCheck([script("a", "# lab-run: { share: s }"), script("b", "# lab-run: { share: s }", ["sso"])]);
    expect(plan.groups[0].flags).toEqual(["--sso"]);
  });

  it("refuses a script that shares a lab and asks for a different one, and keeps the rest", () => {
    const plan = planCheck([
      script("a", "# lab-run: { share: s }"),
      script("b", "# lab-run: { share: s, flags: [--systems, 20] }"),
      script("c", "# lab-run: { wat: 1 }"),
      script("d"),
    ]);
    expect(ids(plan)).toEqual([["a"], ["d"]]);
    expect(plan.refused.map((r) => r.id)).toEqual(["b", "c"]);
    expect(plan.refused[0].why).toMatch(/shares the lab "s" with a but asks for a different one/);
  });
});

describe("clock", () => {
  it("is the offset from now to that UTC time of the lab's day", () => {
    const now = new Date("2026-12-31T15:05:30Z");
    expect(clockOffset("13:00", now)).toBe("-125m");
    expect(clockOffset("16:00", now)).toBe("55m");
  });
});

describe("report", () => {
  it("names each failed script, its step and its picture, and counts what passed", () => {
    const out = formatReport([
      { id: "good", ok: true },
      { id: "broken", ok: false, why: "step 2 (wait) failed at visible: waited 2s", picture: "out/broken/step-02-failed.png" },
      { id: "early", ok: false, why: "the lab did not start" },
    ]);
    expect(out).toBe(
      [
        "1 of 3 passed. 2 failed:",
        "  FAIL broken: step 2 (wait) failed at visible: waited 2s",
        "       picture: out/broken/step-02-failed.png",
        "  FAIL early: the lab did not start",
      ].join("\n"),
    );
    expect(formatReport([{ id: "good", ok: true }])).toBe("1 of 1 passed.");
    // The folder is named at the end, passing or not: the docs send a reader there.
    expect(formatReport([{ id: "good", ok: true }], "/x/check")).toBe("1 of 1 passed.\nStills and logs: /x/check");
    expect(formatReport([{ id: "early", ok: false, why: "w" }], "/x/check")).toBe("0 of 1 passed. 1 failed:\n  FAIL early: w\nStills and logs: /x/check");
  });
});

describe("cli steps on another release", () => {
  it("runs the omniglass in OG_CLI_BIN, else the tree's", () => {
    expect(cliCommand("http://s", "x", { OG_CLI_BIN: "/ogbin", PATH: "/p" }).env.PATH).toBe("/ogbin:/p");
    expect(cliCommand("http://s", "x", { PATH: "/p" }).env.PATH).toMatch(/\/bin:\/p$/);
  });
});

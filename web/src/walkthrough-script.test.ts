import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import {
  MAX_BYTES,
  MAX_PREVIEW_BYTES,
  MAX_SECONDS,
  PREVIEW_MIN_YMAX,
  budgetLimits,
  previewOpeningProblem,
  paintSeconds,
  parseLumas,
  previewScanProblem,
  previewStartFromLumas,
  TITLE_HOLD_MS,
  readyFailure,
  budgetProblems,
  idProblem,
  parseWalkthrough,
  runSetup,
  awaitShaping,
  setupBudget,
  probeTimeout,
  setupCollisions,
  stepFailure,
  stepOutput,
  stillName,
  validateWalkthrough,
  readMs,
  titleMs,
  READ_MIN_MS,
  READ_OUTPUT_MAX_MS,
  countCopyIn,
  openStep,
} from "../e2e/walkthroughlib.mjs";
import { attentionPhrase } from "./lib/attention";

// The walkthrough script format (#924) is data, so its validation is pure and
// strict: a typo in a script fails before a browser starts, naming the file and
// the step, never as a puzzling recording. The recorder's browser half is
// proven against the real stack by make test-walkthroughs.
const F = "w.yaml";
const ok = (steps: unknown[], extra = {}) => validateWalkthrough({ title: "T", steps, ...extra }, F);
const bad = (doc: unknown) => {
  try {
    validateWalkthrough(doc, F);
  } catch (e) {
    return (e as Error).message;
  }
  throw new Error("expected the walkthrough to be rejected");
};

describe("walkthrough script validation", () => {
  it("normalizes every step kind", () => {
    const w = ok(
      [
        { goto: "/simulation", caption: "a" },
        { click: '[data-testid="sim-row"] >> nth=0', caption: "b" },
        { click: { role: "button", name: "Close", exact: true }, caption: "c" },
        { hover: { role: "button", name: "Latency" }, caption: "i" },
        { type: { target: "#q", text: "display" }, caption: "d" },
        { select: { target: { role: "combobox", name: "Product" }, value: "x" }, caption: "e" },
        { press: "Escape", caption: "f", hold: 500 },
        { wait: { text: "Hits", timeout: 5000, exact: true }, caption: "g" },
        { wait: { selector: "[data-testid=sim-table]" }, caption: "h" },
      ],
      { description: "D" },
    );
    expect(w.title).toBe("T");
    expect(w.description).toBe("D");
    expect(w.steps.map((s) => s.kind)).toEqual(["goto", "click", "click", "hover", "type", "select", "press", "wait", "wait"]);
    expect(w.steps[0].path).toBe("/simulation");
    expect(w.steps[3]).toMatchObject({ n: 4, target: { role: "button", name: "Latency" } });
    expect(w.steps[4]).toMatchObject({ n: 5, target: "#q", text: "display", hold: 0 });
    expect(w.steps[6]).toMatchObject({ key: "Escape", hold: 500 });
    expect(w.steps[7]).toMatchObject({ target: { text: "Hits" }, timeout: 5000 });
    expect(w.steps[8].timeout).toBe(10_000);
  });

  it("rejects an unknown top-level key and a missing title, naming the file", () => {
    const m = bad({ titel: "T", steps: [{ press: "Enter", caption: "a" }] });
    expect(m).toContain('w.yaml: unknown key "titel"');
    expect(m).toContain("w.yaml: needs a title");
  });

  it("rejects an unknown kind, naming the step", () => {
    expect(bad({ title: "T", steps: [{ press: "Enter", caption: "a" }, { drag: "#x", caption: "b" }] })).toContain(
      'w.yaml: step 2 has no kind: one of goto, click, hover, type, select, press, back, reload, wait, cli (unknown kind or key "drag")',
    );
  });

  it("rejects an unknown key on a step, naming the step and its kind", () => {
    expect(bad({ title: "T", steps: [{ click: "#x", caption: "a", timeout: 3 }] })).toContain('w.yaml: step 1 (click) has unknown key "timeout"');
    expect(bad({ title: "T", steps: [{ type: { target: "#x", text: "a", delay: 9 }, caption: "a" }] })).toContain(
      'w.yaml: step 1 (type) has unknown key "delay"',
    );
    expect(bad({ title: "T", steps: [{ click: { role: "row", label: "x" }, caption: "a" }] })).toContain(
      'w.yaml: step 1 (click) has unknown key "label"',
    );
  });

  it("rejects two kinds on one step, a missing caption, and a bad wait", () => {
    expect(bad({ title: "T", steps: [{ click: "#x", press: "Enter", caption: "a" }] })).toBe("w.yaml: step 1 has more than one kind: click, press");
    expect(bad({ title: "T", steps: [{ press: "Enter" }] })).toContain("w.yaml: step 1 (press) needs a caption");
    expect(bad({ title: "T", steps: [{ wait: { timeout: 100 }, caption: "a" }] })).toContain("step 1 (wait) needs text, selector, or role");
    expect(bad({ title: "T", steps: [{ wait: { text: "x", timeout: 0 }, caption: "a" }] })).toContain("timeout must be whole milliseconds");
    expect(bad({ title: "T", steps: [{ goto: "simulation", caption: "a" }] })).toContain('must be a console path starting with "/"');
    expect(bad({ title: "T", steps: [] })).toContain("needs steps");
  });

  it("takes the poster from the step that asks, else the last, and only one", () => {
    const done = { wait: { text: "x" }, caption: "c" };
    expect(ok([{ press: "a", caption: "a" }, done]).poster).toBe(2);
    expect(ok([{ press: "a", caption: "a", poster: true }, done]).poster).toBe(1);
    expect(bad({ title: "T", steps: [{ press: "a", caption: "a", poster: true }, { ...done, poster: true }] })).toBe(
      "w.yaml: only one step may be the poster (steps 1, 2 are)",
    );
    expect(bad({ title: "T", steps: [{ press: "a", caption: "a", poster: "yes" }, done] })).toBe("w.yaml: step 1 (press): poster is true or absent");
  });

  it("holds modifier keys through a click, and only a click", () => {
    const done = { wait: { text: "x" }, caption: "c" };
    expect(ok([{ click: "#row", modifiers: ["Alt", "Shift"], caption: "a" }, done]).steps[0].modifiers).toEqual(["Alt", "Shift"]);
    expect(ok([{ click: "#row", caption: "a" }, done]).steps[0].modifiers).toBeUndefined();
    expect(bad({ title: "T", steps: [{ click: "#row", modifiers: ["Hyper"], caption: "a" }, done] })).toBe(
      "w.yaml: step 1 (click): modifiers is a list of Alt, Shift, Control, Meta",
    );
    expect(bad({ title: "T", steps: [{ hover: "#row", modifiers: ["Alt"], caption: "a" }, done] })).toBe(
      'w.yaml: step 1 (hover) has unknown key "modifiers"',
    );
  });

  it("refuses exact on a selector target, where it means nothing", () => {
    expect(bad({ title: "T", steps: [{ wait: { selector: "#x", exact: true }, caption: "a" }] })).toBe(
      'w.yaml: step 1 (wait) has unknown key "exact"',
    );
  });

  it("refuses a script that ends on an action, since nothing proves the action worked", () => {
    for (const last of [{ click: "#x" }, { hover: "#x" }, { press: "Escape" }, { type: { target: "#q", text: "a" } }, { select: { target: "#p", value: "v" } }]) {
      const kind = Object.keys(last)[0];
      expect(bad({ title: "T", steps: [{ goto: "/a", caption: "a" }, { ...last, caption: "b" }] })).toBe(
        `w.yaml: step 2 (${kind}) is the last step: end on a wait for the result it should produce, or the walkthrough proves nothing`,
      );
    }
    expect(ok([{ goto: "/a", caption: "a" }]).steps).toHaveLength(1);
    expect(ok([{ press: "Escape", caption: "a" }, { wait: { role: "table" }, caption: "b" }]).steps).toHaveLength(2);
  });

  it("takes back and reload, the browser's own two moves (#3893)", () => {
    const w = ok([{ back: true, caption: "a" }, { reload: true, caption: "b" }, { wait: { role: "table" }, caption: "c" }]);
    expect(w.steps.map((s) => s.kind)).toEqual(["back", "reload", "wait"]);
    expect(bad({ title: "T", steps: [{ back: "yes", caption: "a" }, { wait: { role: "table" }, caption: "b" }] })).toBe("w.yaml: step 1 (back) is true");
    expect(bad({ title: "T", steps: [{ goto: "/a", caption: "a" }, { reload: true, caption: "b" }] })).toContain("step 2 (reload) is the last step");
  });

  it("names the file on a YAML syntax error", () => {
    expect(() => parseWalkthrough("title: [unclosed", F)).toThrow(/^w\.yaml: not valid YAML/);
  });

  it("lists every problem at once", () => {
    const m = bad({ title: "T", steps: [{ drag: 1 }, { wait: { text: "x" } }] });
    expect(m.split("\n")).toHaveLength(2);
  });
});

// A walkthrough's setup (#1197): what the scene needs that the walkthrough
// does not teach, made through the API off camera before the title card
// (set-up-monitoring's display in Bay 2, which nothing collects from yet).
describe("reading time", () => {
  it("holds a caption long enough to read, longer for a longer caption", () => {
    expect(readMs("Open it.")).toBeGreaterThanOrEqual(READ_MIN_MS);
    const short = readMs("Open the rule.");
    const long = readMs("A check now reads each pull request. A long description with no video fails, and the check says why.");
    expect(long).toBeGreaterThan(short);
    // about 15 characters a second, plus a beat to find the caption
    expect(long).toBeGreaterThanOrEqual(7000);
  });

  it("holds the title card shorter than a caption of the same length: it is read once, at the start", () => {
    const card = "A pull request that explains itself Every pull request now opens with a few plain sentences and a short video like this one. The video can show the console and the command line together.";
    expect(titleMs(card)).toBeLessThan(readMs(card) - 3000);
    expect(titleMs(card)).toBeGreaterThanOrEqual(7000);
    expect(titleMs("Short")).toBe(TITLE_HOLD_MS);
  });

  it("adds time to read what a command printed, up to a cap", () => {
    const caption = "It can show the command line.";
    expect(readMs(caption, "ok")).toBeGreaterThan(readMs(caption));
    expect(readMs(caption, "x".repeat(10_000)) - readMs(caption)).toBe(READ_OUTPUT_MAX_MS);
  });
});

// The title card is a page of its own, so a caption drawn on it is thrown away
// by the first page load and drawn again: the viewer sees a blink (#4074).
describe("how a step opens", () => {
  // A screen that shows what `first` names until a page load replaces it.
  const open = async (kind: string, first: string) => {
    let screen = first;
    const beats: string[] = [];
    const beat = (name: string) => async () => void beats.push(`${name} on ${screen}`);
    await openStep(
      { kind },
      {
        caption: beat("caption"),
        read: beat("read"),
        load: async () => {
          screen = "the app";
          beats.push("load");
        },
        settle: beat("settle"),
      },
    );
    return beats;
  };

  it("draws no caption while the title card is on screen", async () => {
    expect(await open("goto", "the title card")).toEqual(["load", "settle on the app", "caption on the app"]);
  });

  it("puts a later page load's caption up once, on the new page", async () => {
    expect(await open("goto", "the last page")).toEqual(["load", "settle on the app", "caption on the app"]);
  });

  it("puts the caption up and gives it a beat before any other action", async () => {
    for (const kind of ["click", "wait", "cli", "reload"]) {
      expect(await open(kind, "the app")).toEqual(["caption on the app", "read on the app"]);
    }
  });
});

describe("walkthrough cli step", () => {
  it("normalizes a cli step and lets a script end on one, since it proves itself", () => {
    const w = ok([
      { goto: "/systems", caption: "a" },
      { cli: { run: "omniglass system list", shows: "hq-mr65-1" }, caption: "b" },
    ]);
    expect(w.steps[1]).toMatchObject({ kind: "cli", run: "omniglass system list", shows: "hq-mr65-1", lines: 12, exits: 0 });
    const refused = ok([{ cli: { run: "omniglass secret reveal x", shows: "denied", exits: 1 }, caption: "a" }]);
    expect(refused.steps[0]).toMatchObject({ exits: 1 });
  });

  it("refuses a cli step with no command, no proof, an unknown key or too many lines", () => {
    expect(bad({ title: "T", steps: [{ cli: { shows: "x" }, caption: "a" }] })).toContain("needs run");
    expect(bad({ title: "T", steps: [{ cli: { run: "omniglass auth me" }, caption: "a" }] })).toContain("needs shows");
    expect(bad({ title: "T", steps: [{ cli: { run: "x", shows: "y", color: 1 }, caption: "a" }] })).toContain('unknown key "color"');
    expect(bad({ title: "T", steps: [{ cli: { run: "x", shows: "y", lines: 99 }, caption: "a" }] })).toContain("lines must be");
    expect(bad({ title: "T", steps: [{ cli: "omniglass auth me", caption: "a" }] })).toContain("must be { run, shows");
    expect(bad({ title: "T", steps: [{ cli: { run: "x", shows: "y", exits: -1 }, caption: "a" }] })).toContain("exits must be");
  });
});

describe("walkthrough setup", () => {
  const body = { name: "bay-2-display", product: "boreal-edge-55", location: "bay-2" };
  it("is optional, and a list of API creates when present", () => {
    expect(ok([{ wait: { text: "x" }, caption: "a" }]).setup).toEqual([]);
    const w = ok([{ wait: { text: "x" }, caption: "a" }], { setup: [{ post: "/components", body }] });
    expect(w.setup).toEqual([{ method: "POST", path: "/components", body }]);
  });
  it("reads a patch, for a switch a create cannot set", () => {
    const w = ok([{ wait: { text: "x" }, caption: "a" }], { setup: [{ patch: "/correlation-rules/local/x", body: { enabled: true } }] });
    expect(w.setup).toEqual([{ method: "PATCH", path: "/correlation-rules/local/x", body: { enabled: true } }]);
  });
  it("refuses a setup that is not a list of { post, body }, naming the item", () => {
    const m = bad({ title: "T", steps: [{ wait: { text: "x" }, caption: "a" }], setup: [{ post: "components", body }, { get: "/x" }, { post: "/y" }] });
    expect(m).toContain('setup 1 (post) must be an API path starting with "/"');
    expect(m).toContain('setup 2 has unknown key "get"');
    expect(m).toContain("setup 3 (post) needs a body");
    expect(bad({ title: "T", steps: [{ wait: { text: "x" }, caption: "a" }], setup: { post: "/x" } })).toContain("setup must be a list");
  });

  // A scene that needs a fault and its recovery (#2425: an alarm raised and
  // cleared before the camera rolls) puts a device's state, waits until a
  // read says the platform saw it, and pauses while time passes.
  it("takes a put, an until and a pause beside the creates", () => {
    const w = ok([{ wait: { text: "x" }, caption: "a" }], {
      setup: [
        { put: "/components/d/impairment", body: { unplugged: true } },
        { until: { get: "/components/d/alarms", contains: "raised_at", timeout: 120000 } },
        { pause: 60 },
      ],
    });
    expect(w.setup).toEqual([
      { method: "PUT", path: "/components/d/impairment", body: { unplugged: true } },
      { method: "UNTIL", path: "/components/d/alarms", contains: "raised_at", timeout: 120000 },
      { method: "PAUSE", seconds: 60 },
    ]);
  });
  // A correlation rule is saved off and only a PATCH switches it on (#3759).
  it("takes a patch beside them", () => {
    const w = ok([{ wait: { text: "x" }, caption: "a" }], { setup: [{ patch: "/correlation-rules/local/x", body: { enabled: true } }] });
    expect(w.setup).toEqual([{ method: "PATCH", path: "/correlation-rules/local/x", body: { enabled: true } }]);
  });
  it("refuses an until without a read or a text, and a pause past five minutes", () => {
    const m = bad({
      title: "T",
      steps: [{ wait: { text: "x" }, caption: "a" }],
      setup: [{ until: { get: "x", contains: "" } }, { pause: 301 }, { put: "/x" }],
    });
    expect(m).toContain('setup 1 (until) needs get: an API path starting with "/"');
    expect(m).toContain("setup 1 (until) needs contains: the text the read must hold");
    expect(m).toContain("setup 2 (pause) must be 1 to 300 seconds");
    expect(m).toContain("setup 3 (put) needs a body");
  });

});

// What a walkthrough's lab runs beyond the dev fleet (#2362): a closed list,
// so a script that needs the identity provider says so and the lab facts can
// tell a learner it is a script lab's.
describe("walkthrough lab", () => {
  const done = [{ wait: { text: "x" }, caption: "a" }];
  it("is empty unless the script names what its lab runs", () => {
    expect(ok(done).lab).toEqual([]);
    expect(ok(done, { lab: ["sso"] }).lab).toEqual(["sso"]);
  });
  it("refuses a need outside the list, a repeat, or a list that is not one", () => {
    expect(bad({ title: "T", steps: done, lab: ["kafka"] })).toContain('w.yaml: lab: unknown need "kafka" (one of sso, shaping)');
    expect(bad({ title: "T", steps: done, lab: ["sso", "sso"] })).toContain("w.yaml: lab: sso is listed twice");
    expect(bad({ title: "T", steps: done, lab: "sso" })).toContain("w.yaml: lab must be a list drawn from sso, shaping");
    expect(bad({ title: "T", steps: done, lab: [] })).toContain("w.yaml: lab must be a list drawn from sso, shaping");
  });
});

// Loss and delay need the kernel's netem. Without it the simulator's apply
// fails and a walkthrough waits for a gap that never opens (#4119), so one that
// shapes traffic says so and stops before recording.
describe("walkthrough shaping", () => {
  // The simulation read each call answers, in turn; the last one repeats.
  const reads = (...impairments: Record<string, unknown>[]) => {
    const urls: string[] = [];
    let t = 0;
    return {
      urls,
      at: {
        base: "http://lab",
        token: "tk",
        fetch: async (url: string) => {
          urls.push(url);
          const { devices = [], ...state }: Record<string, unknown> = impairments[Math.min(urls.length, impairments.length) - 1];
          return new Response(JSON.stringify({ impairments: state, devices }));
        },
        sleep: async (ms: number) => void (t += ms),
        now: () => t,
      },
    };
  };
  const cannot = { available: true, error: "impair: shaping: netem for 127.60.0.6: no such file or directory" };

  it("says plainly why a machine with no shaping cannot record it", async () => {
    const { at, urls } = reads({ available: false }, cannot);
    await expect(awaitShaping(at)).rejects.toThrow("this machine's kernel cannot shape network traffic (netem)");
    expect(urls[0]).toBe("http://lab/api/v1/outposts/edge-hq/simulation");
  });
  const unplugged = { impaired: true, impairment: { unplugged: true, latency_ms: 0, jitter_ms: 0, loss_pct: 0, rate_kbit: 0 } };
  const slow = { impaired: true, impairment: { unplugged: false, latency_ms: 400, jitter_ms: 0, loss_pct: 0, rate_kbit: 0 } };

  // An unplug is a firewall rule, which works without netem.
  it("does not take an unplugged component as proof of shaping", async () => {
    const { at } = reads({ available: true, impaired: ["c-dsp"], devices: [unplugged] }, cannot);
    await expect(awaitShaping(at)).rejects.toThrow("cannot shape network traffic");
  });
  it("goes on once the simulator reports a slowed component applied", async () => {
    const { at, urls } = reads({ available: true, impaired: ["c-dsp", "c-amp"], devices: [unplugged, slow] });
    await awaitShaping(at);
    expect(urls).toHaveLength(1);
  });
  it("goes on after a while when there is nothing to judge by", async () => {
    const { at } = reads({ available: true });
    await awaitShaping(at);
  });
  it("is named by every script that drops or delays traffic", () => {
    const shapes = /Loss \(%\)|Latency \(ms\)|latency_ms: [1-9]|loss_pct: [1-9]|rate_kbit: [1-9]/;
    for (const [id, text] of scripts()) {
      if (shapes.test(text)) expect(parseWalkthrough(text, id).lab, id).toContain("shaping");
    }
  });
});

// What the scripts say and select, held to the product's words and screens.
describe("walkthrough scripts", () => {
  // A system is not a room (#4118). A location of type room may be called one.
  it("never call a system a room", () => {
    const wrong = /kind of room|every room|one room\b|room's own values|own starred values of its room|its room's own|room's alarm|on the room\b|room is built to|to the room\b/i;
    for (const [id, text] of scripts()) {
      const w = parseWalkthrough(text, id);
      for (const said of [w.title, w.description, ...w.steps.map((s) => s.caption)]) expect(said, id).not.toMatch(wrong);
    }
  });
  // An alarm row names its component by label, not name (#4050), so a selector
  // that looks for the name in the Alarms box waits for text that never shows.
  it("find a component in the Alarms box by its label", () => {
    for (const [id, text] of scripts()) {
      for (const s of parseWalkthrough(text, id).steps) {
        // A wait names its selector as { selector }, a click as a string.
        const t = s.target;
        const target = typeof t === "string" ? t : t && "selector" in t ? t.selector : "";
        if (target.includes("alarm")) expect(target, `${id} step ${s.n}`).not.toMatch(/has-text\(["'](hq|regional-01|branch-01)-/);
      }
    }
  });
});

// A walkthrough's ready condition (#1645): a state the scene needs that only
// time makes (the server's first report window), waited for in the console off
// camera before the title card, so the wait never counts against the budget.
describe("walkthrough ready", () => {
  const done = [{ wait: { text: "x" }, caption: "a" }];
  it("is optional, and a console path with a visible result to wait for when present", () => {
    expect(ok(done).ready).toBeNull();
    const w = ok(done, { ready: { goto: "/platform", wait: { selector: "#rows", timeout: 120_000 } } });
    expect(w.ready).toEqual({ path: "/platform", target: { selector: "#rows" }, timeout: 120_000 });
    expect(ok(done, { ready: { goto: "/platform", wait: { text: "Requests" } } }).ready?.timeout).toBe(10_000);
  });
  it("refuses a ready that is not { goto, wait }, naming what is wrong", () => {
    const m = bad({ title: "T", steps: done, ready: { goto: "platform", wait: { timeout: 1 }, hold: 3 } });
    expect(m).toContain('ready has unknown key "hold"');
    expect(m).toContain('ready (goto) must be a console path starting with "/"');
    expect(m).toContain("ready (wait) needs text, selector, or role");
    expect(bad({ title: "T", steps: done, ready: { goto: "/p", wait: { text: "x", timeout: 300_000 } } })).toContain(
      "ready (wait): timeout must be whole milliseconds, 1 to 180000",
    );
    expect(bad({ title: "T", steps: done, ready: { goto: "/p" } })).toContain("ready needs wait: a visible result");
    expect(bad({ title: "T", steps: done, ready: "/p" })).toContain("ready must be { goto, wait }");
  });
  it("names what a ready that never came waited for, on which path, and for how long", () => {
    const w = ok(done, { ready: { goto: "/platform", wait: { selector: "#rows", timeout: 90_000 } } });
    expect(readyFailure("d", w.ready!, "Timeout 90000ms exceeded.\n  call log")).toBe(
      'walkthrough d: not ready: waited 90s on /platform for selector "#rows" to be visible (Timeout 90000ms exceeded.)',
    );
  });
});

describe("walkthrough setup requests", () => {
  const body = { name: "bay-2-display", product: "boreal-edge-55", location: "bay-2" };
  type Call = { url: string; init: RequestInit };
  const fake = (statuses: number[]) => {
    const calls: Call[] = [];
    const fetch = async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      const status = statuses[calls.length - 1];
      return new Response(status === 409 ? '{"detail":"exists"}' : "{}", { status });
    };
    return { calls, fetch };
  };
  const setup = [{ method: "POST" as const, path: "/components", body }];

  it("posts each create to the API with the owner token, and takes an existing one as made", async () => {
    for (const status of [201, 409]) {
      const f = fake([status]);
      await runSetup(setup, { base: "http://server:8080", token: "ogp_t", fetch: f.fetch });
      expect(f.calls).toHaveLength(1);
      expect(f.calls[0].url).toBe("http://server:8080/api/v1/components");
      expect(f.calls[0].init.method).toBe("POST");
      expect((f.calls[0].init.headers as Record<string, string>).Authorization).toBe("Bearer ogp_t");
      expect(JSON.parse(f.calls[0].init.body as string)).toEqual(body);
    }
  });
  it("fails naming the setup item, the request and the answer", async () => {
    const f = fake([422]);
    await expect(runSetup(setup, { base: "http://s", token: "t", fetch: f.fetch })).rejects.toThrow(/setup 1: POST \/components answered 422/);
  });
  it("puts a state, polls a read until it holds the text, and pauses, on an injected clock", async () => {
    const calls: Call[] = [];
    const answers = ["{}", '{"alarms":[]}', '{"alarms":[{"raised_at":"t"}]}'];
    const fetch = async (url: string, init: RequestInit) => {
      calls.push({ url, init });
      return new Response(answers[calls.length - 1] ?? "{}", { status: 200 });
    };
    let clock = 0;
    const slept: number[] = [];
    const sleep = async (ms: number) => {
      slept.push(ms);
      clock += ms;
    };
    await runSetup(
      [
        { method: "PUT", path: "/components/d/impairment", body: { unplugged: true } },
        { method: "UNTIL", path: "/components/d/alarms", contains: "raised_at", timeout: 60000 },
        { method: "PAUSE", seconds: 30 },
      ],
      { base: "http://s", token: "t", fetch, sleep, now: () => clock },
    );
    expect(calls.map((c) => `${c.init.method} ${c.url}`)).toEqual(["PUT http://s/api/v1/components/d/impairment", "GET http://s/api/v1/components/d/alarms", "GET http://s/api/v1/components/d/alarms"]);
    expect(slept).toEqual([2000, 30000]);
  });
  it("fails an until that never holds, naming it and how long it waited", async () => {
    let clock = 0;
    const fetch = async () => new Response("{}", { status: 200 });
    await expect(
      runSetup([{ method: "UNTIL", path: "/x", contains: "never", timeout: 10000 }], {
        base: "http://s",
        token: "t",
        fetch,
        sleep: async (ms: number) => void (clock += ms),
        now: () => clock,
      }),
    ).rejects.toThrow(/setup 1: GET \/x never held "never" in 10s/);
  });
  it("needs a token only when there is something to set up", async () => {
    await expect(runSetup([], { base: "http://s", token: undefined, fetch: fake([]).fetch })).resolves.toBeUndefined();
    await expect(runSetup(setup, { base: "http://s", token: undefined, fetch: fake([201]).fetch })).rejects.toThrow(/OG_TOKEN/);
  });
});

describe("walkthrough failure and budget messages", () => {
  const step = validateWalkthrough({ title: "T", steps: [{ wait: { text: "Nope", timeout: 2000 }, caption: "c" }] }, F).steps[0];

  it("names the walkthrough, the step number and kind, the phase, and what it waited for", () => {
    expect(stepFailure("demo", step, { name: "visible", timeoutMs: 2000 }, "Timeout 2000ms exceeded.\n  call log...")).toBe(
      'walkthrough demo: step 1 (wait) failed at visible: waited 2s for text "Nope" to be visible (Timeout 2000ms exceeded.)',
    );
  });

  it("says a cli step ran a command, and keeps what it printed", () => {
    // What a failed command printed is the evidence: the still shows the step before (#4345).
    const step = { n: 5, kind: "cli" as const, run: "omniglass system list", shows: "nope", caption: "c", hold: 0 };
    const reason = 'the command\'s output never showed "nope": omniglass system list\nNAME\nhq-mr65-1\n';
    expect(stepFailure("demo", step as never, { name: "act", timeoutMs: 30_000 }, reason)).toBe(
      'walkthrough demo: step 5 (cli) failed at act: ran the command (the command\'s output never showed "nope": omniglass system list)',
    );
    expect(stepOutput(step as never, reason)).toBe("NAME\nhq-mr65-1");
    // A browser step's other lines are Playwright's call log, not evidence.
    expect(stepOutput({ ...step, kind: "click" } as never, "Timeout.\n  call log")).toBe("");
  });

  it("names the phase that failed with that phase's own timeout", () => {
    const w = validateWalkthrough(
      {
        title: "T",
        steps: [
          { goto: "/sim", caption: "a" },
          { click: "#x", caption: "b" },
          { type: { target: "#q", text: "ab" }, caption: "c" },
          { select: { target: "#p", value: "v" }, caption: "d" },
          { press: "Escape", caption: "e" },
          { hover: "#t", caption: "f" },
          { wait: { text: "y" }, caption: "g" },
        ],
      },
      F,
    );
    const [go, click, type, select, press, hover] = w.steps;
    expect(stepFailure("d", go, { name: "load", timeoutMs: 10_000 })).toBe("walkthrough d: step 1 (goto) failed at load: waited 10s for the console path /sim to load");
    expect(stepFailure("d", click, { name: "scroll", timeoutMs: 10_000 })).toBe('walkthrough d: step 2 (click) failed at scroll: waited 10s to scroll selector "#x" into view');
    expect(stepFailure("d", click, { name: "act", timeoutMs: 10_000 })).toBe('walkthrough d: step 2 (click) failed at act: waited 10s to click selector "#x"');
    expect(stepFailure("d", type, { name: "act", timeoutMs: 10_220 })).toBe('walkthrough d: step 3 (type) failed at act: waited 10.22s to type into selector "#q"');
    expect(stepFailure("d", select, { name: "act", timeoutMs: 10_000 })).toBe('walkthrough d: step 4 (select) failed at act: waited 10s to select "v" in selector "#p"');
    expect(stepFailure("d", press, { name: "act", timeoutMs: null }, 'Unknown key: "Escpe"')).toBe(
      'walkthrough d: step 5 (press) failed at act: could not press the key Escape (Unknown key: "Escpe")',
    );
    expect(stepFailure("d", press, { name: "still", timeoutMs: null })).toBe("walkthrough d: step 5 (press) failed at still: could not take its still");
    expect(stepFailure("d", hover, { name: "act", timeoutMs: 10_000 })).toBe('walkthrough d: step 6 (hover) failed at act: waited 10s to hover over selector "#t"');
  });

  it("holds the ruled budget: under 120 seconds and 10 MB of mp4, under 5 MB of preview", () => {
    expect(MAX_SECONDS).toBe(120);
    expect(MAX_BYTES).toBe(10_000_000);
    expect(MAX_PREVIEW_BYTES).toBe(5_000_000);
    expect(budgetProblems("demo", { seconds: 119.9, bytes: 9_999_999, previewBytes: 4_999_999 })).toEqual([]);
  });

  // The calc rule walkthrough ran 118.9s and could not be recorded again (#3996).
  it("passes the long calc rule walkthrough that the old one minute limit refused", () => {
    expect(budgetProblems("derive-a-value-with-a-calc-rule", { seconds: 118.9, bytes: 1, previewBytes: 1 })).toEqual([]);
  });

  it("names which limit an over-budget walkthrough breaks", () => {
    expect(budgetProblems("demo", { seconds: 120, bytes: 1, previewBytes: 1 })).toEqual(["walkthrough demo: over budget: duration 120.0s, the limit is under 120s"]);
    expect(budgetProblems("demo", { seconds: 1, bytes: 12_500_000, previewBytes: 1 })).toEqual([
      "walkthrough demo: over budget: size 12.50 MB, the limit is under 10.00 MB",
    ]);
    expect(budgetProblems("demo", { seconds: 1, bytes: 1, previewBytes: 5_000_000 })).toEqual([
      "walkthrough demo: over budget: preview 5.00 MB, the limit is under 5.00 MB",
    ]);
    expect(budgetProblems("demo", { seconds: 5, bytes: 340_000, previewBytes: 120_000 }, { maxSeconds: 2, maxBytes: 1000, maxPreviewBytes: 1000 })).toEqual([
      "walkthrough demo: over budget: duration 5.0s, the limit is under 2s",
      "walkthrough demo: over budget: size 0.34 MB, the limit is under 1000 bytes",
      "walkthrough demo: over budget: preview 0.12 MB, the limit is under 1000 bytes",
    ]);
  });

  it("refuses a duration that was never measured instead of passing it", () => {
    expect(budgetProblems("demo", { seconds: Number(""), bytes: 1, previewBytes: 1 })).toEqual(["walkthrough demo: no duration measured (got 0): the recording could not be read"]);
    expect(budgetProblems("demo", { seconds: NaN, bytes: 1, previewBytes: 1 })).toEqual(["walkthrough demo: no duration measured (got NaN): the recording could not be read"]);
    expect(budgetProblems("demo", { seconds: Infinity, bytes: 1, previewBytes: 1 })).toHaveLength(1);
    expect(budgetProblems("demo", { seconds: -1, bytes: 1, previewBytes: 1 })).toHaveLength(1);
  });

  it("refuses a recording with no preview, or an empty one, instead of passing it", () => {
    expect(budgetProblems("demo", { seconds: 5, bytes: 1, previewBytes: undefined })).toEqual([
      "walkthrough demo: no preview (preview.webp) was encoded",
    ]);
    expect(budgetProblems("demo", { seconds: 5, bytes: 1, previewBytes: 0 })).toEqual(["walkthrough demo: no preview (preview.webp) was encoded"]);
  });

  it("holds a PR's story to its own shorter ceiling, and lets the environment lower only that", () => {
    expect(budgetLimits({ OG_WALKTHROUGH_KIND: "story" }).maxSeconds).toBe(90);
    expect(budgetLimits({ OG_WALKTHROUGH_KIND: "story", OG_WALKTHROUGH_MAX_SECONDS: "600" }).maxSeconds).toBe(90);
    expect(budgetLimits({ OG_WALKTHROUGH_KIND: "docs" }).maxSeconds).toBe(120);
  });

  it("lets the environment lower the limits, never raise them, and ignores nonsense", () => {
    const ruled = { maxSeconds: 120, maxBytes: 10_000_000, maxPreviewBytes: 5_000_000 };
    expect(budgetLimits({})).toEqual(ruled);
    expect(budgetLimits({ OG_WALKTHROUGH_MAX_SECONDS: "1", OG_WALKTHROUGH_MAX_BYTES: "1000", OG_WALKTHROUGH_MAX_PREVIEW_BYTES: "500" })).toEqual({
      maxSeconds: 1,
      maxBytes: 1000,
      maxPreviewBytes: 500,
    });
    expect(budgetLimits({ OG_WALKTHROUGH_MAX_SECONDS: "600", OG_WALKTHROUGH_MAX_BYTES: "1e12", OG_WALKTHROUGH_MAX_PREVIEW_BYTES: "1e12" })).toEqual(ruled);
    for (const v of ["", "abc", "0", "-5", "Infinity"]) {
      expect(budgetLimits({ OG_WALKTHROUGH_MAX_SECONDS: v, OG_WALKTHROUGH_MAX_BYTES: v, OG_WALKTHROUGH_MAX_PREVIEW_BYTES: v })).toEqual(ruled);
    }
  });

  it("measures when the title card was painted, in seconds into the video", () => {
    expect(paintSeconds(1_000, 1_000)).toBe(0);
    expect(paintSeconds(10_000, 10_640)).toBe(0.64);
    expect(() => paintSeconds(10_000, 9_000)).toThrow("painted before the video started");
    expect(() => paintSeconds(NaN, 1)).toThrow("not measured");
  });

  it("opens the preview on the first painted frame at or after the paint, however far the video lags", () => {
    const dark = (t: number) => ({ t, ymax: 26 });
    const lit = (t: number) => ({ t, ymax: 255 });
    // A frame before the paint is the lead-in: skipped even when bright.
    expect(previewStartFromLumas(1, [lit(0.5), dark(1), dark(1.2), lit(1.4), lit(1.6)])).toBe(1.4);
    expect(previewStartFromLumas(1, [lit(0.5), lit(1), lit(1.2)])).toBe(1);
    // A half-painted frame (the ground and the rule, no text) does not qualify.
    expect(previewStartFromLumas(0.5, [{ t: 0.6, ymax: 154 }, { t: 0.8, ymax: PREVIEW_MIN_YMAX }])).toBe(0.8);
    // A loaded runner: the card appears late in the video, still inside its hold.
    expect(previewStartFromLumas(0.5, [dark(0.5), dark(1.5), dark(2.5), lit(2.7)])).toBe(2.7);
    // None qualifies, or only one past the card's hold, or none at all.
    expect(previewStartFromLumas(1, [dark(1), dark(1.5), lit(0.9)])).toBeNull();
    expect(previewStartFromLumas(1, [dark(1), lit(1 + TITLE_HOLD_MS / 1000 + 0.04)])).toBeNull();
    expect(previewStartFromLumas(1, [])).toBeNull();
  });

  it("reads the frames from ffmpeg's signalstats listing", () => {
    const text = [
      "frame:0    pts:0       pts_time:0",
      "lavfi.signalstats.YMAX=16",
      "frame:1    pts:40      pts_time:0.04",
      "lavfi.signalstats.YMAX=235",
      "",
    ].join("\n");
    expect(parseLumas(text)).toEqual([{ t: 0, ymax: 16 }, { t: 0.04, ymax: 235 }]);
    expect(parseLumas("")).toEqual([]);
  });

  it("fails a card that never painted, naming the window scanned and the brightest luma", () => {
    const frames = [{ t: 0.4, ymax: 255 }, { t: 0.6, ymax: 26 }, { t: 1.2, ymax: 154 }, { t: 3, ymax: 255 }];
    expect(previewScanProblem("demo", 0.5, [...frames, { t: 1.5, ymax: 255 }])).toBeNull();
    expect(previewScanProblem("demo", 0.5, frames)).toBe(
      "walkthrough demo: the title card never painted between 0.50s and 2.70s (brightest luma 154 over 2 frames, the card's text reaches at least 200)",
    );
    expect(previewScanProblem("demo", 0.5, [])).toBe(
      "walkthrough demo: no frame to open the preview on between 0.50s and 2.70s (the recording has none there)",
    );
  });

  it("refuses a preview that would open on a blank frame, naming its brightest pixel", () => {
    expect(PREVIEW_MIN_YMAX).toBe(200);
    expect(previewOpeningProblem("demo", 255)).toBeNull();
    expect(previewOpeningProblem("demo", PREVIEW_MIN_YMAX)).toBeNull();
    expect(previewOpeningProblem("demo", 26)).toBe(
      "walkthrough demo: the preview opens on a blank frame (brightest luma 26, the title card's text reaches at least 200)",
    );
    expect(previewOpeningProblem("demo", NaN)).toBe("walkthrough demo: the preview's opening frame could not be measured");
  });

  it("names stills by zero-padded step number", () => {
    expect(stillName(3)).toBe("step-03.png");
    expect(stillName(12)).toBe("step-12.png");
  });
});

describe("walkthrough ids", () => {
  it("are lowercase letters, digits and hyphens, since they name a directory and a file", () => {
    expect(idProblem("sample-simulation")).toBeNull();
    expect(idProblem("broken-wait")).toBeNull();
    for (const id of ["", "Sample", "a_b", "../x", "a/b", "a b", "fixtures/tiny"]) {
      expect(idProblem(id)).toBe(`walkthrough id ${JSON.stringify(id)} must be lowercase letters, digits and hyphens`);
    }
  });
});

// Every script in the tree validates, so a broken walkthrough fails make test
// rather than the next recording. The fixtures are valid scripts too: they
// fail at run time (a wait that never resolves), not at parse time.
describe("the shipped walkthroughs", () => {
  const dir = join(__dirname, "../e2e/walkthroughs");
  const files = [
    ...readdirSync(dir).filter((f) => f.endsWith(".yaml")).map((f) => join(dir, f)),
    ...readdirSync(join(dir, "fixtures")).filter((f) => f.endsWith(".yaml")).map((f) => join(dir, "fixtures", f)),
  ];
  it("exist", () => expect(files.length).toBeGreaterThan(0));
  for (const f of files) {
    it(`${f.slice(dir.length + 1)} validates, with an id the recorder accepts`, () => {
      expect(() => parseWalkthrough(readFileSync(f, "utf8"), f)).not.toThrow();
      expect(idProblem(f.slice(f.lastIndexOf("/") + 1, -".yaml".length))).toBeNull();
    });
  }
});

// A wait that names count-dependent copy passes or fails with how many things
// the lab has flagged when the recording reaches it (#2708): "1 system needs
// attention" never contains "need attention". The script format rejects such a
// wait, so the failure is at validation, not a timeout on one lab in three.
describe("waits on count-dependent copy", () => {
  const wait = (target: unknown) => [{ goto: "/", caption: "a" }, { wait: target, caption: "b" }];
  it("matches the attention phrase in each of its forms, so a rewording cannot slip past", () => {
    for (const [systems, components] of [[0, 0], [1, 0], [0, 1], [2, 0], [1, 1], [3, 2]]) {
      const phrase = attentionPhrase({ systems, components, total: systems + components }, true);
      expect(countCopyIn(phrase), phrase).toBe(true);
    }
  });
  it("rejects a text or selector wait on the plural form, naming the step", () => {
    expect(bad({ title: "T", steps: wait({ text: "need attention" }) })).toContain('w.yaml: step 2 (wait) waits on copy that changes with a count ("need attention")');
    expect(bad({ title: "T", steps: wait({ selector: '[data-testid="explore-counts"] button:has-text("need attention")' }) })).toContain("step 2 (wait)");
  });
  it("rejects the singular form and a role name", () => {
    expect(bad({ title: "T", steps: wait({ text: "1 system needs attention" }) })).toContain("waits on copy that changes with a count");
    expect(bad({ title: "T", steps: wait({ role: "button", name: "Needs attention" }) })).toContain("waits on copy that changes with a count");
  });
  it("rejects it in a ready wait", () => {
    expect(bad({ title: "T", ready: { goto: "/", wait: { text: "need attention" } }, steps: wait({ text: "ok" }) })).toContain("ready (wait) waits on copy that changes with a count");
  });
  it("lets a wait on a testid, an attribute or copy that does not change with a count through", () => {
    expect(() => ok(wait({ selector: '[data-testid="explore-counts"] button[aria-pressed="true"]' }))).not.toThrow();
    expect(() => ok(wait({ text: "Matches" }))).not.toThrow();
  });
  it("lets a click on the phrase through: only a wait races the lab's timing", () => {
    expect(() => ok([{ click: 'button:has-text("need attention")', caption: "a" }, { wait: { text: "ok" }, caption: "b" }])).not.toThrow();
  });
});

// The probe replays every walkthrough on one stack, in order (#1404), while the
// recorder gives each a lab of its own, so two walkthroughs whose setups claim
// the same component or alarm and whose steps change it pass recorded and fail
// probed. The lint holds that line at validation.
describe("setup collisions", () => {
  const act = { click: "button", caption: "c" };
  const look = { wait: { text: "x" }, caption: "c" };
  const component = (name: string) => ({ post: "/components", body: { name, product: "p", location: "l" } });
  const alarm = (on: string, dedup_key: string) => ({ post: `/components/${on}/alarms`, body: { severity: "high", message: "m", dedup_key } });
  const w = (id: string, setup: unknown[], steps: unknown[]) => ({ id, ...ok(steps, { setup }) });

  it("flags two walkthroughs that set up the same component when one changes it", () => {
    const found = setupCollisions([w("a", [component("bay-2-display")], [act, look]), w("b", [component("bay-2-display")], [look])]);
    expect(found).toEqual(['walkthroughs a, b both set up component "bay-2-display" and a changes it: give each its own']);
  });
  it("flags the same alarm dedup key on one component, and names who changes it", () => {
    const found = setupCollisions([w("a", [alarm("panel-2", "k")], [act, look]), w("b", [alarm("panel-2", "k")], [act, look])]);
    expect(found).toEqual(['walkthroughs a, b both set up alarm "k" on panel-2 and a, b change it: give each its own']);
  });
  it("lets walkthroughs share what none of them changes, and tell different alarms on one component apart", () => {
    expect(setupCollisions([w("a", [component("c")], [look]), w("b", [component("c")], [look])])).toEqual([]);
    expect(setupCollisions([w("a", [alarm("panel-2", "k1")], [act, look]), w("b", [alarm("panel-2", "k2")], [act, look])])).toEqual([]);
    expect(setupCollisions([w("a", [alarm("panel-2", "k")], [act, look]), w("b", [alarm("panel-3", "k")], [act, look])])).toEqual([]);
  });
  it("ignores setup it does not understand, such as other creates", () => {
    const other = { post: "/notification-types", body: { name: "n" } };
    expect(setupCollisions([w("a", [other], [act, look]), w("b", [other], [act, look])])).toEqual([]);
  });
  it("finds none in the shipped walkthroughs", () => {
    const dir = join(__dirname, "../e2e/walkthroughs");
    const all = readdirSync(dir)
      .filter((f) => f.endsWith(".yaml"))
      .sort()
      .map((f) => ({ id: f.slice(0, -".yaml".length), ...parseWalkthrough(readFileSync(join(dir, f), "utf8"), f) }));
    expect(setupCollisions(all)).toEqual([]);
  });
});

// The probe's runner kills a test at its timeout, and a walkthrough's setup runs
// inside that test (#3077): the timeline's setup pauses four minutes with a
// display unplugged, so a timeout counted from the steps alone ended the test
// mid-setup, recorded nothing, and left the setup running into the walkthroughs
// after it. The timeout is built from the setup too.
describe("probe timeout", () => {
  const look = { wait: { text: "x" }, caption: "c" };
  it("counts each pause in full, each wait up to its timeout, and a request budget per write", () => {
    const w = ok([look], {
      setup: [{ put: "/a", body: {} }, { pause: 20 }, { until: { get: "/b", contains: "x", timeout: 30000 } }],
    });
    expect(setupBudget(w.setup)).toBe(10_000 + 20_000 + 30_000);
    expect(setupBudget([])).toBe(0);
  });
  it("covers the setup before the ready wait and the steps", () => {
    const w = ok([look, look], { setup: [{ pause: 240 }], ready: { goto: "/x", wait: { text: "y", timeout: 5000 } } });
    expect(probeTimeout(w, 10_000)).toBe(30_000 + 240_000 + 5_000 + 20_000);
  });
  it("holds the shipped timeline walkthrough past its four-minute pause, its ready wait and its longest step wait", () => {
    // The script that was killed mid-setup (#3077): pauses 240 s, waits up to
    // 120 s to be ready, and one step waits up to 60 s. Without the setup term
    // the timeout is about 260 s and this fails.
    const f = "read-what-happened-on-the-timeline.yaml";
    const w = parseWalkthrough(readFileSync(join(__dirname, "../e2e/walkthroughs", f), "utf8"), f);
    expect(probeTimeout(w, 10_000)).toBeGreaterThanOrEqual(240_000 + 120_000 + 60_000);
  });
});

// Platform health's walkthrough (#1730) teaches the page as it is: it opens
// "Lost work" (#1646) and reads the simulation section
// (#1647), each captioned as a loss ratio where 0 is healthy. The recording
// replays these steps, so the stills carry what the script reaches.
describe("read-platform-health", () => {
  const file = join(__dirname, "../e2e/walkthroughs/read-platform-health.yaml");
  const w = parseWalkthrough(readFileSync(file, "utf8"), file);
  // A click's target is its selector; a wait's is { selector }.
  const selector = (t: unknown) => (typeof t === "string" ? t : ((t as { selector?: string } | undefined)?.selector ?? ""));
  const on = (needle: string) => w.steps.filter((s) => selector(s.target).includes(needle));

  it("opens Lost work and waits on its hops", () => {
    expect(on("section-pipeline").some((s) => s.kind === "click")).toBe(true);
    expect(on("pipeline-hop-").some((s) => s.kind === "wait")).toBe(true);
  });

  it("reads the hops as a loss ratio where 0 is healthy", () => {
    const captions = on("pipeline").map((s) => s.caption).join(" ");
    expect(captions).toMatch(/loss ratio/);
    expect(captions).toMatch(/0% is healthy/);
  });

  it("reads the simulation section as a loss ratio where 0 is healthy", () => {
    const sim = on("platform-simulation");
    expect(sim.some((s) => s.kind === "wait")).toBe(true);
    expect(sim.map((s) => s.caption).join(" ")).toMatch(/loss ratio.*0 is healthy/);
  });
});

function scripts(): [string, string][] {
  const dir = join(process.cwd(), "e2e/walkthroughs");
  return readdirSync(dir)
    .filter((f) => f.endsWith(".yaml"))
    .map((f) => [f, readFileSync(join(dir, f), "utf8")]);
}

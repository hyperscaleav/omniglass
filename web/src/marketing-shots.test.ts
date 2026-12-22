import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  CAMERA,
  beatEnds,
  beatStill,
  CAPTURE_CSS,
  LOOP_MAX_BYTES,
  LOOP_MAX_SECONDS,
  LOOP_MAX_SECONDS_CAP,
  LOOP_MIN_SECONDS,
  budgetProblems,
  loopMaxBytes,
  renderSize,
  pointerTrack,
  jpegSize,
  frameSizeProblem,
  cameraTail,
  retime,
  memberRefs,
  substituteRefs,
  thinFrames,
  concatList,
  buildManifest,
  cameraTrack,
  lapseBadges,
  MIN_LAPSE_BADGE,
  spotFor,
  MAX_FAST,
  LOOP_TOLERANCE,
  PACE,
  authoredSeconds,
  lapseSpeed,
  overrunReport,
  frameFor,
  followFrame,
  clickFrame,
  landWaitMs,
  lapseLabel,
  frameRect,
  missingText,
  conditionMet,
  destProblem,
  expandAddress,
  parseShots,
  pick,
  pointerX,
  referencedResources,
  replayProblems,
  setupProblems,
  shotFiles,
} from "../e2e/marketinglib.mjs";

const LAB = "lab: { scenario: corporate, systems: 1000 }\n";
const STILL = "  - id: a-still\n    kind: still\n    alt: A still.\n    start: /explore\n";

describe("parseShots", () => {
  it("accepts a minimal list and defaults the viewport", () => {
    const { list, problems } = parseShots(`${LAB}shots:\n${STILL}`);
    expect(problems).toEqual([]);
    expect(list?.lab).toEqual({ scenario: "corporate", systems: 1000, omnibotReplay: "", healthHistory: false });
    expect(list?.shots[0].viewport).toEqual({ width: 1440, height: 900 });
  });

  it("takes a list viewport, and a shot's own over it", () => {
    const { list } = parseShots(
      `${LAB}viewport: { width: 1280, height: 800 }\nshots:\n${STILL}  - id: wide\n    kind: still\n    alt: Wide.\n    start: /explore\n    viewport: { width: 1920, height: 1080 }\n`,
    );
    expect(list?.shots.map((s: { viewport: unknown }) => s.viewport)).toEqual([
      { width: 1280, height: 800 },
      { width: 1920, height: 1080 },
    ]);
  });

  it("rejects a shot without alt, naming the shot", () => {
    const { list, problems } = parseShots(`${LAB}shots:\n  - id: mute\n    kind: still\n    start: /explore\n`);
    expect(list).toBeNull();
    expect(problems).toContain("shot mute: needs alt text (the page's description of the capture)");
  });

  it("rejects a bad id, a duplicate id and an unknown kind", () => {
    const { problems } = parseShots(
      `${LAB}shots:\n  - id: Bad_Id\n    kind: still\n    alt: x\n    start: /a\n  - id: dup\n    kind: still\n    alt: x\n    start: /a\n  - id: dup\n    kind: movie\n    alt: x\n    start: /a\n`,
    );
    expect(problems.join("\n")).toContain("shot Bad_Id: id must be lowercase letters, digits and hyphens");
    expect(problems).toContain("shot dup: id is used twice");
    expect(problems).toContain("shot dup: kind is still or loop");
  });

  it("rejects a loop with no steps and a caption on a step", () => {
    const { problems } = parseShots(
      `${LAB}shots:\n  - id: empty\n    kind: loop\n    alt: x\n    start: /a\n  - id: talky\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - click: button\n        caption: hi\n`,
    );
    expect(problems).toContain("shot empty: a loop needs steps");
    expect(problems).toContain("shot talky: step 1 has a caption: a marketing capture has none");
  });

  it("rejects an Escape: it swaps the view with nothing on screen to show why (#2868)", () => {
    const { problems } = parseShots(
      `${LAB}shots:\n  - id: back\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - press: Escape\n      - press: Enter\n`,
    );
    expect(problems).toEqual([
      "shot back: step 1 (press): Escape closes a drawer with no pointer to show it; click its Back or Close button instead",
    ]);
  });

  it("rejects a step with two kinds, an unknown key and a bad hold", () => {
    const { problems } = parseShots(
      `${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - click: a\n        hover: b\n      - click: a\n        speed: 2\n      - click: a\n        hold: 99999\n`,
    );
    expect(problems.join("\n")).toContain("shot s: step 1 must have exactly one kind");
    expect(problems).toContain('shot s: step 2 (click) has unknown key "speed"');
    expect(problems.join("\n")).toContain("shot s: step 3 (click): hold must be whole milliseconds");
  });

  it("parses the steps of the walkthrough grammar", () => {
    const { list, problems } = parseShots(
      `${LAB}shots:\n  - id: g\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - goto: /b\n      - click: { role: button, name: Go }\n      - type: { target: "#f", text: hello }\n      - select: { target: "#s", value: v }\n      - press: Enter\n      - wait: { text: Done, timeout: 5000 }\n        hold: 300\n`,
    );
    expect(problems).toEqual([]);
    expect(list?.shots[0].steps.map((s: { kind: string }) => s.kind)).toEqual(["goto", "click", "type", "select", "press", "wait"]);
    expect(list?.shots[0].steps[5]).toMatchObject({ timeout: 5000, hold: 300 });
  });

  it("takes replace on a type step, and rejects it elsewhere or non-boolean", () => {
    const ok = parseShots(`${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - type: { target: "#f", text: hi, replace: true }\n`);
    expect(ok.problems).toEqual([]);
    expect(ok.list?.shots[0].steps[0]).toMatchObject({ kind: "type", replace: true });
    const bad = parseShots(`${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - type: { target: "#f", text: hi, replace: yes please }\n      - select: { target: "#f", value: v, replace: true }\n`);
    expect(bad.problems).toContain("shot s: step 1 (type): replace is true or false");
    expect(bad.problems).toContain('shot s: step 2 (select) has unknown key "replace"');
  });

  it("parses prep steps off a loop, and refuses them on a still", () => {
    const ok = parseShots(`${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    prep:\n      - click: button\n    steps:\n      - hover: a\n`);
    expect(ok.problems).toEqual([]);
    expect(ok.list?.shots[0].prep).toHaveLength(1);
    const bad = parseShots(`${LAB}shots:\n  - id: s\n    kind: still\n    alt: x\n    start: /a\n    prep:\n      - click: button\n        caption: no\n`);
    expect(bad.problems).toContain("shot s: prep step 1 has a caption: a marketing capture has none");
    expect(bad.problems).toContain("shot s: prep belongs on a loop (a still is shot after its steps)");
  });

  it("parses setup: calls and awaited state, and rejects a malformed item", () => {
    const ok = parseShots(
      `${LAB}setup:\n  - put: /components/{a.$comp.b}/impairment\n    body: { unplugged: true }\n  - wait: { get: /alarms, field: alarms.0.active, equals: true, timeout: 5000 }\nshots:\n${STILL}`,
    );
    expect(ok.problems).toEqual([]);
    expect(ok.list?.setup[0]).toMatchObject({ kind: "call", method: "PUT" });
    expect(ok.list?.setup[1]).toMatchObject({ kind: "await", field: "alarms.0.active", timeout: 5000 });
    const bad = parseShots(`${LAB}setup:\n  - put: components/x\n  - frob: 1\nshots:\n${STILL}`);
    expect(bad.problems.join("\n")).toContain("the list setup item 1: put must be an API path starting with");
    expect(bad.problems.join("\n")).toContain("the list setup item 2 must be one of put, post, patch or wait");
  });

  it("takes a health_history switch on the lab, off unless set, and refuses one that is not a boolean", () => {
    const shots = "shots:\n  - id: s\n    kind: still\n    alt: x\n    start: /a\n";
    expect(parseShots(`lab: { scenario: corporate, systems: 1000 }\n${shots}`).list?.lab.healthHistory).toBe(false);
    expect(parseShots(`lab: { scenario: corporate, systems: 1000, health_history: true }\n${shots}`).list?.lab.healthHistory).toBe(true);
    expect(parseShots(`lab: { scenario: corporate, systems: 1000, health_history: yes please }\n${shots}`).problems).toContain(
      "lab health_history is true or false: whether the lab seeds its scenario's health storyline",
    );
  });

  it("rejects a lab without a size, and a non-YAML list", () => {
    expect(parseShots("lab: { scenario: corporate }\nshots: []\n").problems).toContain(
      "lab must be { scenario, systems (a positive whole number), omnibot_replay? }",
    );
    expect(parseShots("{ unclosed").problems[0]).toContain("is not YAML");
  });

  it("parses the committed shot list: nine shots, the two kinds, every one with alt", () => {
    const text = readFileSync(join(__dirname, "../e2e/marketing/shots.yaml"), "utf8");
    const { list, problems } = parseShots(text);
    expect(problems).toEqual([]);
    // The captures' lab seeds the corporate storyline's 30 days of health (#2729).
    expect(list?.lab).toMatchObject({ scenario: "corporate", systems: 1000, omnibotReplay: "corporate-outage", healthHistory: true });
    const byId = Object.fromEntries((list?.shots ?? []).map((s: { id: string; kind: string }) => [s.id, s.kind]));
    expect(byId).toEqual({
      "fleet-overview": "loop",
      "omniglass-teaser": "loop",
      "fleet-explore": "loop",
      "fleet-scale": "loop",
      "credential-fix": "loop",
      "device-everything": "loop",
      "alarm-outage": "loop",
      "system-why": "still",
      "omnibot-ask": "loop",
    });
    for (const s of list?.shots ?? []) expect(s.alt.length).toBeGreaterThan(20);
  });
});

describe("budgetProblems", () => {
  it("passes a loop inside the budget", () => {
    expect(budgetProblems("a", { seconds: 7, bytes: 900_000 })).toEqual([]);
    expect(budgetProblems("a", { seconds: LOOP_MIN_SECONDS, bytes: LOOP_MAX_BYTES })).toEqual([]);
    expect(budgetProblems("a", { seconds: LOOP_MAX_SECONDS, bytes: 1 })).toEqual([]);
  });

  it("names the shot and the limit for a loop too short, too long or too big", () => {
    expect(budgetProblems("quick", { seconds: 4.2, bytes: 1000 })).toEqual(["shot quick: loop is 4.2s, under the 5s minimum"]);
    expect(budgetProblems("slow", { seconds: 10.5, bytes: 1000 })).toEqual(["shot slow: loop is 10.5s, over the 9s maximum and its 15% allowance for the lab's speed (10.35s)"]);
    expect(budgetProblems("fat", { seconds: 7, bytes: 4_000_001 })).toEqual(["shot fat: loop is 4000001 bytes, over the 4000000-byte limit"]);
  });

  it("lets a loop run up to LOOP_TOLERANCE past its maximum, since the lab sets how long its waits take", () => {
    expect(LOOP_TOLERANCE).toBe(0.15);
    expect(budgetProblems("a", { seconds: 9.5, bytes: 1000 })).toEqual([]);
    expect(budgetProblems("a", { seconds: 10.35, bytes: 1000 })).toEqual([]);
    expect(budgetProblems("a", { seconds: 10.36, bytes: 1000 })).toHaveLength(1);
    expect(budgetProblems("a", { seconds: 16, bytes: 1000 }, 14)).toEqual([]);
  });

  it("reports every limit a loop is over, and an unmeasured duration", () => {
    expect(budgetProblems("both", { seconds: 20, bytes: 6_000_000 })).toHaveLength(2);
    expect(budgetProblems("nan", { seconds: NaN, bytes: 1000 })[0]).toContain("under the 5s minimum");
  });
});

describe("destProblem", () => {
  it("names an unset, empty or relative destination and accepts an absolute one", () => {
    expect(destProblem(undefined)).toContain("MARKETING_DEST is not set");
    expect(destProblem("")).toContain("MARKETING_DEST is not set");
    expect(destProblem("images/shots")).toBe('MARKETING_DEST "images/shots" is not an absolute path');
    expect(destProblem("/srv/landing/public/images/omniglass/shots")).toBeNull();
  });
});

describe("buildManifest", () => {
  const lab = { scenario: "corporate", systems: 1000 };
  const shots = [
    { id: "a-loop", kind: "loop" as const, file: "a-loop.mp4", poster: "a-loop.webp", alt: "A loop.", width: 1440, height: 900 },
    { id: "a-still", kind: "still" as const, file: "a-still.webp", alt: "A still.", width: 1440, height: 900 },
  ];

  it("writes bare names, alt text and the lab, with a poster on loops only", () => {
    const m = buildManifest({ generatedAt: "2026-11-23T00:00:00.000Z", lab, shots });
    expect(m).toEqual({
      generatedAt: "2026-11-23T00:00:00.000Z",
      lab: { scenario: "corporate", systems: 1000 },
      shots: [
        { id: "a-loop", kind: "loop", file: "a-loop.mp4", poster: "a-loop.webp", alt: "A loop.", width: 1440, height: 900 },
        { id: "a-still", kind: "still", file: "a-still.webp", alt: "A still.", width: 1440, height: 900 },
      ],
    });
  });

  it("refuses a missing alt, a path in a file name and a loop with no poster", () => {
    expect(() => buildManifest({ generatedAt: "x", lab, shots: [{ ...shots[1], alt: "" }] })).toThrow("shot a-still: alt is required");
    expect(() => buildManifest({ generatedAt: "x", lab, shots: [{ ...shots[1], file: "../x.webp" }] })).toThrow("is not a bare file name");
    expect(() => buildManifest({ generatedAt: "x", lab, shots: [{ ...shots[0], poster: undefined }] })).toThrow("is not a bare file name");
  });

  it("carries a loop's beats and drops them from a still", () => {
    const beats = [{ step: 2, from: 1, to: 2.5, frame: { x: 0, y: 0, width: 720, height: 450 } }];
    const m = buildManifest({ generatedAt: "x", lab, shots: [{ ...shots[0], beats }, { ...shots[1], beats }] });
    expect(m.shots[0]).toMatchObject({ id: "a-loop", beats });
    expect(m.shots[1]).not.toHaveProperty("beats");
  });

  it("names a shot's files by kind", () => {
    expect(shotFiles({ id: "x", kind: "loop" })).toEqual({ file: "x.mp4", poster: "x.webp" });
    expect(shotFiles({ id: "x", kind: "still" })).toEqual({ file: "x.webp", poster: "x.webp" });
  });
});

describe("addresses and conditions", () => {
  it("encodes a braced address whole, leaving the route around it", () => {
    expect(expandAddress("/components/{a.b.$comp.display-1}/impairment")).toBe("/components/a.b.%24comp.display-1/impairment");
    expect(expandAddress("/endpoints/{a.$comp.v/https}")).toBe("/endpoints/a.%24comp.v%2Fhttps");
    expect(expandAddress("/systems/hq-mr86-1/health")).toBe("/systems/hq-mr86-1/health");
  });

  it("reads a dotted field through objects and arrays", () => {
    const body = { alarms: [{ active: true }, { active: false }], health: "degraded" };
    expect(pick(body, "alarms.0.active")).toBe(true);
    expect(pick(body, "alarms.1.active")).toBe(false);
    expect(pick(body, "health")).toBe("degraded");
    expect(pick(body, "alarms.5.active")).toBeUndefined();
    expect(pick(null, "a")).toBeUndefined();
  });

  it("compares by value", () => {
    expect(conditionMet(true, true)).toBe(true);
    expect(conditionMet("rejected", "up")).toBe(false);
    expect(conditionMet({ a: 1 }, { a: 1 })).toBe(true);
  });

  it("finds the components, systems and endpoints a list names, not what it creates", () => {
    const { list: parsed } = parseShots(
      `${LAB}setup:\n  - put: /components/{a.$comp.d}/impairment\n    body: { unplugged: true }\n  - post: /secrets\n    body: { name: s }\n  - patch: /endpoints/{a.$comp.v/https}\n    body: { inputs: {} }\n  - wait: { get: /systems/hq-mr86-1/health, field: health, equals: degraded }\nshots:\n  - id: s\n    kind: still\n    alt: x\n    start: /systems/hq-mr65-59\n`,
    );
    const list = parsed!;
    const refs = referencedResources(list.setup, list.shots[0].start);
    expect(refs.map((r: { kind: string; id: string }) => `${r.kind}:${r.id}`)).toEqual([
      "component:a.$comp.d",
      "endpoint:a.$comp.v/https",
      "system:hq-mr86-1",
      "system:hq-mr65-59",
    ]);
    expect(refs[0].path).toBe("/components/{a.$comp.d}");
  });
});

describe("the capture-only stylesheet", () => {
  it("hides the lab banner, and nothing else", () => {
    expect(CAPTURE_CSS).toContain('[data-testid="lab-banner"]');
    // Placeholders go; data never does: no rule reaches a table, a row or a figure.
    expect(CAPTURE_CSS.split("\n")).toHaveLength(1);
    expect(CAPTURE_CSS).not.toMatch(/table|tr\b|treeitem|health|alarm/i);
  });
});

const LOOP = (steps: string) =>
  `${LAB}shots:\n  - id: a-loop\n    kind: loop\n    alt: A loop.\n    start: /explore\n    steps:\n${steps}`;

describe("focus and zoom on a step", () => {
  it("takes here, out, a target of its own, and a zoom with a focus", () => {
    const { list, problems } = parseShots(
      LOOP(
        "      - click: { role: button, name: Go }\n        focus: here\n        zoom: 1.5\n" +
          "      - wait: { text: Done }\n        focus: { selector: '#panel' }\n" +
          "      - press: Enter\n        focus: out\n",
      ),
    );
    expect(problems).toEqual([]);
    const steps = list?.shots[0].steps ?? [];
    expect(steps.map((s: { focus?: unknown; zoom?: number }) => [s.focus, s.zoom])).toEqual([
      ["here", 1.5],
      [{ selector: "#panel" }, undefined],
      ["out", undefined],
    ]);
  });

  it("names a zoom out of range, a zoom with no focus, and here on a step with no target", () => {
    const { problems } = parseShots(
      LOOP(
        "      - click: a\n        focus: here\n        zoom: 3.5\n" +
          "      - click: b\n        zoom: 1.5\n" +
          "      - press: Enter\n        focus: here\n",
      ),
    );
    expect(problems).toEqual([
      `shot a-loop: step 1 (click): zoom must be a number from ${CAMERA.minZoom} to ${CAMERA.maxZoom}`,
      "shot a-loop: step 2 (click): zoom goes with a focus on a target",
      "shot a-loop: step 3 (press): focus here needs a step with a target",
    ]);
  });

  it("takes spot: false on a focus on a target, and names it anywhere else", () => {
    const ok = parseShots(LOOP("      - click: a\n        focus: here\n        spot: false\n"));
    expect(ok.problems).toEqual([]);
    expect(ok.list?.shots[0].steps[0].spot).toBe(false);
    const { problems } = parseShots(
      LOOP("      - click: a\n        focus: here\n        spot: true\n" + "      - click: b\n        spot: false\n"),
    );
    expect(problems).toEqual([
      "shot a-loop: step 1 (click): spot takes only false, to light the whole frame",
      "shot a-loop: step 2 (click): spot goes with a focus on a target",
    ]);
  });

  it("refuses a focus on a still and on a loop's prep, which is cut", () => {
    const still = parseShots(`${LAB}shots:\n${STILL}    steps:\n      - click: a\n        focus: here\n`);
    expect(still.problems).toEqual(["shot a-still: step 1 has a focus: the camera moves on a loop only"]);
    const prep = parseShots(LOOP("      - click: a\n").replace("    steps:", "    prep:\n      - click: b\n        focus: here\n    steps:"));
    expect(prep.problems).toEqual(["shot a-loop: prep step 1 has a focus: prep is cut from the recording"]);
  });
});

describe("expect on a beat", () => {
  it("takes the text a focused beat's frame must show", () => {
    const { list, problems } = parseShots(LOOP("      - click: a\n        focus: here\n        expect: [Reachability lost, display-1]\n"));
    expect(problems).toEqual([]);
    expect(list?.shots[0].steps[0].expect).toEqual(["Reachability lost", "display-1"]);
  });

  it("names an expect with no focus, on a focus out, and one that is not a list of text", () => {
    const { problems } = parseShots(
      LOOP(
        "      - click: a\n        expect: [x]\n" +
          "      - click: b\n        focus: out\n        expect: [x]\n" +
          "      - click: c\n        focus: here\n        expect: x\n" +
          "      - click: d\n        focus: here\n        expect: []\n",
      ),
    );
    expect(problems).toEqual([
      "shot a-loop: step 1 (click): expect goes with a focus on a target",
      "shot a-loop: step 2 (click): expect goes with a focus on a target",
      "shot a-loop: step 3 (click): expect is a list of the text the frame must show",
      "shot a-loop: step 4 (click): expect is a list of the text the frame must show",
    ]);
  });
});

describe("a beat's frame and its text", () => {
  const vp = { width: 1440, height: 900 };

  it("is the part of the capture the landed camera shows, and the part of that on screen", () => {
    expect(frameRect({ scale: 2, x: 720, y: 450 }, vp)).toEqual({
      rect: { x: 360, y: 225, width: 720, height: 450 },
      onScreen: { x: 360, y: 225, width: 720, height: 450 },
    });
    // Centred near the right edge: the frame reaches past it, the backdrop shows there.
    expect(frameRect({ scale: 2, x: 1300, y: 450 }, vp)).toEqual({
      rect: { x: 940, y: 225, width: 720, height: 450 },
      onScreen: { x: 940, y: 225, width: 500, height: 450 },
    });
  });

  it("finds expected text across pieces and spacing, and names what is missing", () => {
    const seen = ["Reachability lost", "display-1", "impairs  Main\nDisplay"];
    expect(missingText(seen, ["Reachability lost display-1", "impairs Main Display"])).toEqual([]);
    expect(missingText(seen, ["Acknowledge", "display-1"])).toEqual(["Acknowledge"]);
  });
});

describe("frameFor", () => {
  const vp = { width: 1440, height: 900 };

  it("is the whole frame for no box", () => {
    expect(frameFor(null, vp)).toEqual({ scale: 1, x: 720, y: 450 });
  });

  it("fits a box with a margin, capped at the largest zoom", () => {
    // 576 x 360 with a 10% margin each side fits at 2x.
    expect(frameFor({ x: 432, y: 270, width: 576, height: 360 }, vp).scale).toBe(2);
    expect(frameFor({ x: 700, y: 440, width: 10, height: 10 }, vp).scale).toBe(CAMERA.maxZoom);
    expect(frameFor({ x: 0, y: 0, width: 1440, height: 900 }, vp).scale).toBe(1);
  });

  it("takes a zoom over the fit, and centres the box away from the capture's edges", () => {
    const f = frameFor({ x: 600, y: 400, width: 40, height: 20 }, vp, 1.5);
    expect(f).toEqual({ scale: 1.5, x: 620, y: 410 });
  });

  it("never looks past the capture: a box at its edge sits off centre instead", () => {
    // At 1.5 the frame is 960 x 600: a chip in the top-left corner puts the
    // frame's centre 480 x 300 in, not on the chip, so no backdrop shows.
    expect(frameFor({ x: 10, y: 10, width: 40, height: 20 }, vp, 1.5)).toEqual({ scale: 1.5, x: 480, y: 300 });
    // At 2 the frame is 720 x 450: a span at the right end, 1300 to 1400.
    expect(frameFor({ x: 1300, y: 400, width: 100, height: 14 }, vp, 2)).toEqual({ scale: 2, x: 1080, y: 407 });
  });

  it("keeps a box taller than the frame's top in view, a margin in", () => {
    // At 1.2 the frame is 750 tall; a 1000-tall card at y=100 keeps its top 75 in.
    const f = frameFor({ x: 400, y: 100, width: 600, height: 1000 }, vp, 1.2);
    expect(f).toEqual({ scale: 1.2, x: 700, y: 100 - 75 + 375 });
  });
});

describe("followFrame", () => {
  const vp = { width: 1440, height: 900 };
  // At 2x on a form in the right half: the frame is 720 x 450, centred at 1080, 300.
  const form = { scale: 2, x: 1080, y: 300 };

  it("leaves the camera where it is while the target is in its frame", () => {
    expect(followFrame({ x: 1000, y: 250, width: 80, height: 30 }, form, vp)).toBeNull();
  });

  it("pans at the same zoom to a target outside the frame, so the click is on screen", () => {
    // The Issue button below the form, at y 600: outside a frame that ends at 525.
    expect(followFrame({ x: 1300, y: 600, width: 60, height: 28 }, form, vp)).toEqual(frameFor({ x: 1300, y: 600, width: 60, height: 28 }, vp, 2));
  });

  it("pans for a target only partly in frame, or within the margin of its edge", () => {
    expect(followFrame({ x: 1000, y: 500, width: 80, height: 40 }, form, vp)).not.toBeNull();
  });

  it("never moves a camera showing the whole capture", () => {
    expect(followFrame({ x: 10, y: 10, width: 20, height: 20 }, { scale: 1, x: 720, y: 450 }, vp)).toBeNull();
  });
});

describe("clickFrame", () => {
  const vp = { width: 1440, height: 900 };
  const button = { x: 1300, y: 600, width: 60, height: 28 };

  it("closes in on a click target from a wider frame, to the click zoom", () => {
    const f = clickFrame(button, { scale: 1, x: 720, y: 450 }, vp);
    expect(f).toEqual(frameFor(button, vp, CAMERA.clickZoom));
  });

  it("keeps a closer zoom it already holds, panning only if the target is out of frame", () => {
    expect(clickFrame(button, { scale: 2.6, x: 1300, y: 610 }, vp)).toBeNull();
    expect(clickFrame(button, { scale: 2.6, x: 700, y: 300 }, vp)).toEqual(frameFor(button, vp, 2.6));
  });

  it("closes in on a target in frame when the frame is too wide to read it", () => {
    expect(clickFrame(button, { scale: 1.4, x: 1000, y: 500 }, vp)).toEqual(frameFor(button, vp, CAMERA.clickZoom));
  });
});

describe("landWaitMs", () => {
  it("holds a click the camera moved for until the move lands, beyond the pointer's glide", () => {
    expect(landWaitMs(true)).toBe(Math.max(0, CAMERA.ease * 1000 - PACE.glide));
    expect(landWaitMs(true)).toBeGreaterThan(0);
  });

  it("adds nothing when the camera did not move", () => {
    expect(landWaitMs(false)).toBe(0);
  });
});

describe("member addresses", () => {
  it("finds each {@system/member} in a path, once", () => {
    expect(memberRefs("/components/{@hq-conf-1/videobar-1}/simulation:fire")).toEqual([{ ref: "{@hq-conf-1/videobar-1}", system: "hq-conf-1", member: "videobar-1" }]);
    expect(memberRefs("/components/{@a/b}?x={@a/b}")).toHaveLength(1);
    expect(memberRefs("/components/{hq.x.$comp.display-1}/impairment")).toEqual([]);
  });

  it("puts each member's component id in its place, and refuses one it was not given", () => {
    const ids = new Map([["{@hq-conf-1/videobar-1}", "01a2"]]);
    expect(substituteRefs("/components/{@hq-conf-1/videobar-1}?tab=timeline", ids)).toBe("/components/01a2?tab=timeline");
    expect(() => substituteRefs("/components/{@hq-conf-1/dsp-1}", ids)).toThrow("{@hq-conf-1/dsp-1}");
  });
});

describe("beatEnds", () => {
  it("ends a beat at the next focus, through a wait that closed it early", () => {
    const beats = [{ from: 2.468, to: 2.475 }, { from: 4.286, to: 6.9 }];
    const events = [{ t: 2.468, box: null }, { t: 4.286, box: null }];
    expect(beatEnds(beats, events)).toEqual([{ from: 2.468, to: 4.286 }, { from: 4.286, to: 6.9 }]);
  });

  it("runs a beat on through a camera that follows the pointer", () => {
    const beats = [{ from: 1, to: 2 }];
    const events = [{ t: 1, box: null }, { t: 1.5, box: { x: 1, y: 1, width: 5, height: 5 }, follow: true as const }, { t: 3, box: null }];
    expect(beatEnds(beats, events)).toEqual([{ from: 1, to: 3 }]);
  });
});

describe("beatStill", () => {
  it("takes the still when the frame was checked, once the camera has landed", () => {
    expect(beatStill({ from: 1, at: 3, to: 5 })).toBe(3);
    expect(beatStill({ from: 2.497, at: 2.499, to: 4.292 })).toBe(2.497 + CAMERA.ease);
  });

  it("never past the beat's end", () => {
    expect(beatStill({ from: 1, at: 1.1, to: 1.3 })).toBe(1.25);
  });
});

describe("cameraTrack", () => {
  const vp = { width: 1440, height: 900 };
  const box = { x: 600, y: 400, width: 100, height: 50 };

  it("eases in on a focus and back out before the loop's end", () => {
    const moves = cameraTrack([{ t: 1, box, zoom: 1.5 }], vp, 6);
    expect(moves).toEqual([
      { at: 1, dur: CAMERA.ease, scale: 1.5, x: 650, y: 425, spot: { x: 588, y: 388, width: 124, height: 74 } },
      { at: 6 - CAMERA.ease, dur: CAMERA.ease, scale: 1, x: 720, y: 450, spot: null },
    ]);
  });

  it("lights the whole frame on a focus that asks for no spot", () => {
    const moves = cameraTrack([{ t: 1, box, zoom: 1.5, spot: false }], vp, 6);
    expect(moves[0]).toEqual({ at: 1, dur: CAMERA.ease, scale: 1.5, x: 650, y: 425, spot: null });
  });

  it("waits for a move to land before the next, and drops one that changes nothing", () => {
    const moves = cameraTrack(
      [
        { t: 1, box, zoom: 1.5 },
        { t: 1.2, box: null },
        { t: 2.5, box: null },
      ],
      vp,
      6,
    );
    expect(moves.map((m: { at: number; scale: number }) => [m.at, m.scale])).toEqual([
      [1, 1.5],
      [1 + CAMERA.ease, 1],
    ]);
  });

  it("drops a focus too late to land, and still ends on the whole frame", () => {
    const moves = cameraTrack([{ t: 1, box, zoom: 2 }, { t: 5.8, box: null }], vp, 6);
    expect(moves.at(-1)).toMatchObject({ scale: 1, x: 720, y: 450 });
    expect(moves.at(-1)!.at + moves.at(-1)!.dur).toBeLessThanOrEqual(6);
  });

  it("is empty with no focus", () => {
    expect(cameraTrack([], vp, 6)).toEqual([]);
  });
});

describe("the spotlight and the sped-up badge", () => {
  const vp = { width: 1440, height: 900 };

  it("lights the focus box with a margin, kept on the capture", () => {
    expect(spotFor({ x: 600, y: 400, width: 100, height: 50 }, vp)).toEqual({ x: 588, y: 388, width: 124, height: 74 });
    expect(spotFor({ x: 4, y: 0, width: 100, height: 50 }, vp)).toEqual({ x: 0, y: 0, width: 116, height: 62 });
  });

  it("lights nothing for the whole frame, or a box that fills it", () => {
    expect(spotFor(null, vp)).toBeNull();
    expect(spotFor({ x: 0, y: 0, width: 1400, height: 880 }, vp)).toBeNull();
  });

  it("badges each lapse in the clip's own time, and skips one too short to read", () => {
    const lapses = [{ from: 1, to: 3, speed: 2 }, { from: 5, to: 65, speed: 32 }, { from: 70, to: 71, speed: 4 }];
    expect(lapseBadges(lapses)).toEqual([
      { from: 1, to: 2, speed: 2, label: "+2 s" },
      { from: 4, to: 5.875, speed: 32, label: "+60 s" },
    ]);
  });

  it("badges a lapse that plays exactly the shortest badged length, whatever rounding does", () => {
    for (const [from, real] of [[12.345, 3.333], [4.2, 5.7], [0.1, 9.9]]) {
      const lapses = [{ from, to: from + real, speed: lapseSpeed(real, MIN_LAPSE_BADGE) }];
      expect(lapseBadges(lapses)).toHaveLength(1);
    }
  });

  it("reads a lapse's derived speed as a whole number on its badge", () => {
    expect(lapseBadges([{ from: 0, to: 28.5, speed: 31.67 }])).toEqual([{ from: 0, to: 0.9, speed: 32, label: "+29 s" }]);
  });

  it("labels a lapse by the real time it covers, as a clock would", () => {
    expect(lapseLabel(45)).toBe("+45 s");
    expect(lapseLabel(89)).toBe("+89 s");
    expect(lapseLabel(180)).toBe("+3 min");
    expect(lapseLabel(600)).toBe("+10 min");
    expect(lapseLabel(7200)).toBe("+2 h");
  });
});

describe("the camera's tail and time-lapsed waits", () => {
  it("keeps recording after a clip's last focus, and not after a zoom-out", () => {
    expect(cameraTail([])).toBe(0);
    expect(cameraTail([{ t: 1, box: { x: 1, y: 1, width: 5, height: 5 } }])).toBeCloseTo(0.75);
    expect(cameraTail([{ t: 1, box: { x: 1, y: 1, width: 5, height: 5 } }, { t: 2, box: null }])).toBe(0);
    // the last event by time, whatever order they were logged in
    expect(cameraTail([{ t: 5, box: null }, { t: 1, box: { x: 1, y: 1, width: 5, height: 5 } }])).toBe(0);
  });

  it("keeps a lapse as short as its speed: a run of frames closer than a gap thins to one per gap", () => {
    // 180 s of frames at 30 a second, retimed into 0.6 s of clip: each is
    // 0.0001 s apart, and the joined clip gave each at least 0.001 s, so the
    // lapse played for 5.4 s (#2722).
    const lapse = Array.from({ length: 5400 }, (_, i) => ({ t: 1 + i * (0.6 / 5400), data: String(i) }));
    const frames = [{ t: 0, data: "a" }, ...lapse, { t: 1.6, data: "z" }];
    const kept = thinFrames(frames, 0.04);
    expect(kept[0]).toEqual({ t: 0, data: "a" });
    expect(kept[kept.length - 1]).toEqual({ t: 1.6, data: "z" });
    // 0.6 s at one frame per 0.04 s, give or take the run's ends.
    expect(kept.length).toBeGreaterThanOrEqual(15);
    expect(kept.length).toBeLessThanOrEqual(19);
    for (let i = 1; i < kept.length - 1; i++) expect(kept[i].t - kept[i - 1].t).toBeGreaterThanOrEqual(0.04);
    // the joined clip is as long as the frames span, not stretched
    const total = concatList(kept, (i) => `f${i}.jpg`)
      .split("\n")
      .filter((l) => l.startsWith("duration"))
      .reduce((sum, l) => sum + Number(l.split(" ")[1]), 0);
    expect(total).toBeCloseTo(1.6 + 0.04, 2);
  });

  it("leaves frames already a gap apart alone", () => {
    const frames = [0, 0.05, 0.1, 0.2].map((t) => ({ t, data: String(t) }));
    expect(thinFrames(frames, 0.04)).toEqual(frames);
  });

  it("shortens each second inside a lapse by its speed and leaves the rest", () => {
    const lapses = [{ from: 2, to: 6, speed: 4 }];
    expect(retime(1, lapses)).toBe(1);
    expect(retime(2, lapses)).toBe(2);
    expect(retime(4, lapses)).toBeCloseTo(2.5);
    expect(retime(6, lapses)).toBeCloseTo(3);
    expect(retime(8, lapses)).toBeCloseTo(5);
    expect(retime(3, [])).toBe(3);
  });

  it("composes lapses in order", () => {
    const lapses = [{ from: 1, to: 3, speed: 2 }, { from: 5, to: 9, speed: 4 }];
    expect(retime(9, lapses)).toBeCloseTo(9 - 1 - 3);
    expect(retime(10, lapses)).toBeCloseTo(6);
  });

  it("takes lapse on a wait only, as the seconds of clip it plays in", () => {
    const ok = parseShots(`${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - wait: { text: Done }\n        lapse: 1.2\n`);
    expect(ok.problems).toEqual([]);
    expect(ok.list?.shots[0].steps[0]).toMatchObject({ lapse: 1.2 });
    const bad = parseShots(`${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - click: a\n        lapse: 1\n      - wait: { text: Done }\n        lapse: 0\n      - wait: { text: Done }\n        lapse: 9.5\n`);
    expect(bad.problems).toContain("shot s: step 1 (click): lapse belongs on a wait");
    expect(bad.problems.filter((p: string) => p.includes("lapse is the seconds"))).toHaveLength(2);
  });

  it("refuses the retired fast, pointing at lapse", () => {
    const { problems } = parseShots(`${LAB}shots:\n  - id: s\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n      - wait: { text: Done }\n        fast: 4\n`);
    expect(problems).toEqual(["shot s: step 1 (wait): fast is retired; lapse: <seconds> plays the wait in that many seconds of the clip"]);
  });

  it("speeds a lapse up as much as its wait needs, never slows one down, and caps it at MAX_FAST", () => {
    expect(lapseSpeed(28.5, 0.9)).toBeCloseTo(31.67);
    expect(lapseSpeed(0.4, 0.9)).toBe(1);
    expect(lapseSpeed(0, 0.9)).toBe(1);
    expect(lapseSpeed(180, 0.6)).toBeCloseTo(300);
    expect(lapseSpeed(1200, 0.9)).toBe(MAX_FAST);
  });
});

// #2722: a wait may be for time itself, seconds of the lab running on, so a
// stretch of the room's record is long enough to see: off camera in setup (the
// room down for ten minutes before the shot), or on camera as a lapse (minutes
// after the fix, played in seconds under the speed badge).
describe("a timed wait", () => {
  const loop = (steps: string) => `${LAB}shots:\n  - id: t\n    kind: loop\n    alt: x\n    start: /a\n    steps:\n${steps}`;

  it("waits for seconds, with no target, and a lapse plays it in the lapse's seconds", () => {
    const { list, problems } = parseShots(loop("      - wait: { seconds: 180 }\n        lapse: 0.6\n"));
    expect(problems).toEqual([]);
    const step = list!.shots[0].steps[0];
    expect(step).toMatchObject({ kind: "wait", seconds: 180, lapse: 0.6 });
    expect(step.target).toBeUndefined();
    expect(authoredSeconds(list!.shots[0])).toBeCloseTo((600 + 300) / 1000);
  });

  it("spends its whole seconds on screen without a lapse", () => {
    const { list } = parseShots(loop("      - wait: { seconds: 2 }\n"));
    expect(authoredSeconds(list!.shots[0])).toBeCloseTo((2000 + 300) / 1000);
  });

  it("refuses no seconds, too many, a target beside them, and a focus on itself", () => {
    expect(parseShots(loop("      - wait: { seconds: 0 }\n")).problems.join()).toContain("seconds");
    expect(parseShots(loop("      - wait: { seconds: 999 }\n")).problems.join()).toContain("seconds");
    expect(parseShots(loop("      - wait: { seconds: 5, text: Done }\n")).problems.join()).toContain("either a target or seconds");
    expect(parseShots(loop("      - wait: { seconds: 5 }\n        focus: here\n")).problems.join()).toContain("focus here needs a target");
  });

  it("runs off camera in setup, up to fifteen minutes", () => {
    const setup = (secs: number) =>
      `${LAB}shots:\n  - id: s\n    kind: still\n    alt: x\n    start: /a\n    setup:\n      - wait: { seconds: ${secs} }\n`;
    const ok = parseShots(setup(600));
    expect(ok.problems).toEqual([]);
    expect(ok.list!.shots[0].setup[0]).toEqual({ kind: "pause", seconds: 600 });
    expect(parseShots(setup(901)).problems.join()).toContain("seconds");
    // A pause names no resource for the preflight to check.
    expect(referencedResources(ok.list!.shots[0].setup, "/systems/hq-mr86-1")).toEqual([
      { kind: "system", id: "hq-mr86-1", path: "/systems/hq-mr86-1" },
    ]);
  });
});

describe("a loop's authored length", () => {
  const shot = (steps: string, extra = "") => parseShots(LOOP(steps).replace("    kind: loop\n", `    kind: loop\n${extra}`));

  it("is what the shot list spends: holds, the recorder's pace, each lapse and the closing settle", () => {
    const { list, problems } = shot("      - goto: /b\n        hold: 500\n      - click: a\n      - type: { target: a, text: abcd }\n      - wait: { text: Done }\n        lapse: 1.5\n      - wait: { text: Done }\n      - press: Enter\n        hold: 1000\n");
    expect(problems).toEqual([]);
    const s = list!.shots[0];
    const want = (PACE.load + 500 + PACE.glide + PACE.glide + 4 * PACE.key + 1500 + 1000 + PACE.settle) / 1000;
    expect(authoredSeconds(s)).toBeCloseTo(want);
  });

  it("adds the camera's ease back out when the last focus leaves it zoomed", () => {
    const zoomed = shot("      - click: a\n        focus: here\n").list!.shots[0];
    const out = shot("      - click: a\n        focus: here\n      - press: Enter\n        focus: out\n").list!.shots[0];
    expect(authoredSeconds(zoomed) - authoredSeconds(out)).toBeCloseTo(CAMERA.ease + 0.15);
  });

  it("fails the parse when the steps alone are over the maximum, before any lab is started", () => {
    const { problems } = shot("      - click: a\n        hold: 8000\n      - click: b\n        hold: 2000\n");
    expect(problems).toEqual(["shot a-loop: its steps spend 10.8s before the lab adds any, over the 9s maximum"]);
  });
});

describe("where an overrun's seconds went", () => {
  it("names the steps the lab stretched most past what the shot list spends on them", () => {
    const steps = [
      { n: 1, kind: "click", target: "a", clip: 0.45, authored: 0.45 },
      { n: 2, kind: "wait", target: "text Done", clip: 3.2, authored: 0 },
      { n: 3, kind: "click", target: "b", clip: 1.7, authored: 0.5 },
      { n: 4, kind: "press", target: "", clip: 1.0, authored: 1.0 },
    ];
    expect(overrunReport("s", 9.6, 9, steps)).toEqual([
      "shot s: loop is 9.6s, past its 9s maximum; the lab's speed added 4.4s, most in:",
      "  step 2 (wait text Done): 3.2s, 3.2s past its 0.0s",
      "  step 3 (click b): 1.7s, 1.2s past its 0.5s",
    ]);
  });

  it("says nothing for a loop inside its maximum", () => {
    expect(overrunReport("s", 8.9, 9, [])).toEqual([]);
  });
});

describe("a loop's own maximum", () => {
  it("defaults to the usual maximum, and a loop may raise it up to the cap", () => {
    const plain = parseShots(LOOP("      - click: a\n"));
    expect(plain.list?.shots[0].maxSeconds).toBe(LOOP_MAX_SECONDS);
    const long = parseShots(LOOP("      - click: a\n").replace("    kind: loop\n", "    kind: loop\n    max_seconds: 14\n"));
    expect(long.problems).toEqual([]);
    expect(long.list?.shots[0].maxSeconds).toBe(14);
  });

  it("refuses one at or under the usual maximum, over the cap, or on a still", () => {
    for (const v of [LOOP_MAX_SECONDS, LOOP_MAX_SECONDS_CAP + 1]) {
      const { problems } = parseShots(LOOP("      - click: a\n").replace("    kind: loop\n", `    kind: loop\n    max_seconds: ${v}\n`));
      expect(problems).toEqual([`shot a-loop: max_seconds is over ${LOOP_MAX_SECONDS} and at most ${LOOP_MAX_SECONDS_CAP}`]);
    }
    const still = parseShots(`${LAB}shots:\n${STILL}    max_seconds: 12\n`);
    expect(still.problems).toEqual(["shot a-still: max_seconds belongs on a loop"]);
  });

  it("is the limit the budget holds the loop to", () => {
    expect(budgetProblems("long", { seconds: 12, bytes: 1000 }, 14)).toEqual([]);
    expect(budgetProblems("long", { seconds: 16.5, bytes: 1000 }, 14)).toEqual(["shot long: loop is 16.5s, over the 14s maximum and its 15% allowance for the lab's speed (16.1s)"]);
  });

  it("earns a byte budget at the same rate past 15 seconds, and only past it", () => {
    expect(loopMaxBytes(LOOP_MAX_SECONDS)).toBe(LOOP_MAX_BYTES);
    expect(loopMaxBytes(15)).toBe(LOOP_MAX_BYTES);
    expect(loopMaxBytes(30)).toBe(2 * LOOP_MAX_BYTES);
    expect(budgetProblems("teaser", { seconds: 28, bytes: 7_900_000 }, 30)).toEqual([]);
    expect(budgetProblems("teaser", { seconds: 28, bytes: 8_000_001 }, 30)).toEqual(["shot teaser: loop is 8000001 bytes, over the 8000000-byte limit"]);
    expect(budgetProblems("short", { seconds: 8, bytes: 4_000_001 })).toHaveLength(1);
  });
});

describe("the size a loop's frames are captured at (#2876)", () => {
  // A JPEG's size sits in its start-of-frame marker (FFC0, or FFC2 when
  // progressive), after the markers before it.
  const jpeg = (width: number, height: number, sof = 0xc0) =>
    Buffer.from([0xff, 0xd8, 0xff, 0xe0, 0x00, 0x04, 0x00, 0x00, 0xff, sof, 0x00, 0x11, 0x08, height >> 8, height & 255, width >> 8, width & 255, 0x03]);

  it("reads a JPEG's size from its frame header, baseline or progressive", () => {
    expect(jpegSize(jpeg(2880, 1800))).toEqual({ width: 2880, height: 1800 });
    expect(jpegSize(jpeg(1440, 900, 0xc2))).toEqual({ width: 1440, height: 900 });
    expect(jpegSize(Buffer.from([0x89, 0x50, 0x4e, 0x47]))).toBeNull();
  });

  it("refuses a frame not at the render size, naming both, so a 1x capture cannot pass for 2x", () => {
    const vp = { width: 1440, height: 900 };
    expect(frameSizeProblem("teaser", jpeg(2880, 1800), vp)).toBeNull();
    expect(frameSizeProblem("teaser", jpeg(1440, 900), vp)).toBe(
      "shot teaser: its frames were captured at 1440x900, not the 2880x1800 it renders at",
    );
    expect(frameSizeProblem("teaser", Buffer.from([0x89, 0x50]), vp)).toBe("shot teaser: its first frame is not a JPEG");
  });
});

describe("the pointer the camera pass draws (#2879)", () => {
  it("turns the recorder's log into glides and presses on the clip's clock", () => {
    const track = pointerTrack(
      [
        { t: 0, x: 720, y: 450, glide: 0 },
        { t: 1, x: 100, y: 200, glide: 0.25 },
        { t: 1.6, x: 100, y: 200, press: true },
      ],
      [],
    );
    expect(track).toEqual({
      glides: [
        { at: 0, dur: 0, x: 720, y: 450 },
        { at: 1, dur: 0.25, x: 100, y: 200 },
      ],
      presses: [{ at: 1.6, x: 100, y: 200 }],
    });
  });

  it("retimes through a lapse, so the pointer moves on the frame it was logged for", () => {
    // Four seconds played at 4x take one second of clip: what follows moves up three.
    const lapses = [{ from: 2, to: 6, speed: 4 }];
    const { glides, presses } = pointerTrack(
      [
        { t: 7, x: 10, y: 20, glide: 0.25 },
        { t: 7.5, x: 10, y: 20, press: true },
      ],
      lapses,
    );
    expect(glides).toEqual([{ at: 4, dur: 0.25, x: 10, y: 20 }]);
    expect(presses).toEqual([{ at: 4.5, x: 10, y: 20 }]);
  });

  it("cuts a glide short when the next starts first, so the pointer never lags behind the page", () => {
    const { glides } = pointerTrack(
      [
        { t: 1, x: 0, y: 0, glide: 0.25 },
        { t: 1.1, x: 50, y: 50, glide: 0.25 },
      ],
      [],
    );
    expect(glides.map((g: { dur: number }) => g.dur)).toEqual([0.1, 0.25]);
  });

  it("orders an unsorted log by time", () => {
    const { glides } = pointerTrack(
      [
        { t: 2, x: 2, y: 2, glide: 0 },
        { t: 1, x: 1, y: 1, glide: 0 },
      ],
      [],
    );
    expect(glides.map((g: { x: number }) => g.x)).toEqual([1, 2]);
  });
});

describe("the size a loop renders at (#2868)", () => {
  it("is twice the viewport, the pixels the frames were taken at, so a retina desktop sees no upscale", () => {
    expect(renderSize({ width: 1440, height: 900 })).toEqual({ width: 2880, height: 1800, scale: 2 });
  });

  it("carries the scale the scene applies, so the stage fills the render exactly", () => {
    for (const vp of [{ width: 1440, height: 900 }, { width: 1280, height: 720 }]) {
      const r = renderSize(vp);
      expect([r.width / r.scale, r.height / r.scale]).toEqual([vp.width, vp.height]);
    }
  });

  it("budgets about 2 Mbps for that size: 4 MB a 15 second loop", () => {
    expect(LOOP_MAX_BYTES).toBe(4_000_000);
    expect(loopMaxBytes(60)).toBe(16_000_000);
  });
});

describe("a call step", () => {
  const CALL = "      - call: { put: '/components/{a.$comp.display-1}/impairment', body: { unplugged: false } }\n";

  it("is an API request mid-clip, with its method, path and body", () => {
    const { list, problems } = parseShots(LOOP("      - click: a\n" + CALL + "        hold: 500\n"));
    expect(problems).toEqual([]);
    expect(list?.shots[0].steps[1]).toMatchObject({ kind: "call", method: "PUT", path: "/components/{a.$comp.display-1}/impairment", body: { unplugged: false }, hold: 500 });
  });

  it("names a missing method, a bad path, a missing body and a focus", () => {
    const { problems } = parseShots(
      LOOP(
        "      - call: { body: {} }\n" +
          "      - call: { put: components/x, body: {} }\n" +
          "      - call: { post: /secrets }\n" +
          "      - call: { patch: /endpoints/x, body: {} }\n        focus: '#x'\n",
      ),
    );
    expect(problems).toEqual([
      "shot a-loop: step 1 (call) needs exactly one of put, post, patch",
      'shot a-loop: step 2 (call): put must be an API path starting with "/"',
      "shot a-loop: step 3 (call): needs a body mapping",
      "shot a-loop: step 4 (call): a call is off camera, so it takes no focus",
    ]);
  });

  it("addresses the lab the way a setup item does, so the preflight checks it", () => {
    const refs = referencedResources([{ kind: "call", method: "PUT", path: "/components/{a.$comp.display-1}/impairment", body: {} }], null);
    expect(refs).toEqual([{ kind: "component", id: "a.$comp.display-1", path: "/components/{a.$comp.display-1}" }]);
  });
});

describe("where the pointer rests on a step's target", () => {
  const box = { x: 100, y: 50, width: 360, height: 36 };
  it("clicks and hovers in the middle", () => {
    expect(pointerX("click", box)).toBe(280);
    expect(pointerX("hover", box)).toBe(280);
  });
  it("types at the field's start", () => {
    expect(pointerX("type", box)).toBe(124);
  });
  it("picks a select's value from its chevron end, so the value stays in sight", () => {
    expect(pointerX("select", box)).toBe(444);
    // A narrow select still rests no further left than its middle.
    expect(pointerX("select", { x: 0, y: 0, width: 20, height: 20 })).toBe(10);
  });
});

describe("the questions a shot asks the lab's recorded omnibot (#2526)", () => {
  const ask = (text: string) => ({ id: "omnibot-ask", steps: [{ kind: "click" }, { kind: "type", target: 'textarea[aria-label="Ask omnibot"]', text }] });
  const prompts = ["Why is the 86-inch meeting room degraded?", undefined as unknown as string, "What is wrong with the main display?"];
  it("passes a question that holds one of the recording's prompts, as the replay compares them", () => {
    expect(replayProblems([ask("why is the 86-inch   meeting room degraded")], prompts)).toEqual([]);
    expect(replayProblems([ask("So: what is wrong with the main display?")], prompts)).toEqual([]);
  });
  it("names a question the recording would refuse, by shot and step", () => {
    const got = replayProblems([ask("Why is this room degraded?")], prompts);
    expect(got).toHaveLength(1);
    expect(got[0]).toContain('omnibot-ask step 2 asks omnibot "Why is this room degraded?"');
  });
  it("leaves other typing alone", () => {
    expect(replayProblems([{ id: "search", steps: [{ kind: "type", target: "input[type=search]", text: "lobby" }] }], prompts)).toEqual([]);
  });
  it("the shipped shot list asks only what its recording answers", () => {
    const list = parseShots(readFileSync(join(__dirname, "../e2e/marketing/shots.yaml"), "utf8")).list!;
    const rec = readFileSync(join(__dirname, `../../internal/lab/omnibot/${list.lab.omnibotReplay}.yaml`), "utf8");
    const recorded = [...rec.matchAll(/^\s*-?\s*prompt:\s*(.+)$/gm)].map((m) => m[1].trim());
    expect(recorded).toContain("Why is the 86-inch meeting room down?");
    expect(replayProblems(list.shots as never, recorded)).toEqual([]);
  });
});

describe("the calls a shot's setup makes, against the published API (#3731)", () => {
  const spec = JSON.parse(readFileSync(join(__dirname, "../../api/openapi.json"), "utf8"));
  const withSetup = (item: string) => parseShots(`${LAB}shots:\n${STILL}    setup:\n      - ${item}\n`).list!;
  it("names a field the API does not take, at any depth", () => {
    const got = setupProblems(withSetup("post: /event-rules\n        body: { name: a, sample_key: b, fire_event_type: c, clear_event_type: d, fire_criteria: { op: ne, value: x, nope: 1 }, selector: {} }"), spec);
    expect(got).toEqual([
      "shot a-still: POST /event-rules does not take fire_criteria.nope",
      "shot a-still: POST /event-rules does not take selector",
    ]);
  });
  it("names a field the API needs", () => {
    const got = setupProblems(withSetup("post: /event-rules\n        body: { name: a, sample_key: b, fire_criteria: { op: ne, value: x } }"), spec);
    expect(got).toContain("shot a-still: POST /event-rules needs fire_event_type");
  });
  it("names a call the API does not have", () => {
    expect(setupProblems(withSetup("put: /components/{a.b}/nothing\n        body: { a: 1 }"), spec)).toEqual(["shot a-still: PUT /components/{a.b}/nothing: the API has no such call"]);
  });
  it("the shipped shot list makes only calls the API takes", () => {
    const list = parseShots(readFileSync(join(__dirname, "../e2e/marketing/shots.yaml"), "utf8")).list!;
    expect(list.setup.length).toBeGreaterThan(0);
    expect(setupProblems(list, spec)).toEqual([]);
  });
});

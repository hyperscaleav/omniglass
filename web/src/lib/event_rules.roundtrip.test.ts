import { describe, expect, it } from "vitest";
import {
  changedBody, createBody, draftFromRule, instancesApart, lowerShort, previewBody, toBuilder, toExpression, updateBody, validateDraft, withLane, opWas,
  type EventRule, type RuleCriteriaInput, type RuleDraft, type RuleLane,
} from "./event_rules";

// The stored text is the truth (#4449, #4450): reading a rule into the form and
// writing it back without a change gives the same text on both sides, and a
// change to one side leaves the other side's text alone.

const rule = (lane: RuleLane, fire: string, clear?: string): EventRule => ({
  id: "00000000-0000-0000-0000-000000000001", namespace: "local", name: "a-rule", official: false, enabled: true,
  sample_key: "k", sample_lane: lane, fire_criteria: { expr: fire }, clear_criteria: clear === undefined ? undefined : { expr: clear },
  fire_sustain: "0s", clear_sustain: "0s", sample_window: "0s", fire_event_type: "rule-fired",
  version: 1, firing: 0, open_alarms: 0, pending_streaks: 0,
} as unknown as EventRule);

// The text the server stores for a criterion as sent.
const stored = (c: RuleCriteriaInput | undefined, lane: RuleLane, dataType?: string) =>
  c === undefined ? undefined : c.expr ?? lowerShort(c.op!, c.value as string | number, lane, dataType);

const on = (n: string, inner: string) => `instance == "${n}" && (${inner})`;

const shapes: [string, RuleLane, string, string | undefined, string?][] = [
  ["no instance", "metric", "value > 90.0", "value < 60.0"],
  ["the same instance on both sides", "metric", on("3", "value > 90.0"), on("3", "value < 60.0")],
  ["different instances", "metric", on("3", "value > 90.0"), on("4", "value < 60.0")],
  ["an instance on fire only", "metric", on("3", "value > 90.0"), "value < 60.0"],
  ["an instance on clear only", "metric", "value > 90.0", on("4", "value < 60.0")],
  ["a clear that names an instance its own way", "metric", on("3", "value > 90.0"), 'instance == "3" && value < 60.0'],
  ["a clear on another instance, not wrappable", "metric", on("3", "value > 90.0"), 'instance != "3"'],
  ["an instance with quotes and brackets", "metric", 'instance == "a \\"b\\" )(" && (value > 1.0)', 'instance == "a \\"b\\" )(" && (value < 1.0)'],
  ["an instance written with an escape", "metric", 'instance == "\\u0033" && (value > 90.0)', "value < 60.0"],
  ["a very small number", "metric", "value > 0.0000001", "value < 0.00000001"],
  ["a very large number", "metric", "value > 9007199254740991.0", "value < 100000000000000000000.0"],
  ["negative numbers", "metric", "value > -2.5", "value < -40.0"],
  ["a small negative number", "metric", "value > -0.0000001", undefined],
  ["a number by hand with no point", "metric", "value > 40", "value < 35"],
  ["a number by hand with a trailing zero", "metric", "value > 40.50", undefined],
  ["a number by hand past a float's digits", "metric", "value > 1.00000000000000000001", undefined],
  ["a minus zero", "metric", "value > -0.0", undefined],
  ["a number by hand with an exponent", "metric", "value > 1e-7", undefined],
  ["empty text", "property", 'value == ""', 'value != ""'],
  ["text with an end space", "property", 'value == "off "', 'value == " on"'],
  ["text of spaces", "property", 'value == " "', undefined],
  ["text with spaces, quotes and brackets", "property", 'value == "a \\"b\\" (c) )"', 'value != "x && (y)"'],
  ["text with a slash and a line break", "property", 'value == "a\\\\b\\nc"', undefined],
  ["text written with an escape", "property", 'value == "\\u0041"', undefined],
  ["a yes value", "property", "value == true", "value == false", "bool"],
  ["a no value", "property", "value != false", undefined, "bool"],
  ["a constant", "property", "false", "true", "bool"],
  ["empty text on one instance", "property", on("3", 'value == ""'), on("4", 'value == "off "')],
  ["expressions by hand", "metric", 'value > 40 && instance != "aux"', "value <  35.0"],
  ["expressions by hand on one instance", "metric", on("3", "value > 40 || value < 2"), on("3", "abs(value) < 1")],
];

describe("a stored rule written back unchanged keeps its text", () => {
  it.each(shapes)("%s", (_, lane, fire, clear, dataType) => {
    const r = rule(lane, fire, clear);
    const d = draftFromRule(r);
    // The form accepts what it shows.
    expect(validateDraft(d, r.name)).toEqual({});
    const body = createBody(d, dataType);
    expect(stored(body.fire_criteria, lane, dataType)).toBe(fire);
    expect(stored(body.clear_criteria, lane, dataType)).toBe(clear);
    // A change of the label saves, and sends neither side.
    expect(updateBody({ ...d, label: "New" }, r, dataType)).toEqual({ label: "New" });
    // Looking at a side the other way and back changes nothing.
    for (const side of ["fire", "clear"] as const) {
      if (side === "clear" && clear === undefined) continue;
      const expr = side === "fire" ? d.fireExpr : d.clearExpr;
      const back = expr === null ? toBuilder(toExpression(d, side, dataType), side) : toExpression(toBuilder(d, side), side, dataType);
      expect(updateBody(back, r, dataType)).toEqual({});
    }
  });
});

describe("changing one side leaves the other as stored (#4449)", () => {
  const threshold = (d: RuleDraft): RuleDraft =>
    d.fireExpr === null ? { ...d, fireValue: "95" } : { ...d, fireExpr: "value > 95.0" };

  it.each([
    ["different instances", on("3", "value > 90.0"), on("4", "value < 60.0")],
    ["an instance on fire only", on("3", "value > 90.0"), "value < 60.0"],
    ["an instance on clear only", "value > 90.0", on("4", "value < 60.0")],
    ["a clear by hand", on("3", "value > 90.0"), 'instance == "3" && value < 60.0'],
  ])("%s", (_, fire, clear) => {
    const r = rule("metric", fire, clear);
    // What Save sends: both criteria together.
    const body = changedBody(threshold(draftFromRule(r)), draftFromRule(r), undefined, "save");
    expect(stored(body.fire_criteria, "metric")).toBe(fire.replace("90.0", "95.0"));
    expect(stored(body.clear_criteria, "metric")).toBe(clear);
  });

  it("changes both sides with the instance when they had the same one", () => {
    const r = rule("metric", on("3", "value > 90.0"), on("3", "value < 60.0"));
    const body = updateBody({ ...draftFromRule(r), instance: "5" }, r);
    expect([body.fire_criteria, body.clear_criteria]).toEqual([{ expr: on("5", "value > 90.0") }, { expr: on("5", "value < 60.0") }]);
  });

  it("changes only the fire side's instance when they differed", () => {
    const r = rule("metric", on("3", "value > 90.0"), on("4", "value < 60.0"));
    const body = changedBody({ ...draftFromRule(r), instance: "5" }, draftFromRule(r), undefined, "save");
    expect([body.fire_criteria, body.clear_criteria]).toEqual([{ expr: on("5", "value > 90.0") }, { expr: on("4", "value < 60.0") }]);
  });

  it.each([
    ["fire on an instance, clear on none", on("3", "value > 90.0"), "value < 60.0"],
    ["a clear spelled by hand", on("3", "value > 90.0"), "value<60"],
  ])("keeps %s when the clear is only looked at in the builder", (_, fire, clear) => {
    const r = rule("metric", fire, clear);
    const d = toBuilder(draftFromRule(r), "clear");
    expect(d.clearExpr).toBeNull();
    expect(updateBody(d, r)).toEqual({});
    // A save for another change sends it as stored, and the form still says what it is about.
    expect(stored(changedBody({ ...d, fireValue: "95" }, draftFromRule(r), undefined, "save").clear_criteria, "metric")).toBe(clear);
    expect(instancesApart(d, "outlet")).toEqual({ fire: "About outlet 3", clear: "About every outlet" });
  });

  it("never puts an instance around a clear that names one itself", () => {
    const clear = 'instance == "3" && value < 60.0';
    const r = rule("metric", "value > 90.0", clear);
    const body = changedBody({ ...draftFromRule(r), instance: "5" }, draftFromRule(r), undefined, "save");
    expect([body.fire_criteria, body.clear_criteria]).toEqual([{ expr: on("5", "value > 90.0") }, { expr: clear }]);
  });

  it("reads the word instance inside quoted text as text", () => {
    const d = draftFromRule(rule("property", 'value == "up"', 'value == "instance"'));
    expect([d.clearExpr, d.clearValue, d.clearWhole]).toEqual([null, "instance", false]);
  });

  it.each([
    ["on every instance", "value < 60.0"],
    ["spelled by hand", "value<60"],
  ])("leaves a clear %s there when its number is changed in the builder", (_, clear) => {
    const r = rule("metric", on("3", "value > 90.0"), clear);
    const d = { ...toBuilder(draftFromRule(r), "clear"), clearValue: "55" };
    expect(updateBody(d, r).clear_criteria).toEqual({ expr: "value < 55.0" });
    expect(instancesApart(d, "outlet")).toEqual({ fire: "About outlet 3", clear: "About every outlet" });
    expect(updateBody(toExpression(d, "clear"), r).clear_criteria).toEqual({ expr: "value < 55.0" });
    expect(updateBody({ ...d, instance: "5" }, r).clear_criteria).toEqual({ expr: "value < 55.0" });
  });

  it.each([
    ["the boxes held it first", "value < 60.0"],
    ["the boxes never held it", "value < 60.0 && value > 10.0"],
  ])("leaves a clear on every instance there when a kept expression sits behind the boxes: %s", (_, clear) => {
    const r = rule("metric", on("3", "value > 90.0"), clear);
    const loaded = draftFromRule(r);
    const typed = { ...toExpression(toBuilder(loaded, "clear"), "clear"), clearExpr: "value < 50.0 && value > 20.0" };
    const d = { ...toBuilder(typed, "clear"), clearOp: "lt" as const, clearValue: "55" };
    expect(updateBody(d, r).clear_criteria).toEqual({ expr: "value < 55.0" });
    expect(instancesApart(d, "outlet")).toEqual({ fire: "About outlet 3", clear: "About every outlet" });
  });

  it("moves a broken clear with the instance when both sides had the same one", () => {
    const r = { ...rule("metric", on("3", "value > 90.0"), on("3", "value < true")), criteria_error: { field: "clear_criteria", line: 1, column: 1, message: "no" } } as EventRule;
    const d = draftFromRule(r);
    expect([d.instance, d.clearExpr, d.clearWhole]).toEqual(["3", "value < true", false]);
    const body = updateBody({ ...d, instance: "5", clearExpr: "value < 60.0" }, r);
    expect([body.fire_criteria, body.clear_criteria]).toEqual([{ expr: on("5", "value > 90.0") }, { expr: on("5", "value < 60.0") }]);
  });

  it("puts a comparison typed over an own side on the rule's instance, and keeps it there as an expression", () => {
    const r = rule("metric", on("3", "value > 90.0"), on("4", "value < 60.0"));
    const typed = { ...toBuilder(draftFromRule(r), "clear"), clearOp: "lt" as const, clearValue: "50" };
    expect(updateBody(typed, r).clear_criteria).toEqual({ expr: on("3", "value < 50.0") });
  });
});

describe("a number that is not one is still refused", () => {
  it.each(["ten", "1e-7", "0x10", ""])("%j", (raw) => {
    const d = { ...draftFromRule(rule("metric", "value > 1.0")), fireValue: raw };
    expect(validateDraft(d, "a-rule").fireValue).toBeTruthy();
  });
});

describe("the form says which instance each side is about when they differ (#4449)", () => {
  const apart = (fire: string, clear: string) => instancesApart(draftFromRule(rule("metric", fire, clear)), "outlet");

  it.each([
    ["different instances", on("3", "value > 90.0"), on("4", "value < 60.0"), { fire: "About outlet 3", clear: "About outlet 4" }],
    ["fire only", on("3", "value > 90.0"), "value < 60.0", { fire: "About outlet 3", clear: "About every outlet" }],
    ["clear only", "value > 90.0", on("4", "value < 60.0"), { fire: "About every outlet", clear: "About outlet 4" }],
    ["a clear naming instances its own way", on("3", "value > 90.0"), 'instance != "3"', { fire: "About outlet 3", clear: null }],
    ["a fire naming its instance its own way", 'instance == "3" && value > 90.0', on("3", "value < 60.0"), { fire: null, clear: "About outlet 3" }],
    ["only a hand-written clear naming one", "value > 90.0", 'instance == "3" && value < 60.0', { fire: "About every outlet", clear: null }],
    ["only a hand-written fire naming one", 'instance == "3" && value > 90.0', "value < 60.0", { fire: null, clear: "About every outlet" }],
    ["the same instance", on("3", "value > 90.0"), on("3", "value < 60.0"), null],
    ["no instance", "value > 90.0", "value < 60.0", null],
  ])("%s", (_, fire, clear, want) => {
    expect(apart(fire, clear)).toEqual(want);
  });
});

// A comparison spelled another way that means the same still opens in the
// boxes, and an untouched side keeps its own spelling.
describe("a harmless spelling opens in the builder and is kept", () => {
  it.each([
    ["no point", "value > 40", "40"],
    ["a point", "value > 40.0", "40"],
    ["a trailing zero", "value > 40.50", "40.5"],
    ["an exponent", "value > 1e3", "1000"],
    ["a small exponent", "value > 1e-7", "0.0000001"],
    ["no spaces", "value>40", "40"],
    ["more spaces", "  value  >  40 ", "40"],
    ["outer brackets", "(value > 40)", "40"],
    ["two outer brackets", "((value>40.0))", "40"],
  ])("%s", (_, text, box) => {
    for (const [fire, clear] of [[text, "value < 35"], [on("3", text), on("3", "value < 35")]]) {
      const r = rule("metric", fire, clear);
      const d = draftFromRule(r);
      expect([d.fireExpr, d.fireValue, d.clearExpr, d.clearValue]).toEqual([null, box, null, "35"]);
      expect(updateBody({ ...d, label: "New" }, r)).toEqual({ label: "New" });
      // A save sends both sides: the untouched one as it was stored.
      const saved = changedBody({ ...d, clearValue: "30" }, d, undefined, "save");
      expect(stored(saved.fire_criteria, "metric")).toBe(fire);
      expect(stored(saved.clear_criteria, "metric")).toBe(clear.replace("35", "30.0"));
      // So does a preview of it, and so does one with no saved rule.
      expect(stored(previewBody(d).fire_criteria, "metric")).toBe(fire);
      // Someone else raised it since: the preview of this form still sends the stored text.
      expect(stored(previewBody({ ...d, clearValue: "30" }, undefined, rule("metric", fire.replace(text, "value > 70.0"), clear), d).fire_criteria, "metric")).toBe(fire);
      // Typing the same number again is no change; another one is written the builder's way.
      expect(updateBody({ ...d, fireValue: `${box}${box.includes(".") ? "0" : ".0"}` }, r)).toEqual({});
      expect(stored(updateBody({ ...d, fireValue: "50" }, r).fire_criteria, "metric")).toBe(fire.startsWith("instance") ? on("3", "value > 50.0") : "value > 50.0");
      // Looking at it as an expression shows the stored text.
      const as = toExpression(d, "fire");
      expect(updateBody(as, r)).toEqual({});
      expect(updateBody(toBuilder(as, "fire"), r)).toEqual({});
    }
  });
});

describe("a spelling that could mean something else stays an expression", () => {
  it.each<[string, RuleLane, string]>([
    ["a number against text", "property", "value == 5"],
    ["text against a number", "metric", 'value == "5"'],
    ["a leading zero", "metric", "value > 007"],
    ["a number too large to hold", "metric", "value > 9007199254740993"],
    ["empty text", "property", 'value == ""'],
    ["text with an end space", "property", '(value == "off ")'],
    ["logic", "metric", "(value > 40) || (value < 2)"],
    ["two comparisons", "metric", "value > 40 && value < 50"],
    ["an instance without its brackets", "metric", 'instance == "3" && value > 90'],
    ["the sides the other way round", "metric", "40 < value"],
    ["a sum", "metric", "value > 40 + 2"],
  ])("%s", (_, lane, text) => {
    expect(draftFromRule(rule(lane, text)).fireExpr).toBe(text);
  });
});

// Whatever was clicked in between, a form that shows what it loaded writes the
// stored text (#4449).
describe("clicks that end where they started keep the stored text", () => {
  type Click = (d: RuleDraft) => RuleDraft;
  const flip = (side: "fire" | "clear"): Click => (d) =>
    (side === "fire" ? d.fireExpr : d.clearExpr) === null ? toExpression(d, side) : toBuilder(d, side);
  const reads: Click = (d) => ({ ...withLane(withLane({ ...d, instance: "" }, "other", d.lane), "k", d.lane), instance: d.instance });
  const instance: Click = (d) => ({ ...d, instance: d.instance });
  const opposite: Click = (d) => ({ ...d, clearMode: "custom" });
  const away: Record<string, Click[]> = {
    "Reads there and back": [reads],
    "the fire switch once": [flip("fire")],
    "the clear switch once": [flip("clear")],
    "both switches twice": [flip("fire"), flip("clear"), flip("clear"), flip("fire")],
    "a switch, then Reads": [flip("fire"), flip("clear"), reads],
    "Reads, then the switches": [reads, flip("fire"), flip("clear")],
    "instance there and back": [(d) => ({ ...d, instance: "9" }), instance],
    "the opposite there and back": [(d) => ({ ...d, clearMode: "opposite" }), opposite],
  };
  const pairs: [string, string, string][] = [
    ["spelled by hand", "value > 40", "value < 35"],
    ["a clear on every instance with an end space", on("3", "value > 90.0"), "value < 60.0 "],
    ["a clear on every instance", on("3", "value > 90.0"), "value < 60.0"],
    ["a clear on another instance", on("3", "value>90"), on("4", "value < 60")],
    ["both on one instance", on("3", "value > 90 "), on("3", " value < 60")],
  ];
  it.each(pairs.flatMap(([shape, fire, clear]) => Object.entries(away).map(([name, clicks]) => [shape, name, fire, clear, clicks] as const)))(
    "%s: %s",
    (_, __, fire, clear, clicks) => {
      const r = rule("metric", fire, clear);
      const loaded = draftFromRule(r);
      const d = clicks.reduce((x, click) => click(x), loaded);
      let back: RuleDraft = { ...d, instance: loaded.instance };
      // Boxes that cannot hold the clear are empty: the form refuses them, and
      // the switch brings the clear back.
      if (back.clearExpr === null && back.clearKept !== null) {
        expect(validateDraft(back, r.name).clearValue).toBeTruthy();
        back = toExpression(back, "clear");
      }
      expect(updateBody(back, r)).toEqual({});
      const body = createBody(back);
      expect([stored(body.fire_criteria, "metric"), stored(body.clear_criteria, "metric")]).toEqual([fire, clear]);
    },
  );
});

describe("a clear that names instance itself is saved as typed", () => {
  it.each([
    'instance == "2" && value < 60.0',
    'instance != "1"',
    'instance == "2" && (value < 60.0)',
  ])("%s", (typed) => {
    for (const clear of ["value < 60.0", on("1", "value < 60.0"), undefined]) {
      const r = rule("metric", on("1", "value > 90.0"), clear);
      const d = { ...draftFromRule(r), clearMode: "custom" as const, clearExpr: typed };
      expect(updateBody(d, r).clear_criteria).toEqual({ expr: typed });
      expect(createBody(d).clear_criteria).toEqual({ expr: typed });
    }
  });

  it("moves that wrapper with the instance, edited or not", () => {
    const r = rule("metric", on("3", "value > 90.0"), on("3", 'value < 60.0 && instance != "aux"'));
    const d = { ...draftFromRule(r), instance: "5" };
    expect(updateBody(d, r).clear_criteria).toEqual({ expr: on("5", 'value < 60.0 && instance != "aux"') });
    expect(updateBody({ ...d, clearExpr: 'value < 50.0 && instance != "aux"' }, r).clear_criteria).toEqual({ expr: on("5", 'value < 50.0 && instance != "aux"') });
    expect(instancesApart(d, "outlet")).toBeNull();
  });

  it.each([
    ["the clear in boxes", (d: RuleDraft) => toBuilder(d, "clear")],
    ["the clear as an expression", (d: RuleDraft) => d],
  ])("sends the same after Reads changes, with %s", (_, show) => {
    const r = rule("metric", on("3", "value > 90.0"), "value < 60.0");
    const moved = { ...withLane({ ...show(draftFromRule(r)), instance: "" }, "other", "metric"), instance: "5" };
    const switched = moved.clearExpr === null ? toExpression(moved, "clear") : toBuilder(moved, "clear");
    for (const d of [moved, switched]) expect(createBody(d).clear_criteria).toEqual({ expr: on("5", "value < 60.0") });
  });

  it("keeps a stored wrapper around a clear that names instance inside it", () => {
    const clear = on("3", 'instance != "4"');
    const r = rule("metric", on("3", "value > 90.0"), clear);
    expect(createBody(draftFromRule(r)).clear_criteria).toEqual({ expr: clear });
    expect(updateBody(draftFromRule(r), r)).toEqual({});
  });
});

// Coming back to the key the rule reads brings each side back as it was left,
// unless it was changed by hand on the way (#4449).
describe("Reads away and back", () => {
  type Click = (d: RuleDraft) => RuleDraft;
  const reads = (key: string, lane: RuleLane): Click => (d) => withLane(d, key, lane);
  const flip = (side: "fire" | "clear"): Click => (d) =>
    (side === "fire" ? d.fireExpr : d.clearExpr) === null ? toExpression(d, side) : toBuilder(d, side);

  const rules: [string, string, string][] = [
    ["above and below", "value > 40.0", "value < 35.0"],
    ["spelled by hand", "value>40", "(value < 35)"],
    ["a clear on every instance", on("1", "value > 90.0"), "value >= 40.50"],
    ["on one instance", on("1", "value >= 40.50"), on("1", "value<=35")],
    ["an expression", "value > 40 || value < 2", "value <  35.0"],
  ];
  const trips: Record<string, Click[]> = {
    "a state and back": [reads("state", "property"), reads("k", "metric")],
    "another number and back": [reads("cpu", "metric"), reads("k", "metric")],
    "both kinds and back": [reads("state", "property"), reads("cpu", "metric"), reads("text", "property"), reads("k", "metric")],
    "the clear switch twice on another number": [reads("cpu", "metric"), flip("clear"), flip("clear"), reads("k", "metric")],
    "both switches on a state": [reads("state", "property"), flip("fire"), flip("clear"), flip("fire"), flip("clear"), reads("k", "metric")],
    "one switch on a state": [reads("state", "property"), flip("fire"), flip("clear"), reads("k", "metric")],
  };
  const settled = (d: RuleDraft, r: EventRule) => {
    let back: RuleDraft = d;
    // Boxes that cannot hold a side are empty until the switch brings it back.
    if (back.fireExpr === null && back.fireKept !== null && validateDraft(back, r.name).fireValue) back = toExpression(back, "fire");
    if (back.clearExpr === null && back.clearKept !== null && validateDraft(back, r.name).clearValue) back = toExpression(back, "clear");
    expect(updateBody({ ...back, label: "New" }, r)).toEqual({ label: "New" });
    const body = createBody(back);
    expect([stored(body.fire_criteria, "metric"), stored(body.clear_criteria, "metric")]).toEqual([r.fire_criteria.expr, r.clear_criteria!.expr]);
  };

  it.each(rules.flatMap(([shape, fire, clear]) => Object.entries(trips).map(([name, clicks]) => [shape, name, fire, clear, clicks] as const)))(
    "%s: %s",
    (_, __, fire, clear, clicks) => {
      const r = rule("metric", fire, clear);
      settled(clicks.reduce((x, click) => click(x), draftFromRule(r)), r);
    },
  );

  it.each(rules)("%s: clicks in any order", (_, fire, clear) => {
    const r = rule("metric", fire, clear);
    const clicks: Click[] = [
      reads("state", "property"), reads("text", "property"), reads("cpu", "metric"), reads("k", "metric"),
      flip("fire"), flip("clear"),
      (d) => ({ ...d, instance: d.instance ? "" : "9" }),
      (d) => ({ ...d, clearMode: d.clearMode === "custom" ? "opposite" : "custom" }),
    ];
    // A seeded walk, so a failure comes back.
    let seed = 1;
    const next = () => (seed = (seed * 48271) % 2147483647);
    for (let run = 0; run < 2000; run++) {
      let d = draftFromRule(r);
      const walk = Array.from({ length: next() % 9 }, () => next() % clicks.length);
      for (const i of walk) d = clicks[i](d);
      // Only the instance click changes the instance by hand.
      settled({ ...reads("k", "metric")(d), clearMode: "custom", instance: draftFromRule(r).instance }, r);
    }
  });

  it.each([
    ["above and below", "value > 40.0", "value < 35.0"],
    ["not equal", "value != 40.0", "value >= 35.0"],
  ])("brings %s back after the switches on a yes or no key", (_, fire, clear) => {
    const r = rule("metric", fire, clear);
    let d = withLane(draftFromRule(r), "online", "property");
    for (const side of ["fire", "clear"] as const) d = toBuilder(toExpression(d, side, "bool"), side);
    for (const back of [withLane(d, "k", "metric"), withLane(toExpression(toExpression(d, "fire", "bool"), "clear", "bool"), "k", "metric")]) {
      expect(updateBody(back, r)).toEqual({});
    }
  });

  // Every kind of edit by hand, on every kind of key, survives the way back.
  it.each(
    ([["cpu", "metric"], ["state", "property"]] as const).flatMap(([key, lane]) =>
      (["fire", "clear"] as const).flatMap((side) =>
        ([
          ["a new value", { Value: "95" }],
          ["a new comparison", { Op: "ne" }],
          ["a new expression", { Expr: "value > 95.0 || value < 1.0" }],
        ] as const).flatMap(([what, change]) =>
          ["value > 40.0", "value > 40 || value < 2"].map((was) => [key, side, what, was, lane, change] as const),
        ),
      ),
    ),
  )("keeps on %s, %s side, %s over %s", (key, side, _, was, lane, change) => {
    const r = rule("metric", was, was);
    let away = withLane(draftFromRule(r), key, lane);
    const [field, typed] = Object.entries(change)[0] as ["Value" | "Op" | "Expr", string];
    // The boxes are typed in with the switch off.
    if (field !== "Expr" && away[`${side}Expr`] !== null) away = toBuilder(away, side);
    away = { ...away, [`${side}${field}`]: typed };
    const back = withLane(away, "k", "metric");
    expect(back[`${side}${field}`]).toBe(typed);
  });

  it("brings the instance back with the key, and not to another one", () => {
    const d = draftFromRule(rule("metric", on("3", "value > 90.0"), on("3", "value < 60.0")));
    const away = withLane(d, "cpu", "metric");
    expect(away.instance).toBe("");
    expect(withLane({ ...away, instance: "7" }, "state", "property").instance).toBe("");
    expect(withLane({ ...away, instance: "7" }, "k", "metric").instance).toBe("3");
  });

  it("compares text exactly when looking for a change by hand", () => {
    const d = draftFromRule(rule("property", 'value == "2.10"'));
    const away = withLane(d, "text", "property");
    expect(withLane({ ...away, fireValue: "2.1" }, "k", "property").fireValue).toBe("2.1");
  });

  it("keeps what was changed by hand on the other kind, and says what the comparison was", () => {
    const r = rule("metric", "value > 40.0", "value < 35.0");
    const away = withLane(draftFromRule(r), "state", "property");
    expect([away.fireOp, opWas(away, "fire"), opWas(away, "clear")]).toEqual(["eq", "above", "below"]);
    const back = withLane({ ...away, fireValue: "7" }, "k", "metric");
    const body = createBody(back);
    expect([stored(body.fire_criteria, "metric"), stored(body.clear_criteria, "metric")]).toEqual(["value == 7.0", "value < 35.0"]);
    expect([opWas(back, "fire"), opWas(draftFromRule(r), "fire")]).toEqual([null, null]);
  });
});

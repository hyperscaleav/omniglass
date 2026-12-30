import { describe, expect, it } from "vitest";
import { distribution, foldPropertyState, initPropertyState, propertyView } from "./property_series";
import type { ViewBinding, ViewResult } from "./binding";
import { uuidFor } from "./testids";

const t0 = Date.parse("2026-01-01T10:00:00Z");
const at = (s: number) => new Date(t0 + s * 1000).toISOString();
const AMP = uuidFor("amp");
const DISPLAY = uuidFor("display");
const b: ViewBinding = { primitive: "property", kind: "component", refs: ["amp", "display"], keys: ["input"], window_seconds: 100 };
const result = (): ViewResult => ({
  cursor: "b.1",
  covered_from: at(-3600),
  from: at(-100),
  to: at(0),
  entities: [
    { id: AMP, name: "amp", kind: "component" },
    { id: DISPLAY, name: "display", kind: "component" },
  ],
  property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points: [{ ts: at(-60), value: "usbc" }, { ts: at(-20), value: "hdmi1" }] }],
});
const change = (s: number, value: string, entity = AMP) => ({ entity, key: "input", instance: "", ts: at(s), value });
const spans = (v: ReturnType<typeof propertyView>, i = 0) => v.rows[i].spans.map((s) => [s.value, Math.round((s.from - t0) / 1000), Math.round((s.to - t0) / 1000)]);

describe("propertyView", () => {
  it("answers a row per entity and key, one that never reported included", () => {
    const v = propertyView(b, initPropertyState(result(), t0), t0);
    expect(v.rows.map((r) => [r.label, r.key, r.last])).toEqual([["amp", "input", "hdmi1"], ["display", "input", undefined]]);
    expect(spans(v)).toEqual([["hdmi1", -100, -60], ["usbc", -60, -20], ["hdmi1", -20, 0]]);
    expect(v.rows[1].spans).toEqual([]);
  });

  it("takes a change stamped now as the value now", () => {
    const s = foldPropertyState(b, initPropertyState(result(), t0), { binding: 0, property: [change(5, "usbc")] }, t0 + 1000);
    expect(propertyView(b, s, t0 + 1000).rows[0].last).toBe("usbc");
  });

  it("folds a live change onto the end, and slides the window", () => {
    const s = foldPropertyState(b, initPropertyState(result(), t0), { binding: 0, property: [change(5, "usbc"), change(5, "hdmi1", DISPLAY)] }, t0 + 5000);
    const v = propertyView(b, s, t0 + 50_000);
    expect(spans(v)).toEqual([["usbc", -50, -20], ["hdmi1", -20, 5], ["usbc", 5, 50]]);
    expect(spans(v, 1)).toEqual([["hdmi1", 5, 50]]);
  });

  it("keeps only what the window can still draw, however many changes land", () => {
    let s = initPropertyState(result(), t0);
    for (let i = 1; i <= 500; i++) s = foldPropertyState(b, s, { binding: 0, property: [change(i, i % 2 ? "usbc" : "hdmi1")] }, t0 + i * 1000);
    const held = [...s.series.values()].find((h) => h.entity === AMP)!;
    expect(held.points.length).toBeLessThanOrEqual(101);
    expect(held.carried).toBeDefined();
  });

  it("counts no time that has not happened in a range that ends later", () => {
    const later: ViewBinding = { primitive: "property", kind: "component", refs: ["amp"], keys: ["input"], from: at(-100), to: at(1000) };
    const r = { ...result(), to: at(1000), now: at(0) };
    const v = propertyView(later, initPropertyState(r, t0), t0);
    expect(spans(v)).toEqual([["hdmi1", -100, -60], ["usbc", -60, -20], ["hdmi1", -20, 0]]);
    expect(Math.round((v.now - t0) / 1000)).toBe(1000);
    expect(Math.round((v.until - t0) / 1000)).toBe(0);
  });

  it("knows a range that has ended is over", () => {
    const past: ViewBinding = { primitive: "property", kind: "component", refs: ["amp"], keys: ["input"], from: at(-100), to: at(0) };
    const v = propertyView(past, initPropertyState({ ...result(), now: at(500) }, t0), t0);
    expect(v.until).toBeGreaterThan(v.rows[0].spans.at(-1)!.to);
  });

  it("ignores an event with no property rows", () => {
    const s = initPropertyState(result(), t0);
    expect(foldPropertyState(b, s, { binding: 0 }, t0)).toBe(s);
  });
});

describe("distribution", () => {
  it("gives each value its share of the known time and the times it took that value", () => {
    const v = propertyView(b, initPropertyState(result(), t0), t0);
    expect(distribution(v.rows[0].spans).map((d) => [d.value, Math.round(d.share * 100), d.times])).toEqual([
      ["hdmi1", 60, 2],
      ["usbc", 40, 1],
    ]);
    expect(distribution([])).toEqual([]);
  });
});

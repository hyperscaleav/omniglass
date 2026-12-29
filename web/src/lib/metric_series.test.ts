import { describe, expect, it } from "vitest";
import { foldMetricState, initMetricState, metricView } from "./metric_series";
import type { ViewBinding, ViewResult } from "./binding";
import { uuidFor } from "./testids";

const t0 = Date.parse("2026-01-01T10:00:00Z");
const at = (s: number) => new Date(t0 + s * 1000).toISOString();
const idA = uuidFor("amp");
const idB = uuidFor("display");
const raw: ViewBinding = { primitive: "metric", kind: "component", refs: ["a", "b"], keys: ["temp"], window_seconds: 600 };
const result = (over: Partial<ViewResult> = {}): ViewResult => ({
  cursor: "b.1",
  covered_from: at(-3600),
  from: at(-600),
  to: at(0),
  entities: [
    { id: idA, name: "amp", kind: "component" },
    { id: idB, name: "display", kind: "component" },
  ],
  metric: [{ entity: idA, key: "temp", instance: "", points: [{ ts: at(-500), value: 1 }, { ts: at(-10), value: 2 }] }],
  ...over,
});
const sample = (entity: string, s: number, value: number, instance = "") => ({ entity, key: "temp", instance, ts: at(s), value });

describe("metricView", () => {
  it("answers one series per entity and key, one with no samples included, never as a zero", () => {
    const v = metricView(raw, initMetricState(result(), t0), t0);
    expect(v.series.map((s) => [s.label, s.last])).toEqual([["amp", 2], ["display", undefined]]);
    expect(v.windowMs).toBe(600_000);
    expect(v.now).toBe(t0);
  });

  it("splits an entity's instances, and tells apart two entities with one name", () => {
    const one = uuidFor("first");
    const two = uuidFor("second");
    const r = result({
      entities: [
        { id: one, name: "amp", kind: "component" },
        { id: two, name: "amp", kind: "component" },
      ],
      metric: [
        { entity: one, key: "temp", instance: "1", points: [] },
        { entity: one, key: "temp", instance: "2", points: [] },
      ],
    });
    const v = metricView(raw, initMetricState(r, t0), t0);
    expect(v.series.map((s) => s.label)).toEqual([`amp (${one.slice(-4)}) · 1`, `amp (${one.slice(-4)}) · 2`, `amp (${two.slice(-4)})`]);
    expect(new Set(v.series.map((s) => s.slot)).size).toBe(3);
  });

  it("slides a relative window with time, so a sample that left it is gone", () => {
    const v = metricView(raw, initMetricState(result(), t0), t0 + 120_000);
    expect(v.now).toBe(t0 + 120_000);
    expect(v.series[0].samples?.map((p) => p.value)).toEqual([2]);
  });

  it("holds an absolute range still", () => {
    const b: ViewBinding = { ...raw, window_seconds: undefined, from: at(-600), to: at(0) };
    const v = metricView(b, initMetricState(result(), t0), t0 + 9_000_000);
    expect(v.now).toBe(t0);
    expect(v.windowMs).toBe(600_000);
    expect(v.series[0].samples).toHaveLength(2);
  });
});

describe("foldMetricState", () => {
  it("adds a live sample to its series, opening a series the history did not have", () => {
    const s = foldMetricState(raw, initMetricState(result(), t0), { binding: 0, metric: [sample(idA, 5, 7), sample(idB, 6, 9)] }, t0 + 6000);
    const v = metricView(raw, s, t0 + 6000);
    expect(v.series.map((x) => x.last)).toEqual([7, 9]);
    expect(v.series[0].samples).toHaveLength(3);
  });

  it("folds live samples into buckets on a stepped binding", () => {
    const b: ViewBinding = { ...raw, step_seconds: 60 };
    const r = result({ metric: [{ entity: idA, key: "temp", instance: "", buckets: [{ ts: at(-60), count: 1, min: 4, max: 4, avg: 4, last: 4 }] }] });
    const s = foldMetricState(b, initMetricState(r, t0), { binding: 0, metric: [sample(idA, -30, 8)] }, t0);
    const first = metricView(b, s, t0).series[0];
    expect(first.buckets).toEqual([{ ts: at(-60), count: 2, min: 4, max: 8, avg: 6, last: 8 }]);
    expect(first.last).toBe(8);
  });

  it("leaves the state alone when nothing landed", () => {
    const s = initMetricState(result(), t0);
    expect(foldMetricState(raw, s, { binding: 0 }, t0)).toBe(s);
  });
});

describe("a row stamped ahead of the server's clock", () => {
  it("does not move the window, so it cannot empty the other series", () => {
    const s = foldMetricState(raw, initMetricState(result(), t0), { binding: 0, metric: [sample(idB, 3600, 9)] }, t0 + 1000);
    const v = metricView(raw, s, t0 + 1000);
    expect(v.now).toBe(t0 + 1000);
    expect(v.series[0].samples).toHaveLength(2);
    expect(v.series[1].last).toBe(9);
  });

  it("ends the window at a row only a little ahead, between two clock ticks", () => {
    const s = foldMetricState(raw, initMetricState(result(), t0), { binding: 0, metric: [sample(idA, 8, 7)] }, t0);
    expect(metricView(raw, s, t0).now).toBe(t0 + 8000);
  });
});

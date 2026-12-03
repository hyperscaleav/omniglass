import { describe, expect, it } from "vitest";
import type { ChartBucket } from "./chart";
import { busyLimit, envelope, metricAt, readoutMany, readoutOne, shareOverTime, stripModel, trendBuckets } from "./trends";
import type { ValueSpan } from "./timeline_lanes";

// The Telemetry list's trends (#3094), pure: what each trend draws and what
// the cursor reads at an instant.

const T0 = Date.parse("2026-12-03T12:00:00Z");
const MIN = 60_000;
const at = (m: number) => new Date(T0 + m * MIN).toISOString();
const b = (m: number, avg: number | null, min = avg, max = avg): ChartBucket => ({ ts: at(m), count: avg === null ? 0 : 1, avg, min, max, last: avg });
const w = { from: T0, to: T0 + 10 * MIN, stepMs: MIN };

describe("metricAt", () => {
  const series = [b(0, 1), b(1, 2), b(2, null), b(3, 4)];
  it("reads the bucket the instant falls in", () => {
    expect(metricAt(series, T0 + 1.5 * MIN, MIN)).toBe(2);
    expect(metricAt(series, T0 + 3 * MIN, MIN)).toBe(4);
  });
  it("reads the last bucket at the instant it ends, the range's very end", () => {
    expect(metricAt(series, T0 + 4 * MIN, MIN)).toBe(4);
  });
  it("reads nothing in an empty bucket or outside the series", () => {
    expect(metricAt(series, T0 + 2.5 * MIN, MIN)).toBeUndefined();
    expect(metricAt(series, T0 + 9 * MIN, MIN)).toBeUndefined();
  });
  it("does not care which order the buckets arrive in", () => {
    expect(metricAt([...series].reverse(), T0 + 1.5 * MIN, MIN)).toBe(2);
  });
});

describe("envelope", () => {
  it("is the lowest, median and highest instance at each bucket, across the instances reporting", () => {
    const e = envelope([[b(0, 1), b(1, 10)], [b(0, 3), b(1, null)], [b(0, 2), b(1, 30)]], MIN);
    expect(e).toEqual([
      { t: T0 + MIN / 2, min: 1, med: 2, max: 3, n: 3 },
      { t: T0 + 1.5 * MIN, min: 10, med: 20, max: 30, n: 2 },
    ]);
  });
  it("leaves out a bucket no instance reported", () => {
    expect(envelope([[b(0, null)], [b(0, null)]], MIN)).toEqual([]);
  });
});

describe("stripModel", () => {
  const spans: ValueSpan[] = [
    { value: "hdmi2", from: T0 + 2 * MIN, to: T0 + 5 * MIN },
    { value: "hdmi1", from: T0 + 5 * MIN, to: T0 + 10 * MIN },
  ];
  it("draws nothing before the first observation, then a segment per stretch, weighted by its time", () => {
    const m = stripModel(spans, w, 400);
    expect(m.changes).toBe(1);
    expect(m.steady).toBe(false);
    expect(m.segments.map((s) => [s.value, s.weight])).toEqual([[null, 0.2], ["hdmi2", 0.3], ["hdmi1", 0.5]]);
    expect(m.segments[1].tip).toMatch(/^hdmi2, /);
  });
  it("calls a value held the whole range steady", () => {
    const m = stripModel([{ value: "2.4.1", from: T0, to: T0 + 10 * MIN }], w, 400);
    expect(m.steady).toBe(true);
    expect(m.changes).toBe(0);
  });
  it("folds more changes than the width can show into one busy band", () => {
    const many: ValueSpan[] = Array.from({ length: 60 }, (_, i) => ({ value: i % 2 ? "on" : "off", from: T0 + i * 10_000, to: T0 + (i + 1) * 10_000 }));
    const m = stripModel(many, w, 96);
    expect(m.busy).toBe(true);
    expect(m.segments.map((s) => [s.value, s.busy])).toEqual([[null, true]]);
    expect(m.segments[0].tip).toBe("59 changes in range");
    expect(stripModel(many, w, 2000).busy).toBe(false);
  });
  it("scales the busy fold with the width", () => {
    expect(busyLimit(96)).toBe(12);
    expect(busyLimit(426)).toBe(53);
  });
});

describe("shareOverTime", () => {
  const on = (from: number, to: number): ValueSpan => ({ value: "on", from: T0 + from * MIN, to: T0 + to * MIN });
  const off = (from: number, to: number): ValueSpan => ({ value: "off", from: T0 + from * MIN, to: T0 + to * MIN });
  it("counts the instances in each value at each moment", () => {
    const s = shareOverTime([[on(0, 10)], [on(0, 5), off(5, 10)]], w, 2);
    expect(s.buckets.map((x) => x.counts)).toEqual([[["on", 2]], [["on", 1], ["off", 1]]]);
    expect(s.uniform).toBe(false);
  });
  it("is uniform when every instance held one value across the range", () => {
    expect(shareOverTime([[on(0, 10)], [on(0, 10)]], w, 4).uniform).toBe(true);
  });
  it("orders a bucket's values by their palette slot, so a value stacks in one place", () => {
    const s = shareOverTime([[off(0, 10)], [on(0, 10)]], w, 1, (v) => (v === "on" ? 0 : 1));
    expect(s.buckets[0].counts.map(([v]) => v)).toEqual(["on", "off"]);
  });
});

describe("trendBuckets", () => {
  it("draws about one bucket every three pixels, never fewer than twelve", () => {
    expect(trendBuckets(426)).toBe(142);
    expect(trendBuckets(0)).toBe(12);
  });
});

describe("readouts", () => {
  it("reads one value at the cursor with its unit and time, or says there was none", () => {
    expect(readoutOne(0.2, "ratio", T0)).toMatch(/^20% at /);
    expect(readoutOne("hdmi2", undefined, T0)).toMatch(/^hdmi2 at /);
    expect(readoutOne(undefined, "ms", T0)).toMatch(/^no data at /);
  });
  it("reads a metric key across its instances as its median and range", () => {
    expect(readoutMany({ lane: "metric", values: [95, 128, 115], unit: "Mbps", total: 8, noun: "ports" }, T0)).toMatch(/^median 115, min 95, max 128 Mbps across 8 ports at /);
  });
  it("reads a property key across its instances as a count per value", () => {
    expect(readoutMany({ lane: "property", values: ["on", "off", "on", "on"], total: 4, noun: "outlets", order: (v) => (v === "on" ? 0 : 1) }, T0)).toMatch(/^on 3, off 1 of 4 outlets at /);
  });
  it("says when no instance reported at the cursor", () => {
    expect(readoutMany({ lane: "metric", values: [], total: 8, noun: "ports" }, T0)).toMatch(/^no data at /);
  });
});

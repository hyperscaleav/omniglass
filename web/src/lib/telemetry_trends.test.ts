import { describe, expect, it } from "vitest";
import { foldTrends, metricTrend, propertyTrend, seriesId, trendBindings, telemetryTrendsKey } from "./telemetry_trends";

const T0 = Date.parse("2026-12-03T12:00:00Z");
const w = { from: T0, to: T0 + 3600_000, stepSeconds: 60 };
const b = (m: number, avg: number | null) => ({ ts: new Date(T0 + m * 60_000).toISOString(), count: avg === null ? 0 : 1, avg, min: avg, max: avg, last: avg });

describe("trendBindings", () => {
  it("reads every metric at the range's step and every property's changes, in one run", () => {
    const bs = trendBindings("c-switch", ["cpu", "link-speed"], ["firmware"], w);
    expect(bs).toEqual([
      { primitive: "metric", kind: "component", refs: ["c-switch"], keys: ["cpu", "link-speed"], from: new Date(T0).toISOString(), to: new Date(T0 + 3600_000).toISOString(), step_seconds: 60 },
      { primitive: "property", kind: "component", refs: ["c-switch"], keys: ["firmware"], from: new Date(T0).toISOString(), to: new Date(T0 + 3600_000).toISOString() },
    ]);
  });
  it("splits a key list past the binding's cap into more bindings", () => {
    const keys = Array.from({ length: 120 }, (_, i) => `k${i}`);
    expect(trendBindings("c", keys, [], w).map((x) => x.keys?.length)).toEqual([50, 50, 20]);
  });
  it("reads nothing for a component with no key", () => {
    expect(trendBindings("c", [], [], w)).toEqual([]);
  });
});

describe("telemetryTrendsKey", () => {
  it("names the keys in any order and the range, not the instant, so a refetch slides the same read", () => {
    expect(telemetryTrendsKey("c", ["b", "a"], [], { kind: "preset", preset: "24h" })).toEqual(telemetryTrendsKey("c", ["a", "b"], [], { kind: "preset", preset: "24h" }));
  });
});

describe("foldTrends", () => {
  const t = foldTrends(
    [
      { covered_from: "", metric: [{ entity: "e", key: "cpu", instance: "snmp", buckets: [b(0, 0.1)] }, { entity: "e", key: "link-speed", instance: "ge1", buckets: [b(0, 1000)] }] },
      { covered_from: "", property: [{ entity: "e", key: "video-input", instance: "", carried_in: "hdmi1", points: [{ ts: new Date(T0 + 30 * 60_000).toISOString(), value: "hdmi2" }] }] },
    ],
    w,
    T0 + 3600_000,
  );
  it("keeps each metric series' buckets by key and instance", () => {
    expect(t.metrics[seriesId("link-speed", "ge1")]).toHaveLength(1);
    expect(t.stepMs).toBe(60_000);
  });
  it("turns each property series into its stretches over the window", () => {
    expect(t.properties[seriesId("video-input", "")].map((s) => s.value)).toEqual(["hdmi1", "hdmi2"]);
  });
  it("finds a key's own value under the endpoint that collects it", () => {
    expect(metricTrend(t, "cpu", "")?.[0].avg).toBe(0.1);
    expect(metricTrend(t, "link-speed", "ge2")).toBeUndefined();
    expect(propertyTrend(t, "video-input", "")).toHaveLength(2);
    expect(metricTrend(undefined, "cpu", "")).toBeUndefined();
  });
});

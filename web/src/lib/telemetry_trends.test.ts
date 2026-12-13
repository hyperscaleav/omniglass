import { describe, expect, it } from "vitest";
import { foldTrends, itemTrend, keyTrend, metricTrend, propertyTrend, seriesId, trendBindings, trendKeys, trendReadout, telemetryTrendsLive, trendsArgs } from "./telemetry_trends";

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
  it("reads a system's own keys through system bindings", () => {
    expect(trendBindings("hq-room", ["occupancy"], ["mode"], w, "systems").map((x) => [x.kind, x.refs])).toEqual([["system", ["hq-room"]], ["system", ["hq-room"]]]);
  });
  it("splits a key list past the binding's cap into more bindings", () => {
    const keys = Array.from({ length: 120 }, (_, i) => `k${i}`);
    expect(trendBindings("c", keys, [], w).map((x) => x.keys?.length)).toEqual([50, 50, 20]);
  });
  it("reads nothing for a component with no key", () => {
    expect(trendBindings("c", [], [], w)).toEqual([]);
  });
});

describe("telemetryTrendsLive key", () => {
  it("names the keys in any order and the range, not the instant, so a refetch slides the same read", () => {
    const keyOf = (...a: Parameters<typeof trendsArgs>) => telemetryTrendsLive.keyFor(...trendsArgs(...a));
    expect(keyOf("c", ["b", "a"], [], { kind: "preset", preset: "24h" })).toEqual(keyOf("c", ["a", "b"], [], { kind: "preset", preset: "24h" }));
    expect(keyOf("c", [], [], { kind: "preset", preset: "24h" }, "systems")).not.toEqual(keyOf("c", [], [], { kind: "preset", preset: "24h" }));
  });
});

describe("foldTrends", () => {
  const t = foldTrends(
    [
      { covered_from: "", cursor: "", entities: [], from: "", to: "", metric: [{ entity: "e", key: "cpu", instance: "snmp", buckets: [b(0, 0.1)] }, { entity: "e", key: "link-speed", instance: "ge1", buckets: [b(0, 1000)] }] },
      { covered_from: "", cursor: "", entities: [], from: "", to: "", property: [{ entity: "e", key: "video-input", instance: "", carried_in: "hdmi1", points: [{ ts: new Date(T0 + 30 * 60_000).toISOString(), value: "hdmi2" }] }] },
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
  it("prefers the series that holds samples over an empty owner-level one (#3574)", () => {
    const empty = [b(0, null), b(1, null)];
    const held = [b(0, 4), b(1, 5)];
    const m = { from: T0, to: T0 + 3600_000, stepMs: 60_000, metrics: { [seriesId("audio-level", "")]: empty, [seriesId("audio-level", "snmp")]: held }, properties: { [seriesId("mute", "")]: [], [seriesId("mute", "tcp")]: [{ from: T0, to: T0 + 60_000, value: "false" }] } } as never;
    expect(metricTrend(m, "audio-level", "")).toBe(held);
    expect(propertyTrend(m, "mute", "")).toHaveLength(1);
    const item = { key: "audio-level", lane: "metric", instance: "", unit: "dBFS" } as never;
    expect(itemTrend(m, item)?.kind).toBe("spark");
  });
});

describe("row trends", () => {
  const base = { label: "", presence: "live" as const, observed: { exact: true }, isDefault: false };
  const port = { id: "p", noun: "port", keys: [], rows: [], reads: [] };
  const speed = (i: string) => ({ ...base, id: `link-speed@${i}`, key: "link-speed", lane: "metric" as const, instance: i, unit: "Mbps", value: 1, group: port });
  const state = (i: string) => ({ ...base, id: `link-state@${i}`, key: "link-state", lane: "property" as const, instance: i, value: "up", group: port });
  const span = (value: string, from: number, to: number) => ({ value, from: T0 + from * 60_000, to: T0 + to * 60_000 });
  const t = {
    from: T0, to: T0 + 3600_000, stepMs: 60_000,
    metrics: { [seriesId("link-speed", "ge1")]: [b(0, 1000), b(1, 1000)], [seriesId("link-speed", "ge2")]: [b(0, 100), b(1, null)], [seriesId("cpu", "snmp")]: [b(0, 0.2)] },
    properties: { [seriesId("link-state", "ge1")]: [span("up", 0, 60)], [seriesId("link-state", "ge2")]: [span("up", 0, 30), span("down", 30, 60)], [seriesId("icmp-reachable", "snmp")]: [span("answers", 0, 60)] },
  };

  it("asks for every metric and property key the list holds, a probe under its check", () => {
    const probe = { ...base, id: "probe:snmp:icmp-reachable", key: "icmp-reachable", lane: "property" as const, instance: "", value: "answers", probe: true, endpoint: "snmp" };
    expect(trendKeys([speed("ge1"), speed("ge2"), state("ge1"), probe])).toEqual({ metrics: ["link-speed"], properties: ["icmp-reachable", "link-state"] });
  });

  it("draws a metric's sparkline, a property's strip, and a probe's strip from its endpoint's series", () => {
    expect(itemTrend(t, speed("ge1"))).toMatchObject({ kind: "spark", unit: "Mbps" });
    expect(itemTrend(t, state("ge2"))).toMatchObject({ kind: "strip", key: "link-state" });
    const probe = { ...base, id: "probe", key: "icmp-reachable", lane: "property" as const, instance: "", value: "answers", probe: true, endpoint: "snmp" };
    expect(itemTrend(t, probe)).toMatchObject({ kind: "strip" });
    const cpu = { ...base, id: "cpu@", key: "cpu", lane: "metric" as const, instance: "", value: 0.2, unit: "ratio" };
    expect(itemTrend(t, cpu)).toMatchObject({ kind: "spark" });
  });

  it("draws nothing for a value the range holds no data for", () => {
    expect(itemTrend(t, speed("ge9"))).toBeUndefined();
    expect(itemTrend(undefined, speed("ge1"))).toBeUndefined();
  });

  it("draws a key with instances across every one: a metric's envelope, a property's share over time", () => {
    const m = keyTrend(t, { id: "link-speed", key: "link-speed", label: "Link Speed", lane: "metric", unit: "Mbps", instances: [speed("ge1"), speed("ge2"), speed("ge3")], group: port });
    expect(m).toMatchObject({ kind: "envelope", noun: "ports", total: 3 });
    expect(m && m.kind === "envelope" && m.series).toHaveLength(2);
    const p = keyTrend(t, { id: "link-state", key: "link-state", label: "Link State", lane: "property", instances: [state("ge1"), state("ge2")], group: port });
    expect(p).toMatchObject({ kind: "share", noun: "ports", total: 2 });
  });

  it("reads each kind at the cursor", () => {
    const mid = T0 + 45 * 60_000;
    expect(trendReadout(itemTrend(t, speed("ge1"))!, T0 + 30_000, 60_000)).toMatch(/^1000 Mbps at /);
    expect(trendReadout(itemTrend(t, state("ge2"))!, mid, 60_000)).toMatch(/^down at /);
    const m = keyTrend(t, { id: "link-speed", key: "link-speed", label: "Link Speed", lane: "metric", unit: "Mbps", instances: [speed("ge1"), speed("ge2")], group: port })!;
    expect(trendReadout(m, T0 + 30_000, 60_000)).toMatch(/^median 550, min 100, max 1000 Mbps across 2 ports at /);
    const p = keyTrend(t, { id: "link-state", key: "link-state", label: "Link State", lane: "property", instances: [state("ge1"), state("ge2")], group: port })!;
    expect(trendReadout(p, mid, 60_000)).toMatch(/^up 1, down 1 of 2 ports at /);
  });
});

import { describe, expect, it } from "vitest";
import { lastObserved } from "./last_observed";
import type { EffectiveMetric } from "./component_metrics";
import type { EffectiveProperty } from "./component_properties";
import type { ComponentInstance } from "./component_instances";
import type { ProbeRow } from "./component_leaf";

const metric = (extra: Partial<EffectiveMetric> = {}): EffectiveMetric => ({
  data_type: "float", from_contract: true, instance: "snmp", instance_count: 1, is_sampled: true, metric_type_id: "m1",
  metric_type_name: "cpu-utilization", missing_count: 0, required: false, source: "snmp", value: 0.04,
  instances: [
    { instance: "http", ts: "2026-12-03T10:00:00Z", value: 0.03, source: "http", endpoint: true, presence: "live" },
    { instance: "snmp", ts: "2026-12-03T10:05:00Z", value: 0.04, source: "snmp", endpoint: true, presence: "live" },
  ],
  ...extra,
});
const cell = (extra: Partial<ComponentInstance> = {}): ComponentInstance => ({
  instance: "ge1", value: "up", ts: "2026-12-03T09:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", ...extra,
});

// #3093: Last observed reads through this one accessor, so #3091's
// observed_at on every read swaps in here and nowhere else.
describe("lastObserved", () => {
  it("reads a sampled metric's newest point: the shown series' latest sample, exact", () => {
    expect(lastObserved({ kind: "metric", metric: metric() })).toEqual({ at: "2026-12-03T10:05:00Z", exact: true });
  });

  it("has none for a single-series metric whose read carries no time: no series read guesses one (#3091)", () => {
    expect(lastObserved({ kind: "metric", metric: metric({ instances: [] }) })).toEqual({ exact: false });
  });

  it("has no observation for a metric the contract's default stands in for", () => {
    expect(lastObserved({ kind: "metric", metric: metric({ is_sampled: false, instances: [] }) })).toEqual({ exact: false });
  });

  it("has none for an own property: the properties read carries no time yet", () => {
    const p = { property_type_name: "firmware", value: "1.2" } as EffectiveProperty;
    expect(lastObserved({ kind: "property", property: p })).toEqual({ exact: false });
  });

  it("reads observed_at where the read carries it (#3091): a system's values have no instances to guess from", () => {
    expect(lastObserved({ kind: "metric", metric: metric({ instances: [], observed_at: "2026-12-03T10:09:00Z" }) })).toEqual({ at: "2026-12-03T10:09:00Z", exact: true });
    const p = { property_type_name: "firmware", value: "1.2", observed_at: "2026-12-03T10:08:00Z" } as EffectiveProperty;
    expect(lastObserved({ kind: "property", property: p })).toEqual({ at: "2026-12-03T10:08:00Z", exact: true });
  });

  it("dates a calculated value by when its rule last worked it out, not by when it last moved (#4268)", () => {
    const calc = { source_rule_id: "r1", observed_at: "2026-12-03T07:00:00Z", calculated_at: "2026-12-03T10:07:00Z" };
    expect(lastObserved({ kind: "metric", metric: metric(calc) })).toEqual({ at: "2026-12-03T10:07:00Z", exact: true });
    expect(lastObserved({ kind: "property", property: { property_type_name: "busy", value: true, ...calc } as EffectiveProperty })).toEqual({ at: "2026-12-03T10:07:00Z", exact: true });
    expect(lastObserved({ kind: "metric", metric: metric({ ...calc, calculated_at: undefined }) })).toEqual({ at: "2026-12-03T07:00:00Z", exact: false });
  });

  it("reads a table row's last complete read as exact", () => {
    expect(lastObserved({ kind: "instance", lane: "property", cell: cell({ last_observed_at: "2026-12-03T10:06:00Z" }) })).toEqual({ at: "2026-12-03T10:06:00Z", exact: true });
  });

  it("reads a metric instance's sample time as exact, and a property instance's stored time as not", () => {
    expect(lastObserved({ kind: "instance", lane: "metric", cell: cell({ value: 3 }) })).toEqual({ at: "2026-12-03T09:00:00Z", exact: true });
    expect(lastObserved({ kind: "instance", lane: "property", cell: cell() })).toEqual({ at: "2026-12-03T09:00:00Z", exact: false });
  });

  it("reads one endpoint's latest sample of a metric several collect as exact", () => {
    expect(lastObserved({ kind: "metric-instance", instance: { instance: "tcp", ts: "2026-12-03T10:01:00Z", value: 4.8, source: "tcp", endpoint: true, presence: "live" } })).toEqual({ at: "2026-12-03T10:01:00Z", exact: true });
  });

  it("reads a probe's last delivering run where the reachability read carries it (#3091), else its change time as not exact", () => {
    const p: ProbeRow = { key: "e:icmp-reachable", check: "icmp-reachable", label: "Ping", word: "answers", up: true, ts: "2026-12-03T10:00:00Z", endpoint: "e" };
    expect(lastObserved({ kind: "probe", probe: { ...p, observed_at: "2026-12-03T10:08:00Z" } })).toEqual({ at: "2026-12-03T10:08:00Z", exact: true });
    expect(lastObserved({ kind: "probe", probe: p })).toEqual({ at: "2026-12-03T10:00:00Z", exact: false });
  });
});

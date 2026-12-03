import { describe, expect, it } from "vitest";
import { lastObserved } from "./last_observed";
import type { EffectiveMetric } from "./component_metrics";
import type { EffectiveProperty } from "./component_properties";
import type { ComponentInstance } from "./component_instances";
import type { ProbeRow } from "./component_leaf";

const metric = (extra: Partial<EffectiveMetric> = {}): EffectiveMetric => ({
  data_type: "float", from_contract: true, instance: "snmp", instance_count: 1, is_sampled: true, metric_type_id: "m1",
  metric_type_name: "cpu-utilization", missing_count: 0, required: false, source: "snmp", value: 0.04,
  instances: [{ instance: "snmp", ts: "2026-12-03T10:05:00Z", value: 0.04, source: "snmp", endpoint: true, presence: "live" }],
  ...extra,
});
const cell = (extra: Partial<ComponentInstance> = {}): ComponentInstance => ({
  instance: "ge1", value: "up", ts: "2026-12-03T09:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", ...extra,
});
const probe = (extra: Partial<ProbeRow> = {}): ProbeRow => ({ key: "e:icmp-reachable", check: "icmp-reachable", label: "Ping", word: "up", up: true, ts: "2026-12-03T08:00:00Z", endpoint: "e", ...extra });

// Last observed reads through this one accessor (#3093), from the
// observed_at every value read serves (#3091), and guesses nothing.
describe("lastObserved", () => {
  it("reads a metric's observed_at", () => {
    expect(lastObserved({ kind: "metric", metric: metric({ observed_at: "2026-12-03T10:06:00Z" }) })).toEqual({ at: "2026-12-03T10:06:00Z" });
  });

  it("has none for a metric whose read carries none, a contract default's, not a sample time in its place", () => {
    expect(lastObserved({ kind: "metric", metric: metric({ is_sampled: false }) })).toEqual({ at: undefined });
  });

  it("reads a property's observed_at, which advances while the value stands still", () => {
    const p = { property_type_name: "firmware", value: "1.2", observed_at: "2026-12-03T10:07:00Z" } as EffectiveProperty;
    expect(lastObserved({ kind: "property", property: p })).toEqual({ at: "2026-12-03T10:07:00Z" });
    expect(lastObserved({ kind: "property", property: { ...p, observed_at: undefined } })).toEqual({ at: undefined });
  });

  it("reads a table row's last complete read", () => {
    expect(lastObserved({ kind: "instance", lane: "property", cell: cell({ last_observed_at: "2026-12-03T10:06:00Z" }) })).toEqual({ at: "2026-12-03T10:06:00Z" });
  });

  it("reads a metric instance's sample time, and nothing for a property instance's stored time", () => {
    expect(lastObserved({ kind: "instance", lane: "metric", cell: cell({ value: 3 }) })).toEqual({ at: "2026-12-03T09:00:00Z" });
    expect(lastObserved({ kind: "instance", lane: "property", cell: cell() })).toEqual({ at: undefined });
  });

  it("reads one endpoint's latest sample of a metric several collect", () => {
    expect(lastObserved({ kind: "metric-instance", instance: { instance: "tcp", ts: "2026-12-03T10:01:00Z", value: 4.8, source: "tcp", endpoint: true, presence: "live" } })).toEqual({ at: "2026-12-03T10:01:00Z" });
  });

  it("reads a probe's last run that delivered its result, not when the result last changed", () => {
    expect(lastObserved({ kind: "probe", probe: probe({ observed_at: "2026-12-03T10:08:00Z" }) })).toEqual({ at: "2026-12-03T10:08:00Z" });
    expect(lastObserved({ kind: "probe", probe: probe() })).toEqual({ at: undefined });
  });
});

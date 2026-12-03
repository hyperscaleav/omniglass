import type { MetricInstanceBody } from "../api/api.gen";
import type { EffectiveMetric } from "./component_metrics";
import type { EffectiveProperty } from "./component_properties";
import type { ComponentInstance } from "./component_instances";
import type { ProbeRow } from "./component_leaf";

// lastObserved (#3093, #3091) is the one place the console decides when a
// value was last observed: the Telemetry list's Last observed column and its
// stale marker read nothing else. Every value read serves it (#3091): a
// metric's and a property's `observed_at`, a table row's last complete read,
// a probe's last run that delivered its result. A property is stored only
// when it changes, so its observed_at advances while the value stands still.
// A read that carries none (nothing observes the value, a calc rule writes
// it, a contract default stands in) has no observation, and the column shows
// a dash rather than a guess.
export type Observation = { at?: string };

export type ObservedSource =
  | { kind: "metric"; metric: EffectiveMetric }
  | { kind: "property"; property: EffectiveProperty }
  | { kind: "instance"; lane: "property" | "metric"; cell: ComponentInstance }
  | { kind: "metric-instance"; instance: MetricInstanceBody }
  | { kind: "probe"; probe: ProbeRow };

export function lastObserved(src: ObservedSource): Observation {
  switch (src.kind) {
    case "metric":
      return { at: src.metric.observed_at };
    case "property":
      return { at: src.property.observed_at };
    case "instance":
      // A table row's last complete read; a metric row keeps every sample,
      // so its sample time is an observation too.
      return { at: src.cell.last_observed_at ?? (src.lane === "metric" ? src.cell.ts : undefined) };
    case "metric-instance":
      // One endpoint's latest sample of a metric several collect.
      return { at: src.instance.last_observed_at ?? src.instance.ts };
    case "probe":
      return { at: src.probe.observed_at };
  }
}

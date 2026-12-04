import type { MetricInstanceBody } from "../api/api.gen";
import type { EffectiveMetric } from "./component_metrics";
import type { EffectiveProperty } from "./component_properties";
import type { ComponentInstance } from "./component_instances";
import type { ProbeRow } from "./component_leaf";

// lastObserved (#3093) is the one place the console decides when a value was
// last observed: the Telemetry list's Last observed column and its stale
// marker read nothing else. Today's reads do not all carry an observation
// time, so this works it out from what each does carry; #3091 adds
// `observed_at` to every value read and replaces the body of this function,
// and no caller changes.
//
// exact says the time is a real observation (a sample, a table read's last
// sight), so a value whose time is older than its poll allows reads as stale.
// A time that is only when the value was stored (a property is stored when it
// changes) is shown, but never marked stale.
export type Observation = { at?: string; exact: boolean };

export type ObservedSource =
  | { kind: "metric"; metric: EffectiveMetric }
  | { kind: "property"; property: EffectiveProperty }
  | { kind: "instance"; lane: "property" | "metric"; cell: ComponentInstance }
  | { kind: "metric-instance"; instance: MetricInstanceBody }
  | { kind: "probe"; probe: ProbeRow };

const newest = (xs: (string | undefined)[]) => xs.filter((x): x is string => !!x).sort().at(-1);

export function lastObserved(src: ObservedSource): Observation {
  switch (src.kind) {
    case "metric": {
      // The shown series' newest point: the read's latest sample of the
      // instance it shows (a metric is kept on every sample).
      const m = src.metric;
      if (!m.is_sampled) return { exact: false };
      // The read says it itself (#3091); the guesses below serve a read that does not.
      if (m.observed_at) return { at: m.observed_at, exact: true };
      const shown = (m.instances ?? []).find((i) => i.instance === m.instance)?.ts;
      const at = shown ?? newest((m.instances ?? []).map((i) => i.ts));
      return at ? { at, exact: true } : { exact: false };
    }
    case "property":
      // The read's own time (#3091), absent for a default, a calc rule's
      // value, or a value nothing observes: those have no observation.
      return src.property.observed_at ? { at: src.property.observed_at, exact: true } : { exact: false };
    case "instance": {
      const c = src.cell;
      if (c.last_observed_at) return { at: c.last_observed_at, exact: true };
      return { at: c.ts, exact: src.lane === "metric" };
    }
    case "metric-instance":
      // One endpoint's latest sample of a metric several collect.
      return { at: src.instance.last_observed_at ?? src.instance.ts, exact: true };
    case "probe":
      // The last probe run that delivered the result (#3091), which advances
      // while it stands still; without it, only when it last changed.
      return src.probe.observed_at ? { at: src.probe.observed_at, exact: true } : { at: src.probe.ts, exact: false };
  }
}

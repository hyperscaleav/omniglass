import { createMemo } from "solid-js";
import { useQueries } from "@tanstack/solid-query";
import type { MetricInstanceBody } from "../api/api.gen";
import { metricSeries, metricSeriesKey } from "./series";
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
  | { kind: "metric"; metric: EffectiveMetric; seriesNewest?: string }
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
      const at = shown ?? newest((m.instances ?? []).map((i) => i.ts)) ?? src.seriesNewest;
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
      return { at: src.probe.ts, exact: false };
  }
}

// The series' newest point, for the sampled metrics whose read lists no
// instance to carry a sample time (a single-series metric): one read of the
// newest sample each (limit 1, newest kept). It rides the metrics read's own
// poll rather than a timer of its own, read again at most every 30 s (a stale
// mark needs three poll intervals, so it lags by less than one), and #3091's
// observed_at retires it with the rest of this file's guesswork.
const NEWEST_EVERY_MS = 30_000;

export function createSeriesNewest(p: { kind: () => "components" | "systems"; owner: () => string; metrics: () => EffectiveMetric[]; readAt: () => number }) {
  const wanted = createMemo(
    () => p.metrics().filter((m) => m.is_sampled && !(m.instances ?? []).some((i) => i.ts)).map((m) => m.metric_type_name),
    [],
    { equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]) },
  );
  const tick = () => Math.floor(p.readAt() / NEWEST_EVERY_MS);
  const reads = useQueries(() => ({
    queries: wanted().map((key) => ({
      queryKey: [...metricSeriesKey(p.kind(), p.owner(), key, 24), 1, tick()],
      queryFn: () => metricSeries(p.kind(), p.owner(), key, 24, 1),
      staleTime: NEWEST_EVERY_MS,
      placeholderData: (prev: unknown) => prev,
    })),
  }));
  return createMemo(() => {
    const out = new Map<string, string>();
    wanted().forEach((key, i) => {
      const at = newest(((reads[i]?.data as { ts: string }[] | undefined) ?? []).map((x) => x.ts));
      if (at) out.set(key, at);
    });
    return out as ReadonlyMap<string, string>;
  });
}

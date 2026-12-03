// The Telemetry list's trend read (#3094): every key the list draws, over
// the page's range, in one views run (one metric binding at the range's
// bucket step, one property binding of changes; a key list past the
// binding's cap splits into more bindings in the same request). The window
// is resolved when the read runs, so a refetch of a preset range slides it
// to now; the answer carries the window it was read over.
import { api } from "../api/client";
import type { ViewBindingBody, ViewResultBody } from "../api/api.gen";
import type { ChartBucket } from "./chart";
import { gridWindow } from "./metrics_grid";
import { rangeKey, type TimeRange } from "./time_range";
import { PROPERTY_KEYS_MAX } from "./timeline_reads";
import { propertyBands, type ValueSpan } from "./timeline_lanes";

export type TelemetryTrends = {
  from: number;
  to: number;
  stepMs: number;
  // Keyed `${key}\u0000${instance}`, the owner-level series' instance "".
  metrics: Record<string, ChartBucket[]>;
  properties: Record<string, ValueSpan[]>;
};

export const seriesId = (key: string, instance: string) => `${key}\u0000${instance}`;

export const telemetryTrendsKey = (id: string, metrics: readonly string[], properties: readonly string[], range: TimeRange) =>
  ["telemetry-trends", id, [...metrics].sort().join(","), [...properties].sort().join(","), rangeKey(range)] as const;

const chunks = <T,>(xs: readonly T[], n: number): T[][] => Array.from({ length: Math.ceil(xs.length / n) }, (_, i) => xs.slice(i * n, i * n + n));

// trendBindings is the run's bindings for a component's keys over a window.
export function trendBindings(id: string, metrics: readonly string[], properties: readonly string[], w: { from: number; to: number; stepSeconds: number }): ViewBindingBody[] {
  const from = new Date(w.from).toISOString();
  const to = new Date(w.to).toISOString();
  return [
    ...chunks(metrics, PROPERTY_KEYS_MAX).map((keys): ViewBindingBody => ({ primitive: "metric", kind: "component", refs: [id], keys, from, to, step_seconds: w.stepSeconds })),
    ...chunks(properties, PROPERTY_KEYS_MAX).map((keys): ViewBindingBody => ({ primitive: "property", kind: "component", refs: [id], keys, from, to })),
  ];
}

// foldTrends folds the run's results into the list's lookups: a metric's
// buckets, a property's stretches of one value over the window.
export function foldTrends(results: readonly ViewResultBody[], w: { from: number; to: number; stepSeconds: number }, now: number): TelemetryTrends {
  const out: TelemetryTrends = { from: w.from, to: Math.min(w.to, now), stepMs: w.stepSeconds * 1000, metrics: {}, properties: {} };
  for (const r of results) {
    for (const s of r.metric ?? []) out.metrics[seriesId(s.key, s.instance)] = (s.buckets ?? []) as ChartBucket[];
    for (const s of r.property ?? []) out.properties[seriesId(s.key, s.instance)] = propertyBands(s.points ?? [], s.carried_in, w, now);
  }
  return out;
}

export async function telemetryTrends(id: string, metrics: readonly string[], properties: readonly string[], range: TimeRange, now = Date.now()): Promise<TelemetryTrends> {
  const w = gridWindow(range, now);
  const bindings = trendBindings(id, metrics, properties, w);
  if (bindings.length === 0) return foldTrends([], w, now);
  const res = await api.POST("/views:run", { body: { bindings } });
  if (res.error) throw res.error;
  return foldTrends(res.data?.results ?? [], w, now);
}

// metricTrend is a value's series: its own instance's, else, for a key's
// own value (instance ""), the key's one series with data, as the metric
// reads pick it (the owner-level series is named by its endpoint).
export function metricTrend(t: TelemetryTrends | undefined, key: string, instance: string): ChartBucket[] | undefined {
  if (!t) return undefined;
  const exact = t.metrics[seriesId(key, instance)];
  if (exact || instance) return exact;
  const all = Object.entries(t.metrics).filter(([k]) => k.startsWith(`${key}\u0000`)).map(([, v]) => v);
  return all.find((b) => b.some((x) => x.count > 0)) ?? all[0];
}

// propertyTrend is a value's stretches, the same way: a probe's result is
// recorded per endpoint, so a probe asks by its endpoint.
export function propertyTrend(t: TelemetryTrends | undefined, key: string, instance: string): ValueSpan[] | undefined {
  if (!t) return undefined;
  const exact = t.properties[seriesId(key, instance)];
  if (exact || instance) return exact;
  return Object.entries(t.properties).find(([k]) => k.startsWith(`${key}\u0000`))?.[1];
}

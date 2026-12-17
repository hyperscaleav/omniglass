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
import type { TimeRange } from "./time_range";
import { PROPERTY_KEYS_MAX } from "./timeline_reads";
import { propertyBands, spanAt, type ValueSpan } from "./timeline_lanes";
import type { KeyRow, TelemetryItem } from "./telemetry";
import { nounWords } from "./instance_groups";
import { metricAt, readoutMany, readoutOne } from "./trends";
import { liveRead } from "./live";

export type TelemetryTrends = {
  from: number;
  to: number;
  stepMs: number;
  // Keyed `${key}\u0000${instance}`, the owner-level series' instance "".
  metrics: Record<string, ChartBucket[]>;
  properties: Record<string, ValueSpan[]>;
};

export const seriesId = (key: string, instance: string) => `${key}\u0000${instance}`;

// Whose values: a component's, or a system's own (#3097).
export type TrendOwner = "components" | "systems";

// trendsArgs is a trends read's arguments. The keys ride as sorted, comma-joined
// text, so the same keys in any order are one read; follow is the topic to
// follow when it is not the owner's own (a glance following its system's).
export const trendsArgs = (id: string, metrics: readonly string[], properties: readonly string[], range: TimeRange, owner: TrendOwner = "components", follow = "") =>
  [id, [...metrics].sort().join(","), [...properties].sort().join(","), range, owner, follow] as const;

const splitKeys = (s: string): string[] => (s ? s.split(",") : []);

// telemetryTrendsLive follows the owner's topic on the tab's stream (never a timer).
export const telemetryTrendsLive = liveRead(
  "telemetry-trends",
  (id: string, metrics: string, properties: string, range: TimeRange, owner: TrendOwner, _follow: string) =>
    telemetryTrends(id, splitKeys(metrics), splitKeys(properties), range, owner),
  (id, _metrics, _properties, _range, owner, follow) => [follow || `${owner === "systems" ? "system" : "component"}:${id}`],
);

const chunks = <T,>(xs: readonly T[], n: number): T[][] => Array.from({ length: Math.ceil(xs.length / n) }, (_, i) => xs.slice(i * n, i * n + n));

// trendBindings is the run's bindings for a component's keys over a window.
export function trendBindings(id: string, metrics: readonly string[], properties: readonly string[], w: { from: number; to: number; stepSeconds: number }, owner: TrendOwner = "components"): ViewBindingBody[] {
  const kind = owner === "systems" ? "system" : "component";
  const from = new Date(w.from).toISOString();
  const to = new Date(w.to).toISOString();
  return [
    ...chunks(metrics, PROPERTY_KEYS_MAX).map((keys): ViewBindingBody => ({ primitive: "metric", kind, refs: [id], keys, from, to, step_seconds: w.stepSeconds })),
    ...chunks(properties, PROPERTY_KEYS_MAX).map((keys): ViewBindingBody => ({ primitive: "property", kind, refs: [id], keys, from, to })),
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

export async function telemetryTrends(id: string, metrics: readonly string[], properties: readonly string[], range: TimeRange, owner: TrendOwner = "components", now = Date.now()): Promise<TelemetryTrends> {
  const w = gridWindow(range, now);
  const bindings = trendBindings(id, metrics, properties, w, owner);
  if (bindings.length === 0) return foldTrends([], w, now);
  const res = await api.POST("/views:run", { body: { bindings } });
  if (res.error) throw res.error;
  return foldTrends(res.data?.results ?? [], w, now);
}

// A key's own value (instance "") is read as the Timeline reads it: its
// owner-level series when that holds samples, else the key's one series that
// does, else the first (#3574). An owner-level series with nothing in the
// range never hides the series that has it.
function ownSeries<T>(own: T | undefined, all: T[], held: (x: T) => boolean): T | undefined {
  if (own && held(own)) return own;
  return all.find(held) ?? own ?? all[0];
}

// metricTrend is a value's series: its own instance's, else, for a key's
// own value (instance ""), the key's one series with data, as the metric
// reads pick it (the owner-level series is named by its endpoint).
export function metricTrend(t: TelemetryTrends | undefined, key: string, instance: string): ChartBucket[] | undefined {
  if (!t) return undefined;
  const exact = t.metrics[seriesId(key, instance)];
  if (instance) return exact;
  const all = Object.entries(t.metrics).filter(([k]) => k.startsWith(`${key}\u0000`)).map(([, v]) => v);
  return ownSeries(exact, all, (b) => b.some((x) => x.count > 0));
}

// propertyTrend is a value's stretches, the same way: a probe's result is
// recorded per endpoint, so a probe asks by its endpoint.
export function propertyTrend(t: TelemetryTrends | undefined, key: string, instance: string): ValueSpan[] | undefined {
  if (!t) return undefined;
  const exact = t.properties[seriesId(key, instance)];
  if (instance) return exact;
  const all = Object.entries(t.properties).filter(([k]) => k.startsWith(`${key}\u0000`)).map(([, v]) => v);
  return ownSeries(exact, all, (s) => s.length > 0);
}

// trendKeys is what the list's trend read asks for: every metric key and
// every property key it lists (a probe's result is recorded as a property
// under its check).
export function trendKeys(items: readonly TelemetryItem[]): { metrics: string[]; properties: string[] } {
  const metrics = new Set<string>();
  const properties = new Set<string>();
  for (const x of items) (x.lane === "metric" ? metrics : properties).add(x.key);
  return { metrics: [...metrics].sort(), properties: [...properties].sort() };
}

// What a row's Trend cell draws.
export type RowTrend =
  | { kind: "spark"; buckets: ChartBucket[]; unit?: string }
  | { kind: "strip"; key: string; spans: ValueSpan[] }
  | { kind: "envelope"; series: ChartBucket[][]; unit?: string; noun: string; total: number }
  | { kind: "share"; key: string; histories: ValueSpan[][]; noun: string; total: number };

// A probe's result is recorded per endpoint; the key's own value under its
// one series.
const itemSpans = (t: TelemetryTrends | undefined, x: TelemetryItem) =>
  x.probe ? (propertyTrend(t, x.key, x.endpoint ?? "") ?? propertyTrend(t, x.key, "")) : propertyTrend(t, x.key, x.instance);

// itemTrend is one value's trend: a metric's sparkline, a property's strip;
// nothing where the range holds none.
export function itemTrend(t: TelemetryTrends | undefined, x: TelemetryItem): RowTrend | undefined {
  if (x.lane === "metric") {
    const b = metricTrend(t, x.key, x.instance);
    return b && b.some((y) => y.count > 0) ? { kind: "spark", buckets: b, unit: x.unit } : undefined;
  }
  const spans = itemSpans(t, x);
  return spans && spans.length ? { kind: "strip", key: x.key, spans } : undefined;
}

// keyTrend is a key row's: across every instance where it has them (an
// envelope, a share over time), else its own value's.
export function keyTrend(t: TelemetryTrends | undefined, r: KeyRow): RowTrend | undefined {
  if (!r.instances.length) return r.own ? itemTrend(t, r.own) : undefined;
  const noun = nounWords(r.group?.noun ?? "").many;
  if (r.lane === "metric") {
    const series = r.instances.map((x) => metricTrend(t, x.key, x.instance) ?? []).filter((b) => b.some((y) => y.count > 0));
    return series.length ? { kind: "envelope", series, unit: r.unit, noun, total: r.instances.length } : undefined;
  }
  const histories = r.instances.map((x) => propertyTrend(t, x.key, x.instance) ?? []).filter((h) => h.length > 0);
  return histories.length ? { kind: "share", key: r.key, histories, noun, total: r.instances.length } : undefined;
}

// trendReadout is what a row's readout says at the cursor's instant.
export function trendReadout(tr: RowTrend, at: number, stepMs: number, order?: (key: string) => (v: string) => number): string {
  switch (tr.kind) {
    case "spark":
      return readoutOne(metricAt(tr.buckets, at, stepMs), tr.unit, at);
    case "strip":
      return readoutOne(spanAt(tr.spans, at)?.value, undefined, at);
    case "envelope":
      return readoutMany({ lane: "metric", values: tr.series.map((b) => metricAt(b, at, stepMs)), unit: tr.unit, total: tr.total, noun: tr.noun }, at);
    case "share":
      return readoutMany({ lane: "property", values: tr.histories.map((h) => spanAt(h, at)?.value), total: tr.total, noun: tr.noun, order: order?.(tr.key) }, at);
  }
}

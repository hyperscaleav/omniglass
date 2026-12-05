// The series reads (#794): one metric series' raw samples, one property
// series' change history, for either owner arc. The server windows and caps.
// With a resolution (#1269) the same route answers with every regular bucket
// of the window instead, which is what a chart over a long range wants: a
// capped raw read keeps only the newest rows.
import { api } from "../api/client";
import type { ChartBucket } from "./chart";
import { runView } from "./binding";

// SERIES_POLL_MS is a polled sparkline's cadence (the Data table, a system
// zoom): a line over hours moves too little in the leaf's five seconds to be
// worth a request per series, so a sparkline polls on its own, slower clock.
export const SERIES_POLL_MS = 30_000;

export type MetricPoint = { ts: string; value: number; instance?: string; provenance: string; source?: string };
export type PropertyPoint = { ts: string; value: string; instance?: string; provenance: string; source?: string };

export const metricSeriesKey = (kind: "components" | "systems", owner: string, metric: string, hours: number) =>
  ["metric-series", kind, owner, metric, hours] as const;

export async function metricSeries(kind: "components" | "systems", owner: string, metric: string, hours: number, limit?: number): Promise<MetricPoint[]> {
  const res = await api.GET(`/${kind}/{name}/metrics/{metric}/samples`, {
    params: { path: { name: owner, metric }, query: limit ? { hours, limit } : { hours } },
  });
  if (res.error) throw res.error;
  return ((res.data as { samples?: MetricPoint[] })?.samples ?? []) as MetricPoint[];
}

// SERIES_PAGE is the raw samples one page of a range read holds (the route's
// most).
export const SERIES_PAGE = 2000;

// metricSeriesRange reads every raw sample of [from, to], newest first, by
// walking the route's cursor page by page to the start of the range (#3111).
// `fetchPage` is the read of one page, injectable for a test.
export async function metricSeriesRange(
  kind: "components" | "systems",
  owner: string,
  metric: string,
  from: number,
  to: number,
  fetchPage: PageFetch = (q) => rangePage(kind, owner, metric, q),
): Promise<MetricPoint[]> {
  const out: MetricPoint[] = [];
  const range = { from: new Date(from).toISOString(), to: new Date(to).toISOString() };
  let cursor: string | undefined;
  do {
    const page = await fetchPage(cursor ? { ...range, cursor } : range);
    out.push(...page.samples);
    cursor = page.next_cursor || undefined;
  } while (cursor);
  return out;
}

type PageFetch = (q: { from: string; to: string; cursor?: string }) => Promise<{ samples: MetricPoint[]; next_cursor?: string }>;

// metricSeriesRefresh brings a held range read (newest first, from
// metricSeriesRange) up to `to` with one request, not a walk of the whole
// range again (#3111): it reads from REFRESH_OVERLAP_MS before the newest held
// sample (clamped to the range start), so a sample that lands late inside the
// margin is picked up, and splices the read over that window (the fresh read is
// authoritative there), time ordered. What fell before `from` (a preset that
// slid) is dropped. With nothing held it is the full walk.
// How far before the newest held sample a refresh reads again, so samples an
// outpost replays late from its spool still appear. The spool drops items at
// maxSpoolAge (12h, internal/outpost/spool.go); a replay after a short outage
// is minutes, so 10 minutes covers it without re-reading a day of a wide
// metric on every notice. Older replays wait for a range change or Retry.
export const REFRESH_OVERLAP_MS = 10 * 60_000;

export async function metricSeriesRefresh(
  kind: "components" | "systems",
  owner: string,
  metric: string,
  held: readonly MetricPoint[],
  from: number,
  to: number,
  fetchPage: PageFetch = (q) => rangePage(kind, owner, metric, q),
): Promise<MetricPoint[]> {
  if (held.length === 0) return metricSeriesRange(kind, owner, metric, from, to, fetchPage);
  const newest = held.reduce((m, s) => Math.max(m, Date.parse(s.ts)), -Infinity);
  const start = Math.max(from, newest - REFRESH_OVERLAP_MS);
  const fresh = await metricSeriesRange(kind, owner, metric, start, to, fetchPage);
  // The fresh read is authoritative for [start, to]: it replaces what was held
  // there (a correction, a second sample at one instant) and the older held
  // samples stay.
  const kept = held.filter((s) => Date.parse(s.ts) < start);
  return [...fresh, ...kept].filter((s) => Date.parse(s.ts) >= from).sort((x, y) => Date.parse(y.ts) - Date.parse(x.ts));
}

async function rangePage(kind: "components" | "systems", owner: string, metric: string, q: { from: string; to: string; cursor?: string }) {
  const res = await api.GET(`/${kind}/{name}/metrics/{metric}/samples`, {
    params: { path: { name: owner, metric }, query: { ...q, limit: SERIES_PAGE } },
  });
  if (res.error) throw res.error;
  const d = res.data as { samples?: MetricPoint[]; next_cursor?: string };
  return { samples: d?.samples ?? [], next_cursor: d?.next_cursor };
}

export const propertySeriesKey = (kind: "components" | "systems", owner: string, property: string, hours: number) =>
  ["property-series", kind, owner, property, hours] as const;

export async function propertySeries(kind: "components" | "systems", owner: string, property: string, hours: number, limit?: number): Promise<PropertyPoint[]> {
  const res = await api.GET(`/${kind}/{name}/properties/{property}/samples`, {
    params: { path: { name: owner, property }, query: limit ? { hours, limit } : { hours } },
  });
  if (res.error) throw res.error;
  return ((res.data as { samples?: PropertyPoint[] })?.samples ?? []) as PropertyPoint[];
}

// A bucketed metric read: every bucket of the last `hours`, `resolutionSeconds`
// wide, oldest first, and the instant before which retention left nothing to
// read (a bucket earlier than it is empty because of retention). A bucket is one
// instance's measured samples (#1485): `instance` names it, and left undefined
// the server reads the one instance with measured samples in the window, or
// answers 422 when there are several. The empty string is an instance (the
// owner-level series) and is sent as one.
export type MetricBuckets = { buckets: ChartBucket[]; coveredFrom: string | null };

export const metricBucketsKey = (
  kind: "components" | "systems",
  owner: string,
  metric: string,
  hours: number,
  resolutionSeconds: number,
  instance?: string,
) => ["metric-buckets", kind, owner, metric, hours, resolutionSeconds, instance ?? null] as const;

export async function metricBuckets(
  kind: "components" | "systems",
  owner: string,
  metric: string,
  hours: number,
  resolutionSeconds: number,
  instance?: string,
): Promise<MetricBuckets> {
  const res = await api.GET(`/${kind}/{name}/metrics/{metric}/samples`, {
    params: { path: { name: owner, metric }, query: { hours, resolution: resolutionSeconds, ...(instance === undefined ? {} : { instance }) } },
  });
  if (res.error) throw res.error;
  const body = res.data as { buckets?: ChartBucket[]; covered_from?: string } | undefined;
  return { buckets: body?.buckets ?? [], coveredFrom: body?.covered_from ?? null };
}

// `last` is the bucket's own newest change; `held` is the value in force across
// the bucket (its last, else the one carried from before), so an empty bucket
// still says what the property was (#1488). `carriedIn` is the value in force
// when the window opens: a step chart draws it to the first change.
export type PropertyBucket = { ts: string; count: number; last: string | null; held: string | null };
export type PropertyBuckets = { buckets: PropertyBucket[]; coveredFrom: string | null; carriedIn: string | null };

export const propertyBucketsKey = (
  kind: "components" | "systems",
  owner: string,
  property: string,
  hours: number,
  resolutionSeconds: number,
  instance?: string,
) => ["property-buckets", kind, owner, property, hours, resolutionSeconds, instance ?? null] as const;

export async function propertyBuckets(
  kind: "components" | "systems",
  owner: string,
  property: string,
  hours: number,
  resolutionSeconds: number,
  instance?: string,
): Promise<PropertyBuckets> {
  const res = await api.GET(`/${kind}/{name}/properties/{property}/samples`, {
    params: { path: { name: owner, property }, query: { hours, resolution: resolutionSeconds, ...(instance === undefined ? {} : { instance }) } },
  });
  if (res.error) throw res.error;
  const body = res.data as { buckets?: PropertyBucket[]; covered_from?: string; carried_in?: string } | undefined;
  return { buckets: body?.buckets ?? [], coveredFrom: body?.covered_from ?? null, carriedIn: body?.carried_in ?? null };
}

// A bucketed metric read over an absolute range (#2304): the same buckets as
// metricBuckets, read through the views binding (/views:run), which takes a
// from and a to where the series route only counts hours back from now. The
// binding answers one series per instance: `instance` picks one, and left
// undefined the read keeps the one with measured samples in the range (the
// series route's own rule), else the first.
export const metricBucketsBetweenKey = (
  kind: "components" | "systems",
  owner: string,
  metric: string,
  from: number,
  to: number,
  resolutionSeconds: number,
  instance?: string,
) => ["metric-buckets-between", kind, owner, metric, from, to, resolutionSeconds, instance ?? null] as const;

export async function metricBucketsBetween(
  kind: "components" | "systems",
  owner: string,
  metric: string,
  from: number,
  to: number,
  resolutionSeconds: number,
  instance?: string,
): Promise<MetricBuckets> {
  const result = await runView({
    primitive: "metric",
    kind: kind === "systems" ? "system" : "component",
    refs: [owner],
    keys: [metric],
    from: new Date(from).toISOString(),
    to: new Date(to).toISOString(),
    step_seconds: resolutionSeconds,
  });
  const series = result.metric ?? [];
  const measured = (s: (typeof series)[number]) => (s.buckets ?? []).some((b) => b.count > 0);
  const pick =
    instance !== undefined ? series.find((s) => s.instance === instance) : (series.find(measured) ?? series[0]);
  return { buckets: (pick?.buckets ?? []) as ChartBucket[], coveredFrom: result.covered_from || null };
}

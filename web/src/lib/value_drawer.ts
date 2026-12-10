// The value drawer's model (#3095, the #3061 design), pure: its address, the
// row it opens on, its series and its history tables. The drawer owns the
// reads; this shapes them.
//
// A drawer is addressed by ?value=key, a key with every instance it has, or
// ?value=key:instance, one of them (a probe's result by its endpoint). Its
// history is newest first, fifty rows a page: a metric's samples with the
// change from the one before, a property's stretches with what it changed
// from and how long it held.
import type { ChartBucket } from "./chart";
import type { MetricPoint } from "./series";
import { keyRows, type KeyRow, type TelemetryItem } from "./telemetry";
import { propertyBands, type ValueSpan } from "./timeline_lanes";
import { instanceName } from "./component_leaf";
import { nounWords } from "./instance_groups";
import { formatValue, unitGap } from "./value_format";
import { fmtClock, fmtDay } from "./format";
import { resolveRange, type TimeRange } from "./time_range";
import { liveRead } from "./live";
import { metricSeriesRange, metricSeriesRefresh } from "./series";
import { propertiesOver } from "./timeline_reads";

export const HISTORY_PAGE = 50;

export type ValueAddress = { key: string; instance?: string };

// parseValueAddress reads ?value=: the key up to the first colon (a catalog
// name holds none), the instance everything after it.
export function parseValueAddress(raw: string | undefined): ValueAddress | undefined {
  if (!raw) return undefined;
  const i = raw.indexOf(":");
  const key = i < 0 ? raw : raw.slice(0, i);
  if (!key) return undefined;
  const instance = i < 0 ? "" : raw.slice(i + 1);
  return instance ? { key, instance } : { key };
}

export const valueAddress = (a: ValueAddress): string => (a.instance ? `${a.key}:${a.instance}` : a.key);

// addressOf is a value's address: a probe's result is recorded per endpoint,
// so it is addressed by it.
export function addressOf(x: TelemetryItem): ValueAddress {
  const instance = x.probe ? x.endpoint : x.instance;
  return instance ? { key: x.key, instance } : { key: x.key };
}

// What a drawer opens on: the key's row, and the one value it is focused on
// (none for a key read across its instances).
export type DrawerTarget = { row: KeyRow; focus?: TelemetryItem };

// resolveAddress finds an address among the list's values; undefined when it
// names a key or an instance the component does not hold.
export function resolveAddress(items: readonly TelemetryItem[], a: ValueAddress): DrawerTarget | undefined {
  const rows = keyRows([...items]);
  if (a.instance) {
    const probe = items.find((x) => x.probe && x.key === a.key && x.endpoint === a.instance);
    if (probe) {
      const row = rows.find((r) => r.id === probe.id);
      return row && { row, focus: probe };
    }
    const row = rows.find((r) => r.key === a.key && !r.probe);
    const focus = row?.instances.find((x) => x.instance === a.instance);
    return row && focus ? { row, focus } : undefined;
  }
  const row = rows.find((r) => r.key === a.key && !r.probe) ?? rows.find((r) => r.key === a.key);
  if (!row) return undefined;
  return { row, focus: row.instances.length ? undefined : row.own };
}

export type Pt = { t: number; v: number };

// The drawer's one read over its range: a metric's samples by instance, or a
// property's stretches by instance, and the window it was read over.
export type DrawerData = { from: number; to: number; points: Map<string, Pt[]>; spans: Map<string, ValueSpan[]> };

// A metric's range is walked once; a topic notice then reads only what came
// after the newest sample held, so the held samples ride between reads, by the
// read's key. A few reads are kept (the drawer in view and the last ones).
const HELD_MAX = 8;
const held = new Map<string, MetricPoint[]>();

// forgetValueDrawer drops what a read held, so its next read walks the whole
// range again (Retry).
export function forgetValueDrawer(owner: "components" | "systems", id: string, key: string, lane: "metric" | "property", range: TimeRange): void {
  held.delete(JSON.stringify([owner, id, key, lane, range]));
}

async function readValueDrawer(owner: "components" | "systems", id: string, key: string, lane: "metric" | "property", range: TimeRange): Promise<DrawerData> {
  const now = Date.now();
  const w = resolveRange(range, now);
  const to = Math.min(w.to, now);
  if (lane === "metric") {
    const k = JSON.stringify([owner, id, key, lane, range]);
    const prior = held.get(k) ?? [];
    const samples = prior.length ? await metricSeriesRefresh(owner, id, key, prior, w.from, to) : await metricSeriesRange(owner, id, key, w.from, to);
    held.delete(k);
    held.set(k, samples);
    if (held.size > HELD_MAX) held.delete(held.keys().next().value!);
    return { from: w.from, to, points: pointsBy(samples, w.from, to), spans: new Map<string, ValueSpan[]>() };
  }
  const series = await propertiesOver(owner, id, [key], w.from, to);
  const spans = new Map<string, ValueSpan[]>();
  for (const s of series) spans.set(s.instance ?? "", propertyBands(s.points ?? [], s.carried_in, { from: w.from, to }, now));
  return { from: w.from, to, points: new Map<string, Pt[]>(), spans };
}

// valueDrawerLive is the drawer's read, fresh over the tab's stream on its owner's topic.
export const valueDrawerLive = liveRead("value-drawer", readValueDrawer, (owner, id) => [`${owner === "systems" ? "system" : "component"}:${id}`]);

// pointsBy splits a read's samples by instance (the owner-level series is
// ""), keeping those inside [from, to], oldest first.
export function pointsBy(samples: readonly MetricPoint[], from: number, to: number): Map<string, Pt[]> {
  const out = new Map<string, Pt[]>();
  for (const s of samples) {
    const t = Date.parse(s.ts);
    if (!(t >= from && t <= to)) continue;
    const k = s.instance ?? "";
    out.set(k, [...(out.get(k) ?? []), { t, v: s.value }]);
  }
  for (const v of out.values()) v.sort((a, b) => a.t - b.t);
  return out;
}

// samplesAsBuckets draws raw samples through the bucketed trend primitives:
// each sample a bucket of one.
export function samplesAsBuckets(pts: readonly Pt[]): ChartBucket[] {
  return pts.map((p) => ({ ts: new Date(p.t).toISOString(), count: 1, avg: p.v, min: p.v, max: p.v, last: p.v }));
}

// seriesOf is which series a focused value reads: its instance's, a probe's
// endpoint's, else the owner-level series, else the one observed last
// (newest: each series' newest instant).
export function seriesOf(newest: ReadonlyMap<string, number>, focus: TelemetryItem): string {
  if (focus.instance) return focus.instance;
  if (focus.probe && focus.endpoint) return focus.endpoint;
  if (newest.has("")) return "";
  return [...newest.entries()].sort((a, b) => b[1] - a[1])[0]?.[0] ?? "";
}

export type MetricRow = { t: number; instance: string; value: number; prev?: number };

// metricHistory is every sample, newest first, each with the sample before
// it in its own series; only one series when asked.
export function metricHistory(by: ReadonlyMap<string, readonly Pt[]>, only?: string): MetricRow[] {
  const out: MetricRow[] = [];
  for (const [instance, pts] of by) {
    if (only !== undefined && instance !== only) continue;
    pts.forEach((p, i) => out.push({ t: p.t, instance, value: p.v, prev: pts[i - 1]?.v }));
  }
  return out.sort((a, b) => b.t - a.t || a.instance.localeCompare(b.instance));
}

export type PropertyRow = { t: number; instance: string; from?: string; to: string; heldMs: number; carried: boolean };

// propertyHistory is every stretch of one value, newest first: when it
// began, what it changed from (none for the range's first), and how long it
// held (to the range's end, or now, for the last). A first stretch starting
// at the range's start (windowFrom) was carried in from before it: no change
// happened then.
export function propertyHistory(by: ReadonlyMap<string, readonly ValueSpan[]>, only?: string, windowFrom?: number): PropertyRow[] {
  const out: PropertyRow[] = [];
  for (const [instance, spans] of by) {
    if (only !== undefined && instance !== only) continue;
    spans.forEach((s, i) => out.push({ t: s.from, instance, from: spans[i - 1]?.value, to: s.value, heldMs: s.to - s.from, carried: i === 0 && windowFrom !== undefined && s.from <= windowFrom }));
  }
  return out.sort((a, b) => b.t - a.t || a.instance.localeCompare(b.instance));
}

// changeWords is a sample's change from the one before, signed, in its unit.
export function changeWords(v: number, prev: number | undefined, unit?: string): string {
  if (prev === undefined) return "";
  const d = v - prev;
  if (d === 0) return "0";
  const f = formatValue(Math.abs(d), unit);
  return `${d > 0 ? "+" : "−"}${f.text}${f.unit ? `${unitGap(f.unit)}${f.unit}` : ""}`;
}

// laneLabel is an instance as a swimlane's axis names it: a bare number
// takes its noun ("Outlet 4"), a name reads as itself ("ge1").
export function laneLabel(instance: string, noun: string): string {
  const name = instanceName(instance);
  return /^\d+$/.test(name) ? `${nounWords(noun).title} ${name}` : name;
}

// heldTotals is how long each value held across the spans, in colour order.
export function heldTotals(spans: readonly ValueSpan[], order: (v: string) => number): [string, number][] {
  const t = new Map<string, number>();
  for (const s of spans) t.set(s.value, (t.get(s.value) ?? 0) + (s.to - s.from));
  return [...t.entries()].sort((a, b) => order(a[0]) - order(b[0]) || a[0].localeCompare(b[0]));
}

// metricStats is a series' lowest, average and highest sample.
export function metricStats(pts: readonly Pt[]): { min: number; max: number; avg: number; n: number } | undefined {
  if (!pts.length) return undefined;
  const v = pts.map((p) => p.v);
  return { min: Math.min(...v), max: Math.max(...v), avg: v.reduce((a, b) => a + b, 0) / v.length, n: v.length };
}

// historyTime is a history row's time to the second (samples land seconds
// apart), with its day when it is not today.
export function historyTime(t: number, now: number): string {
  const iso = new Date(t).toISOString();
  const clock = fmtClock(iso, { seconds: true });
  return new Date(t).toDateString() === new Date(now).toDateString() ? clock : `${fmtDay(iso, { local: true })}, ${clock}`;
}

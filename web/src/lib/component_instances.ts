// A component's instances, key by key (#2889, ADR-2877): the read its
// Telemetry list draws a key's instances from (#3093). An instance is one value of a key on the
// component (an outlet, a port, a channel: one row of a table its endpoint
// reads); a row a complete read no longer sees is missing until it returns or
// its table's expiry ends it. The server lists live and missing instances and
// leaves ended ones out; this file fetches, ends, and words what it read.
import { api } from "../api/client";
import type { KeyInstanceBody, KeyInstancesBody } from "../api/api.gen";
import type { ChartSample } from "./chart";
import { fmtClock, fmtTime } from "./format";
import { formatValue } from "./value_format";

export type ComponentKeyInstances = KeyInstancesBody;
export type ComponentInstance = KeyInstanceBody;

export const componentInstancesKey = (component: string, key?: string) => ["component-instances", component, key ?? null] as const;
export const COMPONENT_INSTANCES_PREFIX = ["component-instances"] as const;

export async function componentInstances(component: string, key?: string): Promise<ComponentKeyInstances[]> {
  const res = await api.GET("/components/{name}/instances", { params: { path: { name: component }, query: key ? { key } : {} } });
  if (res.error) throw res.error;
  return (res.data?.keys ?? []) as ComponentKeyInstances[];
}

// removeInstance takes an instance out of the component's tables now, rather
// than at its table's expiry: the soft DELETE (the alarm clear's precedent),
// its row ended by an operator, its history kept, back live if a read sees it.
// With reads, only those table reads lose the row (the architect's ruling of
// 2026-11-30 on #2910), one DELETE each; a read holding no such row is no
// failure while another removed it. Without, every table of the component.
export async function removeInstance(component: string, instance: string, reads?: { endpoint: string; poll: string }[]): Promise<void> {
  const path = { name: component, instance };
  if (!reads || reads.length === 0) {
    const res = await api.DELETE("/components/{name}/instances/{instance}", { params: { path } });
    if (res.error) throw res.error;
    return;
  }
  const results = await Promise.all(
    reads.map((r) => api.DELETE("/components/{name}/instances/{instance}", { params: { path, query: { endpoint: r.endpoint, poll: r.poll } } })),
  );
  const failed = results.filter((r) => r.error);
  if (failed.length === results.length) throw failed[0].error;
  const other = failed.find((r) => (r.error as { status?: number } | undefined)?.status !== 404);
  if (other) throw other.error;
}

// expiryWords is a table's expiry as a reader says it: "7 days", "1 day",
// "36 hours", "90 minutes". Whole days when it is whole days, else whole
// hours, else minutes.
export function expiryWords(seconds: number): string {
  const unit = (n: number, word: string) => `${n} ${word}${n === 1 ? "" : "s"}`;
  if (seconds >= 86400 && seconds % 86400 === 0) return unit(seconds / 86400, "day");
  if (seconds >= 3600 && seconds % 3600 === 0) return unit(seconds / 3600, "hour");
  return unit(Math.max(1, Math.round(seconds / 60)), "minute");
}

// whenWords is an instant on the row: its time of day when it is today, else
// its day and time, so "since 14:02" reads short and an older one says the day.
export function whenWords(iso: string, now: number): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toDateString() === new Date(now).toDateString() ? fmtClock(iso) : fmtTime(iso);
}

// missingWords is a missing row's sentence (the architect's ruling of
// 2026-11-30 on #2910): "Missing since 14:02. Leaves the list Dec 6, 02:01
// PM unless it returns." The table's footer says its expiry, so the row does
// not. Empty for a live row.
export function missingWords(i: Pick<ComponentInstance, "presence" | "missing_since" | "ends_at">, now: number): string {
  if (i.presence !== "missing") return "";
  const since = i.missing_since ? `Missing since ${whenWords(i.missing_since, now)}.` : "Missing.";
  return i.ends_at ? `${since} Leaves the list ${fmtTime(i.ends_at)} unless it returns.` : since;
}

// instanceValueText is how an instance's value reads in its row: a metric's
// number through the shared formatter (a ratio as a percent), a property's
// text as it is.
export function instanceValueText(value: unknown, unit?: string): string {
  if (value === null || value === undefined) return "";
  return typeof value === "number" ? formatValue(value, unit).text : typeof value === "string" ? value : JSON.stringify(value);
}

// staleTables are a key's tables whose reads are failing: their rows are as
// the last complete read left them, none made missing by the failure.
export function staleTables(k: Pick<ComponentKeyInstances, "tables">) {
  return (k.tables ?? []).filter((t) => !!t.stale_since);
}

// tableKeys are the keys a component's page lists by a table's instances: those
// read from a table or declared with static instances (the architect's
// ruling of 2026-11-29 on #2889). A probe key's per-endpoint instances are
// spread by endpoint from the metrics read (#1020), whatever this read lists.
export function tableKeys(keys: ComponentKeyInstances[] | undefined): ComponentKeyInstances[] {
  return (keys ?? []).filter((k) => k.table || k.static);
}

// instanceTableKeys is every key the component's page lists by a table's
// instances, so its facts and its charts do not show the key a second time.
export function instanceTableKeys(keys: ComponentKeyInstances[] | undefined): Set<string> {
  return new Set(tableKeys(keys).map((k) => k.key));
}

export type SeriesPoint = { ts: string; value: unknown; instance?: string; provenance?: string };
export type SparkLine = { samples: ChartSample[]; carriedIn?: number };

// sparkLines splits one key's samples by instance into each row's sparkline.
// A metric's values are its numbers. A property's are its states drawn as
// steps on the levels its values take, in order (off below on, false below
// true, a number at its own height), so a state that flips reads as a step;
// and a property row with no change in the window carries its current value
// across it (a property is stored when it changes, so no change is a held
// value, not a gap). Each instance's current value joins the levels, so the
// held rows sit at their state's height.
export function sparkLines(points: SeriesPoint[], lane: "metric" | "property", instances: { instance: string; value: unknown }[] | null = []): Map<string, SparkLine> {
  const rows = instances ?? [];
  // The observed series alone: a command's intended row is no reading.
  const seen = points.filter((p) => (p.provenance ?? "observed") === "observed");
  const level = levelsOf([...seen.map((p) => p.value), ...rows.map((i) => i.value)], lane);
  const out = new Map<string, SparkLine>();
  for (const p of seen) {
    const v = level(p.value);
    if (v === undefined) continue;
    const key = p.instance ?? "";
    const line = out.get(key) ?? { samples: [] };
    line.samples.push({ ts: p.ts, value: v });
    out.set(key, line);
  }
  if (lane === "property") {
    for (const i of rows) {
      if (out.has(i.instance)) continue;
      const v = level(i.value);
      if (v !== undefined) out.set(i.instance, { samples: [], carriedIn: v });
    }
  }
  return out;
}

// levelsOf is sparkLines' value-to-height map: a number is itself; any other
// value takes its rank among the distinct values seen (numbers when every one
// is one, else text order), so on/off and true/false are two steps.
export function levelsOf(values: unknown[], lane: "metric" | "property"): (v: unknown) => number | undefined {
  if (lane === "metric") return (v) => (typeof v === "number" && Number.isFinite(v) ? v : undefined);
  const texts = [...new Set(values.filter((v) => v !== null && v !== undefined).map((v) => (typeof v === "string" ? v : JSON.stringify(v))))];
  const numeric = texts.length > 0 && texts.every((t) => t.trim() !== "" && Number.isFinite(Number(t)));
  if (numeric) return (v) => (v === null || v === undefined ? undefined : Number(typeof v === "string" ? v : JSON.stringify(v)));
  const rank = new Map(texts.sort().map((t, i) => [t, i]));
  return (v) => (v === null || v === undefined ? undefined : rank.get(typeof v === "string" ? v : JSON.stringify(v)));
}

// sparkLimit is the row cap a key's sparkline read asks for: the series read
// caps every instance together (newest kept), so a table of many rows asks for
// enough to cover each across the window, up to the read's own maximum.
export function sparkLimit(rows: number, lane: "metric" | "property"): number {
  const perRow = lane === "metric" ? 130 : 50;
  return Math.min(2000, Math.max(500, rows * perRow));
}

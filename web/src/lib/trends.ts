// The Telemetry list's trends (#3094, the #3061 design), pure: what each
// row's Trend cell draws over the page's range, and what the shared cursor
// reads at an instant. The tab owns the reads; this shapes them.
//
//   a metric               its bucketed series (a sparkline)
//   a property             its stretches of one value (a state strip)
//   a metric key with      the envelope: the lowest, median and highest
//   instances              instance at each bucket
//   a property key with    the share over time: how many instances held each
//   instances              value at each moment
import type { ChartBucket } from "./chart";
import { fmtClock } from "./format";
import type { ValueSpan } from "./timeline_lanes";
import { formatValue, valueWords } from "./value_format";

export type TrendWindow = { from: number; to: number; stepMs: number };

const ms = (iso: string) => Date.parse(iso);

// atWords is the cursor's instant as the readouts and the header say it.
export const atWords = (t: number) => fmtClock(new Date(t).toISOString(), { seconds: true });

// metricAt is one series' value at an instant: the average of the bucket the
// instant falls in (the range's very end reads the last bucket, which ends
// there), nothing where that bucket is empty or past the series.
export function metricAt(buckets: readonly ChartBucket[], t: number, stepMs: number): number | undefined {
  let hit: ChartBucket | undefined;
  for (const b of buckets) {
    const s = ms(b.ts);
    if ((t >= s && t < s + stepMs) || (t === s + stepMs && !hit)) hit = b;
    if (t >= s && t < s + stepMs) break;
  }
  return hit && hit.count > 0 && hit.avg !== null ? hit.avg : undefined;
}

export type EnvelopePoint = { t: number; min: number; med: number; max: number; n: number };

const median = (sorted: readonly number[]) => {
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
};

// envelope is a metric key across its instances: at each bucket of the
// shared grid, the lowest, median and highest of the instances that
// reported, drawn at the bucket's middle. A bucket no instance reported is
// left out (no data is never drawn as a value).
export function envelope(series: readonly (readonly ChartBucket[])[], stepMs: number): EnvelopePoint[] {
  const at = new Map<number, number[]>();
  for (const s of series) {
    for (const b of s) {
      if (b.count === 0 || b.avg === null) continue;
      const t = ms(b.ts);
      at.set(t, [...(at.get(t) ?? []), b.avg]);
    }
  }
  return [...at.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([t, vs]) => {
      const sorted = [...vs].sort((a, b) => a - b);
      return { t: t + stepMs / 2, min: sorted[0], med: median(sorted), max: sorted[sorted.length - 1], n: sorted.length };
    });
}

// envelopeAt is the envelope's point in force at an instant.
export function envelopeAt(points: readonly EnvelopePoint[], t: number, stepMs: number): EnvelopePoint | undefined {
  return points.find((p) => t >= p.t - stepMs / 2 && t < p.t + stepMs / 2);
}

// trendBuckets is how finely a drawn trend divides its width: about one
// bucket every three pixels, never fewer than twelve.
export function trendBuckets(width: number): number {
  return Math.max(12, Math.floor(width / 3));
}

// busyLimit is the most changes a strip draws as segments at a width: past
// it, the stretches are thinner than a reader can tell apart.
export function busyLimit(width: number): number {
  return Math.max(12, Math.floor(width / 8));
}

// A strip segment: a value (null before the first observation and for the
// folded busy band), its share of the range, and its tip.
export type StripPiece = { value: string | null; weight: number; busy?: true; tip?: string };
export type StripModel = { segments: StripPiece[]; changes: number; steady: boolean; busy: boolean };

// stripModel is a property's state strip: nothing before its first
// observation, then a segment per stretch of one value. A value held the
// whole range is steady (it draws quiet grey); more changes than the width
// can show fold into one busy band that says how many.
export function stripModel(spans: readonly ValueSpan[], w: Pick<TrendWindow, "from" | "to">, width: number): StripModel {
  const span = Math.max(w.to - w.from, 1);
  const changes = Math.max(spans.length - 1, 0);
  const busy = changes > busyLimit(width);
  const out: StripPiece[] = [];
  const first = spans[0]?.from ?? w.to;
  if (first > w.from) out.push({ value: null, weight: (first - w.from) / span });
  if (busy) {
    out.push({ value: null, busy: true, weight: (spans[spans.length - 1].to - first) / span, tip: `${changes} changes in range` });
  } else {
    for (const s of spans) out.push({ value: s.value, weight: (s.to - s.from) / span, tip: `${s.value}, ${atWords(s.from)} to ${atWords(s.to)}` });
  }
  return { segments: out, changes, steady: spans.length === 1, busy };
}

export type ShareBucket = { t0: number; t1: number; counts: [string, number][]; total: number };

// shareOverTime is a property key across its instances: at each of n
// moments, how many instances held each value, a bucket's values in palette
// order (first seen without one), so a value stacks in one place. Uniform:
// every instance held one value, the same one, all the range.
export function shareOverTime(histories: readonly (readonly ValueSpan[])[], w: Pick<TrendWindow, "from" | "to">, n: number, order?: (v: string) => number): { buckets: ShareBucket[]; uniform: boolean } {
  const seen = new Map<string, number>();
  for (const h of histories) for (const s of h) if (!seen.has(s.value)) seen.set(s.value, seen.size);
  const rank = order ?? ((v: string) => seen.get(v) ?? 0);
  const step = (w.to - w.from) / Math.max(n, 1);
  const buckets: ShareBucket[] = [];
  for (let i = 0; i < n; i++) {
    const t0 = w.from + i * step;
    const mid = t0 + step / 2;
    const c = new Map<string, number>();
    for (const h of histories) {
      const s = h.find((x) => mid >= x.from && mid < x.to);
      if (s) c.set(s.value, (c.get(s.value) ?? 0) + 1);
    }
    const counts = [...c.entries()].sort((a, b) => rank(a[0]) - rank(b[0]));
    buckets.push({ t0, t1: t0 + step, counts, total: counts.reduce((a, [, k]) => a + k, 0) });
  }
  const uniform = seen.size <= 1 && histories.every((h) => h.length <= 1);
  return { buckets, uniform };
}

// readoutOne is a row's readout at the cursor: its value then, or none.
export function readoutOne(value: unknown, unit: string | undefined, t: number): string {
  return value === undefined ? `no data at ${atWords(t)}` : `${valueWords(value, unit)} at ${atWords(t)}`;
}

const bare = (v: number, unit?: string) => {
  const f = formatValue(v, unit);
  return f.unit === "%" ? `${f.text}%` : f.text;
};

// readoutMany is a key's readout across its instances: a metric's median and
// range, a property's count per value, of every instance it has.
export function readoutMany(
  x: { lane: "metric" | "property"; values: readonly unknown[]; unit?: string; total: number; noun: string; order?: (v: string) => number },
  t: number,
): string {
  const when = atWords(t);
  if (x.lane === "metric") {
    const n = x.values.filter((v): v is number => typeof v === "number" && Number.isFinite(v)).sort((a, b) => a - b);
    if (!n.length) return `no data at ${when}`;
    return `median ${bare(median(n), x.unit)}, min ${bare(n[0], x.unit)}, max ${valueWords(n[n.length - 1], x.unit)} across ${x.total} ${x.noun} at ${when}`;
  }
  const vals = x.values.filter((v) => v !== undefined && v !== null).map(String);
  if (!vals.length) return `no data at ${when}`;
  const c = new Map<string, number>();
  for (const v of vals) c.set(v, (c.get(v) ?? 0) + 1);
  const rank = x.order ?? (() => 0);
  return `${[...c.entries()].sort((a, b) => rank(a[0]) - rank(b[0])).map(([v, k]) => `${v} ${k}`).join(", ")} of ${x.total} ${x.noun} at ${when}`;
}

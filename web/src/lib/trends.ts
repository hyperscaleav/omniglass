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

type Sample = { t: number; v: number };

// samplesOf is a series' measured buckets, oldest first.
function samplesOf(buckets: readonly ChartBucket[]): Sample[] {
  return buckets.filter((b) => b.count > 0 && b.avg !== null).map((b) => ({ t: ms(b.ts), v: b.avg as number })).sort((a, b) => a.t - b.t);
}

// reachOf is how long a sample stands for its series: half again the
// series' own cadence (the median gap between its measured buckets), never
// less than one bucket. A 30 s poll read at a 5 s step leaves five empty
// buckets between samples; that is its cadence, not a gap in the data.
export function reachOf(samples: readonly { t: number }[], stepMs: number): number {
  const gaps = samples.slice(1).map((s, i) => s.t - samples[i].t).sort((a, b) => a - b);
  return Math.max(stepMs, gaps.length ? 1.5 * median(gaps) : stepMs);
}

// latestAt is the latest sample at or before t, while it still stands.
function latestAt(samples: readonly Sample[], t: number, reach: number): number | undefined {
  let hit: Sample | undefined;
  for (const s of samples) {
    if (s.t > t) break;
    hit = s;
  }
  return hit && t - hit.t < reach ? hit.v : undefined;
}

// seriesReach is reachOf for a bucketed series.
export function seriesReach(buckets: readonly ChartBucket[], stepMs: number): number {
  return reachOf(samplesOf(buckets), stepMs);
}

// metricAt is one series' value at an instant: its latest measured bucket
// at or before it, within the series' own cadence (reachOf), nothing past
// that or before its first sample. Never an interpolation.
export function metricAt(buckets: readonly ChartBucket[], t: number, stepMs: number): number | undefined {
  const samples = samplesOf(buckets);
  return latestAt(samples, t, reachOf(samples, stepMs));
}

export type EnvelopePoint = { t: number; min: number; med: number; max: number; n: number };

const median = (sorted: readonly number[]) => {
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
};

// envelope is a metric key across its instances: at each bucket any instance
// reported in, the lowest, median and highest of every instance's latest
// sample still standing (metricAt's rule, so instances polled out of step
// are all counted), drawn at the bucket's middle. A moment no instance
// stands at is left out (no data is never drawn as a value).
export function envelope(series: readonly (readonly ChartBucket[])[], stepMs: number): EnvelopePoint[] {
  const lines = series.map(samplesOf).map((s) => ({ s, reach: reachOf(s, stepMs) }));
  const times = [...new Set(lines.flatMap((l) => l.s.map((x) => x.t)))].sort((a, b) => a - b);
  const idx = lines.map(() => -1);
  const out: EnvelopePoint[] = [];
  for (const t of times) {
    const vals: number[] = [];
    lines.forEach((l, j) => {
      while (idx[j] + 1 < l.s.length && l.s[idx[j] + 1].t <= t) idx[j]++;
      const hit = idx[j] >= 0 ? l.s[idx[j]] : undefined;
      if (hit && t - hit.t < l.reach) vals.push(hit.v);
    });
    if (!vals.length) continue;
    const sorted = vals.sort((a, b) => a - b);
    out.push({ t: t + stepMs / 2, min: sorted[0], med: median(sorted), max: sorted[sorted.length - 1], n: sorted.length });
  }
  return out;
}

// envelopeAt is the envelope's point in force at an instant: its latest at
// or before it, within the envelope's own cadence.
export function envelopeAt(points: readonly EnvelopePoint[], t: number, stepMs: number): EnvelopePoint | undefined {
  const starts = points.map((p) => ({ t: p.t - stepMs / 2, p }));
  const reach = reachOf(starts, stepMs);
  let hit: (typeof starts)[number] | undefined;
  for (const s of starts) {
    if (s.t > t) break;
    hit = s;
  }
  return hit && t - hit.t < reach ? hit.p : undefined;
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

// The bands of a stacked share `height` tall, first at the top. A small share is
// raised to one unit so it is seen (less with more values than units), taken
// from the others, and the taller of two neighbours gives up one unit between
// them, so a band never leaves the bar.
export function stackBands(counts: readonly number[], total: number, height: number): { y: number; h: number }[] {
  const least = Math.min(1, height / (2 * Math.max(counts.length, 1)));
  const raised = counts.map((k) => Math.max((k / total) * height, least));
  const over = Math.max(raised.reduce((a, b) => a + b, 0) - height, 0);
  const spare = raised.reduce((a, b) => a + b - least, 0);
  const sizes = raised.map((h) => (over && spare ? h - ((h - least) * over) / spare : h));
  let y = 0;
  const bands = sizes.map((h) => ({ y: (y += h) - h, h }));
  for (let i = 1; i < bands.length; i++) {
    if (sizes[i] >= sizes[i - 1] && bands[i].h >= 2) {
      bands[i].y += 1;
      bands[i].h -= 1;
    } else if (bands[i - 1].h >= 2) bands[i - 1].h -= 1;
  }
  const round = (n: number) => Math.round(n * 1000) / 1000;
  return bands.map((b) => ({ y: round(b.y), h: round(b.h) }));
}

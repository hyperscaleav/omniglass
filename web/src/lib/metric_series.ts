// The pure core of the metric widgets (#1831): a metric binding's history and
// live rows, shaped into one series per entity, key and instance. No clock of
// its own: a caller says what time it is.
import { foldMetricBuckets, type ViewBinding, type ViewResult, type ViewTail } from "./binding";
import type { ChartBucket, ChartSample } from "./chart";
import { entityNames, newestAfter, viewClock, windowAt, type ViewClock } from "./view_window";

type Held = { entity: string; key: string; instance: string; samples?: ChartSample[]; buckets?: ChartBucket[] };

export type MetricState = ViewClock & {
  entities: NonNullable<ViewResult["entities"]>;
  series: ReadonlyMap<string, Held>;
};

export type MetricSeries = Held & {
  id: string;
  // The entity's name, and its instance when it has one.
  label: string;
  // The series' place among all of them, so it keeps one look on every plot.
  slot: number;
  // The newest value in the window; unset when it holds none, never 0.
  last?: number;
};

export type MetricViewModel = { now: number; windowMs: number; stepMs?: number; series: MetricSeries[] };

const seriesId = (entity: string, key: string, instance: string) => `${entity}\u0000${key}\u0000${instance}`;

export function initMetricState(r: ViewResult, receivedAt: number): MetricState {
  return {
    ...viewClock(r, receivedAt),
    entities: r.entities ?? [],
    series: new Map(
      (r.metric ?? []).map((m) => [
        seriesId(m.entity, m.key, m.instance),
        { entity: m.entity, key: m.key, instance: m.instance, samples: m.points ?? undefined, buckets: m.buckets ?? undefined },
      ]),
    ),
  };
}

export function foldMetricState(b: ViewBinding, s: MetricState, t: ViewTail, clock: number): MetricState {
  const landed = new Map<string, NonNullable<ViewTail["metric"]>>();
  for (const m of t.metric ?? []) {
    const id = seriesId(m.entity, m.key, m.instance);
    landed.set(id, [...(landed.get(id) ?? []), m]);
  }
  if (landed.size === 0) return s;
  const newest = newestAfter(s, (t.metric ?? []).map((m) => m.ts), clock);
  const { now, windowMs } = windowAt(b, { ...s, newest }, clock);
  const series = new Map(s.series);
  for (const [id, rows] of landed) {
    const held = s.series.get(id) ?? { entity: rows[0].entity, key: rows[0].key, instance: rows[0].instance };
    series.set(
      id,
      b.step_seconds
        ? { ...held, buckets: foldMetricBuckets(held.buckets ?? [], rows, b.step_seconds * 1000, windowMs, now) }
        : { ...held, samples: [...(held.samples ?? []), ...rows.map((r) => ({ ts: r.ts, value: r.value }))].filter((p) => Date.parse(p.ts) >= now - windowMs) },
    );
  }
  return { ...s, newest, series };
}

// metricView is the state as drawn at clock: a series for every entity and key
// of the binding (one with nothing in the window included), in the order the
// server answered the entities and the binding named its keys.
export function metricView(b: ViewBinding, s: MetricState, clock: number): MetricViewModel {
  const { now, windowMs } = windowAt(b, s, clock);
  const stepMs = b.step_seconds ? b.step_seconds * 1000 : undefined;
  const from = now - windowMs;
  const names = entityNames(s.entities);
  const slots = new Map<string, number>();
  const held = [...s.series.values()];
  const series: MetricSeries[] = [];
  for (const e of s.entities) {
    const name = names.get(e.id)!;
    for (const key of b.keys ?? []) {
      const own = held.filter((h) => h.entity === e.id && h.key === key).sort((x, y) => x.instance.localeCompare(y.instance));
      for (const h of own.length ? own : [{ entity: e.id, key, instance: "" } as Held]) {
        const line = `${e.id}\u0000${h.instance}`;
        if (!slots.has(line)) slots.set(line, slots.size);
        const samples = h.samples?.filter((p) => Date.parse(p.ts) >= from);
        const buckets = h.buckets?.filter((p) => Date.parse(p.ts) + (stepMs ?? 0) > from);
        series.push({
          ...h,
          samples,
          buckets,
          id: seriesId(e.id, key, h.instance),
          label: h.instance ? `${name} · ${h.instance}` : name,
          slot: slots.get(line)!,
          last: lastValue(samples, buckets),
        });
      }
    }
  }
  return { now, windowMs, stepMs, series };
}

function lastValue(samples?: ChartSample[], buckets?: ChartBucket[]): number | undefined {
  if (buckets) {
    const full = buckets.filter((p) => p.count > 0);
    const newest = full.sort((a, z) => Date.parse(a.ts) - Date.parse(z.ts)).at(-1);
    return newest ? (newest.last ?? newest.avg ?? undefined) : undefined;
  }
  let best: ChartSample | undefined;
  for (const p of samples ?? []) if (!best || Date.parse(p.ts) >= Date.parse(best.ts)) best = p;
  return best?.value;
}

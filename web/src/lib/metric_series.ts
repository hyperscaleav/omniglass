// The pure core of the metric widgets (#1831): a metric binding's history and
// live rows, shaped into one series per entity, key and instance. No clock of
// its own: a caller says what time it is.
import { foldMetricBuckets, type ViewBinding, type ViewResult, type ViewTail } from "./binding";
import type { ChartBucket, ChartSample } from "./chart";

type Held = { entity: string; key: string; instance: string; samples?: ChartSample[]; buckets?: ChartBucket[] };

export type MetricState = {
  entities: NonNullable<ViewResult["entities"]>;
  // The range the history answered, and when this tab got it.
  from: number;
  to: number;
  receivedAt: number;
  // The newest live row's time, rows stamped far ahead left out.
  newest: number;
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
    entities: r.entities ?? [],
    from: Date.parse(r.from),
    to: Date.parse(r.to),
    receivedAt,
    newest: 0,
    series: new Map(
      (r.metric ?? []).map((m) => [
        seriesId(m.entity, m.key, m.instance),
        { entity: m.entity, key: m.key, instance: m.instance, samples: m.points ?? undefined, buckets: m.buckets ?? undefined },
      ]),
    ),
  };
}

// How far a live row may end the window past the server's clock: enough for a
// row that lands between two clock ticks. A fast device clock stamps further,
// and must not push every other series out of the window.
const AHEAD_MS = 30_000;

// serverNow is the server's clock at this tab's clock: the history's end plus
// the time since it arrived.
const serverNow = (s: MetricState, clock: number) => s.to + Math.max(clock - s.receivedAt, 0);

// windowAt is the range on screen at clock. A range with an end holds still.
// Any other ends now, as the server's clock had it, so a browser set wrong
// does not move the window.
function windowAt(b: ViewBinding, s: MetricState, clock: number): { now: number; windowMs: number } {
  const now = b.to ? s.to : Math.max(serverNow(s, clock), s.newest);
  return { now, windowMs: b.window_seconds ? b.window_seconds * 1000 : Math.max(now - s.from, 1) };
}

export function foldMetricState(b: ViewBinding, s: MetricState, t: ViewTail, clock: number): MetricState {
  const landed = new Map<string, NonNullable<ViewTail["metric"]>>();
  for (const m of t.metric ?? []) {
    const id = seriesId(m.entity, m.key, m.instance);
    landed.set(id, [...(landed.get(id) ?? []), m]);
  }
  if (landed.size === 0) return s;
  const limit = serverNow(s, clock) + AHEAD_MS;
  const newest = Math.max(s.newest, ...(t.metric ?? []).map((m) => Date.parse(m.ts)).filter((ts) => ts <= limit));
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
  const names = new Map<string, number>();
  for (const e of s.entities) names.set(e.name, (names.get(e.name) ?? 0) + 1);
  const slots = new Map<string, number>();
  const held = [...s.series.values()];
  const series: MetricSeries[] = [];
  for (const e of s.entities) {
    // Two entities may share a name: the end of the id tells them apart.
    const name = names.get(e.name)! > 1 ? `${e.name} (${e.id.slice(-4)})` : e.name;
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

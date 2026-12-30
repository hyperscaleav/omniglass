// The pure core of the property widgets (#1832): a property binding's history
// and live changes, shaped into one row of value stretches per entity, key and
// instance. No clock of its own: a caller says what time it is.
import type { ViewBinding, ViewResult, ViewTail } from "./binding";
import { propertyBands, type ValueSpan } from "./timeline_lanes";
import { entityNames, newestAfter, serverNow, viewClock, windowAt, type ViewClock } from "./view_window";

type Point = { ts: string; value: string };
type Held = { entity: string; key: string; instance: string; carried?: string; points: Point[] };

export type PropertyState = ViewClock & {
  entities: NonNullable<ViewResult["entities"]>;
  series: ReadonlyMap<string, Held>;
};

export type PropertyRow = {
  id: string;
  entity: string;
  key: string;
  // The entity's name, and its instance when it has one.
  label: string;
  name: string;
  instance: string;
  // Oldest first, clipped to the window.
  spans: ValueSpan[];
  // The value in force at the window's end; unset when none is known.
  last?: string;
};

// now ends the axis; until is the time that has happened, short of now only in
// a range that ends later.
export type PropertyViewModel = { now: number; until: number; windowMs: number; rows: PropertyRow[] };

const seriesId = (entity: string, key: string, instance: string) => `${entity}\u0000${key}\u0000${instance}`;

export function initPropertyState(r: ViewResult, receivedAt: number): PropertyState {
  return {
    ...viewClock(r, receivedAt),
    entities: r.entities ?? [],
    series: new Map(
      (r.property ?? []).map((p) => [
        seriesId(p.entity, p.key, p.instance),
        { entity: p.entity, key: p.key, instance: p.instance, carried: p.carried_in ?? undefined, points: p.points ?? [] },
      ]),
    ),
  };
}

// trim moves every change at or before from into the carried-in value, so a
// series holds no more than the window draws.
function trim(h: Held, from: number): Held {
  const points = [...h.points].sort((a, b) => Date.parse(a.ts) - Date.parse(b.ts));
  let cut = 0;
  while (cut < points.length && Date.parse(points[cut].ts) <= from) cut++;
  return cut === 0 ? { ...h, points } : { ...h, carried: points[cut - 1].value, points: points.slice(cut) };
}

export function foldPropertyState(b: ViewBinding, s: PropertyState, t: ViewTail, clock: number): PropertyState {
  if (!t.property?.length) return s;
  const newest = newestAfter(s, t.property.map((p) => p.ts), clock);
  const { now, windowMs } = windowAt(b, { ...s, newest }, clock);
  const series = new Map(s.series);
  for (const p of t.property) {
    const id = seriesId(p.entity, p.key, p.instance);
    const held = series.get(id) ?? { entity: p.entity, key: p.key, instance: p.instance, points: [] };
    series.set(id, { ...held, points: [...held.points, { ts: p.ts, value: p.value }] });
  }
  for (const p of t.property) {
    const id = seriesId(p.entity, p.key, p.instance);
    series.set(id, trim(series.get(id)!, now - windowMs));
  }
  return { ...s, newest, series };
}

// propertyView is the state as drawn at clock: a row for every entity and key
// of the binding (one that never reported included), in the order the server
// answered the entities and the binding named its keys.
export function propertyView(b: ViewBinding, s: PropertyState, clock: number): PropertyViewModel {
  const { now, windowMs } = windowAt(b, s, clock);
  const names = entityNames(s.entities);
  const until = b.to ? Math.max(serverNow(s, clock), s.newest) : now;
  // A millisecond past the end: a change stamped now is the value now.
  const range = { from: now - windowMs, to: Math.min(now, until) + 1 };
  const held = [...s.series.values()];
  const rows: PropertyRow[] = [];
  for (const e of s.entities) {
    for (const key of b.keys ?? []) {
      const own = held.filter((h) => h.entity === e.id && h.key === key).sort((x, y) => x.instance.localeCompare(y.instance));
      for (const h of own.length ? own : [{ entity: e.id, key, instance: "", points: [] } as Held]) {
        const spans = propertyBands(h.points, h.carried, range, range.to);
        const name = names.get(e.id)!;
        rows.push({ id: seriesId(e.id, key, h.instance), entity: e.id, key, label: h.instance ? `${name} · ${h.instance}` : name, name, instance: h.instance, spans, last: spans.at(-1)?.value });
      }
    }
  }
  return { now, until, windowMs, rows };
}

export type Share = { value: string; ms: number; share: number; times: number; last: number };

// distribution is each value's share of the time a value was known, and how
// many stretches it held, largest first.
export function distribution(spans: readonly ValueSpan[]): Share[] {
  const by = new Map<string, Share>();
  let total = 0;
  for (const s of spans) {
    const e = by.get(s.value) ?? { value: s.value, ms: 0, share: 0, times: 0, last: 0 };
    e.last = Math.max(e.last, s.to);
    e.ms += s.to - s.from;
    e.times += 1;
    total += s.to - s.from;
    by.set(s.value, e);
  }
  return [...by.values()].map((e) => ({ ...e, share: total ? e.ms / total : 0 })).sort((a, b) => b.ms - a.ms || a.value.localeCompare(b.value));
}

// The pure core of the event and log list widgets (#1832): a binding's page
// and its live rows, held newest first and capped, as the occurrence rows the
// console draws everywhere. No clock of its own: a caller says what time it is.
import type { ViewBinding, ViewResult, ViewTail } from "./binding";
import type { ViewEventBody, ViewLogBody } from "../api/api.gen";
import { fromLog, type Occurrence } from "./occurrence";
import { entityNames, newestAfter, viewClock, windowAt, type ViewClock } from "./view_window";

// The rows held when the binding names no page size: the read's own default.
export const FEED_DEFAULT = 100;

// at and seq are the order the read pages in: an event by its time, a line by
// when it arrived, the row's id breaking a tie.
type Held = { at: number; seq: number; row: Occurrence };

export type FeedState = ViewClock & {
  entities: NonNullable<ViewResult["entities"]>;
  rows: Held[];
  // The read or the cap left older rows out.
  more: boolean;
};

export type FeedViewModel = { rows: Occurrence[]; more: boolean; sources: string[]; now: number; windowMs: number };

// A row names its owner only where the binding spans several.
function owner(entities: FeedState["entities"]): (id: string) => string | undefined {
  const names = entityNames(entities);
  return (id) => (entities.length > 1 ? names.get(id) : undefined);
}

function fromEventRow(b: ViewBinding, e: ViewEventBody, name: string | undefined): Held {
  return {
    at: Date.parse(e.ts),
    seq: e.id,
    row: {
      kind: "event",
      id: `e:${e.id}`,
      ts: e.ts,
      badge: e.key,
      badgeClass: "badge-ghost",
      owner: name,
      message: e.message,
      source: e.source,
      instance: e.instance,
      provenance: e.provenance,
      origin: e.origin,
      attributes: e.attributes,
      // A system rule's event never carries the rule's id, so a missing one
      // does not say the rule is gone.
      rule: e.derived_by_rule ? { name: e.derived_by_rule, id: e.derived_by_rule_id, noId: b.kind === "system" } : undefined,
      upstream: { managed_by: e.managed_by, scheduled_by: e.scheduled_by },
      // An alarm's timeline is read off its component.
      alarm: e.alarm_id && b.kind === "component" ? { id: e.alarm_id, component: e.entity } : undefined,
    },
  };
}

function fromLogRow(l: ViewLogBody, name: string | undefined): Held {
  return {
    at: Date.parse(l.received_at ?? l.ts),
    seq: l.id,
    row: { ...fromLog({ ...l, component: l.entity }), id: `l:${l.id}`, owner: name },
  };
}

function shape(b: ViewBinding, entities: FeedState["entities"], events: ViewEventBody[] | null | undefined, logs: ViewLogBody[] | null | undefined): Held[] {
  const name = owner(entities);
  return b.primitive === "event" ? (events ?? []).map((e) => fromEventRow(b, e, name(e.entity))) : (logs ?? []).map((l) => fromLogRow(l, name(l.entity)));
}

function newestFirst(b: ViewBinding, rows: Held[]): { rows: Held[]; cut: boolean } {
  const cap = b.limit ?? FEED_DEFAULT;
  const sorted = rows.sort((x, y) => y.at - x.at || y.seq - x.seq);
  return { rows: sorted.slice(0, cap), cut: sorted.length > cap };
}

export function initFeed(b: ViewBinding, r: ViewResult, receivedAt: number = Date.parse(r.to)): FeedState {
  const entities = r.entities ?? [];
  const { rows, cut } = newestFirst(b, shape(b, entities, r.events, r.logs));
  return { ...viewClock(r, receivedAt), entities, rows, more: cut || Boolean(r.next_page) };
}

export function foldFeed(b: ViewBinding, s: FeedState, t: ViewTail, clock: number = s.receivedAt): FeedState {
  const landed = shape(b, s.entities, t.events, t.logs);
  if (landed.length === 0) return s;
  const { rows, cut } = newestFirst(b, [...landed, ...s.rows]);
  return { ...s, newest: newestAfter(s, landed.map((h) => new Date(h.at).toISOString()), clock), rows, more: s.more || cut };
}

// feedView is the rows still inside the window at clock.
export function feedView(b: ViewBinding, s: FeedState, clock: number): FeedViewModel {
  const { now, windowMs } = windowAt(b, s, clock);
  const rows = s.rows.filter((h) => h.at >= now - windowMs).map((h) => h.row);
  return { now, windowMs, rows, more: s.more, sources: [...new Set(rows.map((r) => r.source).filter((x): x is string => Boolean(x)))].sort() };
}

import { api } from "../api/client";
import type { EventBody } from "../api/api.gen";
import { rangeQuery, type TimeRange } from "./time_range";
import { query } from "@solidjs/router";

// The events data layer: a thin typed wrapper over the generated client for a
// component's recent events. Where reachability samples a value on a cadence (a
// metric or a state), the event sink collects discrete occurrences a component
// published natively or a rule derived, each a message stamped when it happened. The
// API returns them newest first (last 24 hours, capped), so this layer is pure I/O
// over the generated client and unit-testable against a mocked fetch. Shapes follow
// the OpenAPI (see api/events.go); the row type is the generated EventBody, never
// hand-typed.

export type ComponentEvent = EventBody;
export type ComponentEvents = { component: string; events: ComponentEvent[] };

// EventFilter is the read's narrowing (#2437): the event type's name, the
// transport, and a substring of the message, each empty for all, and the page's time
// range (#2750), the last 24 hours when absent.
export type EventFilter = { key?: string; source?: string; q?: string; range?: TimeRange };

// eventQuery renders a filter as the read's query parameters, leaving out what is empty.
export function eventQuery(f: EventFilter = {}, now: number = Date.now()): { key?: string; source?: string; q?: string; since?: string; until?: string } {
  const q: { key?: string; source?: string; q?: string; since?: string; until?: string } = {};
  if (f.range) Object.assign(q, rangeQuery(f.range, now));
  if (f.key) q.key = f.key;
  if (f.source) q.source = f.source;
  if (f.q) q.q = f.q;
  return q;
}

export async function getEvents(name: string, f: EventFilter = {}): Promise<ComponentEvents> {
  const { data, error } = await api.GET("/components/{name}/events", { params: { path: { name }, query: eventQuery(f) } });
  if (error) throw error;
  return { component: data?.component ?? name, events: (data?.events ?? []) as ComponentEvent[] };
}

// The filter rides as its four fields and the range, so the key names the read.
export const eventsQuery = query((name: string, key: string, source: string, q: string, range?: TimeRange) => getEvents(name, { key, source, q, range }), "events");

// formatAttributes renders an event's structured payload as a compact JSON snippet
// for the row's disclosure. Returns null when the occurrence carried no payload (so
// the panel omits the disclosure entirely) or when the value cannot be stringified.
export function formatAttributes(attributes: unknown): string | null {
  if (attributes === undefined || attributes === null) return null;
  try {
    return JSON.stringify(attributes, null, 2);
  } catch {
    return null;
  }
}

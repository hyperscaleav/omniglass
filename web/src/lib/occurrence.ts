import type { ComponentEvent } from "./events";
import type { RelatedBody, ValueOriginBody } from "../api/api.gen";
import type { UpstreamRefs } from "./relationships";
import type { ComponentLog, LogSeverity } from "./logs";
import { severityVariant } from "./logs";
import type { SystemEvent } from "./system_activity";
import type { SystemLog } from "./system_activity";

// The occurrence: one event or one log line as a list row sees it (#2437). The
// two lanes keep their own wire shapes, but a row reads, filters and opens the
// same way wherever it is listed, so each is normalized here once and
// OccurrenceRow draws only this.

export type OccurrenceKind = "event" | "log";

export type Occurrence = {
  kind: OccurrenceKind;
  // A key the list can hold an open row by; ts and the message are not unique.
  id: string;
  ts: string;
  // The kind badge: an event's key, or a log's severity colored by level.
  badge: string;
  badgeClass: string;
  // The owning entity when the list spans several (a system's members).
  owner?: string;
  message: string;
  source?: string;
  instance?: string;
  provenance?: string;
  origin?: string;
  facility?: string;
  correlationId?: string;
  receivedAt?: string;
  attributes?: unknown;
  labels?: unknown;
  // noId: the read that made this row never carries a rule id, so a missing one
  // does not mean the rule is gone.
  rule?: { name: string; id?: string; noId?: boolean };
  // Where the occurrence came from, as the server worked it out (#2864).
  valueOrigin?: ValueOriginBody;
  // The component a log line came through, under the name of the
  // relationship it came through (#3739).
  upstream?: UpstreamRefs;
  // What a Related to rule linked this event to (#4198).
  related?: RelatedBody[];
  // The alarm a rule's event opened or resolved, and the component whose
  // timeline it lives on.
  alarm?: { id: string; component: string };
};

// The filter every occurrence list shares: a log severity threshold, an event
// key, a source, and free text. Each narrows the server read.
export type OccurrenceFilter = { severity?: LogSeverity | ""; key?: string; source?: string; q?: string };

export const EMPTY_FILTER: OccurrenceFilter = {};

export const isFiltered = (f: OccurrenceFilter) => Boolean(f.severity || f.key || f.source || f.q);

export function fromEvent(e: ComponentEvent | SystemEvent, _i: number, component?: string): Occurrence {
  const sys = e as Partial<SystemEvent>;
  const alarmComponent = sys.owner_kind ? (sys.owner_kind === "component" ? sys.owner_id : undefined) : component;
  return {
    kind: "event",
    id: `e:${e.ts}:${e.key}:${e.message}`,
    ts: e.ts,
    badge: e.key,
    badgeClass: "badge-ghost",
    owner: sys.owner,
    message: e.message,
    source: e.source,
    instance: e.instance,
    provenance: e.provenance,
    origin: e.origin,
    attributes: e.attributes,
    rule: e.derived_by_rule ? { name: e.derived_by_rule, id: e.derived_by_rule_id } : undefined,
    valueOrigin: e.value_origin,
    related: e.related ?? undefined,
    alarm: e.alarm_id && alarmComponent ? { id: e.alarm_id, component: alarmComponent } : undefined,
  };
}

export function fromLog(l: ComponentLog | SystemLog, _i: number = 0): Occurrence {
  const sys = l as Partial<SystemLog>;
  return {
    kind: "log",
    id: `l:${l.ts}:${l.message}`,
    ts: l.ts,
    badge: l.severity || "log",
    badgeClass: severityVariant(l.severity),
    owner: sys.component,
    message: l.message,
    source: l.source,
    instance: l.instance,
    facility: l.facility,
    correlationId: l.correlation_id,
    receivedAt: l.received_at,
    attributes: l.attributes,
    labels: l.labels,
    upstream: { managed_by: l.managed_by, scheduled_by: l.scheduled_by },
  };
}

// A line that arrived well after the time it claims says so; within a minute
// the two are the same moment.
export function arrivedApart(o: Pick<Occurrence, "ts" | "receivedAt">): boolean {
  if (!o.receivedAt) return false;
  return Math.abs(Date.parse(o.receivedAt) - Date.parse(o.ts)) > 60_000;
}

export type MessagePart = { text: string } | { ref: string; label: string; short: string };

const HEX64 = /\b[0-9a-f]{64}\b/gi;
// The word naming what an id is: "task 3f..", "task_id=3f..", "task: 3f..".
const NAMING = /([A-Za-z][A-Za-z0-9]*?)(?:[_-]?id)?\s*[:=]?\s*$/;

// messageParts splits a message so a task or other internal id (a 64-hex
// string) renders as a short labelled reference, never raw. The word that names
// the id is folded into the reference's label; with none the label is "id".
// The full id stays reachable (the reference's title, and the open detail).
export function messageParts(message: string): MessagePart[] {
  const parts: MessagePart[] = [];
  let last = 0;
  for (const m of message.matchAll(HEX64)) {
    const start = m.index ?? 0;
    let before = message.slice(last, start);
    let label = "id";
    const naming = NAMING.exec(before);
    if (naming && naming[1]) {
      label = naming[1].toLowerCase();
      before = before.slice(0, naming.index);
    }
    if (before) parts.push({ text: before });
    parts.push({ ref: m[0], label, short: m[0].slice(0, 8) });
    last = start + m[0].length;
  }
  if (last < message.length) parts.push({ text: message.slice(last) });
  return parts;
}

// keepRows carries an open row through a re-read (#2936). A poll answers with
// fresh objects, and a list keyed by object identity would rebuild every row,
// closing a detail the operator opened. A row's id names it by what it says (not
// by its position, which a newer entry shifts); an identical line repeated gets
// a running suffix so ids stay unique. A row equal to the one the previous read
// held under that id is that same object again, so the list keeps its DOM.
export function keepRows(prev: Occurrence[], next: Occurrence[]): Occurrence[] {
  const before = new Map(prev.map((o) => [o.id, o]));
  const seen = new Map<string, number>();
  return next.map((o) => {
    const n = seen.get(o.id) ?? 0;
    seen.set(o.id, n + 1);
    const row = n === 0 ? o : { ...o, id: `${o.id}#${n}` };
    const old = before.get(row.id);
    return old && JSON.stringify(old) === JSON.stringify(row) ? old : row;
  });
}

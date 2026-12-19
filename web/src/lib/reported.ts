// What a managing component reported on others (#3739): the values, events and
// log lines a component that manages many things (a meeting platform) sent in
// about the components and systems it manages or schedules. The server keeps
// only what the reader may view at both ends and leaves the rest out, with no
// count of it, so nothing on a page hints at what the reader cannot see.
import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { ReportedEventBody, ReportedLogBody, ReportedValueBody } from "../api/api.gen";
import { rangeQuery, type TimeRange } from "./time_range";
import { entityLabel } from "./entities";
import type { TelemetryItem } from "./telemetry";

export const REPORTED_PREFIX = "reported";

export type Reported<T> = { rows: T[]; total?: number; more?: boolean };

// The one thing a read is narrowed to: what the managing component reported on it alone.
export type ReportedOwnerArg = { kind: "component" | "system"; id: string };
const ownerQuery = (o?: ReportedOwnerArg) => (o ? { owner_kind: o.kind, owner: o.id } : {});

export async function reportedValues(component: string, owner?: ReportedOwnerArg): Promise<Reported<ReportedValueBody>> {
  const res = await api.GET("/components/{name}/reported/values", { params: { path: { name: component }, query: ownerQuery(owner) } });
  if (res.error) throw res.error;
  const d = res.data!;
  return { rows: d.values ?? [], total: d.total };
}

export const reportedValuesQuery = query(reportedValues, `${REPORTED_PREFIX}-values`);

// A preset slides to the minute, so the read does not change under a page.
const windowOf = (r: TimeRange) => rangeQuery(r, Math.floor(Date.now() / 60_000) * 60_000);

export async function reportedEvents(component: string, range: TimeRange, owner?: ReportedOwnerArg): Promise<Reported<ReportedEventBody>> {
  const { since, until } = windowOf(range);
  const res = await api.GET("/components/{name}/reported/events", { params: { path: { name: component }, query: { since, until, ...ownerQuery(owner) } } });
  if (res.error) throw res.error;
  return { rows: res.data!.events ?? [], more: res.data!.more };
}

export const reportedEventsQuery = query(reportedEvents, `${REPORTED_PREFIX}-events`);

export async function reportedLogs(component: string, range: TimeRange, owner?: ReportedOwnerArg): Promise<Reported<ReportedLogBody>> {
  const { since, until } = windowOf(range);
  const res = await api.GET("/components/{name}/reported/logs", { params: { path: { name: component }, query: { since, until, ...ownerQuery(owner) } } });
  if (res.error) throw res.error;
  return { rows: res.data!.logs ?? [], more: res.data!.more };
}

export const reportedLogsQuery = query(reportedLogs, `${REPORTED_PREFIX}-logs`);

// moreWords is the line for rows the reader may view that the page did not
// draw, which a narrower range shows.
export const moreWords = (what: string): string => `Only the newest ${what} are shown. Narrow the time range to see more.`;

// reportedItems turns what a managing component reported into the items the Telemetry
// list draws (#3739), so the same table shows a value read per row as one line
// per key with its rows folded. Two rows for one key on one place are two
// endpoints of the managing component, so each is its own line named by its endpoint.
// owners says which thing each item landed on; ended holds the items whose
// relationship has ended (history, not current).
export type ReportedItems = { items: TelemetryItem[]; owners: Map<string, string>; ended: Set<string> };

export function reportedItems(rows: readonly ReportedValueBody[]): ReportedItems {
  const place = (r: ReportedValueBody) => `${r.owner_id}/${r.kind}/${r.key}/${r.instance ?? ""}`;
  const count = new Map<string, number>();
  for (const r of rows) count.set(place(r), (count.get(place(r)) ?? 0) + 1);
  const owners = new Map<string, string>();
  const ended = new Set<string>();
  const items = rows.map((r): TelemetryItem => {
    const twin = !!r.endpoint && (count.get(place(r)) ?? 0) > 1;
    const label = entityLabel({ name: r.key, label: r.label });
    const id = `${place(r)}/${r.endpoint ?? ""}`;
    owners.set(id, r.owner_id);
    if (r.relationship_ended) ended.add(id);
    return {
      id,
      key: twin ? `${r.key} via ${r.endpoint}` : r.key,
      label: twin ? `${label} via ${r.endpoint}` : label,
      lane: r.kind,
      instance: r.instance ?? "",
      value: r.value,
      unit: r.unit,
      presence: "live",
      observed: { at: r.observed_at, exact: true },
      isDefault: false,
    };
  });
  return { items, owners, ended };
}

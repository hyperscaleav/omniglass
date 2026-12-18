// What a service reported on others (#3739): the values, events and log lines
// a service (a platform that watches many things) sent in about components and
// systems of their own. The server keeps only what the reader may view at both
// ends and counts the rest as hidden, so a page says "and 12 more you cannot
// see" without naming them.
import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { ReportedEventBody, ReportedLogBody, ReportedValueBody } from "../api/api.gen";
import { rangeQuery, type TimeRange } from "./time_range";
import { entityLabel } from "./entities";
import type { TelemetryItem } from "./telemetry";

export const REPORTED_PREFIX = "reported";

export type Reported<T> = { rows: T[]; hidden: number; total?: number; hiddenCapped?: boolean; more?: boolean };

// The one thing a read is narrowed to: what the service reported on it alone.
export type ReportedOwnerArg = { kind: "component" | "system"; id: string };
const ownerQuery = (o?: ReportedOwnerArg) => (o ? { owner_kind: o.kind, owner: o.id } : {});

export async function reportedValues(component: string, owner?: ReportedOwnerArg): Promise<Reported<ReportedValueBody>> {
  const res = await api.GET("/components/{name}/reported/values", { params: { path: { name: component }, query: ownerQuery(owner) } });
  if (res.error) throw res.error;
  const d = res.data!;
  return { rows: d.values ?? [], hidden: d.hidden, total: d.total };
}

export const reportedValuesQuery = query(reportedValues, `${REPORTED_PREFIX}-values`);

// A preset slides to the minute, so the read does not change under a page.
const windowOf = (r: TimeRange) => rangeQuery(r, Math.floor(Date.now() / 60_000) * 60_000);

export async function reportedEvents(component: string, range: TimeRange, owner?: ReportedOwnerArg): Promise<Reported<ReportedEventBody>> {
  const { since, until } = windowOf(range);
  const res = await api.GET("/components/{name}/reported/events", { params: { path: { name: component }, query: { since, until, ...ownerQuery(owner) } } });
  if (res.error) throw res.error;
  return { rows: res.data!.events ?? [], hidden: res.data!.hidden, hiddenCapped: res.data!.hidden_capped, more: res.data!.more };
}

export const reportedEventsQuery = query(reportedEvents, `${REPORTED_PREFIX}-events`);

export async function reportedLogs(component: string, range: TimeRange, owner?: ReportedOwnerArg): Promise<Reported<ReportedLogBody>> {
  const { since, until } = windowOf(range);
  const res = await api.GET("/components/{name}/reported/logs", { params: { path: { name: component }, query: { since, until, ...ownerQuery(owner) } } });
  if (res.error) throw res.error;
  return { rows: res.data!.logs ?? [], hidden: res.data!.hidden, hiddenCapped: res.data!.hidden_capped, more: res.data!.more };
}

export const reportedLogsQuery = query(reportedLogs, `${REPORTED_PREFIX}-logs`);

// hiddenWords is the one line for what the reader may not view; empty for none.
// A count that stopped at its cap reads "1000+".
export const hiddenWords = (n: number, shown: number, capped = false): string => {
  const count = `${n}${capped ? "+" : ""}`;
  return n <= 0 ? "" : shown > 0 ? `and ${count} more you cannot see` : `${count} you cannot see`;
};

// moreWords is the line for rows the reader may view that the page did not
// draw, which a narrower range shows.
export const moreWords = (what: string): string => `Only the newest ${what} are shown. Narrow the time range to see more.`;

// reportedItems turns what a service reported into the items the Telemetry
// list draws (#3739), so the same table shows a value read per row as one line
// per key with its rows folded. Two rows for one key on one place are two
// endpoints of the service, so each is its own line named by its endpoint.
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

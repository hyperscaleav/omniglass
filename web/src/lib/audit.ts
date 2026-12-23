import { api } from "../api/client";
import { ListAuditLogChannel } from "../api/api.gen";
import type { FilterKey } from "./predicate";
import { fmtTime, rel } from "./format";

// The audit data layer: a thin typed wrapper over the generated client for the
// read-only audit trail. Gated by audit:read (admin and owner), so a viewer never
// reaches it.
export type AuditEvent = {
  id: string;
  ts: string;
  actor?: string;
  actor_name?: string;
  real_actor?: string;
  real_actor_name?: string;
  verb: string;
  resource: string;
  // The name the resource's kind goes by now: resource itself unless the row
  // was written under a name since retired (a rule kind took its catalog's
  // name, #3224), so one kind's rows facet together across the rename.
  current_resource?: string;
  resource_id?: string;
  // The row images the write recorded (#473): a create carries only new, a
  // delete only old, an update both; auth events carry neither. The server
  // owns redaction, so whatever arrives here is safe to render.
  old?: unknown;
  new?: unknown;
  // How the action arrived (#1162): mcp for a tool call on the MCP server,
  // omnibot for one omnibot made (#1166), absent for a direct API call. Stamped by the server, never by a caller.
  channel?: string;
  // The name and version the MCP client declared about itself, as asserted.
  client?: string;
  // The agent that acted on the actor's behalf, from its agent token (#1179).
  agent?: string;
};

// DIRECT_CHANNEL names a row with no channel: a plain API call. It is the
// filter value the API's `channel=direct` takes too, never a stored channel.
export const DIRECT_CHANNEL = "direct";

// channelOf is the channel a row arrived through, direct when it carries none.
export const channelOf = (e: AuditEvent): string => e.channel || DIRECT_CHANNEL;

// KNOWN_CHANNELS is every value the API's channel filter takes, from the
// generated enum, so the facet offers a channel before any loaded row has it.
export const KNOWN_CHANNELS: string[] = Object.values(ListAuditLogChannel);

// The number of rows a single page fetches; "load older" pages back from the
// oldest loaded row via the server `before` cursor. Kept under the server's 500 cap.
export const AUDIT_PAGE = 100;

// The skeleton rows the table holds while the first page loads: a screenful, so
// the loaded rows land in place rather than shifting the page (#1461).
export const AUDIT_LOADING_ROWS = 12;

// listAuditLog fetches one page, newest first. `before` (an RFC3339 timestamp)
// pages backward for load-older; `limit` bounds the page, and the retired
// resource names it carries come back beside the rows. `resource`/`verb` are the
// server-side narrowing the API also supports (the console filters client-side, so
// it does not use them today, but they stay wired for callers that want them).
export async function listAuditLog(params?: {
  resource?: string;
  verb?: string;
  before?: string;
  limit?: number;
}): Promise<{ events: AuditEvent[]; retired: Record<string, string[]> }> {
  const q: Record<string, string | number> = {};
  if (params?.resource) q.resource = params.resource;
  if (params?.verb) q.verb = params.verb;
  if (params?.before) q.before = params.before;
  if (params?.limit) q.limit = params.limit;
  const { data, error } = await api.GET("/audit-log", Object.keys(q).length ? { params: { query: q } } : {});
  if (error) throw error;
  const retired: Record<string, string[]> = {};
  for (const [old, now] of Object.entries(data?.retired_resources ?? {})) retired[old] = now ?? [];
  return { events: (data?.events ?? []) as AuditEvent[], retired };
}

// actorLabel resolves an event's actor to something human: the username if the
// actor is a human, else the id, else "system" (a platform-internal write). Under
// impersonation the actor is the user whose identity was assumed (the target).
export function actorLabel(e: AuditEvent): string {
  return e.actor_name || e.actor || "system";
}

// accountableLabel is who the trail holds responsible for a row: the real actor
// (the impersonator, the human who acted) when the action was impersonated, else
// the actor. This is the name shown as the primary "who"; the assumed identity
// rides alongside as an "as <actor>" tag.
export function accountableLabel(e: AuditEvent): string {
  return e.real_actor_name || e.real_actor || actorLabel(e);
}

// Some resources carry their operator-facing handle under a resource-specific
// key rather than a name field: a tag binding is read by its tag key, a
// property by its property type, an assignment or grant by its role, an alarm
// by the component it sits on, a command by its type.
// Casing follows the writer (Go structs marshal field names, map projections
// lowercase).
const RESOURCE_LABEL_KEYS: Record<string, string[]> = {
  tag_binding: ["key"],
  property: ["PropertyTypeName", "property_type_name"],
  alarm: ["component", "Component"],
  command: ["command_type"],
  system_slot_assignment: ["slot"],
  slot_fill: ["slot"],
  user_grant: ["Role", "role"],
};

// resourceLabel resolves the friendly handle an operator reads for a row's
// resource (ADR-0062: the uuid is identity, the name is the address). The
// trail stores resource_id as the stable form, which for uuid-keyed resources
// is opaque; the row's own images almost always carry the handle, so prefer
// the resource-specific key, then the generic name keys, then the raw id.
export function resourceLabel(e: AuditEvent): string {
  const keys = [...(RESOURCE_LABEL_KEYS[e.resource] ?? []), "name", "Name", "username", "Username"];
  for (const img of [e.new, e.old]) {
    if (typeof img !== "object" || img === null) continue;
    const o = img as Record<string, unknown>;
    for (const k of keys) {
      if (typeof o[k] === "string" && o[k]) return o[k] as string;
    }
  }
  return e.resource_id ?? "";
}

const uniqSorted = (xs: string[]): string[] => [...new Set(xs.filter(Boolean))].sort();

// resourceKind is the name a row's kind goes by now, the one the resource
// facet groups and filters on, so a rule's history before and after its kind
// took its catalog's name reads as one list.
export const resourceKind = (e: AuditEvent): string => e.current_resource || e.resource;

// shownTexts is what the trail's columns print for a row, one text each, so a
// plain word searches all of them and never a run of two. The time reads both
// ways it is shown: the age in the cell and the date on hover.
export const shownTexts = (e: AuditEvent): string[] => [
  rel(e.ts), fmtTime(e.ts),
  accountableLabel(e), e.real_actor ? `as ${actorLabel(e)}` : "", e.agent ? `agent ${e.agent}` : "",
  e.channel ?? "", e.channel ? (e.client ?? "") : "",
  e.verb,
  e.resource, resourceKind(e),
  resourceLabel(e), e.resource_id ?? "",
];

// auditFilterKeys are the faceted-search fields for the audit trail, consumed by
// the shared FilterBar exactly as the inventory list views do: who (the acting
// user), action (the verb), resource (the kind, by its current name), id (the resource id), and
// how it arrived: channel (direct or mcp), the client an MCP caller declared,
// and the agent that acted.
// Matching is client-side over the loaded rows via lib/predicate. `any` is first
// and takes a plain word, so a bare term searches every column. Time is navigated by
// load-older + newest-first, not a facet (the predicate compares gt/lt
// numerically, so an ISO-timestamp facet needs a date-aware operator first).
// retired maps each retired resource name to the names it matches now, as GET
// /audit-log sends it (retired_resources): the server's own resolution, so a
// chip typed with an old name filters as its resource filter does.
export const auditFilterKeysWith = (retired: Record<string, string[]>): FilterKey<AuditEvent>[] => [
  { key: "any", type: "string", hint: "substring", plain: true, get: shownTexts, resolve: (v) => [v, ...(retired[v] ?? [])] },
  // `who` matches the accountable actor and, for an impersonated row, the assumed
  // identity too, so a search finds either the impersonator or their target.
  { key: "who", type: "string", hint: "substring", get: (e) => (e.real_actor ? `${accountableLabel(e)} ${actorLabel(e)}` : accountableLabel(e)), values: (rows) => uniqSorted(rows.map(accountableLabel)) },
  { key: "action", type: "string", hint: "exact", get: (e) => e.verb, values: (rows) => uniqSorted(rows.map((e) => e.verb)) },
  { key: "resource", type: "string", hint: "exact", get: resourceKind, values: (rows) => uniqSorted(rows.map(resourceKind)), resolve: (v) => retired[v] ?? [v] },
  { key: "id", type: "string", hint: "substring", get: (e) => `${resourceLabel(e)} ${e.resource_id ?? ""}` },
  // Every known channel is offered, direct included: it is the channel most
  // rows have, and the one that answers "what did NOT come through an agent?".
  { key: "channel", type: "string", hint: "exact", get: channelOf, values: (rows) => uniqSorted([...KNOWN_CHANNELS, ...rows.map(channelOf)]) },
  { key: "client", type: "string", hint: "substring", get: (e) => e.client ?? "", values: (rows) => uniqSorted(rows.map((e) => e.client ?? "")) },
  { key: "agent", type: "string", hint: "exact", get: (e) => e.agent ?? "", values: (rows) => uniqSorted(rows.map((e) => e.agent ?? "")) },
];

// auditFilterKeys resolves no retired name: until the first page names them.
export const auditFilterKeys = auditFilterKeysWith({});

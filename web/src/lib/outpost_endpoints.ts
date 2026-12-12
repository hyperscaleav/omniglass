import { api } from "../api/client";
import type { ListOutpostEndpointsOutputBody, OutpostEndpointBody } from "../api/api.gen";
import { liveRead } from "./live";

// One outpost's endpoints (#3579): the read an outpost's detail shows, and the
// pure derivations that turn 2,500 rows into an answer: a state per endpoint,
// counts, the ones that need attention, groups and a search. Nothing here
// reads the clock: the state takes now, so the page's ticking clock (and a
// test's frozen one) decides when an endpoint goes stale.

export type OutpostEndpoint = OutpostEndpointBody;
export type OutpostEndpoints = ListOutpostEndpointsOutputBody;

export async function listOutpostEndpoints(name: string): Promise<OutpostEndpoints> {
  const { data, error } = await api.GET("/outposts/{name}/endpoints", { params: { path: { name } } });
  if (error) throw error;
  return data as OutpostEndpoints;
}

// The outpost detail's read: fresh over the tab's stream on the outpost's
// topic, which a write notes when what the outpost collects changes, when an
// endpoint's reachability moves, or when the outpost itself changes. Time
// passing is not a notice: staleness is worked out here, on the page's clock.
export const outpostEndpointsLive = liveRead("outpost-endpoints/live", (name: string) => listOutpostEndpoints(name), (name) => [`outpost:${name}`]);

// An endpoint's state, as the strip counts it and a row shows it:
// responding (up and heard lately), down (down and heard lately), stale (not
// heard within the freshness window, whatever it last said), unknown (no
// reachability yet) and disabled (no enabled task collects it).
export type EndpointState = "responding" | "down" | "stale" | "unknown" | "disabled";

// The order the strip reads in: everything first, then what is wrong.
export const ENDPOINT_STATES: EndpointState[] = ["responding", "down", "stale", "unknown", "disabled"];

// heardAt is when the endpoint was last heard: its last-seen stamp, else when
// its reachability last changed (a reading had to arrive for it to change).
export function heardAt(e: OutpostEndpoint): string | undefined {
  return e.last_seen_at ?? e.reach?.changed_at;
}

// endpointState works out the state at now. The window's boundary is still
// fresh.
export function endpointState(e: OutpostEndpoint, freshForMs: number, now: number): EndpointState {
  if (!e.task_enabled) return "disabled";
  if (!e.reach) return "unknown";
  const heard = heardAt(e);
  if (!heard || now - Date.parse(heard) > freshForMs) return "stale";
  return e.reach.value === "up" ? "responding" : "down";
}

// endpointLabel is how a row names an endpoint: its own label, else its
// component and its name (an endpoint's name alone, "icmp", says little).
export function endpointLabel(e: OutpostEndpoint): string {
  if (e.label) return e.label;
  return e.component_label ? `${e.component_label} / ${e.name}` : e.name;
}

export type StateCounts = Record<EndpointState, number> & { total: number };

// stateCounts counts each state; the counts add up to total.
export function stateCounts(rows: readonly OutpostEndpoint[], stateOf: (e: OutpostEndpoint) => EndpointState): StateCounts {
  const c: StateCounts = { total: rows.length, responding: 0, down: 0, stale: 0, unknown: 0, disabled: 0 };
  for (const e of rows) c[stateOf(e)]++;
  return c;
}

export type GroupBy = "system" | "location" | "transport";

export type EndpointGroup = {
  key: string;
  label: string;
  // What the group is: a system, a component (Needs attention's fallback), a
  // location, a transport, or none (the endpoints the grouping does not reach).
  kind: "system" | "component" | "location" | "transport" | "none";
  // The name of the component or system a group links to, when it does.
  ref?: string;
  rows: OutpostEndpoint[];
  down: number;
};

const NONE_LABEL: Record<GroupBy, string> = { system: "No system", location: "Unplaced", transport: "Unknown" };

function groupOf(e: OutpostEndpoint, by: GroupBy): Pick<EndpointGroup, "key" | "label" | "kind" | "ref"> {
  if (by === "system") return e.system ? { key: `s:${e.system_id ?? e.system}`, label: e.system_label ?? e.system, kind: "system", ref: e.system } : { key: "none", label: NONE_LABEL.system, kind: "none" };
  if (by === "location") return e.location ? { key: `l:${e.location_id ?? e.location}`, label: e.location_label ?? e.location, kind: "location", ref: e.location } : { key: "none", label: NONE_LABEL.location, kind: "none" };
  return e.transport ? { key: `t:${e.transport}`, label: e.transport, kind: "transport" } : { key: "none", label: NONE_LABEL.transport, kind: "none" };
}

// collect folds rows into groups by keyOf, each group's rows in input order.
function collect(rows: readonly OutpostEndpoint[], keyOf: (e: OutpostEndpoint) => Pick<EndpointGroup, "key" | "label" | "kind" | "ref">, stateOf: (e: OutpostEndpoint) => EndpointState): EndpointGroup[] {
  const at = new Map<string, EndpointGroup>();
  for (const e of rows) {
    const g = keyOf(e);
    let group = at.get(g.key);
    if (!group) {
      group = { ...g, rows: [], down: 0 };
      at.set(g.key, group);
    }
    group.rows.push(e);
    if (stateOf(e) === "down") group.down++;
  }
  return [...at.values()];
}

const byLabel = (a: EndpointGroup, b: EndpointGroup) => a.label.localeCompare(b.label);

// groupEndpoints groups the rows for the All endpoints list: the groups with
// the most down first, then by label, and the ones the grouping does not
// reach (no system, unplaced) last.
export function groupEndpoints(rows: readonly OutpostEndpoint[], by: GroupBy, stateOf: (e: OutpostEndpoint) => EndpointState): EndpointGroup[] {
  return collect(rows, (e) => groupOf(e, by), stateOf).sort((a, b) => {
    if ((a.kind === "none") !== (b.kind === "none")) return a.kind === "none" ? 1 : -1;
    return b.down - a.down || byLabel(a, b);
  });
}

// attentionGroups is Needs attention: the down and the stale, grouped by the
// system they sit in, or by their component when they sit in none, the down
// first within a group.
export function attentionGroups(rows: readonly OutpostEndpoint[], stateOf: (e: OutpostEndpoint) => EndpointState): EndpointGroup[] {
  const bad = rows.filter((e) => {
    const s = stateOf(e);
    return s === "down" || s === "stale";
  });
  const groups = collect(
    bad,
    (e) =>
      e.system
        ? { key: `s:${e.system_id ?? e.system}`, label: e.system_label ?? e.system, kind: "system", ref: e.system }
        : e.component
          ? { key: `c:${e.component_id ?? e.component}`, label: e.component_label ?? e.component, kind: "component", ref: e.component }
          : { key: "none", label: "No component", kind: "none" },
    stateOf,
  );
  for (const g of groups) g.rows.sort((a, b) => Number(stateOf(b) === "down") - Number(stateOf(a) === "down"));
  return groups.sort(byLabel);
}

// matchesSearch reports whether every word of term appears in what a row
// shows: the endpoint's label and name, its component, system and location, and
// its transport. Case does not matter; an empty term matches everything.
export function matchesSearch(e: OutpostEndpoint, term: string): boolean {
  const words = term.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return true;
  const hay = [e.label, e.name, e.component, e.component_label, e.system, e.system_label, e.location, e.location_label, e.transport]
    .filter(Boolean)
    .join(" ")
    .toLowerCase();
  return words.every((w) => hay.includes(w));
}

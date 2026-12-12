import { describe, expect, it } from "vitest";
import {
  attentionGroups,
  endpointLabel,
  endpointState,
  groupEndpoints,
  heardAt,
  matchesSearch,
  stateCounts,
  type EndpointState,
  type OutpostEndpoint,
} from "./outpost_endpoints";

const NOW = Date.UTC(2026, 11, 9, 12, 0, 0);
const ago = (ms: number) => new Date(NOW - ms).toISOString();
const FRESH = 150_000;

const ep = (over: Partial<OutpostEndpoint>): OutpostEndpoint => ({
  id: over.id ?? "e",
  name: "icmp",
  transport: "icmp",
  task_enabled: true,
  ...over,
});

describe("endpointState", () => {
  it("reads a fresh up as responding and a fresh down as down", () => {
    expect(endpointState(ep({ reach: { value: "up", changed_at: ago(3_600_000) }, last_seen_at: ago(10_000) }), FRESH, NOW)).toBe("responding");
    expect(endpointState(ep({ reach: { value: "down", changed_at: ago(60_000) }, last_seen_at: ago(10_000) }), FRESH, NOW)).toBe("down");
  });

  it("reads one not heard within the window as stale, whatever it last said", () => {
    expect(endpointState(ep({ reach: { value: "up", changed_at: ago(3_600_000) }, last_seen_at: ago(FRESH + 1) }), FRESH, NOW)).toBe("stale");
    // The boundary itself is still fresh.
    expect(endpointState(ep({ reach: { value: "up", changed_at: ago(3_600_000) }, last_seen_at: ago(FRESH) }), FRESH, NOW)).toBe("responding");
    // Never stamped: heard when its reachability last changed.
    expect(endpointState(ep({ reach: { value: "down", changed_at: ago(FRESH + 1) } }), FRESH, NOW)).toBe("stale");
  });

  it("reads one with no reachability yet as unknown, and one no task collects as disabled", () => {
    expect(endpointState(ep({}), FRESH, NOW)).toBe("unknown");
    expect(endpointState(ep({ task_enabled: false, reach: { value: "down", changed_at: ago(0) }, last_seen_at: ago(0) }), FRESH, NOW)).toBe("disabled");
  });
});

describe("heardAt and endpointLabel", () => {
  it("is the last stamp, else when the reachability changed, else nothing", () => {
    expect(heardAt(ep({ last_seen_at: ago(5), reach: { value: "up", changed_at: ago(50) } }))).toBe(ago(5));
    expect(heardAt(ep({ reach: { value: "up", changed_at: ago(50) } }))).toBe(ago(50));
    expect(heardAt(ep({}))).toBeUndefined();
  });

  it("labels an endpoint by its label, else its component and name", () => {
    expect(endpointLabel(ep({ label: "Codec LAN" }))).toBe("Codec LAN");
    expect(endpointLabel(ep({ component_label: "Room codec", name: "icmp" }))).toBe("Room codec / icmp");
    expect(endpointLabel(ep({ name: "icmp" }))).toBe("icmp");
  });
});

const rows: OutpostEndpoint[] = [
  ep({ id: "a", component: "codec-1", component_label: "Codec 1", system: "huddle", system_label: "Huddle", location: "rm-1", location_label: "Room 1", transport: "icmp" }),
  ep({ id: "b", component: "display-1", component_label: "Display 1", system: "huddle", system_label: "Huddle", location: "rm-1", location_label: "Room 1", transport: "tcp" }),
  ep({ id: "c", component: "switch-1", component_label: "Switch 1", location: "closet", location_label: "Closet", transport: "snmp" }),
  ep({ id: "d", component: "panel-1", component_label: "Panel 1", transport: "http" }),
];
const states: Record<string, EndpointState> = { a: "down", b: "responding", c: "stale", d: "disabled" };
const stateOf = (e: OutpostEndpoint) => states[e.id];

describe("stateCounts", () => {
  it("counts every state and the total, so the strip's counts add up to the rows", () => {
    const c = stateCounts(rows, stateOf);
    expect(c).toEqual({ total: 4, responding: 1, down: 1, stale: 1, unknown: 0, disabled: 1 });
  });
});

describe("attentionGroups", () => {
  it("takes the down and the stale, grouped by system, and an endpoint with no system under its component", () => {
    const g = attentionGroups(rows, stateOf);
    expect(g.map((x) => [x.label, x.rows.map((r) => r.id)])).toEqual([
      ["Huddle", ["a"]],
      ["Switch 1", ["c"]],
    ]);
    expect(g[0].kind).toBe("system");
    expect(g[1].kind).toBe("component");
  });
});

describe("groupEndpoints", () => {
  it("groups by system, the down first, with the ungrouped last", () => {
    const g = groupEndpoints(rows, "system", stateOf);
    expect(g.map((x) => [x.label, x.rows.length, x.down])).toEqual([
      ["Huddle", 2, 1],
      ["No system", 2, 0],
    ]);
  });

  it("groups by location and by transport", () => {
    expect(groupEndpoints(rows, "location", stateOf).map((x) => x.label)).toEqual(["Room 1", "Closet", "Unplaced"]);
    expect(groupEndpoints(rows, "transport", stateOf).map((x) => x.label)).toEqual(["icmp", "http", "snmp", "tcp"]);
  });
});

describe("matchesSearch", () => {
  it("matches any word of the term against the endpoint, its component, system, place and transport", () => {
    expect(matchesSearch(rows[0], "")).toBe(true);
    expect(matchesSearch(rows[0], "huddle")).toBe(true);
    expect(matchesSearch(rows[0], "ROOM 1 codec")).toBe(true);
    expect(matchesSearch(rows[0], "closet")).toBe(false);
    expect(matchesSearch(rows[2], "snmp")).toBe(true);
  });
});

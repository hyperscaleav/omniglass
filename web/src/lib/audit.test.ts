import { describe, it, expect } from "vitest";
import { auditFilterKeys, auditFilterKeysWith, actorLabel, accountableLabel, resourceLabel, type AuditEvent } from "./audit";
import { buildPredicate, type Chip } from "./predicate";

// The audit facets are the console's shared faceted search applied to the trail:
// who (actor), action (verb), resource (kind), id (resource id). These pin the
// filtering behavior the FilterBar drives, independent of the page render.
const ev = (p: Partial<AuditEvent>): AuditEvent => ({ id: "e", ts: "2026-07-07T00:00:00Z", verb: "read", resource: "auth", ...p });

const rows: AuditEvent[] = [
  ev({ id: "1", actor_name: "alice", verb: "login", resource: "auth" }),
  ev({ id: "2", actor_name: "bob", verb: "delete", resource: "component", resource_id: "cmp_9f2" }),
  ev({ id: "3", actor_name: "alice", verb: "logout", resource: "auth" }),
  ev({ id: "4", actor_name: "carol", verb: "create", resource: "user_grant", resource_id: "grant_01" }),
];

const shown = (chips: Chip[]): string[] => rows.filter(buildPredicate(auditFilterKeys, chips)).map((e) => e.id);

describe("auditFilterKeys", () => {
  it("filters by who (actor substring)", () => {
    expect(shown([{ key: "who", op: "contains", values: ["ali"] }])).toEqual(["1", "3"]);
  });
  it("filters by action (verb, exact)", () => {
    expect(shown([{ key: "action", op: "eq", values: ["login"] }])).toEqual(["1"]);
    // Within one chip, values OR: login OR create.
    expect(shown([{ key: "action", op: "eq", values: ["login", "create"] }])).toEqual(["1", "4"]);
  });
  it("filters by resource (exact)", () => {
    expect(shown([{ key: "resource", op: "eq", values: ["auth"] }])).toEqual(["1", "3"]);
  });
  it("filters a kind by its current name, rows written under a retired one included", () => {
    const renamed = [
      ev({ id: "old", verb: "create", resource: "event_rule", current_resource: "component_event_rule", resource_id: "r-1" }),
      ev({ id: "new", verb: "rename", resource: "component_event_rule", current_resource: "component_event_rule", resource_id: "r-1" }),
      ev({ id: "other", verb: "create", resource: "system_event_rule", current_resource: "system_event_rule" }),
    ];
    const hit = (v: string) => renamed.filter(buildPredicate(auditFilterKeys, [{ key: "resource", op: "eq", values: [v] }])).map((e) => e.id);
    expect(hit("component_event_rule")).toEqual(["old", "new"]);
    const byKey = Object.fromEntries(auditFilterKeys.map((k) => [k.key, k]));
    expect(byKey.resource.values!(renamed)).toEqual(["component_event_rule", "system_event_rule"]);
  });
  it("resolves a retired name the way the server does, from the map the server sends", () => {
    const renamed = [
      ev({ id: "old", verb: "create", resource: "event_rule", current_resource: "component_event_rule", resource_id: "r-1" }),
      ev({ id: "new", verb: "rename", resource: "component_event_rule", current_resource: "component_event_rule", resource_id: "r-1" }),
      ev({ id: "calc-c", verb: "create", resource: "component_calc_rule", current_resource: "component_calc_rule" }),
      ev({ id: "calc-s", verb: "create", resource: "calc_rule", current_resource: "system_calc_rule" }),
      ev({ id: "other", verb: "create", resource: "system_event_rule", current_resource: "system_event_rule" }),
    ];
    const keys = auditFilterKeysWith({ event_rule: ["component_event_rule"], calc_rule: ["component_calc_rule", "system_calc_rule"], standard_rule: ["system_event_rule"] });
    const hit = (v: string) => renamed.filter(buildPredicate(keys, [{ key: "resource", op: "eq", values: [v] }])).map((e) => e.id);
    expect(hit("event_rule")).toEqual(["old", "new"]);
    expect(hit("calc_rule")).toEqual(["calc-c", "calc-s"]);
    expect(hit("standard_rule")).toEqual(["other"]);
    expect(hit("component_event_rule")).toEqual(["old", "new"]);
  });
  it("filters by id (resource_id substring), empty on rows without one", () => {
    expect(shown([{ key: "id", op: "contains", values: ["cmp_"] }])).toEqual(["2"]);
    expect(shown([{ key: "id", op: "contains", values: ["grant"] }])).toEqual(["4"]);
  });
  it("ANDs across chips", () => {
    expect(shown([
      { key: "who", op: "contains", values: ["alice"] },
      { key: "action", op: "eq", values: ["logout"] },
    ])).toEqual(["3"]);
  });
  it("offers a sorted, de-duplicated value catalog per facet", () => {
    const byKey = Object.fromEntries(auditFilterKeys.map((k) => [k.key, k]));
    expect(byKey.who.values!(rows)).toEqual(["alice", "bob", "carol"]);
    expect(byKey.action.values!(rows)).toEqual(["create", "delete", "login", "logout"]);
    expect(byKey.resource.values!(rows)).toEqual(["auth", "component", "user_grant"]);
  });
  it("who falls back to system when the actor is unknown", () => {
    expect(actorLabel(ev({ actor_name: undefined, actor: undefined }))).toBe("system");
  });

  it("holds the impersonator accountable, and `who` matches either party", () => {
    // root acted while impersonating alice: the impersonator (root) is accountable.
    const imp = [ev({ id: "imp", actor_name: "alice", real_actor: "u-root", real_actor_name: "root", verb: "update", resource: "user" })];
    expect(accountableLabel(imp[0])).toBe("root");
    const hit = (term: string) => imp.filter(buildPredicate(auditFilterKeys, [{ key: "who", op: "contains", values: [term] }])).map((e) => e.id);
    expect(hit("root")).toEqual(["imp"]); // the impersonator
    expect(hit("alice")).toEqual(["imp"]); // the assumed identity
  });
});

// The trail stores resource_id in its stable form (a uuid for uuid-keyed
// resources); the console labels every row with the friendly handle an
// operator reads (ADR-0062), resolved from the row's own images. Each
// resource kind carries its handle under its own key, so the resolver knows
// them per resource before falling back to the generic name keys and then
// the raw id.
const labelEv = (resource: string, img: Record<string, unknown>, resource_id = "00000000-0000-4000-8000-000000000001"): AuditEvent =>
  ({ id: "1", ts: "", verb: "set", resource, resource_id, new: img });

describe("resourceLabel", () => {
  it("labels a tag binding by its tag key", () => {
    expect(resourceLabel(labelEv("tag_binding", { key: "environment", owner_kind: "location", owner_id: "u-1", value: "prod" }))).toBe("environment");
  });

  it("labels a property by its property type name", () => {
    expect(resourceLabel(labelEv("property", { PropertyTypeName: "site.timezone", OwnerKind: "location", OwnerID: "u-1" }))).toBe("site.timezone");
  });

  it("labels an alarm by the component it is raised on", () => {
    expect(resourceLabel(labelEv("alarm", { component: "disp-1", cleared_at: "now" }))).toBe("disp-1");
  });

  it("labels a slot assignment by the slot, a grant by its role", () => {
    expect(resourceLabel(labelEv("system_slot_assignment", { system: "boardroom", slot: "camera", component: "cam-1" }))).toBe("camera");
    expect(resourceLabel(labelEv("slot_fill", { system: "boardroom", slot: "camera", component: "cam-1" }))).toBe("camera");
    expect(resourceLabel(labelEv("user_grant", { Role: "admin", ScopeKind: "all" }))).toBe("admin");
  });

  it("labels a command by its type", () => {
    expect(resourceLabel(labelEv("command", { command_type: "reboot", owner: "u-1" }))).toBe("reboot");
  });

  it("still prefers the generic name keys and falls back to the raw id", () => {
    expect(resourceLabel(labelEv("driver", { Name: "snmp-generic" }))).toBe("snmp-generic");
    expect(resourceLabel(labelEv("credential", {}, "u-alice"))).toBe("u-alice");
  });
});

describe("channel facet", () => {
  // The facet offers every channel the API filters on, not only the ones on the
  // loaded page, so an operator can ask for omnibot rows before one is loaded.
  it("offers every known channel even when no row carries it", () => {
    const channel = auditFilterKeys.find((k) => k.key === "channel")!;
    expect(channel.values!(rows)).toEqual(["direct", "mcp", "omnibot"]);
  });
});

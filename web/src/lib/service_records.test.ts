import { describe, expect, it } from "vitest";
import { downstreamChoices, observedRecords, recordRowKey, refusalWords, type Relationship } from "./service_records";
import { uuidFor } from "./testids";
import type { Me } from "./auth";
import type { System } from "./systems";
import type { Component } from "./components";

const admin: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };
const componentOnly: Me = { user: { id: "p", kind: "person" }, permissions: ["*:read", "component:update"], grants: [] };

const systems: System[] = [
  { id: uuidFor("sys-b"), name: "briefing", label: "Briefing", member_count: 1, actions: ["update"] },
  { id: uuidFor("sys-a"), name: "annex", label: "Annex", member_count: 1, actions: ["update"] },
  { id: uuidFor("sys-ro"), name: "lobby", label: "Lobby", member_count: 1, actions: [] },
];
const components: Component[] = [
  { id: uuidFor("service"), name: "ucc-platform", system_count: 0, actions: ["update"] },
  { id: uuidFor("panel"), name: "panel-1", label: "Panel 1", system_count: 1, actions: ["update"] },
  { id: uuidFor("bar-ro"), name: "bar-1", system_count: 1, actions: ["read"] },
];

describe("downstreamChoices", () => {
  it("offers only what the caller may update, never the service itself, sorted by label", () => {
    const c = downstreamChoices(systems, components, uuidFor("service"), admin);
    expect(c.systems.map((s) => s.name)).toEqual(["annex", "briefing"]);
    expect(c.components.map((s) => s.name)).toEqual(["panel-1"]);
  });

  it("drops a whole kind the caller holds no update on", () => {
    const c = downstreamChoices(systems, components, uuidFor("service"), componentOnly);
    expect(c.systems).toEqual([]);
    expect(c.components.map((s) => s.name)).toEqual(["panel-1"]);
  });

  it("falls back to the permission when a row carries no actions", () => {
    const bare: System[] = [{ id: uuidFor("sys-x"), name: "x", member_count: 0 }];
    expect(downstreamChoices(bare, [], "", admin).systems.map((s) => s.name)).toEqual(["x"]);
  });
});

describe("refusalWords", () => {
  it("says a 403 is a missing permission, then the server's reason", () => {
    expect(refusalWords({ status: 403, detail: "Ask for system:update over the system." })).toBe(
      "Not allowed: Ask for system:update over the system.",
    );
  });
  it("says a 404 is something gone or out of sight, without naming more", () => {
    expect(refusalWords({ status: 404, detail: "system not found" })).toBe(
      "Not found: it is gone, or outside what you can see.",
    );
  });
  it("says a 422 is a relationship the rules refuse, then why", () => {
    expect(refusalWords({ status: 422, detail: "a service does not observe itself" })).toBe(
      "Not a valid relationship: a service does not observe itself",
    );
  });
  it("falls back to the server's words for anything else", () => {
    expect(refusalWords({ status: 500, detail: "boom" })).toBe("boom");
  });
});

describe("recordRowKey", () => {
  it("keeps a key and a value apart even when one holds the other's separator", () => {
    expect(recordRowKey("a", "b c")).not.toBe(recordRowKey("a b", "c"));
  });
});

describe("observedRecords", () => {
  const service = uuidFor("service");
  const row = (over: Partial<Relationship>) => ({ id: uuidFor("r"), type: "observation", upstream_id: service, ...over }) as Relationship;

  it("keeps the component's own observations, not the relationships that point at it or of another type", () => {
    const mine = row({ value: "R-1" });
    const list = [mine, row({ upstream_id: uuidFor("other") }), row({ type: "management" })];
    expect(observedRecords({ component: "ucc", relationships: list, hidden_upstreams: 0, hidden_downstreams: 0 }, service)).toEqual([mine]);
    expect(observedRecords({ component: "ucc", relationships: null, hidden_upstreams: 0, hidden_downstreams: 0 }, service)).toEqual([]);
  });
});

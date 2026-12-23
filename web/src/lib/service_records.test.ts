import { describe, expect, it } from "vitest";
import { downstreamChoices, mayUpdateEnd, recordRowKey, refusalWords } from "./service_records";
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
  { id: uuidFor("service"), name: "ucc-platform", system_count: 0, actions: ["update", "link"] },
  { id: uuidFor("panel"), name: "panel-1", label: "Panel 1", system_count: 1, actions: ["update", "link"] },
  { id: uuidFor("bar-ro"), name: "bar-1", system_count: 1, actions: ["update"] },
];

describe("downstreamChoices", () => {
  it("offers only what the caller may link to, never the service itself, sorted by label", () => {
    const c = downstreamChoices(systems, components, uuidFor("service"), admin);
    expect(c.systems.map((s) => s.name)).toEqual(["annex", "briefing"]);
    expect(c.components.map((s) => s.name)).toEqual(["panel-1"]);
  });

  it("offers no component when the service itself cannot be linked, and no system without update on it", () => {
    const service = components.map((c) => (c.name === "ucc-platform" ? { ...c, actions: ["update"] } : c));
    expect(downstreamChoices(systems, service, uuidFor("service"), admin).components).toEqual([]);
    expect(downstreamChoices(systems, service, uuidFor("service"), admin).systems.map((s) => s.name)).toEqual(["annex", "briefing"]);
    expect(downstreamChoices(systems, components, uuidFor("service"), componentOnly).systems).toEqual([]);
  });
});

describe("mayUpdateEnd", () => {
  it("takes the kind's update permission and the row's own actions", () => {
    expect(mayUpdateEnd(admin, "system", ["update"])).toBe(true);
    expect(mayUpdateEnd(admin, "system", ["read"])).toBe(false);
    expect(mayUpdateEnd(componentOnly, "system", ["update"])).toBe(false);
  });

  it("falls back to the permission when a row carries no actions", () => {
    expect(mayUpdateEnd(admin, "system")).toBe(true);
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
    expect(refusalWords({ status: 422, detail: "a service does not manage itself" })).toBe(
      "Not a valid relationship: a service does not manage itself",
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

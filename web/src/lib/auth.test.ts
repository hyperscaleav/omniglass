import { describe, it, expect } from "vitest";
import { can, canAtPlatform, canChangePlatform, canFleet, platformAuthorityHint, platformTierGap, type Me } from "./auth";

const me = (permissions: string[], fleet_permissions: string[]): Me => ({
  user: { id: "p", kind: "person" },
  permissions,
  fleet_permissions,
  grants: [],
});

// canFleet is can() over the permissions an all-scope grant carries: what a
// caller may do to fleet-wide config (event rules), which a grant bounded to a
// location reaches in the flattened set but not on the server.
describe("canFleet", () => {
  it("judges the all-scope permissions, not the flattened set", () => {
    const locationOwner = me([">"], ["*:read"]);
    expect(can(locationOwner, "component", "create")).toBe(true);
    expect(canFleet(locationOwner, "component", "create")).toBe(false);
    expect(canFleet(locationOwner, "rule", "read")).toBe(true);
  });

  it("matches like can, read floor included", () => {
    expect(canFleet(me([], [">"]), "rule", "delete")).toBe(true);
    expect(canFleet(me([], ["rule:update"]), "rule", "update")).toBe(true);
    expect(canFleet(me([], ["rule:update"]), "rule", "read")).toBe(true);
    expect(canFleet(me([], ["rule:update"]), "rule", "delete")).toBe(false);
  });

  it("grants nothing without the field or a user", () => {
    expect(canFleet({ ...me([">"], []), fleet_permissions: undefined }, "rule", "read")).toBe(false);
    expect(canFleet(null, "rule", "read")).toBe(false);
  });
});

// A change to a shared list counts only from a grant over everything (#4229), so
// can itself asks for one: a catalog page needs no second check.
describe("can, on a shared list", () => {
  const siteAdmin = me(["*:read", "vendor:*", "rule:*", "tag:*", "component:*"], ["*:read"]);

  it("refuses a change held at one location", () => {
    for (const list of ["vendor", "rule", "tag"]) {
      for (const action of ["create", "update", "rename", "delete"]) expect(can(siteAdmin, list, action)).toBe(false);
    }
  });

  it("allows it over everything", () => {
    expect(can(me(["vendor:*"], ["vendor:*"]), "vendor", "update")).toBe(true);
    expect(can(me([">"], [">"]), "tag", "create")).toBe(true);
  });

  it("leaves reading a list, trying a driver and every other permission to the grant that carries it", () => {
    expect(can(me(["vendor:read"], []), "vendor", "read")).toBe(true);
    expect(can(me(["driver:preview"], []), "driver", "preview")).toBe(true);
    expect(can(siteAdmin, "component", "update")).toBe(true);
  });
});

// A platform right counts only from a grant over the whole install (#4209), as the
// server's canPlatform decides it.
describe("the platform tier", () => {
  const siteAdmin = me(["variable:*", "platform:*"], []);
  const fleetWriter = me(["variable:*"], ["variable:*"]);
  const split = me(["variable:*", "platform:*"], ["variable:*"]);
  const admin = me(["variable:*", "platform:*"], ["variable:*", "platform:*"]);

  it("is open only to a right held over the whole install", () => {
    expect([siteAdmin, fleetWriter, split, admin].map((m) => canChangePlatform(m, "update"))).toEqual([false, false, false, true]);
    expect([siteAdmin, fleetWriter, split, admin].map((m) => canAtPlatform(m, "variable", "update"))).toEqual([false, false, false, true]);
    // The resource permission must reach the whole install as well.
    expect(canAtPlatform(me(["variable:*", "platform:*"], ["platform:*"]), "variable", "update")).toBe(false);
  });

  it("names what is missing over the whole install", () => {
    expect(platformTierGap(siteAdmin, "variable", ["create"])).toEqual(["variable:create", "platform:create"]);
    expect(platformTierGap(split, "variable", ["update", "delete"])).toEqual(["platform:update", "platform:delete"]);
    expect(platformTierGap(admin, "variable", ["create"])).toEqual([]);
    expect(platformTierGap(me(["variable:read"], []), "variable", ["create"])).toEqual([]);
    expect(platformAuthorityHint("A variable", ["variable:create", "platform:create"])).toBe(
      "A variable at the platform tier applies to the whole install, so writing one needs variable:create and platform:create from a grant over the whole install.",
    );
  });
});

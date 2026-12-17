import { describe, it, expect } from "vitest";
import {
  type Template,
  landingHref,
  needsOutpost,
  locationRef,
  locationValue,
  quorumText,
  missingNeeds,
  permText,
  standardBody,
  startNeeds,
  startMissing,
  templateSummary,
} from "./templates";
import { uuidFor } from "./testids";
import type { Me } from "./auth";

// The template catalog's pure rules (#1329): what a standard template's body
// says it creates, what the start form posts, and where a success lands. The
// standard template is the one kind (ADR-3287). The page and its form are thin
// over these.

const std: Template = {
  kind: "standard_template",
  name: "mr55",
  label: "Meeting Room 55",
  standard: {
    parent: "meeting-room",
    slots: [
      { name: "video-bar", label: "Video bar", quorum: 1, capacity: 1 },
      { name: "main-display", label: "Main display", quorum: 2, accepted_types: ["display"], pinned_products: ["boreal-edge-55"] },
    ],
  },
};

describe("what a template creates", () => {
  it("summarizes a standard template from its own body, its parent by label", () => {
    const parent: Template = { kind: "standard_template", name: "meeting-room", label: "Meeting Room", standard: { slots: [] } };
    expect(templateSummary(std, [std, parent])).toBe("2 slots, a variant of Meeting Room");
    // A parent the catalog does not list reads by its name.
    expect(templateSummary(std, [std])).toBe("2 slots, a variant of meeting-room");
    expect(templateSummary({ ...std, standard: { slots: [{ name: "a", label: "A", quorum: 1 }] } }, [])).toBe("1 slot");
  });

  it("reads a slot's quorum as exact, a range, or a floor", () => {
    expect(quorumText({ name: "a", label: "", quorum: 1, capacity: 1 })).toBe("1");
    expect(quorumText({ name: "a", label: "", quorum: 1, capacity: 3 })).toBe("1 to 3");
    expect(quorumText({ name: "a", label: "", quorum: 2 })).toBe("2 or more");
  });

  it("reads a quorum of 0 as an optional slot", () => {
    expect(quorumText({ name: "a", label: "", quorum: 0 })).toBe("Optional");
    expect(quorumText({ name: "a", label: "", quorum: 0, capacity: 2 })).toBe("Optional, up to 2");
  });
});

describe("what a start needs, mirroring the route", () => {
  it("asks standard:create alone, and names it to a caller who lacks it", () => {
    expect(startNeeds(std)).toEqual([["standard", "create"]]);
    const deploy = new Set(["location:create", "system:create", "component:create"]);
    expect(permText(missingNeeds(startNeeds(std), (r, a) => deploy.has(`${r}:${a}`)))).toBe("standard:create");
    expect(missingNeeds(startNeeds(std), () => true)).toEqual([]);
  });

  it("asks the rule writes too of a template that carries rules (#3333)", () => {
    const withRules = { ...std, standard: { ...std.standard!, rules: [{ name: "no-picture-main-display" }] } } as unknown as Template;
    expect(startNeeds(withRules)).toEqual([["standard", "create"], ["rule", "create"], ["rule", "read"], ["standard", "update"], ["system", "update"]]);
    const maker = new Set(["standard:create"]);
    expect(permText(missingNeeds(startNeeds(withRules), (r, a) => maker.has(`${r}:${a}`)))).toBe("rule:create, rule:read, standard:update, system:update");
  });
});

describe("what a start is missing, judged as the route judges it", () => {
  it("counts only an all-scope grant for the rule writes, so a location-scoped user is not offered Start (#3333 review)", () => {
    const withRules = { ...std, standard: { ...std.standard!, rules: [{ name: "no-picture-main-display" }] } } as unknown as Template;
    const scoped: Me = { user: { id: "p", kind: "person" }, grants: [],
      permissions: ["standard:create", "standard:update", "rule:create", "rule:read", "system:update"],
      fleet_permissions: ["standard:create", "standard:update", "rule:read"] };
    expect(permText(startMissing(withRules, scoped))).toBe("rule:create, system:update");
    expect(startMissing(std, scoped)).toEqual([]);
    expect(startMissing(withRules, { ...scoped, fleet_permissions: scoped.permissions })).toEqual([]);
  });
});

describe("what the start form posts", () => {
  it("creates a standard with only what the operator gave", () => {
    expect(standardBody("mr55", { name: " ", label: "", parent: "" })).toEqual({ template: "mr55", name: undefined, label: undefined, parent: undefined });
    expect(standardBody("mr55", { name: "mr55-east", label: "East rooms", parent: "meeting-room" })).toEqual({ template: "mr55", name: "mr55-east", label: "East rooms", parent: "meeting-room" });
  });

  it("asks for an outpost exactly when an address is given", () => {
    expect(needsOutpost({ outpost: "", address: "10.0.0.1" })).toBe(true);
    expect(needsOutpost({ outpost: "n1", address: "10.0.0.1" })).toBe(false);
    expect(needsOutpost({ outpost: "", addresses: { a: ["", " "] } })).toBe(false);
    expect(needsOutpost({ outpost: "", addresses: { a: ["", "h"] } })).toBe(true);
  });
});

describe("which place", () => {
  const rows = [
    { id: uuidFor("l-hq"), name: "hq", path: "hq" },
    { id: uuidFor("l-west"), name: "west", path: "hq.west" },
    { id: uuidFor("l-new"), name: "fresh" },
  ];

  it("offers a location by its dotted path, a row not yet pathed by its uuid", () => {
    expect(locationValue(rows[1])).toBe("hq.west");
    expect(locationValue(rows[2])).toBe(uuidFor("l-new"));
  });

  it("resolves a carried uuid, path or unique name to the offered value", () => {
    expect(locationRef(rows, uuidFor("l-west"))).toBe("hq.west");
    expect(locationRef(rows, "hq.west")).toBe("hq.west");
    expect(locationRef(rows, "west")).toBe("hq.west");
    expect(locationRef(rows, undefined)).toBe("");
  });

});

describe("where a success lands", () => {
  it("carries the template's name as ?from= beside any other param", () => {
    expect(landingHref("/standards", "mr55", { open: "mr55-2" })).toBe("/standards?open=mr55-2&from=mr55");
  });
});

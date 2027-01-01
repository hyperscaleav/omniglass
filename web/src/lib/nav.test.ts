import { describe, it, expect } from "vitest";
import { filterNav, filterWhen, lookupNav, navAllow, navByPath, navItems, OFF_RAIL, PLATFORM_HEALTH_NAME, routeAllowed, routeFleet, routeNeeds, routeTokens, sectionLabel, type NavItem } from "./nav";
import { can, type Me } from "./auth";

const Dummy = () => null;

// A real nav gate: filter the live nav through the actual can() over a set of
// permission strings, exactly as the sidebar does, and read a section's children.
// A grant over the whole fleet carries its permissions in both lists; a grant
// at some locations (scoped) leaves fleet_permissions empty.
const meWith = (permissions: string[], fleet_permissions: string[] = permissions): Me => ({
  user: { id: "p", kind: "person" },
  permissions,
  fleet_permissions,
  grants: [],
});
const section = (label: string, permissions: string[], fleet?: string[]): string[] =>
  filterNav(navItems, navAllow(meWith(permissions, fleet))).find((i) => i.label === label)?.children?.map((c) => c.label) ?? [];
// The rail entries a user keeps, by top-level label (the Catalog entry is a
// single leaf now, so it is addressed here rather than through children).
const rail = (permissions: string[]) => filterNav(navItems, navAllow(meWith(permissions))).map((i) => i.label);

describe("filterNav", () => {
  it("keeps every tab for a user that can read everything", () => {
    const out = filterNav(navItems, () => true);
    expect(out.length).toBe(navItems.length);
  });

  it("keeps resource-less leaves and hides a leaf whose resource is unreadable", () => {
    const nav: NavItem[] = [
      { label: "Home", path: "/", icon: Dummy, hint: "" },
      { label: "Secrets", path: "/secrets", icon: Dummy, hint: "", resource: "secret" },
    ];
    expect(filterNav(nav, () => false).map((i) => i.label)).toEqual(["Home"]);
  });

  it("filters a group's children and drops a group with none readable", () => {
    const nav: NavItem[] = [
      { label: "Inv", icon: Dummy, hint: "", children: [
        { label: "Systems", path: "/systems", hint: "", resource: "system" },
        { label: "Locations", path: "/locations", hint: "", resource: "location" },
      ] },
      { label: "Empty", icon: Dummy, hint: "", children: [{ label: "X", path: "/x", hint: "", resource: "x" }] },
    ];
    const out = filterNav(nav, (tokens) => tokens[0] === "system");
    expect(out.map((i) => i.label)).toEqual(["Inv"]);
    expect(out[0].children!.map((c) => c.label)).toEqual(["Systems"]);
  });

  it("has no Inventory group: Explore is the fleet's one door (#798, #826)", () => {
    const labels = navItems.map((i) => i.label);
    expect(labels).not.toContain("Inventory");
    expect(labels).toContain("Explore");
    // The index entries left the rail but not the app: each keeps its gate and
    // identity through OFF_RAIL, like the catalogs before them.
    for (const top of ["Components", "Systems", "Locations"]) expect(labels).not.toContain(top);
  });

  // Outposts and Platform health (#1644) are administration, so both doors sit
  // under Admin (#1767) behind outpost:read: enrolling an outpost is an admin's job,
  // and the page's rows are the outpost list.
  it("keeps Outposts and Platform health under Admin, and Outposts for an outpost:read holder and Platform health for a platform:read holder", () => {
    expect(rail([">"])).not.toContain("Outposts");
    expect(section("Admin", ["outpost:read"])).toContain("Outposts");
    expect(section("Admin", ["component:read", "system:read"])).not.toContain("Outposts");
    expect(routeTokens("/web/outposts")).toEqual(["outpost", "read"]);
    expect(sectionLabel("/web/outposts")).toBe("Outposts");
    expect(rail([">"])).not.toContain("Status");
    expect(rail([">"])).not.toContain("Platform health");
    expect(section("Admin", ["platform:read"])).toContain("Platform health");
    expect(section("Admin", ["outpost:read"])).not.toContain("Platform health");
    expect(section("Admin", ["component:read", "system:read"])).not.toContain("Platform health");
    expect(routeTokens("/web/platform")).toEqual(["platform", "read"]);
  });

  // #3451: the outposts list is fleet-wide (the server lists it only to an
  // outpost read over the whole fleet), so an outpost read held at some
  // locations neither shows the door nor opens the page, which names the
  // permission and that it must reach the whole fleet.
  it("shows Audit, and opens its page, only for an audit read over the whole fleet", () => {
    expect(section("Admin", ["audit:read:admin"])).toContain("Audit");
    expect(section("Admin", ["audit:read:admin"], [])).not.toContain("Audit");
    // A wide grant of another role does not make up for it.
    expect(section("Admin", ["audit:read:admin", "*:read"], ["*:read"])).not.toContain("Audit");
    expect(routeAllowed("/web/audit", navAllow(meWith(["audit:read:admin"])))).toBe(true);
    expect(routeAllowed("/web/audit", navAllow(meWith(["audit:read:admin"], [])))).toBe(false);
  });

  // #4232: the pages about people follow the audit log's rule.
  it("shows Users and User groups, and opens their pages, only for their admin read over the whole fleet", () => {
    for (const [label, path, perm] of [["Users", "/web/users", "user:read:admin"], ["User groups", "/web/user-groups", "user_group:read:admin"]]) {
      expect(section("Admin", [perm])).toContain(label);
      expect(section("Admin", [perm], [])).not.toContain(label);
      expect(section("Admin", [perm, "*:read"], ["*:read"])).not.toContain(label);
      expect(routeAllowed(path, navAllow(meWith([perm])))).toBe(true);
      expect(routeAllowed(path, navAllow(meWith([perm], [])))).toBe(false);
      expect(routeFleet(path)).toBe(true);
    }
  });

  it("shows Outposts, and opens its page, only for an outpost read over the whole fleet", () => {
    expect(section("Admin", ["outpost:read"], [])).not.toContain("Outposts");
    expect(section("Admin", ["outpost:read"], ["outpost:read"])).toContain("Outposts");
    expect(routeAllowed("/web/outposts", navAllow(meWith(["outpost:read"], [])))).toBe(false);
    expect(routeAllowed("/web/outposts/abc", navAllow(meWith(["outpost:read"], [])))).toBe(false);
    expect(routeAllowed("/web/outposts", navAllow(meWith(["outpost:read"])))).toBe(true);
    expect(routeNeeds("/web/outposts")).toEqual(["outpost:read"]);
    expect(routeFleet("/web/outposts")).toBe(true);
    expect(routeFleet("/web/locations")).toBe(false);
    expect(routeAllowed("/web/locations", navAllow(meWith(["location:read"], [])))).toBe(true);
  });

  // One name (#2446): the sidebar door, the top bar's section and the page's own
  // heading are the same string, and the old one-word door is gone.
  it("names the Platform health page once, in the door, the top bar and the heading", () => {
    expect(PLATFORM_HEALTH_NAME).toBe("Platform health");
    expect(lookupNav("/web/platform").label).toBe(PLATFORM_HEALTH_NAME);
    expect(sectionLabel("/web/platform")).toBe(PLATFORM_HEALTH_NAME);
    const labels = Object.values(navByPath).map((m) => m.label);
    expect(labels).not.toContain("Status");
    expect(labels.filter((l) => l === PLATFORM_HEALTH_NAME)).toHaveLength(1);
  });

  // Every sidebar tab is one word (#1767): a group, a leaf, and a group's child.
  // A tab needing two words is a sign it names a page rather than a door.
  // User groups is the one exception: IAM gave up the bare word group (ADR-2036)
  // and no single word names a set of users without colliding with the fleet's.
  // Platform health is the other (ADR-2446): the page's own name beats the bare
  // "Status", which the top bar and the heading had to be taught to share.
  it("labels every sidebar tab with one word", () => {
    const labels = navItems.flatMap((i) => [i.label, ...(i.children ?? []).map((c) => c.label)]);
    expect(labels.filter((l) => /\s/.test(l) && l !== "User groups" && l !== PLATFORM_HEALTH_NAME)).toEqual([]);
  });

  it("on the real nav, a user who can read none of the fleet kinds loses Explore but keeps Outposts", () => {
    const out = filterNav(navItems, (tokens) => !["location", "system", "component"].includes(tokens[0]));
    expect(out.map((i) => i.label)).not.toContain("Explore");
    // gated on outpost:read, which this filter allows
    expect(out.find((i) => i.label === "Admin")!.children!.map((c) => c.label)).toContain("Outposts");
  });

  // The owner regression (owner's only grant is the `>` tail): every gated tab must
  // return, driven through the real can() the sidebar uses.
  it("restores every Admin tab for the owner (`>`)", () => {
    expect(section("Admin", [">"])).toContain("Users");
    expect(section("Admin", [">"])).toContain("Roles");
    expect(section("Admin", [">"])).toContain("Audit");
  });

  // The Audit tab is gated on the admin tier, not a bare read: a viewer whose
  // `*:read` the server 403s at the 3-token audit route must not see the tab, while
  // an explicit `audit:read:admin` (admin) and `>` (owner) do.
  it("gates Audit on the admin tier, matching the server's audit:read:admin route", () => {
    expect(section("Admin", ["*:read"])).not.toContain("Audit");
    expect(section("Admin", ["audit:read:admin"])).toContain("Audit");
    expect(section("Admin", [">"])).toContain("Audit");
  });

  // The Users, Roles, and User groups directories are admin-tier reads
  // (<resource>:read:admin), matching the server routes: a viewer's *:read cannot
  // reach them, while admin's explicit read:admin grants (and owner's >) do.
  it("hides Users, Roles, and User groups from a *:read user, keeps them for admin", () => {
    const floor = section("Admin", ["*:read"]);
    expect(floor).not.toContain("Users");
    expect(floor).not.toContain("Roles");
    expect(floor).not.toContain("User groups");
    const adm = section("Admin", ["user:read:admin", "role:read:admin", "user_group:read:admin"]);
    expect(adm).toContain("Users");
    expect(adm).toContain("Roles");
    expect(adm).toContain("User groups");
  });

  // Secrets is a sensitive resource: the server takes secret off the *:read floor,
  // so a viewer whose only grant is *:read does not read secrets and must not see
  // the tab, while an operator holding a literal secret:read (and owner's `>`) does.
  // Secrets lives under the Values group.
  it("hides Secrets from a *:read viewer, keeps it for an explicit secret:read and owner", () => {
    expect(section("Values", ["*:read"])).not.toContain("Secrets");
    expect(section("Values", ["*:*"])).not.toContain("Secrets");
    expect(section("Values", ["secret:read"])).toContain("Secrets");
    expect(section("Values", ["secret:read,reveal,create,update"])).toContain("Secrets");
    expect(section("Values", [">"])).toContain("Secrets");
  });

  // The Catalog rail entry is ungated (the browse page permission-filters its
  // own rows), so every user keeps it, floor viewer included. The #598
  // guarantee moved with the gates: what a floor viewer must not reach is the
  // /secret-types ROUTE, and that gate now lives in the off-rail map (asserted
  // under routeTokens below), not a rail child.
  it("keeps the single Catalog entry for every user, floor viewer included", () => {
    expect(rail(["*:read"])).toContain("Catalog");
    expect(rail([])).toContain("Catalog");
    expect(rail([">"])).toContain("Catalog");
  });
});

// can mirrors the server's Allows, including the sensitive-resource set: a bare `*`
// does not reach a sensitive resource in either the direct match or the :read floor,
// but a literal grant, a resource wildcard, and owner's `>` do. Mirrors
// internal/rbac/rbac_test.go so the console hides exactly what the server denies.
describe("can (sensitive resources)", () => {
  const me = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, permissions, grants: [] });
  it("keeps secret off the bare * wildcard but honors literal, resource-wildcard, and owner grants", () => {
    expect(can(me(["*:read"]), "secret", "read")).toBe(false);
    expect(can(me(["*:*"]), "secret", "read")).toBe(false);
    expect(can(me(["secret:read"]), "secret", "read")).toBe(true);
    expect(can(me(["secret:reveal"]), "secret", "read")).toBe(true); // the :read floor
    expect(can(me(["secret:*"]), "secret", "read")).toBe(true);
    expect(can(me([">"]), "secret", "read")).toBe(true);
    // A non-sensitive resource still floors on *:read.
    expect(can(me(["*:read"]), "variable", "read")).toBe(true);
    // A 2-token secret:* cannot reach the admin tier; secret:> does.
    expect(can(me(["secret:*"]), "secret", "reveal", "admin")).toBe(false);
    expect(can(me(["secret:>"]), "secret", "reveal", "admin")).toBe(true);
  });
});

// routeTokens is the route guard's half of the same map that hides the sidebar
// button: a gated route returns the permission it needs, an ungated one returns
// null (always reachable), and a detail route inherits its section's gate.
describe("routeTokens", () => {
  it("returns the permission a gated route requires", () => {
    expect(routeTokens("/web/locations")).toEqual(["location", "read"]);
    expect(routeTokens("/web/components")).toEqual(["component", "read"]);
    expect(routeTokens("/web/systems")).toEqual(["system", "read"]);
    expect(routeTokens("/web/users")).toEqual(["user", "read", "admin"]);
    expect(routeTokens("/web/roles")).toEqual(["role", "read", "admin"]);
    expect(routeTokens("/web/user-groups")).toEqual(["user_group", "read", "admin"]);
    expect(routeTokens("/web/secrets")).toEqual(["secret", "read"]);
    expect(routeTokens("/web/audit")).toEqual(["audit", "read", "admin"]); // the admin tier
    // The split catalogs (#598): each page's URL carries its own gate, and
    // /secret-types requires the same secret resource its API route stamps, so
    // the route guard blocks a floor viewer from the URL the sidebar hid.
    expect(routeTokens("/web/location-types")).toEqual(["location_type", "read"]);
    expect(routeTokens("/web/secret-types")).toEqual(["secret", "read"]);
  });
  it("inherits a section's gate on its detail route (longest prefix)", () => {
    expect(routeTokens("/web/locations/hq")).toEqual(["location", "read"]);
    expect(routeTokens("/web/components/cmp_9f2")).toEqual(["component", "read"]);
  });
  it("returns null for an ungated route (Home, Profile, the stubs)", () => {
    expect(routeTokens("/web/")).toBeNull();
    expect(routeTokens("/web/profile")).toBeNull();
    expect(routeTokens("/web/dashboards")).toBeNull(); // a not-yet-built stub
  });
  // The inbox and a person's own subscriptions (#1355) are self-scoped pages
  // off the rail: ungated at the route (each page gates its own reads and
  // writes on the notification permissions), labelled in the top bar.
  it("labels the inbox and the subscriptions page, and leaves both ungated at the route", () => {
    expect(sectionLabel("/web/inbox")).toBe("Inbox");
    expect(sectionLabel("/web/profile/subscriptions")).toBe("Profile · Alarm subscriptions");
    expect(routeTokens("/web/inbox")).toBeNull();
    expect(routeTokens("/web/profile/subscriptions")).toBeNull();
  });
  it("gates exactly what the sidebar hides: routeTokens is set iff the nav entry has a resource/perm", () => {
    // Every gated nav child's route resolves to a permission; a resource-less stub does not.
    const admin = navItems.find((i) => i.label === "Admin")!;
    for (const c of admin.children!) {
      const need = routeTokens(`/web${c.path}`);
      if (c.resource || c.perm) expect(need).not.toBeNull();
      else expect(need).toBeNull();
    }
  });
});

describe("nav IA rework", () => {
  it("keeps the operator-set values under Values and the re-homed index routes gated off-rail", () => {
    expect(section("Values", [">"])).toEqual(["Variables", "Secrets", "Files"]);
    // The old index URLs redirect into the fleet's list face, but their detail
    // routes remain, so the gates and top-bar identities must survive the move.
    expect(routeTokens("/web/locations")).toEqual(["location", "read"]);
    expect(routeTokens("/web/systems")).toEqual(["system", "read"]);
    expect(routeTokens("/web/components")).toEqual(["component", "read"]);
    expect(sectionLabel("/web/locations/00000000-0000-4000-8000-000000000000")).toBe("Locations");
    expect(sectionLabel("/web/systems/00000000-0000-4000-8000-000000000000")).toBe("Systems");
  });

  it("renames the Settings group to Admin and drops the Settings label", () => {
    const labels = filterNav(navItems, () => true).map((i) => i.label);
    expect(labels).toContain("Admin");
    expect(labels).not.toContain("Settings");
  });

  it("keeps governance plus Settings under Admin for an owner", () => {
    expect(section("Admin", [">"])).toEqual(["Users", "Roles", "User groups", "Audit", "Approvals", "Outposts", "Platform health", "Settings"]);
  });

  it("shows a bare *:read viewer only Outposts under Admin: settings:read is sensitive (#2442)", () => {
    expect(section("Admin", ["*:read"])).toEqual(["Outposts"]);
    expect(section("Admin", ["*:read", "platform:read"])).toContain("Platform health");
    expect(section("Admin", ["settings:read"])).toContain("Settings");
    expect(routeTokens("/web/settings")).toEqual(["settings", "read"]);
  });

  // The guard (#2442): an entry with no gate must say so on purpose. A new nav
  // entry that forgets its permission fails here instead of shipping a door every
  // signed-in person sees and the server then refuses.
  it("declares a permission, a resource, or public on every nav entry", () => {
    type Gate = { label: string; perm?: string; resource?: string; anyResource?: string[]; public?: boolean; children?: Gate[] };
    const leaves = (xs: Gate[]): Gate[] => xs.flatMap((x) => (x.children ? leaves(x.children) : [x]));
    const ungated = [...leaves(navItems as Gate[]), ...(OFF_RAIL as Gate[])]
      .filter((n) => !n.perm && !n.resource && !n.anyResource && !n.public)
      .map((n) => n.label);
    expect(ungated).toEqual([]);
  });

  it("never marks a public entry as also gated", () => {
    type Gate = { label: string; perm?: string; resource?: string; anyResource?: string[]; public?: boolean; children?: Gate[] };
    const leaves = (xs: Gate[]): Gate[] => xs.flatMap((x) => (x.children ? leaves(x.children) : [x]));
    const both = [...leaves(navItems as Gate[]), ...(OFF_RAIL as Gate[])].filter((n) => n.public && (n.perm || n.resource || n.anyResource));
    expect(both.map((n) => n.label)).toEqual([]);
  });

  it("keeps moved entries' gates and leaves the stubs ungated", () => {
    expect(routeTokens("/web/secrets")).toEqual(["secret", "read"]);
    expect(routeTokens("/web/variables")).toEqual(["variable", "read"]);
    expect(routeTokens("/web/settings")).toEqual(["settings", "read"]);
    expect(routeTokens("/web/outposts")).toEqual(["outpost", "read"]); // outpost directory is live, gated on outpost:read
  });
});

// The Catalog rail collapsed to a single browse entry (the single-surface
// prototype): one live, ungated, resource-less leaf at /catalog, declared the
// same way Home and Explore are. The catalogs left the rail but not the app:
// each keeps its route, its top-bar identity, and its gate through OFF_RAIL.
describe("Catalog single entry", () => {
  const cat = navItems.find((i) => i.label === "Catalog")!;

  it("is a live top-level leaf at /catalog with no children and no gate", () => {
    expect(cat.path).toBe("/catalog");
    expect(cat.live).toBe(true);
    expect(cat.children).toBeUndefined();
    expect(cat.resource).toBeUndefined();
    expect(cat.perm).toBeUndefined();
    expect(routeTokens("/web/catalog")).toBeNull();
  });

  it("keeps every former catalog page reachable off-rail with its gate intact", () => {
    const paths = OFF_RAIL.map((o) => o.path);
    for (const p of ["/products", "/vendors", "/drivers", "/component-types", "/standards", "/system-types", "/location-types", "/secret-types", "/metrics", "/properties", "/event-types", "/command-types", "/tags"]) {
      expect(paths).toContain(p);
    }
    // The gates did not loosen when the rail entries vanished: the sensitive
    // catalog still demands secret:read (#598), the plain one its own read.
    expect(routeTokens("/web/secret-types")).toEqual(["secret", "read"]);
    expect(routeTokens("/web/products")).toEqual(["product", "read"]);
    expect(routeTokens("/web/tags")).toEqual(["tag", "read"]);
  });

  it("labels the off-rail pages by their own catalog word in the top bar", () => {
    expect(sectionLabel("/web/catalog")).toBe("Catalog");
    expect(sectionLabel("/web/location-types")).toBe("Location types");
    expect(sectionLabel("/web/secret-types")).toBe("Secret types");
    expect(sectionLabel("/web/metrics")).toBe("Metrics");
    // A detail route resolves by longest prefix, as before.
    expect(sectionLabel("/web/metrics/temperature-c")).toBe("Metrics");
    // Rail entries are unchanged.
    expect(sectionLabel("/web/components")).toBe("Components");
    expect(sectionLabel("/web/users")).toBe("Users");
  });

  it("keeps every off-rail page's identity for bookmarks and stubs", () => {
    expect(lookupNav("/web/products").label).toBe("Products");
    expect(lookupNav("/web/event-rules").label).toBe("Event rules");
    // An address with no page (a retired stub) reads as not found, never "coming soon".
    expect(lookupNav("/web/log-types").label).toBe("Not found");
  });

  it("keeps the notification types page's identity now it is live (#618)", () => {
    expect(lookupNav("/web/notifications").label).toBe("Notifications");
    expect(lookupNav("/web/notifications").issue).toBeUndefined();
  });

  // The shell is presentation over existing routes: every pre-shell URL keeps
  // its path and its exact gate. The whole catalog-area route set, pinned
  // literally so a route or gate change cannot ride in silently.
  it("pins the full catalog-area route set with its gates (no URL and no gate changed with the shell)", () => {
    const expected: Record<string, string[] | null> = {
      "/catalog": null,
      "/metrics": ["metric_type", "read"],
      "/properties": ["property_type", "read"],
      "/event-types": ["event_type", "read"],
      "/command-types": ["command_type", "read"],
      "/vendors": ["vendor", "read"],
      "/products": ["product", "read"],
      "/drivers": ["driver", "read"],
      "/component-types": ["component_type", "read"],
      "/standards": ["standard", "read"],
      "/system-types": ["system_type", "read"],
      "/location-types": ["location_type", "read"],
      "/secret-types": ["secret", "read"],
      "/tags": ["tag", "read"],
      "/event-rules": ["rule", "read"],
      "/calc-rules": ["rule", "read"],
      "/severity-levels": ["severity_level", "read"],
      "/schedules": ["schedule", "read"],
      "/notifications": ["notification_type", "read"],
      "/correlation-rules": ["rule", "read"],
      "/action-rules": ["rule", "read"],
      "/notification-targets": ["notification_target", "read"],
      "/templates": ["template", "read"],
      // The re-homed index routes (#798): off the rail, gates unchanged.
      "/components": ["component", "read"],
      "/systems": ["system", "read"],
      "/locations": ["location", "read"],
      // Capacity (#3281), reached from Platform health: off the rail, gated as it is.
      "/platform/capacity": ["platform", "read"],
    };
    for (const [path, need] of Object.entries(expected)) {
      expect(routeTokens(`/web${path}`), path).toEqual(need);
    }
    // The set is complete: every off-rail page is accounted for above.
    for (const o of OFF_RAIL) expect(Object.keys(expected), o.path).toContain(o.path);
  });
});

describe("nav paths bind to routes (#608)", () => {
  it("has no door to an unbuilt page: every rail entry is live (#2445)", () => {
    const entries: { label: string; live?: boolean }[] = navItems.flatMap((i): { label: string; live?: boolean }[] => (i.children?.length ? i.children : [i]));
    for (const e of entries) expect(e.live, `${e.label} has a rail entry but no page`).toBe(true);
    const labels = entries.map((e) => e.label);
    for (const gone of ["Dashboards", "Learn", "Declared"]) expect(labels).not.toContain(gone);
  });

  it("keeps the off-rail /templates page its identity, live and gated on template:read (#1329)", () => {
    expect(lookupNav("/web/templates").label).toBe("Templates");
    expect(sectionLabel("/web/templates")).toBe("Templates");
    expect(routeTokens("/web/templates")).toEqual(["template", "read"]);
    // A location type is not a template kind: the hint never said so again.
    expect(lookupNav("/web/templates").hint).not.toMatch(/location type/);
  });
});

describe("the fleet rail entry (#633)", () => {
  it("is a live top-level leaf gated on the fleet kinds it draws", () => {
    const entry = navItems.find((n) => n.label === "Explore");
    expect(entry?.live).toBe(true);
    expect(entry?.path).toBe("/explore");
    expect(entry?.children).toBeUndefined();
    // The single-gate view of the any-of door (#798): the first alternative.
    expect(routeTokens("/web/explore")).toEqual(["location", "read"]);
  });

  it("stays for any fleet-kind reader, like the sidebar promises (#798)", () => {
    expect(rail(["location:read"])).toContain("Explore");
    expect(rail(["component:read"])).toContain("Explore");
    expect(rail(["outpost:read"])).not.toContain("Explore");
  });
});

// The fleet door is an any-of gate (#798 review): the one entry replaced three
// sidebar entries with three different resources, so it must open for a
// user who can read ANY of them, or a system-only reader would lose the
// systems index entirely. The faces inside permission-filter themselves.
describe("the fleet any-of gate", () => {
  it("opens for location, system, or component read alone, closes for none", () => {
    for (const r of ["location", "system", "component"]) {
      expect(routeAllowed("/web/explore", (t) => t[0] === r), r).toBe(true);
    }
    expect(routeAllowed("/web/explore", (t) => t[0] === "outpost")).toBe(false);
  });

  it("keeps simple gates exact through the same door", () => {
    expect(routeAllowed("/web/audit", (t) => t.join(":") === "audit:read:admin")).toBe(true);
    expect(routeAllowed("/web/audit", () => false)).toBe(false);
    expect(routeAllowed("/web/", () => false)).toBe(true);
    expect(routeAllowed(`/web/systems/${"00000000-0000-4000-8000-000000000000"}`, (t) => t[0] === "system")).toBe(true);
    expect(routeAllowed(`/web/systems/${"00000000-0000-4000-8000-000000000000"}`, (t) => t[0] === "location")).toBe(false);
  });

  it("keeps Explore in the rail for a system-only reader and drops it for neither", () => {
    expect(filterNav(navItems, (t) => t[0] === "system").map((i) => i.label)).toContain("Explore");
    expect(filterNav(navItems, (t) => t[0] === "outpost").map((i) => i.label)).not.toContain("Explore");
  });
});

describe("filterWhen", () => {
  it("hides the Simulation door until a simulator is connected, while its route stays gated and reachable (#890)", () => {
    const labels = (holds: boolean) => filterWhen(filterNav(navItems, () => true), () => holds).map((i) => i.label);
    expect(labels(false)).not.toContain("Simulation");
    expect(labels(true)).toContain("Simulation");
    expect(routeTokens("/simulation")).toEqual(["simulation", "read"]);
  });
});

// Hints on pathless groups (Values, Admin) are never rendered: the sidebar
// shows the group's label only, and navByPath only indexes items with a path
// (so nothing reads them). Items with a path carry hints because
// the top bar and tests read them through lookupNav.
describe("nav hints (#2106)", () => {
  it("pathless group items carry no hint (they cannot reach navByPath )", () => {
    const pathless = navItems.filter((i) => !i.path);
    for (const item of pathless) {
      expect(item.hint, `${item.label} has no path and must have no hint`).toBeUndefined();
    }
  });

  it("every item with a path carries a hint (live pages document it)", () => {
    for (const item of navItems) {
      if (!item.path) continue;
      expect(item.hint, `${item.label} has a path and must carry a hint`).toBeTruthy();
    }
    for (const item of navItems) {
      for (const child of item.children ?? []) {
        expect(child.hint, `${item.label} > ${child.label} must carry a hint`).toBeTruthy();
      }
    }
  });
});

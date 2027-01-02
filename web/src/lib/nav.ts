import type { Component } from "solid-js";
import * as Icons from "../components/icons";
import { can, canFleet, type Me } from "./auth";

// The operator console IA, from the "Omniglass Console" design. Routes are flat
// and identity-based (a page addresses its entity, never its menu cluster); the
// sidebar groups them for browsing. `live` marks a route backed by a real page;
// an entry exists only for a page that is built (nothing in the console says "soon").
export type NavChild = {
  label: string;
  path: string;
  hint: string;
  live?: boolean;
  issue?: number; // tracking issue, when an entry carries one
  // The authorization resource this tab needs to read. When set, the sidebar hides
  // the tab from a user without <resource>:read. Set it when the entity goes
  // live (its server route already gates on the same resource); leave unset while
  // the section has no gate.
  resource?: string;
  // The exact permission a sensitive tab requires, as a topic string, for when a
  // bare <resource>:read does not describe the route's gate (the audit route
  // requires the admin tier `audit:read:admin`). Takes precedence over `resource`,
  // so the sidebar hides the tab from exactly whoever the server would 403.
  perm?: string;
  // The gate must be held over the whole fleet, not only at some locations,
  // because the page lists something fleet-wide the server shows only to such
  // a grant (#3451: the outposts list). A grant at some locations neither
  // shows the door nor opens the route.
  fleet?: boolean;
  // The section this entry sits under inside its group. A section is named for
  // the fleet noun it serves; the entry keeps the catalog's own word (and where
  // the catalog's only word is "type", the entry is Types). The sidebar renders
  // a section header as a non-folding label before each run of children sharing a
  // section, never as a collapsible fold; filterNav still judges each entry on
  // its own gate, so a section whose entries are all hidden loses its header too.
  section?: string;
  // An explicit "no gate": every signed-in person may open this entry. Set it on
  // purpose (a stub whose "soon" door stays visible, an entry that filters its own
  // contents); nav.test.ts fails an entry that declares no gate and is not public,
  // so a new door cannot ship ungated by omission (#2442).
  public?: boolean;
};

export type NavItem = {
  label: string;
  icon: Component<{ size?: number }>;
  hint?: string;
  path?: string;
  live?: boolean;
  issue?: number;
  resource?: string;
  perm?: string;
  // The gate must be held over the whole fleet, not only at some locations,
  // because the page lists something fleet-wide the server shows only to such
  // a grant (#3451: the outposts list). A grant at some locations neither
  // shows the door nor opens the route.
  fleet?: boolean;
  // An any-of gate: the entry (and its route) opens for a user who can
  // read ANY of these resources. For the one entry that replaced several
  // sidebar doors (#798: Fleet swallowed the Components/Systems/Locations
  // entries), a single resource would silently lock a reader of only one kind
  // out of the whole page; the faces inside permission-filter themselves.
  anyResource?: string[];
  public?: boolean; // see NavChild.public
  // A runtime condition the entry also waits on, beyond its permission: the
  // sidebar shows the entry only while the condition holds (filterWhen). The
  // route itself stays registered and gated as usual, so a bookmark still
  // resolves; only the door hides. "simulator" is a simulator connected to the
  // server (GET /simulation reports connected).
  when?: NavCondition;
  children?: NavChild[];
};

export type NavCondition = "simulator";

// The one name of the Platform health page: its sidebar door, its top bar
// section and its page heading all read this (#2446).
export const PLATFORM_HEALTH_NAME = "Platform health";

export const navItems: NavItem[] = [
  { label: "Home", path: "/", icon: Icons.Home, live: true, public: true, hint: "Your environment at a glance, and what needs attention right now." },
  // Explore (#826): the sidebar's one door into the fleet ("fleet" stays the
  // noun, ADR-0122), the outline of locations (#861). It
  // replaced the Fleet entry and the Explore stub once reserved for a data
  // explorer, which takes a later name. Gated like the location tree it draws;
  // the projection scopes each tier on its own read underneath.
  { label: "Explore", path: "/explore", icon: Icons.Compass, live: true, anyResource: ["location", "system", "component"], hint: "Every location in the fleet, the systems that sit there, and what is in them." },
  { label: "Alarms", path: "/alarms", icon: Icons.Bell, live: true, anyResource: ["component"], hint: "What is firing now across the fleet: acknowledge, snooze, or hand one to omnibot." },
  // The fleet has ONE door (#798, the reconciliation ruled on the #795 review):
  // the old fleet group dissolved into the entry above, whose outline lists
  // every location, system and component, and the old index URLs redirect
  // there. Their detail view routes, gates, and top-bar identities
  // survive through OFF_RAIL below, the same move the catalogs made
  // (#608). Outposts is infrastructure, not part of the fleet; setting one up is
  // administration, so its door is under Admin below (#1767).
  // Simulation (#890): the simulated fleet a simulator beside an outpost serves,
  // its live hits, impairments and each component's API surface. A lab and demo
  // surface, so its door shows only while a simulator is connected.
  { label: "Simulation", path: "/simulation", icon: Icons.FlaskConical, live: true, resource: "simulation", when: "simulator", hint: "The simulated components a simulator serves beside an outpost: the hits collection lands on them, what is broken, and each one's API surface." },
  {
    label: "Values", icon: Icons.Sliders,
    children: [
      { label: "Variables", path: "/variables", live: true, resource: "variable", hint: "Free interpolated values (macros), resolved down the scope cascade." },
      { label: "Secrets", path: "/secrets", live: true, resource: "secret", hint: "Shared component and platform credentials, resolved down the scope cascade." },
      // Files are operator-uploaded content, not a cascaded value: a flat, tenant-wide
      // store of opaque bytes kept beside the fleet. It sits in Values as the
      // non-cascading member (deliberately off the exclusive arc).
      { label: "Files", path: "/files", live: true, resource: "file", hint: "Firmware images, config dumps, runbooks, and captures kept with the fleet, deduplicated and searchable." },
    ],
  },
  // Catalog is a single live entry opening the catalog area: a layout shell
  // (CatalogShell) whose subrail navigates between the catalogs' own routed
  // pages, with the /catalog Overview as its landing. Ungated like Home: the
  // subrail and the Overview permission-filter their entries (and count queries)
  // with the same can() this rail uses, so a floor viewer opens it and sees
  // exactly the catalogs it may read, while each catalog page keeps its own
  // route-guard gate. The per-catalog pages stay declared off-rail (OFF_RAIL
  // below): that carries their top-bar identity and their route-guard gates.
  { label: "Catalog", path: "/catalog", icon: Icons.Layers, live: true, public: true, hint: "Everything the fleet is typed by: every catalog, browsable in one place." },
  {
    label: "Admin", icon: Icons.Settings,
    children: [
      { label: "Users", path: "/users", live: true, perm: "user:read:admin", fleet: true, hint: "People and machine users: status, grants, and tokens." },
      { label: "Roles", path: "/roles", live: true, perm: "role:read:admin", hint: "What each role grants and inherits. Roles come from the seed: you cannot add or edit one here." },
      { label: "User groups", path: "/user-groups", live: true, perm: "user_group:read:admin", fleet: true, hint: "User groups: membership and the grants members inherit." },
      { label: "Audit", path: "/audit", live: true, perm: "audit:read:admin", fleet: true, hint: "The audit trail of every privileged action and sign-in." },
      // The approvals inbox (#3761): what waits for someone who may approve it. Its items are
      // about services' records. Someone who may update either side of a proposed link sees it.
      { label: "Approvals", path: "/approvals", live: true, perm: "component:update", hint: "Changes that wait for someone who may approve them: what the driver's match found for a service's records." },
      // Outposts and Platform health (#1644) are administration: enrolling an outpost
      // is an admin's job, and whether Omniglass itself is well is read off the
      // platform components every outpost and server already has. Both sit here
      // (#1767), Outposts behind outpost:read, Platform health behind platform:read.
      // The door, the top bar and the page heading all say "Platform health"
      // (#2446): one name, not the one-word "Status" the door wore before.
      { label: "Outposts", path: "/outposts", live: true, resource: "outpost", fleet: true, hint: "Collection daemons: their health, enrollment, and the collection tasks assigned to each." },
      { label: "Platform health", path: "/platform", live: true, resource: "platform", hint: "Whether Omniglass itself is well: the build running, how long it has been up, and each outpost's check-in, schedule and command queue." },
      { label: "Settings", path: "/settings", live: true, resource: "settings", hint: "Platform preferences resolved down the cascade: the theme, defaults, and keybindings, each with its provenance and lock state." },
    ],
  },
];

// NavAllow answers whether the user holds a gate's permission tokens; with
// fleet set, the permission must be held over the whole fleet.
export type NavAllow = (tokens: string[], fleet?: boolean) => boolean;

// navAllow is the one NavAllow every surface uses (the sidebar, the route
// guard, the command palette), so a fleet-wide gate is judged the same way on
// each: canFleet for a fleet gate, can otherwise.
export function navAllow(me: Me | null | undefined): NavAllow {
  return (tokens, fleet) => (fleet ? canFleet(me, ...tokens) : can(me, ...tokens));
}

// filterNav drops the tabs a user cannot reach: an ungated leaf is always
// kept; a gated leaf is kept only when `allow` passes its required permission
// tokens (an explicit `perm`, else `<resource>:read`); a group is kept only if it
// has at least one kept child (with its children filtered). The server gates the
// route regardless; this hides what the caller cannot use. `allow` takes the token
// path so a sensitive tab can require a deeper tier (e.g. `audit:read:admin`).
export function filterNav(items: NavItem[], allow: NavAllow): NavItem[] {
  const ok = (n: { resource?: string; perm?: string; anyResource?: string[]; fleet?: boolean }) =>
    n.anyResource
      ? n.anyResource.some((r) => allow([r, "read"], n.fleet))
      : n.perm
        ? allow(n.perm.split(":"), n.fleet)
        : !n.resource || allow([n.resource, "read"], n.fleet);
  const out: NavItem[] = [];
  for (const item of items) {
    if (item.children) {
      const children = item.children.filter(ok);
      if (children.length) out.push({ ...item, children });
    } else if (ok(item)) {
      out.push(item);
    }
  }
  return out;
}

// filterWhen drops the entries whose runtime condition does not hold. Separate
// from filterNav because a condition is not a permission: the route guard reads
// permissions only, so a hidden-by-condition entry's address still resolves.
export function filterWhen(items: NavItem[], holds: (c: NavCondition) => boolean): NavItem[] {
  return items.filter((i) => !i.when || holds(i.when));
}

// Off-rail pages: routed surfaces with no rail entry of their own. The Catalog
// rail collapsed to the single /catalog entry (the shell's subrail navigates
// the catalogs now), but every catalog keeps its own routed page (where the
// create and edit surfaces live), its identity in the top bar, and its
// permission gate in the route guard, all declared here.
// /templates set the precedent when it left the rail (#608). Each entry's
// resource/perm feeds navPerms exactly as a rail entry's would, so collapsing
// the rail loosened no gate: /secret-types still demands secret:read. A
// page's tracking issue, when it has one, rides here too.
export const OFF_RAIL: { path: string; label: string; hint: string; resource?: string; perm?: string; issue?: number; public?: boolean }[] = [
  // The fleet kinds (#798, #861): Explore's outline lists them and each bare
  // URL redirects there, but the detail view routes (/locations/{id} and
  // friends) still resolve identity and gate here.
  { path: "/components", label: "Components", resource: "component", hint: "A component's detail view: its declared values, properties, and tags. Endpoints are a panel on the component." },
  { path: "/systems", label: "Systems", resource: "system", hint: "A system's detail view: its standard, slots, health, and the components that make it up." },
  { path: "/locations", label: "Locations", resource: "location", hint: "A location's detail view: where it sits, what it holds, and the systems placed there." },
  { path: "/products", label: "Products", resource: "product", hint: "A concrete SKU: a vendor's product, its driver, kind, and the component type it is classified under." },
  { path: "/vendors", label: "Vendors", resource: "vendor", hint: "The organizations behind products: manufacturers, integrators, developers." },
  { path: "/drivers", label: "Drivers", resource: "driver", hint: "The implementations that get, emit, and set a product's signals." },
  { path: "/component-types", label: "Component types", resource: "component_type", hint: "The component type catalog: display, projector, mic, and your own, each carrying the icon, stem, and abbreviation its products inherit." },
  { path: "/standards", label: "Standards", resource: "standard", hint: "The contracts a system is built to, each declaring the properties every conforming system exposes." },
  { path: "/system-types", label: "System types", resource: "system_type", hint: "The system type catalog: what a system is for (meeting, teaching, signage), each carrying the icon, stem, and abbreviation its systems inherit." },
  { path: "/location-types", label: "Location types", resource: "location_type", hint: "The location classifier catalog: the shipped types and your own, and where each may sit." },
  { path: "/secret-types", label: "Secret types", resource: "secret", hint: "The shapes a secret can take, read-only reference data that ships with Omniglass." },
  { path: "/metrics", label: "Metrics", resource: "metric_type", hint: "The numeric signal catalog: the canonical series a sample measures, each carrying its unit and precision." },
  { path: "/properties", label: "Properties", resource: "property_type", hint: "The categorical signal catalog: the canonical properties a sample observes and a product contract declares." },
  { path: "/event-types", label: "Events", resource: "event_type", hint: "The occurrence catalog: the discrete happenings an event is typed by." },
  { path: "/command-types", label: "Commands", resource: "command_type", hint: "The do catalog: what a component can be told, with a target and a settle window." },
  { path: "/tags", label: "Tags", resource: "tag", hint: "The governed tag key vocabulary applied across the fleet." },
  { path: "/event-rules", label: "Event rules", resource: "rule", hint: "The event rules, on components and on systems: what each one reads (a key, or a standard's slots together), when it opens and clears an alarm, and what it holds open right now." },
  { path: "/calc-rules", label: "Calc rules", resource: "rule", hint: "The calc rules: what each derives a value from, how it folds its inputs, and what it last computed on each owner." },
  { path: "/schedules", label: "Schedules", resource: "schedule", hint: "The schedules: a time zone, the hours of each weekday and the dates that differ." },
  { path: "/severity-levels", label: "Severity levels", resource: "severity_level", hint: "The severity levels: how bad an alarm is, ranked, each with its color and whether it takes its component out." },
  { path: "/notifications", label: "Notifications", resource: "notification_type", hint: "The notification types: what a message about an alarm says, as a subject and a text, previewed against a real alarm." },
  { path: "/correlation-rules", label: "Correlation rules", resource: "rule", hint: "The correlation rules: which alarm can cause which, across a connection, so the alarms group under the cause." },
  { path: "/action-rules", label: "Action rules", resource: "rule", hint: "The action rules: when a message about an alarm is sent, on which transitions, under which predicate, and to which targets." },
  { path: "/notification-targets", label: "Notification targets", resource: "notification_target", hint: "The notification targets: where a message about an alarm goes, a webhook, a mailbox, a user group or a person. Admin-only." },
  // Capacity (#3281): reached from Platform health, which the sidebar door names.
  { path: "/platform/capacity", label: "Capacity", resource: "platform", hint: "How much load each queue carries, what the deployment forecasts, and how much more it takes." },
  // The template catalog (#1329), live inside the catalog shell: the Systems
  // group's Templates slot opens it. The standard template is the one kind (ADR-3287).
  { path: "/templates", label: "Templates", resource: "template", hint: "Example standards you clone: start a standard of your own from one, then own what you get." },
];

// Flattened title + hint (+ icon + tracking issue) lookup by base-relative path,
// for the top bar and tests. A child inherits its parent group's icon (that is the icon
// the sidebar shows it under), so the placeholder matches the sidebar. A sectioned
// child also carries its group and section labels so the top bar can spell out the
// full address. Off-rail pages keep their identity here too: a bookmark to
// /products must still read "Products", not the anonymous fallback.
export type NavMeta = { label: string; hint: string; issue?: number; icon: Component<{ size?: number }>; group?: string; section?: string };
export const navByPath: Record<string, NavMeta> = (() => {
  const m: Record<string, NavMeta> = {};
  for (const item of navItems) {
    if (item.path) m[item.path] = { label: item.label, hint: item.hint ?? "", issue: item.issue, icon: item.icon };
    for (const child of item.children ?? [])
      m[child.path] = { label: child.label, hint: child.hint, issue: child.issue, icon: item.icon, group: item.label, section: child.section };
  }
  for (const o of OFF_RAIL) m[o.path] = { label: o.label, hint: o.hint, issue: o.issue, icon: Icons.Layers };
  return m;
})();

// The router base; nav paths are base-relative.
const BASE = "/web";
function relative(pathname: string): string {
  const p = pathname.startsWith(BASE) ? pathname.slice(BASE.length) : pathname;
  return p === "" ? "/" : p;
}

export function lookupNav(pathname: string): NavMeta {
  return navByPath[relative(pathname)] ?? { label: "Not found", hint: "That page does not exist in the console.", icon: Icons.Layers };
}

// sectionLabel resolves a pathname to its top-bar section by longest prefix, so
// a detail route (/locations/hq) still resolves to "Locations". A sectioned entry
// spells out its full address (group · section · entry) because a bare label
// would not identify it alone; instanceless today, since no nav child carries a
// section after the shell landed. An unsectioned entry keeps its single label.
export function sectionLabel(pathname: string): string {
  const path = relative(pathname);
  // Profile is reached from the sidebar footer, not a nav item, so it has no
  // navByPath entry; label it explicitly so the top bar reads "Profile". Its
  // subscriptions page (#1355) reads as an address within it, and the inbox,
  // reached from the top bar's bell, labels itself the same way.
  if (path === "/profile") return "Profile";
  if (path === "/profile/subscriptions") return "Profile · Alarm subscriptions";
  if (path === "/inbox") return "Inbox";
  let label = "";
  let best = -1;
  for (const [p, meta] of Object.entries(navByPath)) {
    const hit = p === "/" ? path === "/" : path === p || path.startsWith(`${p}/`);
    if (hit && p.length > best) {
      label = meta.section ? `${meta.group} · ${meta.section} · ${meta.label}` : meta.label;
      best = p.length;
    }
  }
  return label;
}

// sectionTrail is sectionLabel without its last entry: the group and section a
// page sits in, for the top bar of a page whose own header carries the title.
// An unsectioned entry under a nav group falls back to that group, so the bar
// still says where you are (Admin) without repeating the title.
export function sectionTrail(pathname: string): string {
  const label = sectionLabel(pathname);
  const i = label.lastIndexOf(" · ");
  if (i >= 0) return label.slice(0, i);
  const path = relative(pathname);
  let group = "";
  let best = -1;
  for (const [p, meta] of Object.entries(navByPath)) {
    const hit = p === "/" ? path === "/" : path === p || path.startsWith(`${p}/`);
    if (hit && p.length > best) {
      group = meta.group ?? "";
      best = p.length;
    }
  }
  return group;
}

// RouteGate is a route's gate: its alternatives (any one opens it) and whether
// the permission must be held over the whole fleet.
type RouteGate = { alts: string[][]; fleet: boolean };

// navPerms maps a gated route path to the permission tokens it requires, from the
// SAME nav config that hides the sidebar button (an explicit `perm`, else
// `<resource>:read`), plus the off-rail pages, whose gates outlive their rail
// entries. An ungated path (Home, Profile) is absent. This is the
// single source both the sidebar (hide the button) and the route guard (block
// the URL) read, so the two can never diverge.
const navPerms: Record<string, RouteGate> = (() => {
  const m: Record<string, RouteGate> = {};
  const add = (n: { path?: string; resource?: string; perm?: string; anyResource?: string[]; fleet?: boolean }) => {
    if (!n.path) return;
    const fleet = !!n.fleet;
    if (n.anyResource) m[n.path] = { alts: n.anyResource.map((r) => [r, "read"]), fleet };
    else if (n.perm) m[n.path] = { alts: [n.perm.split(":")], fleet };
    else if (n.resource) m[n.path] = { alts: [[n.resource, "read"]], fleet };
  };
  for (const item of navItems) {
    add(item);
    for (const child of item.children ?? []) add(child);
  }
  for (const o of OFF_RAIL) add(o);
  return m;
})();

// routeTokens returns the permission a route requires, or null for an ungated
// route (always reachable). It resolves by longest prefix like sectionLabel, so a
// detail route (/locations/hq) inherits its section's gate (/locations). The route
// guard denies a route whose tokens the caller lacks; the server is still the
// authority, this only keeps the console from rendering a page the caller cannot
// use (and, under impersonation, from painting stale cross-user data).
export function routeTokens(pathname: string): string[] | null {
  const gate = routeGate(pathname);
  return gate ? gate.alts[0] : null;
}

// routeFleet says whether a route's permission must be held over the whole
// fleet (#3451), so the denied face can say so.
export function routeFleet(pathname: string): boolean {
  return routeGate(pathname)?.fleet ?? false;
}

// routeAllowed is the guard's question: may this user open this route?
// True for an ungated route; for a gated one, true when `allow` passes ANY of
// the route's alternatives (a simple gate has exactly one). Built on the same
// nav map as routeTokens and the sidebar, so the three cannot diverge.
export function routeAllowed(pathname: string, allow: NavAllow): boolean {
  const gate = routeGate(pathname);
  return !gate || gate.alts.some((t) => allow(t, gate.fleet));
}

// routeNeeds is routeTokens for every alternative, each as its
// <resource>:<action> string (an empty list for an ungated route): what the denied
// face names, so a person reads which permission opens the page.
export function routeNeeds(pathname: string): string[] {
  return (routeGate(pathname)?.alts ?? []).map((t) => t.join(":"));
}

function routeGate(pathname: string): RouteGate | null {
  const path = relative(pathname);
  let gate: RouteGate | null = null;
  let best = -1;
  for (const [p, need] of Object.entries(navPerms)) {
    const hit = path === p || path.startsWith(`${p}/`);
    if (hit && p.length > best) {
      gate = need;
      best = p.length;
    }
  }
  return gate;
}

import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { fireEvent, render, screen, within } from "./testing/render";
import { reply, serve, type Table } from "./testing/server";
import { SignedIn } from "./testing/signed_in";
import { uuidFor } from "./lib/testids";
import type { Me } from "./lib/auth";
import type { JSX } from "@solidjs/web";
import Explore from "./pages/Explore";
import Audit from "./pages/Audit";
import Rules, { ruleBlade } from "./pages/Rules";
import { systemEventRuleBlade } from "./components/SystemEventRule";
import { endpointBlade } from "./components/endpointBlades";
import { BladeEditContext, BladesContext, createBladeController, createEditSlot, type BladeDef } from "./lib/blades";
import { CollectedByDriver, ProductUsedBy } from "./components/CatalogUsage";
import TagAdder from "./components/TagAdder";
import ReachabilityPanel from "./components/ReachabilityPanel";
import ResolutionPanel from "./components/ResolutionPanel";
import PropertiesPanel from "./components/PropertiesPanel";
import ReconciliationPanel from "./components/ReconciliationPanel";
import SlotsPanel from "./components/SlotsPanel";
import SlotEditor from "./components/SlotEditor";
import ContractEditor from "./components/ContractEditor";
import AlarmsPanel from "./components/AlarmsPanel";
import RecentNotifications from "./components/RecentNotifications";
import OccurrenceList from "./components/OccurrenceList";
import ReportedValues from "./components/ReportedValues";
import ReportedEvents from "./components/ReportedEvents";
import EndpointDetail from "./components/EndpointDetail";
import Groups from "./pages/Groups";
import NotificationTargets from "./pages/NotificationTargets";
import { DEFAULT_RANGE } from "./lib/time_range";

// #4444: a smaller list that could not load is named, with a Retry, and no
// number is shown that the page cannot know.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const down = () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502);
const never = () => new Promise<never>(() => {});
const says = () => document.body.textContent ?? "";

async function page(ui: () => JSX.Element, table: Table) {
  const server = serve({ "/auth/me": me, "/severity-levels": { severity_levels: [] }, ...table });
  const view = render(() => <SignedIn>{ui()}</SignedIn>);
  await server.settle();
  return Object.assign(view, { server });
}

const hq = uuidFor("hq");
const platform = uuidFor("platform");
const fleet: Table = {
  "/views/fleet": {
    locations: [{ id: hq, name: "hq", label: "HQ", location_type: "site" }],
    systems: [{ id: platform, name: "omniglass", label: "Omniglass", dots: [{ component: uuidFor("server"), name: "server" }] }],
  },
  "/locations": { locations: [] },
  "/location-types": { location_types: [] },
  "/systems": { systems: [{ id: platform, name: "omniglass", system_type: "platform" }] },
  "/components": { components: [{ id: uuidFor("server"), name: "server", system_id: platform }, { id: uuidFor("cam"), name: "cam", location_id: hq }] },
  "/component-types": { component_types: [] },
  "/products": { products: [] },
  "/standards": { standards: [] },
  "/alarms": { alarms: [] },
  "/tags": { tags: [] },
};

describe("Explore, when one of its smaller lists could not load", () => {
  for (const [path, what] of [
    ["/systems", "systems"],
    ["/locations", "locations"],
    ["/location-types", "location types"],
    ["/standards", "standards"],
    ["/products", "products"],
    ["/component-types", "component types"],
  ] as const) {
    it(`names the ${what}, offers Retry, and drops the message once they load`, async () => {
      window.history.pushState({}, "", "/web/explore");
      const { server } = await page(() => <Explore />, { ...fleet, [path]: down });
      expect(says()).toContain(`Could not load ${what}: the database is down`);
      server.set(path, fleet[path]);
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));
      await server.settle();
      expect(says()).not.toContain("Could not load");
    });
  }

  it("names every failed list in one message with one Retry", async () => {
    window.history.pushState({}, "", "/web/explore");
    await page(() => <Explore />, { ...fleet, "/systems": down, "/products": down, "/components": down });
    expect(says()).toContain("Could not load components, systems and products");
    expect(screen.getAllByRole("button", { name: "Retry" })).toHaveLength(1);
  });

  for (const [when, systems] of [["could not be read", down], ["are still on their way", never]] as const) {
    it(`counts nothing the systems would decide while they ${when}`, async () => {
      window.history.pushState({}, "", "/web/explore");
      await page(() => <Explore />, { ...fleet, "/systems": systems });
      expect(says()).toContain("HQ");
      expect(screen.getByTestId("explore-counts").textContent).not.toMatch(/\d+\s*systems?/);
      expect(says()).not.toMatch(/\d+ components?/);
    });
  }

  it("counts again once the systems load", async () => {
    window.history.pushState({}, "", "/web/explore");
    await page(() => <Explore />, fleet);
    expect(says()).toContain("1 component");
  });
});

describe("Audit", () => {
  const event = { id: "1", ts: "2026-01-01T00:00:00Z", verb: "create", resource: "vendor", channel: "api" };
  const audit = { events: [event], retired_resources: {} };

  it("shows no count before its first answer", async () => {
    window.history.pushState({}, "", "/web/audit");
    serve({ "/auth/me": me, "/severity-levels": { severity_levels: [] }, "/audit-log": never });
    render(() => <SignedIn><Audit /></SignedIn>);
    await screen.findAllByTestId("list-loading-row");
    expect(says()).not.toContain("shown");
  });

  it("shows no count when it could not load, and Retry reads it again", async () => {
    window.history.pushState({}, "", "/web/audit");
    const { server } = await page(() => <Audit />, { "/audit-log": down });
    expect(says()).toContain("Could not load events: the database is down");
    expect(says()).not.toContain("shown");
    expect(says()).not.toContain("No events");
    server.set("/audit-log", audit);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(says()).not.toContain("Could not load");
    expect(says()).toContain("1 shown");
  });
});

describe("a link to one event rule", () => {
  const sys = { id: uuidFor("s"), name: "other", namespace: "local", official: false, enabled: true, slots: [], fire_criteria: { expr: "true" }, clear_criteria: { expr: "false" } };
  const table: Table = {
    "/event-rules": { event_rules: [] },
    "/system-event-rules": { system_event_rules: [sys] },
    "/metric-types": { metric_types: [] },
    "/property-types": { property_types: [] },
    "/event-types": { event_types: [] },
    "/components": { components: [] },
  };

  it("says the rules could not load, not that the rule is not there", async () => {
    window.history.pushState({}, "", "/web/event-rules?open=local/hot");
    await page(() => <Rules />, { ...table, "/event-rules": down });
    expect(says()).toContain("Could not load event rules: the database is down");
    expect(screen.queryByTestId("drawer-miss")).toBeNull();
  });

  it("says it is not there when both reads answered without it", async () => {
    window.history.pushState({}, "", "/web/event-rules?open=local/hot");
    await page(() => <Rules />, table);
    expect(screen.getByTestId("drawer-miss")).toBeInTheDocument();
  });
});

// #4484: a list inside a panel that could not load has a Retry that loads it.
// Still loading, could not load and truly none stay apart.

const panel = async (ui: () => JSX.Element, table: Table) => {
  const server = serve({ "/auth/me": me, "/severity-levels": { severity_levels: [] }, ...table });
  const view = render(() => <SignedIn>{ui()}</SignedIn>);
  await server.settle();
  return Object.assign(view, { server });
};

const failure = (what: string) => screen.queryAllByRole("alert").find((a) => a.textContent?.startsWith(`Could not load ${what}: the database is down`));

async function retry(server: ReturnType<typeof serve>, what: string, path: string, answer: unknown) {
  server.set(path, answer as object);
  fireEvent.click(within(failure(what)!).getByRole("button", { name: "Retry" }));
  await server.settle();
  expect(says()).not.toContain("the database is down");
}

type Panel = { name: string; ui: () => JSX.Element; table: Table; path: string; what: string; none?: string; loading?: string; fail?: Table };

const c = uuidFor("c1");
const eid = uuidFor("e1");
const system = { id: uuidFor("s1"), name: "s1" };
const panels: Panel[] = [
  {
    name: "a component's tags",
    ui: () => <TagAdder kind="component" name="c1" canUpdate canCreateKey={false} />,
    table: { "/components/c1:listTags": { tags: [] }, "/tags": { tags: [] } },
    path: "/components/c1:listTags",
    what: "tags",
    none: "No tags set on this component",
    loading: "Loading…",
  },
  {
    name: "the endpoints under reachability",
    ui: () => <ReachabilityPanel name="c1" />,
    table: { "/components/{name}/reachability": { endpoints: [] } },
    path: "/components/{name}/reachability",
    what: "endpoints",
    none: "No endpoints on this component yet",
    loading: "Loading endpoints…",
  },
  {
    name: "effective values",
    ui: () => <ResolutionPanel component="c1" />,
    table: {
      "/components/{name}/memberships": { memberships: [] },
      "/components/{name}/effective-tags": { tags: [] },
      "/components/{name}/effective-variables": { variables: [] },
      "/components/{name}/effective-secrets": { secrets: [] },
      "/components/{name}/effective-placement": { candidates: [] },
    },
    path: "/components/{name}/effective-variables",
    what: "every value",
    none: "No values reach this component",
    loading: "Loading…",
  },
  {
    name: "properties",
    ui: () => <PropertiesPanel component="c1" />,
    table: { "/components/{name}/properties": { properties: [] }, "/property-types": { property_types: [] } },
    path: "/components/{name}/properties",
    what: "properties",
    none: "Nothing resolves for this component yet",
  },
  {
    name: "reconciliation",
    ui: () => <ReconciliationPanel component="c1" />,
    table: { "/components/{name}/properties": { properties: [] } },
    path: "/components/{name}/properties",
    what: "reconciliation",
    none: "Nothing declared, observed or told yet",
    loading: "Loading reconciliation…",
  },
  {
    name: "a system's slots",
    ui: () => <SlotsPanel system="s1" canUpdate />,
    table: { "/systems/{name}/slots": { slots: [] }, "/components": { components: [] }, "/systems": { systems: [system] }, "/standards": { standards: [] }, "/systems/{name}/health": { slots: [] } },
    path: "/systems/{name}/slots",
    what: "slots",
    none: "No slots yet",
  },
  {
    name: "a standard's slots",
    ui: () => <SlotEditor namespace="local" id="room" official={false} />,
    table: { "/standards/{namespace}/{id}/slots": { slots: [] }, "/component-types": { component_types: [] }, "/products": { products: [] }, "/standards": { standards: [] }, "/property-types": { property_types: [] } },
    path: "/standards/{namespace}/{id}/slots",
    what: "slots",
    none: "This standard declares no slots",
  },
  {
    name: "a contract",
    ui: () => <ContractEditor namespace="local" classifier="product" id="p" official={false} />,
    table: { "/products/{namespace}/{id}/properties": { properties: [] }, "/property-types": { property_types: [] } },
    path: "/products/{namespace}/{id}/properties",
    what: "the contract",
    none: "This product declares no properties",
  },
  {
    name: "a component's alarms",
    ui: () => <AlarmsPanel component="c1" canUpdate={false} />,
    table: { "/components/{name}/alarms": { component: "c1", alarms: [] } },
    path: "/components/{name}/alarms",
    what: "alarms",
    none: "Nothing is wrong here",
  },
  {
    name: "recent notifications",
    ui: () => <RecentNotifications target="ops" hint="h" />,
    table: { "/notifications": { notifications: [] } },
    path: "/notifications",
    what: "notifications",
    none: "Nothing sent yet",
    loading: "Loading…",
  },
  {
    name: "events",
    ui: () => <OccurrenceList kind="events" scope={{ type: "component", name: "c1" }} hint="h" />,
    table: { "/components/{name}/events": { component: "c1", events: [] } },
    path: "/components/{name}/events",
    what: "events",
    none: "No events in",
    loading: "Loading events…",
  },
  {
    name: "what it reported on others, the values",
    ui: () => <ReportedValues component="c1" />,
    table: { "/components/{name}/reported/values": { component: "c1", values: [], total: 0 } },
    path: "/components/{name}/reported/values",
    what: "what it reported on others",
  },
  {
    name: "what it reported on others, the events",
    ui: () => <ReportedEvents component="c1" range={DEFAULT_RANGE} />,
    table: { "/components/{name}/reported/events": { component: "c1", events: [] }, "/components/{name}/reported/logs": { component: "c1", logs: [] } },
    path: "/components/{name}/reported/logs",
    what: "what it reported on others",
  },
];

describe.each(panels)("$name, when it could not load", (p) => {
  it("says so with no word of none, and Retry loads it", async () => {
    const { server } = await panel(p.ui, { ...p.table, [p.path]: down });
    expect(failure(p.what)).toBeDefined();
    if (p.none) expect(says()).not.toContain(p.none);
    await retry(server, p.what, p.path, p.table[p.path]);
    if (p.none) expect(says()).toContain(p.none);
  });

  it.runIf(p.none)("says neither while it is still on its way", async () => {
    await panel(p.ui, { ...p.table, [p.path]: never });
    expect(says()).not.toContain(p.none!);
    expect(says()).not.toContain("Could not load");
    if (p.loading) expect(says()).toContain(p.loading);
  });
});

describe("Retry keeps what was being typed", () => {
  it("in the tag key box", async () => {
    const tags = panels[0];
    const { server } = await panel(tags.ui, { ...tags.table, [tags.path]: down });
    const box = screen.getByPlaceholderText(/Add a tag/) as HTMLInputElement;
    fireEvent.input(box, { target: { value: "own" } });
    await retry(server, "tags", tags.path, { tags: [] });
    expect(screen.getByPlaceholderText(/Add a tag/)).toBe(box);
    expect(box.value).toBe("own");
  });
});

describe("a user group's lists", () => {
  const gid = uuidFor("g1");
  const group = { id: gid, name: "crew", label: "Crew" };
  const table: Table = {
    "/auth/status": { bootstrapped: true, lab: false, guest_enabled: false, sso_providers: ["default"] },
    "/user-groups": { groups: [group] },
    "/user-groups/{group}": group,
    "/user-groups/{group}/members": { members: [] },
    "/user-groups/{group}/grants": { grants: [] },
    "/user-groups/{group}/idp-mappings": { mappings: [] },
    "/users": { users: [] },
    "/roles": { roles: [], permission_universe: [] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
  };
  for (const [path, none] of [["/user-groups/{group}/members", "No members yet."], ["/user-groups/{group}/idp-mappings", "No identity provider group maps here."]] as const) {
    it(`Retry loads ${path.split("/").pop()}, and keeps what is typed in the panel`, async () => {
      window.history.pushState({}, "", `/web/user-groups?open=${gid}&edit=1`);
      const { server } = await panel(() => <Groups />, { ...table, [path]: down });
      expect(says()).not.toContain(none);
      const typed = screen.getByPlaceholderText("Field Crew") as HTMLInputElement;
      fireEvent.input(typed, { target: { value: "Night crew" } });
      await retry(server, "the list", path, table[path]);
      expect(says()).toContain(none);
      expect(typed.isConnected).toBe(true);
      expect(typed.value).toBe("Night crew");
    });
  }
});

describe("a notification target's Used by", () => {
  const target = { id: uuidFor("t1"), name: "ops", label: "Ops", kind: "webhook", url: "https://x/***", enabled: true };
  const table: Table = {
    "/notification-targets": { notification_targets: [target] },
    "/correlation-rules": { correlation_rules: [] },
    "/action-rules": { action_rules: [] },
    "/notifications": { notifications: [] },
    "/secrets": { secrets: [] },
    "/user-groups": { groups: [] },
  };
  it("Retry loads it, with no count until it answers", async () => {
    window.history.pushState({}, "", "/web/notification-targets?open=ops");
    const { server } = await panel(() => <NotificationTargets />, { ...table, "/action-rules": down });
    expect(says()).not.toContain("No action rule sends here");
    expect(says()).not.toContain("Used by (");
    await retry(server, "action rules", "/action-rules", table["/action-rules"]);
    expect(says()).toContain("No action rule sends here");
  });
});

describe("an endpoint's panel", () => {
  const ep = { id: eid, name: "api", transport: "https", component: "c1", component_id: c, driver: "acme" };
  const driver = { id: uuidFor("d"), name: "acme", namespace: "local", spec: {} };
  const table: Table = {
    "/endpoints": { endpoints: [ep] },
    "/drivers": { drivers: [driver] },
    "/components/{name}/reachability": { endpoints: [] },
    "/components/{name}/metrics": { metrics: [] },
    "/components/{name}/properties": { properties: [] },
    "/metric-types": { metric_types: [] },
  };
  const ui = () => <EndpointDetail id={eid} host="blade" />;

  for (const [path, what, none] of [
    ["/endpoints", "this endpoint", "no longer available"],
    ["/drivers", "its driver", "declares no"],
    ["/components/{name}/reachability", "its reachability", "nothing probed yet"],
  ] as const) {
    it(`says ${what} could not load, and Retry loads it`, async () => {
      const { server } = await panel(ui, { ...table, [path]: down });
      expect(says()).not.toContain(none);
      await retry(server, what, path, table[path]);
    });
    it(`says neither while ${what} is on its way`, async () => {
      await panel(ui, { ...table, [path]: never });
      expect(says()).not.toContain(none);
      expect(says()).toContain("Loading…");
    });
  }

  it("says an endpoint is gone only when the list answered without it", async () => {
    await panel(ui, { ...table, "/endpoints": { endpoints: [] } });
    expect(says()).toContain("This endpoint is no longer available.");
  });

  it("says no secret is bound only once the driver is read", async () => {
    await panel(ui, { ...table, "/drivers": down });
    expect(says()).not.toContain("no secret bound");
  });

  it("says nothing was read by a poll only once the readings answered", async () => {
    const polls = { drivers: [{ ...driver, spec: { polls: [{ name: "status", schedule: { every: "30s" }, emits: [{ name: "power" }] }] } }] };
    const { server } = await panel(ui, { ...table, "/drivers": polls, "/components/{name}/metrics": down });
    expect(says()).not.toContain("nothing read yet");
    await retry(server, "what the polls read", "/components/{name}/metrics", { metrics: [] });
    expect(says()).toContain("nothing read yet");
  });
});

describe("an event rule's panel", () => {
  const rule = {
    id: uuidFor("r"), name: "hot", namespace: "local", official: false, enabled: true, sample_key: "temp", sample_lane: "metric",
    fire_criteria: { expr: "value > 1" }, clear_criteria: { expr: "value < 1" }, fire_sustain: "0s", clear_sustain: "0s", version: 1,
  };
  const table: Table = {
    "/event-rules": { event_rules: [rule] },
    "/system-event-rules": { system_event_rules: [] },
    "/event-rules/{namespace}/{name}/state": { firings: [], open: [], pending: [] },
    "/metric-types": { metric_types: [] },
    "/property-types": { property_types: [] },
    "/event-types": { event_types: [] },
    "/components": { components: [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    "/views/event-rules/{namespace}/{name}/bindings": { bindings: [] },
  };
  it("says what the rule is doing could not load, not Loading for ever, and Retry loads it", async () => {
    window.history.pushState({}, "", "/web/event-rules?open=local/hot");
    const { server } = await panel(() => <Rules />, { ...table, "/event-rules/{namespace}/{name}/state": down });
    const blade = document.querySelector("aside[data-blade]")!;
    expect(blade.querySelector('[aria-label="Firing"]')!.textContent).not.toContain("Loading…");
    await retry(server, "what this rule is doing", "/event-rules/{namespace}/{name}/state", table["/event-rules/{namespace}/{name}/state"]);
    expect(says()).toContain("Not firing anywhere.");
  });
});

describe("a blade reached by a link", () => {
  const shell = (def: BladeDef, id: string) => () => (
    <BladesContext value={createBladeController()}>
      <BladeEditContext value={createEditSlot()}>
        <def.Body id={id} />
      </BladeEditContext>
    </BladesContext>
  );
  for (const [name, def, id, path, key, what, gone] of [
    ["an event rule", ruleBlade, "local/hot", "/event-rules", "event_rules", "this rule", "Rule not found"],
    ["a system event rule", systemEventRuleBlade, "system:local/hot", "/system-event-rules", "system_event_rules", "this rule", "not found"],
    ["an endpoint's editor", endpointBlade, uuidFor("e1"), "/endpoints", "endpoints", "this endpoint", "no longer available"],
  ] as const) {
    it(`says ${name} could not load, not that it is gone, and Retry reads it`, async () => {
      const table: Table = { [path]: down, "/drivers": { drivers: [] }, "/outposts": { outposts: [] }, "/metric-types": { metric_types: [] } };
      const { server } = await panel(shell(def, id), table);
      expect(says()).not.toContain(gone);
      expect(says()).not.toContain("Loading…");
      await retry(server, what, path, { [key]: [] });
      expect(says()).toContain(gone);
    });
  }
});

describe("Used by and Collected by", () => {
  it("Retry reads a count again", async () => {
    const { server } = await panel(() => <ProductUsedBy name="lyra-bar" />, { "/products": { products: [] }, "/components": down });
    expect(says()).not.toContain("None");
    await retry(server, "components", "/components", { components: [], total: 0 });
    expect(says()).toContain("None");
  });

  it("Retry reads what a driver collects again", async () => {
    const drivers = { drivers: [{ id: uuidFor("d"), name: "http", spec: { polls: [{ emits: [{ name: "temp" }] }] } }] };
    const { server } = await panel(() => <CollectedByDriver driver="http" title="Collects" />, {
      "/drivers": drivers, "/metric-types": down, "/property-types": { properties: [] }, "/event-types": { event_types: [] },
    });
    await retry(server, "what the driver collects", "/metric-types", { metric_types: [{ name: "temp" }] });
    expect(says()).toContain("temp");
  });
});

// The fourth state: a read this person may not make never starts.
describe("a list this person may not read", () => {
  const only = (...permissions: string[]): Me => ({ ...me, permissions, fleet_permissions: permissions });

  it("leaves Explore with no message, no Loading and no system count", async () => {
    window.history.pushState({}, "", "/web/explore");
    await page(() => <Explore />, { ...fleet, "/auth/me": only("component:read", "location:read") });
    expect(says()).toContain("HQ");
    expect(says()).not.toContain("Could not load");
    expect(says()).not.toContain("Loading…");
    expect(screen.getByTestId("explore-counts").textContent).not.toMatch(/\d+\s*systems?/);
  });

  it("offers no Retry on Explore for a list the server refuses", async () => {
    window.history.pushState({}, "", "/web/explore");
    const refused = () => reply({ status: 403, title: "Forbidden", detail: "missing product:read" }, 403);
    await page(() => <Explore />, { ...fleet, "/products": refused });
    expect(says()).toContain("HQ");
    expect(says()).not.toContain("Could not load");
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("leaves a notification target with no Used by", async () => {
    window.history.pushState({}, "", "/web/notification-targets?open=ops");
    await page(() => <NotificationTargets />, {
      "/auth/me": only("notification_target:read"),
      "/notification-targets": { notification_targets: [{ id: uuidFor("t1"), name: "ops", label: "Ops", kind: "webhook", url: "https://x/***", enabled: true }] },
    });
    expect(says()).not.toContain("Used by (");
    expect(says()).not.toContain("No action rule sends here");
    expect(says()).not.toContain("Could not load");
  });
});

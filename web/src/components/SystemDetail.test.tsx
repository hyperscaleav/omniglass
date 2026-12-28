import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { cleanup, fireEvent, renderRoutes, screen, waitFor, within } from "../testing/render";
import SystemZoom from "../pages/SystemZoom";
import { SYSTEM_LEGACY_TABS } from "./SystemDetail";
import BladeStack from "./BladeStack";
import { BladesContext, createBladeController, type BladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { type FleetView } from "../lib/fleet";
import { type FleetHealth } from "../lib/health";
import { type Me } from "../lib/auth";
import { pendingTriage, requestTriage } from "../lib/handover";
import { uuidFor } from "../lib/testids";
import { ViewHub } from "../lib/live";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { clickDelete } from "./configure.testkit";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Table } from "../testing/server";
import { idleWatch } from "../testing/idle_watch";
import { revalidated } from "../lib/read";
import { ago, freezeClock } from "../testing/clock";

// The clock stands still (#3499), so every age and snooze below is exact.
freezeClock();

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// SystemDetail (#2423): the system page and the system blade render ONE body,
// so a blade shows every section, tab and action its page shows.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const SID = uuidFor("sd-sys");
const MIC = uuidFor("sd-c-mic");

const view: FleetView = {
  locations: [
    { id: uuidFor("sd-floor"), name: "level-2", label: "Level 2", location_type: "floor", parent: "", health: "degraded" },
    { id: uuidFor("sd-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", parent: uuidFor("sd-floor"), health: "degraded" },
  ],
  systems: [
    {
      id: SID, name: "boardroom", label: "Boardroom", location: uuidFor("sd-room"), health: "degraded",
      dots: [{ component: MIC, name: "mic-1", health: "outage", primary: true, shared: false }],
    },
  ],
} as unknown as FleetView;

const health: FleetHealth = {
  health: "degraded",
  slots: [
    {
      name: "room-mic", label: "Room Microphone", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
      impaired: true, active: true, assigned_to: ["mic-1"], down: ["mic-1"],
      alarms: [{ id: "al-1", component: "mic-1", component_id: MIC, severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" }],
    },
  ],
  systems: [],
  transitions: [
    { ts: "2026-08-01T09:00:00Z", health: "healthy" },
    { ts: "2026-08-15T14:20:00Z", health: "degraded" },
  ],
} as unknown as FleetHealth;

const room = uuidFor("sd-room");
const stdRef = uuidFor("sd-std");
const defaultSlots = [
  { name: "room-mic", label: "Room Microphone", quorum: 1, assigned: 1, from_standard: true, accepted_types: [], pinned_products: [], assigned_to: ["mic-1"], positions: [1], position_labels: [] },
];
const noGlance = { keys: [], properties: [], metrics: [], instances: [], members: [] };

// What the API answers for this system and its place. A test that wants the page
// to read something else passes it here (or sets a route on the server later).
function world(over: { actions?: string[]; components?: unknown[]; health?: unknown; slots?: unknown[]; fleet?: unknown; systems?: unknown[]; locations?: unknown[]; standards?: unknown[]; glance?: unknown; members?: unknown[]; rules?: unknown[]; relationships?: unknown; approvals?: unknown[]; me?: Me } = {}): Table {
  return {
    "/auth/me": over.me ?? me,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/views/fleet": over.fleet ?? view,
    "/components:health": { components: [] },
    "/systems/{name}/health": over.health ?? health,
    "/systems/{name}/slots": { slots: over.slots ?? defaultSlots },
    "/systems/{name}/metrics": {
      metrics: [
        { metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", unit: "C", value: 21.5, is_sampled: true, from_contract: true, required: false, instance: "", instance_count: 1, missing_count: 0, metric_type_id: "m-rt", source: "calc", observed_at: ago(0), instances: [] },
      ],
    },
    "/systems/{name}/properties": {
      properties: [{ property_type_name: "occupancy-mode", label: "Occupancy Mode", value: "meeting", is_set: true, from_contract: true, observed_at: ago(0) }],
    },
    "/systems/{name}/members": { members: over.members ?? [] },
    "/systems/{name}/system-event-rules": { system_event_rules: over.rules ?? [] },
    "/approvals": { approvals: over.approvals ?? [] },
    "/systems/{name}/relationships": over.relationships ?? { system: "boardroom", relationships: [], hidden: 0 },
    "/systems": { systems: over.systems ?? [{ id: SID, name: "boardroom", label: "Boardroom", standard: "huddle-room", location_id: room, actions: over.actions ?? ["update", "delete", "rename"] }] },
    "/components": { components: over.components ?? [{ id: MIC, name: "mic-1", label: "", actions: [] }] },
    "/component-types": { component_types: [] },
    "/system-types": { system_types: [] },
    "/locations": { locations: over.locations ?? [{ id: room, name: "boardroom-a", label: "Boardroom A", location_type: "room", actions: ["update"] }] },
    "/location-types": { location_types: [] },
    "/standards": { standards: over.standards ?? [{ id: stdRef, name: "huddle-room", label: "Huddle Room Standard" }] },
    "/products": { products: [] },
    "/tags": { tags: [] },
    "/endpoints": { endpoints: [] },
    "/drivers": { drivers: [] },
    "/views/systems/{name}/system-event-rules": { system_event_rules: [], actions: [] },
    "/views/systems/{name}/system-calc-rules": { calc_rules: [], actions: [] },
    "/system-event-rules": { system_event_rules: [] },
    "/system-calc-rules": { calc_rules: [] },
    "/views/systems/{name}/glance": over.glance ?? noGlance,
    "/auth/status": { setup_complete: true },
    "/property-types": { properties: [] },
    "/event-rules": { event_rules: [] },
    "/calc-rules": { calc_rules: [] },
    "/locations/{name}/properties": { properties: [] },
    "/locations/{name}:listTags": { tags: [] },
    "/systems/{name}:listTags": { tags: [] },
    "/systems/{name}/alarms": { alarms: [] },
    "/systems/{name}/metrics/{metric}/samples": { samples: [] },
    "/views/components/{name}/glance": noGlance,
    "/views/components/{name}/event-rules": { event_rules: [], actions: [] },
    "/views/components/{name}/calc-rules": { calc_rules: [], actions: [] },
    "/components/{name}/alarms": { alarms: [] },
    "/components/{name}/alarms/{id}:timeline": { entries: [{ at: "2026-08-15T14:00:00Z", kind: "event", what: "icmp-unreachable", alarm: "al-1" }] },
    "/components/{name}/dependencies": { upstream: [], downstream: [] },
    "/components/{name}/ports": { component: "x", ports: [] },
    "/components/{name}/relationships": { relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 },
    "/components/{name}/unmatched": { records: [] },
    "/components/{name}/instances": { keys: [] },
    "/components/{name}/memberships": { memberships: [] },
    "/components/{name}/metrics": { metrics: [] },
    "/components/{name}/properties": { properties: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/locations/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/outposts": { outposts: [] },
    "/components/{name}/reachability": { component: "mic-1", endpoints: [] },
    "/components/{name}/simulation": { component: "mic-1", surfaces: [] },
    "/dependency-proposals": { proposals: [] },
    "POST /views:run": { results: [], cursor: "" },
    "/views:watch": idleWatch,
    "DELETE /systems/{name}": () => reply(null, 204),
  };
}

async function mountPage(path = `/web/systems/${SID}`, table: Table = world()) {
  window.history.pushState({}, "", path);
  const server = serve(table);
  renderRoutes(
    [
      { path: "/systems/:id", component: SystemZoom },
      { path: "/explore", component: () => <div data-testid="explore-page" /> },
    ],
    { base: "/web" },
  );
  await server.settle();
  return { server };
}

async function mountBlade(path = "/web/explore", table: Table = world()) {
  window.history.pushState({}, "", path);
  const server = serve(table);
  let controller!: BladeController;
  renderRoutes(
    [
      {
        path: "/explore",
        component: () => {
          controller = createBladeController();
          controller.push({ kind: "system", id: SID });
          return (
            <BladesContext value={controller}>
              <BladeStack controller={controller} registry={fleetRegistry} />
            </BladesContext>
          );
        },
      },
      { path: "/systems/:id", component: () => <div data-testid="system-page" /> },
    ],
    { base: "/web" },
  );
  await server.settle();
  return { server, controller: () => controller };
}

const sections = (root: HTMLElement) => [...root.querySelectorAll("[data-testid]")].map((e) => e.getAttribute("data-testid")!).filter((t) => !t.startsWith("alarm-marker-"));

async function sectionsPerTab(root: () => HTMLElement, server: { settle(): Promise<void> }) {
  const out: Record<string, string[]> = {};
  for (const tab of ["Overview", "Telemetry", "Timeline", "Configure"]) {
    fireEvent.click(within(root()).getByRole("tab", { name: tab }));
    await waitFor(() => expect(within(root()).getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
    await server.settle();
    if (tab === "Configure") await waitFor(() => expect(within(root()).getAllByTestId("entity-form").length).toBe(2));
    out[tab] = sections(root());
  }
  return out;
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("a system's blade is titled by its name and its address (#2757)", () => {
  it("titles the blade by the system's label with its location's label beside it, the blade having no path", async () => {
    await mountBlade();
    const blade = await screen.findByRole("dialog");
    expect(within(blade).getByText("Boardroom", { selector: "[data-system-label]" })).toBeTruthy();
    expect(within(blade).getByText("Boardroom A", { selector: "[data-system-address]" })).toBeTruthy();
  });
});

// An alarm's row opens it in the side panel (#3671), which holds its full text,
// its rule, what caused it, its actions and its timeline.
const openAlarm = async (box: HTMLElement, message: string) => {
  fireEvent.click(within(box).getByText(message));
  return (await screen.findByTestId("alarm-full-message")).closest<HTMLElement>("[role=dialog]")!;
};

describe("one body in two hosts", () => {
  it("the blade renders every section, on every tab, that the page renders", async () => {
    const page = await mountPage();
    const onPage = await sectionsPerTab(() => screen.getByTestId("system-detail"), page.server);
    cleanup();
    const inHost = await mountBlade();
    const blade = await screen.findByRole("dialog");
    await within(blade).findByTestId("system-detail");
    const inBlade = await sectionsPerTab(() => within(blade).getByTestId("system-detail"), inHost.server);
    // The blade's location card says where the room sits (no breadcrumb).
    expect(inBlade.Overview.filter((t) => t !== "location-path")).toEqual(onPage.Overview);
    expect(inBlade.Telemetry.filter((t) => t !== "location-path")).toEqual(onPage.Telemetry);
    expect(inBlade.Timeline.filter((t) => t !== "location-path")).toEqual(onPage.Timeline);
    expect(inBlade.Configure.filter((t) => t !== "location-path")).toEqual(onPage.Configure);
    expect(onPage.Overview).toEqual(expect.arrayContaining(["system-header", "tab-rail", "alarms-box", "overview-tab"]));
    expect(onPage.Overview).toEqual(expect.arrayContaining(["uptime-kpi", "health-history-30d"]));
    expect(onPage.Telemetry).toEqual(expect.arrayContaining(["telemetry-tab", "key-row-room-temperature"]));
    expect(onPage.Timeline).toEqual(expect.arrayContaining(["timeline-tab"]));
    expect(onPage.Configure).toEqual(expect.arrayContaining(["configure-face-location", "configure-face"]));
    expect(within(blade).getByTestId("location-path").textContent).toBe("Level 2");
    expect(blade.getAttribute("data-blade-width")).toBe("wide");
  });

  // A reader of the system alone reads every location above it here too (#4029).
  it("the blade names every location above a system whose location the reader may not open", async () => {
    const above = [{ name: "hq", label: "Headquarters" }, { name: "level-2", label: "Level 2" }, { name: "boardroom-a", label: "Boardroom A" }];
    await mountBlade(undefined, world({ fleet: { locations: [], systems: [{ ...view.systems![0], location: undefined, above }] }, systems: [{ id: SID, name: "boardroom", label: "Boardroom", location: "boardroom-a", location_label: "Boardroom A" }], locations: [] }));
    const blade = await screen.findByRole("dialog");
    const card = await within(blade).findByTestId("location-card");
    expect(within(card).getByTestId("location-path").textContent).toBe("Headquarters / Level 2 / Boardroom A");
    expect(within(card).queryByRole("link")).toBeNull();
    expect(within(card).queryByRole("button", { name: /Location details/ })).toBeNull();
  });

  it("an alarm's row opens its slot, its timeline and Troubleshoot in the side panel, over the blade too", async () => {
    const r = await mountBlade();
    const blade = await screen.findByRole("dialog");
    const box = await within(blade).findByTestId("alarms-box");
    expect(within(within(box).getByTestId("alarm-controls")).getByRole("button", { name: "Acknowledge No route to host" })).toBeTruthy();
    const panel = await openAlarm(box, "No route to host");
    expect(panel).not.toBe(blade);
    expect(r.controller().stack().map((x) => x.kind)).toEqual(["system"]);
    expect(within(panel).getByText(/^Room Microphone/)).toBeTruthy();
    expect(await within(panel).findByRole("list", { name: "Timeline of No route to host" })).toBeTruthy();
    fireEvent.click(within(panel).getByRole("button", { name: "Ask omnibot" }));
    expect(pendingTriage()?.ref).toMatch(/^mic-1/);
    requestTriage(undefined);
  });

  // One rule raises one alarm per endpoint: a display down on both its
  // endpoints reads two Reachability lost rows, each naming its endpoint.
  it("names each alarm's endpoint, so two alarms of one rule on one component read apart", async () => {
    const a = health.slots![0].alarms![0];
    await mountPage(undefined, world({
      health: {
        ...health,
        slots: [{ ...health.slots![0], alarms: [
          { ...a, id: "al-snmp", message: "Reachability lost", instance: "snmp" },
          { ...a, id: "al-http", message: "Reachability lost", instance: "http" },
        ] }],
      },
    }));
    const box = await screen.findByTestId("alarms-box");
    await waitFor(() => expect(within(box).getAllByTestId("alarm-instance")).toHaveLength(2));
    expect(within(box).getAllByTestId("alarm-instance").map((e) => e.textContent).sort()).toEqual(["on http", "on snmp"]);
    expect(box.textContent).toContain("Reachability lost on snmp");
  });

  it("says a member's worst alarm on its row, the one that put it in outage", async () => {
    const a = health.slots![0].alarms![0];
    await mountPage(undefined, world({
      health: {
        ...health,
        slots: [{ ...health.slots![0], alarms: [
          { ...a, id: "al-info", severity: "info", message: "Firmware update available" },
          { ...a, id: "al-high", severity: "high", message: "Power supply failed" },
          { ...a, id: "al-warn", severity: "warning", message: "Running warm" },
        ] }],
      },
    }));
    const row = await screen.findByTestId(`member-${MIC}`);
    await waitFor(() => expect(row.textContent).toContain("Power supply failed"));
    expect(row.textContent).not.toContain("Firmware update available");
  });

  // Its worst alarm can be drawn below a milder one: a caused alarm sits under
  // the alarm that explains it, wherever that one falls in the order.
  it("says a member's worst alarm on its row when it is nested under another member's milder one", async () => {
    const a = health.slots![0].alarms![0];
    const PDU = uuidFor("sd-c-pdu");
    await mountPage(undefined, world({
      health: {
        ...health,
        slots: [{ ...health.slots![0], alarms: [
          { ...a, id: "al-own", severity: "average", message: "Filter due" },
          { ...a, id: "al-pdu", component: "pdu-1", component_id: PDU, severity: "warning", message: "Outlet off" },
          { ...a, id: "al-worst", severity: "high", message: "Unreachable", caused: true,
            root_alarm: { id: "al-pdu", component: "pdu-1", component_id: PDU, message: "Outlet off", severity: "warning", raised_at: a.raised_at } },
        ] }],
      },
    }));
    const row = await screen.findByTestId(`member-${MIC}`);
    await waitFor(() => expect(row.textContent).toContain("Unreachable"));
    expect(row.textContent).not.toContain("Filter due");
  });

  // The box is titled for what it holds and fits it (ADR-3203, reversing
  // #2568): nothing at all while nothing is alarming, every alarm in full up to
  // four, a scroll beyond that. web/e2e/alarms-box.spec.ts measures it.
  const withAlarms = (n: number) => {
    const a = health.slots![0].alarms![0];
    const alarms = Array.from({ length: n }, (_, i) => ({ ...a, id: `al-${i}`, message: `Fault ${i}` }));
    return world({ health: { ...health, health: n ? "degraded" : "healthy", slots: [{ ...health.slots![0], alarms }], members: [] } });
  };
  const heightClasses = (el: Element) => [...el.classList].filter((c) => /(^|:)(min-|max-)?h-/.test(c) && c !== "min-h-0");

  it("draws no section at all with no active alarms", async () => {
    await mountPage(undefined, withAlarms(0));
    const overview = await screen.findByTestId("overview-tab");
    expect(sections(overview).filter((t) => t.startsWith("alarms-box"))).toEqual([]);
    expect(within(overview).queryByText(/alarm/i)).toBeNull();
  });

  it("says a failed read failed, which is not the same as no alarms", async () => {
    await mountPage(undefined, { ...withAlarms(0), "/systems/{name}/health": () => reply({ title: "Bad Gateway", status: 502, detail: "upstream down" }, 502) });
    expect(await screen.findByText("upstream down")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry" })).toBeTruthy();
    expect(screen.queryByTestId("overview-tab")).toBeNull();
  });

  it("shows four alarms in full, and scrolls the list past four", async () => {
    await mountPage(undefined, withAlarms(4));
    let box = await screen.findByTestId("alarms-box");
    expect(within(box).getByRole("heading", { name: "Alarms (4)" })).toBeTruthy();
    expect(heightClasses(box)).toEqual([]);
    expect(heightClasses(within(box).getByTestId("alarms-box-list"))).toEqual([]);
    cleanup();
    await Promise.resolve();
    await mountPage(undefined, withAlarms(5));
    box = await screen.findByTestId("alarms-box");
    const list = within(box).getByTestId("alarms-box-list");
    expect(heightClasses(list)).not.toEqual([]);
    expect(list.classList.contains("overflow-y-auto")).toBe(true);
    // The cut can fall between two rows, so the title says how many there are.
    expect(within(box).getByRole("heading", { name: "Alarms (5)" })).toBeTruthy();
  });

  // A cause and what it caused are one row until it is opened, and an open one
  // is the reader's own action: the list makes room for it.
  it("counts a cause with what it caused as one row, and lifts the cap while it is open", async () => {
    const a = health.slots![0].alarms![0];
    const cause = { id: "al-0", component: "mic-1", component_id: MIC, message: "Fault 0", raised_at: a.raised_at };
    const alarms = Array.from({ length: 7 }, (_, i) => ({ ...a, id: `al-${i}`, message: `Fault ${i}`, ...(i === 1 || i === 2 ? { caused: true, root_alarm: cause } : {}) }));
    await mountPage(undefined, world({ health: { ...health, slots: [{ ...health.slots![0], alarms }], members: [] } }));
    const box = await screen.findByTestId("alarms-box");
    const list = within(box).getByTestId("alarms-box-list");
    expect(within(box).getByRole("heading", { name: "Alarms (7)" })).toBeTruthy();
    expect(box.querySelectorAll("[data-alarm]")).toHaveLength(5);
    expect(list.classList.contains("overflow-y-auto")).toBe(true);
    fireEvent.click(within(box).getByRole("button", { name: "caused 2 alarms" }));
    await waitFor(() => expect(heightClasses(list)).toEqual([]));
    expect(box.querySelectorAll("[data-alarm]")).toHaveLength(7);
    fireEvent.click(within(box).getByRole("button", { name: "caused 2 alarms" }));
    await waitFor(() => expect(list.classList.contains("overflow-y-auto")).toBe(true));
  });

  // Snooze is offered on a system's alarm as on a component's (#2448): Snooze
  // while it is not snoozed, the chip and Unsnooze once it is.
  it("an unsnoozed alarm offers Snooze, a snoozed one its chip and Unsnooze, page and blade", async () => {
    const snoozed = (until?: string) =>
      world({
        health: {
          ...health,
          slots: [{ ...health.slots![0], alarms: [{ ...health.slots![0].alarms![0], ...(until ? { snoozed_until: until, snoozed_by: "alice" } : {}) }] }],
        },
      });
    await mountPage(undefined, snoozed());
    let controls = within(await screen.findByTestId("alarms-box")).getByTestId("alarm-controls");
    expect(within(controls).getByRole("button", { name: /^Snooze/ })).toBeTruthy();
    expect(within(controls).queryByRole("button", { name: /^Unsnooze/ })).toBeNull();
    cleanup();
    await Promise.resolve(); // a live read of the same key, left in the same tick, would be reused
    const until = ago(-3_600_000);
    await mountPage(undefined, snoozed(until));
    controls = within(await screen.findByTestId("alarms-box")).getByTestId("alarm-controls");
    expect(within(controls).getByRole("button", { name: /^Unsnooze/ })).toBeTruthy();
    expect(within(controls).queryByRole("button", { name: /^Snooze/ })).toBeNull();
    cleanup();
    await Promise.resolve();
    await mountBlade(undefined, snoozed());
    const blade = await screen.findByRole("dialog");
    controls = within(await within(blade).findByTestId("alarms-box")).getByTestId("alarm-controls");
    expect(await within(controls).findByRole("button", { name: /^Snooze/ })).toBeTruthy();
    expect(within(controls).getByRole("button", { name: /acknowledge/i })).toBeTruthy();
  });

  it("a component opens over the system's blade, on the same stack", async () => {
    const r = await mountBlade();
    const blade = await screen.findByRole("dialog");
    const box = await within(blade).findByTestId("alarms-box");
    fireEvent.click(within(box).getByRole("button", { name: "mic-1" }));
    await waitFor(() => expect(r.controller().stack().map((x) => x.kind)).toEqual(["system", "component"]));
  });

  it("expands to the system page and closes the stack", async () => {
    await mountBlade();
    fireEvent.click(await screen.findByRole("button", { name: "Expand" }));
    expect(await screen.findByTestId("system-page")).toBeTruthy();
  });
});

describe("a system with no components (#2464)", () => {
  const blank = (report: unknown = { ...health, slots: [], alarms: [] }) =>
    world({
      fleet: { ...view, systems: [{ ...view.systems![0], dots: [] }] },
      health: report,
      slots: [],
      systems: [{ id: SID, name: "boardroom", label: "Boardroom", location_id: room, actions: ["update"] }],
    });
  it("the page and the blade teach and offer Add component and Start from a standard", async () => {
    await mountPage(undefined, blank());
    const page = await screen.findByTestId("system-empty");
    expect(within(page).getByRole("button", { name: "Add component" })).toBeTruthy();
    expect(within(page).getByRole("button", { name: "Start from a standard" })).toBeTruthy();
    cleanup();
    await mountBlade(undefined, blank());
    const blade = await screen.findByRole("dialog");
    expect(await within(blade).findByTestId("system-empty")).toBeTruthy();
  });
  it("Start from a standard lands on Configure", async () => {
    await mountPage(undefined, blank());
    fireEvent.click(await screen.findByRole("button", { name: "Start from a standard" }));
    expect(await screen.findByTestId("configure-face")).toBeTruthy();
  });
  it("a system whose occupants are all hidden from the reader is not empty, and says how many (#3033)", async () => {
    await mountPage(undefined, blank({ ...health, slots: [{ ...health.slots![0], assigned_to: [], down: [], alarms: [], hidden: 2, impaired: false, satisfying: 2 }], alarms: [] } as FleetHealth));
    expect(await screen.findByTestId("hidden-occupants")).toHaveTextContent("2 not visible to you");
    expect(screen.queryByTestId("system-empty")).toBeNull();
  });
  it("leaves the counts out of the header when some occupants are hidden, and keeps them when none are (#4069)", async () => {
    await mountPage(undefined, blank({ ...health, slots: [{ ...health.slots![0], assigned_to: [], down: [], alarms: [], hidden: 2, impaired: false, satisfying: 2 }], alarms: [] } as FleetHealth));
    await screen.findByTestId("hidden-occupants");
    const header = screen.getByTestId("system-header");
    expect(within(header).queryByTestId("component-count")).toBeNull();
    expect(within(header).queryByTestId("child-system-count")).toBeNull();
    cleanup();
    await mountPage(undefined, world());
    expect(within(await screen.findByTestId("system-header")).getByTestId("component-count")).toBeTruthy();
  });
  // A hidden component that fills no slot is counted nowhere, so a reader who
  // may not read them all is not told there are none (#4086).
  it("tells a reader who may not read every component neither that it has none nor a count of 0 (#4086)", async () => {
    const scoped = { ...me, fleet_permissions: [] };
    await mountPage(undefined, { ...blank(), "/auth/me": scoped });
    const card = await screen.findByTestId("system-empty");
    expect(card).not.toHaveTextContent("No components yet");
    expect(card.textContent).toMatch(/system is the thing Omniglass monitors/);
    expect(within(screen.getByTestId("system-header")).queryByTestId("component-count")).toBeNull();
    cleanup();
    await mountPage(undefined, blank());
    expect(await screen.findByTestId("system-empty")).toHaveTextContent("No components yet");
    expect(within(screen.getByTestId("system-header")).getByTestId("component-count")).toHaveTextContent("0 components");
  });
  // A hidden component in no slot is counted nowhere, so a reader of one
  // location is shown no number the page could have left something out of (#4100).
  it.each([
    ["a reader of everything", true],
    ["a reader of one location", false],
  ])("counts its components, its loose ones and its alarms only for who sees them all: %s", async (_who, counted) => {
    const loose = { kind: "component", id: MIC, name: "mic-1", health: "healthy", slot: "", outside_slot: true, alarms: [] };
    const who = counted ? me : { ...me, fleet_permissions: [] };
    await mountPage(undefined, world({ me: who, health: { ...health, members: [loose] } }));
    const header = await screen.findByTestId("system-header");
    expect(!!within(header).queryByTestId("component-count")).toBe(counted);
    const notice = await screen.findByTestId("outside-slot-notice");
    expect(/1 component is not in a slot/.test(notice.textContent!)).toBe(counted);
    expect(/Alarms \(\d+\)/.test(screen.getByTestId("alarms-box").textContent!)).toBe(counted);
  });

  it("a system with members shows no empty state", async () => {
    await mountPage(undefined, world());
    await screen.findByTestId("system-detail");
    expect(screen.queryByTestId("system-empty")).toBeNull();
  });
});

describe("the blade's tab and edit are its own", () => {
  it("switching tabs in a blade leaves the page's address untouched", async () => {
    await mountBlade("/web/explore?node=x");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Telemetry" }));
    expect(await within(blade).findByTestId("telemetry-tab")).toBeTruthy();
    expect(window.location.search).toBe("?node=x");
  });

  it("a blade opens on the page's range, and a range chosen in it is its own: the page's address keeps its range", async () => {
    await mountBlade("/web/explore?range=1h");
    const blade = await screen.findByRole("dialog");
    const trigger = await within(blade).findByTestId("time-range-trigger");
    // The blade opens on the page's ?range=, as a component's blade does.
    expect(trigger.textContent).toContain("Last 1 hour");
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByTestId("time-range-preset-7d"));
    await waitFor(() => expect(within(blade).getByTestId("time-range-trigger").textContent).toContain("Last 7 days"));
    expect(window.location.search).toBe("?range=1h");
  });

  it("edits the system from the blade's Configure, and a page ?edit=location does not reach it", async () => {
    await mountBlade("/web/explore?edit=location");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const face = await within(blade).findByTestId("configure-face");
    expect(within(blade).queryByDisplayValue("boardroom-a")).toBeNull();
    fireEvent.click(await within(await within(blade).findByTestId("tab-rail")).findByRole("button", { name: "Edit" }));
    expect(await within(face).findByDisplayValue("boardroom")).toBeTruthy();
    expect(window.location.search).toBe("?edit=location");
  });

  // A sole system's location has no page of its own (its address lands on
  // the system), so its section here carries the location's own Delete, on
  // location:delete (#2463): without it a place holding one system could not
  // be deleted from the console at all.
  it("a sole system's location section carries the location's own Delete", async () => {
    const asked = answerConfirms(false);
    await mountPage(`/web/systems/${SID}?tab=configure`, world({ locations: [{ id: room, name: "boardroom-a", label: "Boardroom A", location_type: "room", actions: ["update", "delete"] }] }));
    const face = await screen.findByTestId("configure-face-location");
    await clickDelete(face);
    await waitFor(() => expect(asked).toHaveBeenCalledWith(expect.stringContaining('Delete location "boardroom-a"?')));
  });

  it("the location section offers no Delete without location:delete", async () => {
    await mountPage(`/web/systems/${SID}?tab=configure`);
    const face = await screen.findByTestId("configure-face-location");
    await within(face).findByRole("button", { name: "Edit" });
    expect(within(face).queryByRole("button", { name: "More actions" })).toBeNull();
  });

  it("closing the blade with unsaved drafts asks first", async () => {
    const asked = answerConfirms(false);
    const r = await mountBlade();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const face = await within(blade).findByTestId("configure-face");
    fireEvent.click(await within(await within(blade).findByTestId("tab-rail")).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(face).findByDisplayValue("boardroom"), { target: { value: "boardroom-2" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    expect(r.controller().stack().length).toBe(1);
  });

  it("deletes from the blade's Configure and closes the stack", async () => {
    answerConfirms(true);
    const r = await mountBlade();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    await clickDelete(blade);
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
  });
});

describe("the system follows its topic live (#2731)", () => {
  it("a changed notice on the stream refetches the system's health, and the page shows it without a refresh", async () => {
    let ctl!: ReadableStreamDefaultController<Uint8Array>;
    const watches: string[] = [];
    let healthReads = 0;
    let report: unknown = health;
    const cleared = { ...health, health: "healthy", slots: [{ ...health.slots![0], impaired: false, down: [], alarms: [] }] };
    const { server } = await mountPage(undefined, {
      ...world(),
      "/views:watch": (req: Req) => {
        watches.push(decodeURIComponent(`${req.path}?${req.query}`));
        const body = new ReadableStream<Uint8Array>({ start: (c) => (ctl = c) });
        return new Response(body, { status: 200, headers: { "content-type": "text/event-stream" } });
      },
      "/systems/{name}/health": () => {
        healthReads++;
        return report;
      },
    });
    await screen.findAllByText("No route to host");
    await waitFor(() => expect(watches.some((w) => w.includes(`topics=system:${SID}`))).toBe(true));
    const send = (event: string, data: unknown, id: string) =>
      ctl.enqueue(new TextEncoder().encode(`id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
    send("mark", { cursor: "boot.1" }, "boot.1");
    // The mark's own refresh of what was read before the stream opened reads the same report.
    await server.settle();
    expect(screen.queryAllByText("No route to host").length).toBeGreaterThan(0);
    const before = healthReads;
    report = cleared;
    send("changed", { topic: `system:${SID}`, kind: "system", id: SID, op: "update", v: 2 }, "boot.2");
    await waitFor(() => expect(healthReads).toBeGreaterThan(before));
    await waitFor(() => expect(screen.queryByText("No route to host")).toBeNull());
  });
});

// #3401: the first thing an operator should see on a system is whether it is
// up, so Uptime is the first section of the Overview tab.
describe("Overview opens with Uptime (#3401)", () => {
  it("puts Uptime above every other section of the first tab", async () => {
    await mountPage();
    const tab = await screen.findByTestId("overview-tab");
    const uptime = await screen.findByTestId("uptime-section");
    expect(tab.firstElementChild).toBe(uptime);
  });
});

// #2723: the Uptime KPI and its 30-day strip move with the health poll that
// feeds them, not once a minute, so right after a recovery they catch up with
// the header within one poll and nobody has to refresh. They are Overview's
// since #3097 retired the Activity tab.
describe("Overview's Uptime keeps time with the poll", () => {
  afterEach(() => vi.useRealTimers());

  it("a recovery's healthy time reaches Uptime within one 5 s poll", async () => {
    const recovered = Date.parse("2026-08-20T17:00:00Z");
    vi.useFakeTimers({ now: recovered, shouldAdvanceTime: true });
    await mountPage(`/web/systems/${SID}`, world({
      health: {
        ...health,
        health: "healthy",
        slots: [],
        transitions: [
          { ts: new Date(recovered - 60_000).toISOString(), health: "healthy" },
          { ts: new Date(recovered - 30_000).toISOString(), health: "degraded" },
          { ts: new Date(recovered).toISOString(), health: "healthy" },
        ],
      },
    }));
    const kpi = await screen.findByTestId("uptime-kpi");
    // Healthy 30 s of the 60 s recorded so far.
    await waitFor(() => expect(kpi.textContent).toContain("50.0"));
    vi.advanceTimersByTime(5_000);
    // 35 s healthy of 65 s: the KPI took the poll's next now.
    await waitFor(() => expect(kpi.textContent).toContain("53.8"));
  });
});

// #3097: a system page has the component page's five tabs. Activity is
// retired: its events and logs are lanes on the Timeline (#3096), its health
// history is the Timeline's Health lane, and Uptime (the fixed 30-day KPI,
// with the strip behind it) is Overview's, since a figure that ignores the
// range picker does not belong on a tab the picker governs.
describe("a system page has Overview, Telemetry, Timeline, Relationships and Configure (#3097, #4036)", () => {
  it("lists exactly those five tabs, Activity gone", async () => {
    await mountPage();
    await screen.findByTestId("system-detail");
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Telemetry", "Timeline", "Relationships", "Configure"]);
    expect(screen.queryByRole("tab", { name: "Activity" })).toBeNull();
  });

  it.each(["activity", "history", "events", "logs"])("the retired ?tab=%s address lands on the Timeline", async (old) => {
    await mountPage(`/web/systems/${SID}?tab=${old}`);
    await screen.findByTestId("timeline-tab");
    expect(screen.getByRole("tab", { name: "Timeline" }).getAttribute("aria-selected")).toBe("true");
  });

  it("the retired ?tab=data address lands on Telemetry, which holds the values it held", async () => {
    await mountPage(`/web/systems/${SID}?tab=data`);
    await screen.findByTestId("telemetry-tab");
    expect(screen.getByRole("tab", { name: "Telemetry" }).getAttribute("aria-selected")).toBe("true");
  });

  it("maps every retired address in one place", () => {
    expect(SYSTEM_LEGACY_TABS).toEqual({ map: "overview", data: "telemetry", activity: "timeline", history: "timeline", events: "timeline", logs: "timeline" });
  });

  it("Overview carries Uptime with its 30-day strip; the Timeline carries neither", async () => {
    await mountPage();
    expect(await screen.findByTestId("uptime-kpi")).toBeTruthy();
    expect(screen.getByTestId("health-history-30d")).toBeTruthy();
    fireEvent.click(screen.getByRole("tab", { name: "Timeline" }));
    await screen.findByTestId("timeline-tab");
    expect(screen.queryByTestId("uptime-kpi")).toBeNull();
    expect(screen.queryByTestId("history-tab")).toBeNull();
  });

  it("Telemetry lists the system's own values, and its rows never offer Alarm on this", async () => {
    await mountPage(`/web/systems/${SID}?tab=telemetry`);
    const tab = await screen.findByTestId("telemetry-tab");
    expect(within(tab).getByTestId("key-row-room-temperature").textContent).toContain("21.5");
    expect(within(tab).getByTestId("key-row-occupancy-mode").textContent).toContain("meeting");
    for (const row of within(tab).getAllByTestId(/^key-row-/)) {
      fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
      const menu = await screen.findByRole("menu");
      expect(within(menu).queryByRole("menuitem", { name: /alarm on this/i })).toBeNull();
      fireEvent.keyDown(menu, { key: "Escape" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    }
  });

  it("a Telemetry row's History opens its value drawer, and the drawer's Show on Timeline the Timeline (#3095)", async () => {
    await mountPage(`/web/systems/${SID}?tab=telemetry`);
    const row = await screen.findByTestId("key-row-room-temperature");
    fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
    const menu = await screen.findByRole("menu");
    const item = within(menu).getByRole("menuitem", { name: /history/i });
    item.focus();
    fireEvent.keyDown(item, { key: "Enter" });
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("Room Temperature");
    expect(window.location.search).toContain("value=room-temperature");
    fireEvent.click(within(dlg).getByRole("button", { name: "Show on Timeline" }));
    await screen.findByTestId("timeline-tab");
    expect(window.location.search).toContain("tab=timeline");
    expect(window.location.search).not.toContain("value=");
  });
});

// #2741 and #3097: the page's one range governs the Timeline and every tab but
// Configure shows its picker; the Overview's Uptime and the header's since-when
// read the current report and never the range.
describe("the page's range and the current report (#2741, #3097)", () => {
  const NOW = Date.parse("2026-08-20T16:00:00Z");
  const iso = (ms: number) => new Date(ms).toISOString();
  const HOUR = 3600_000;
  // Healthy when the hour opened, in outage for its last half.
  const hourly = {
    ...health,
    health: "outage",
    carried_in: "healthy",
    first_recorded_at: "2026-07-01T00:00:00Z",
    transitions: [{ ts: iso(NOW - HOUR / 2), health: "outage" }],
  } as unknown as FleetHealth;

  // The system's health answers body; every read of it is kept, with its query.
  const stubHealth = (body: unknown = hourly) => {
    const reads: URLSearchParams[] = [];
    const table = {
      ...world(),
      "/systems/{name}/health": (req: { query: URLSearchParams }) => {
        reads.push(req.query);
        return body;
      },
    };
    return { reads, table };
  };
  const rangedOf = (reads: URLSearchParams[]) => reads.filter((q) => q.has("since"));

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(NOW));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("with range=1h, Uptime stays the 30-day KPI and no health read carries the range", async () => {
    const { reads, table } = stubHealth();
    await mountPage(`/web/systems/${SID}?range=1h`, table);
    const kpi = await screen.findByTestId("uptime-kpi");
    // Out for the last half hour of 30 days: 99.9%, whatever the picker says.
    await waitFor(() => expect(kpi.textContent).toContain("of the last 30 days"));
    expect(kpi.textContent).toContain("99.9%");
    expect(kpi.textContent).not.toContain("of the last hour");
    expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 1 hour");
    expect(rangedOf(reads)).toEqual([]);
  });

  it("with no range given, every tab but Configure shows the last 24 hours, the picker on the rail", async () => {
    await mountPage(`/web/systems/${SID}`, stubHealth().table);
    const trigger = await screen.findByTestId("time-range-trigger");
    expect(screen.getByTestId("tab-rail").contains(trigger)).toBe(true);
    expect(trigger.textContent).toContain("Last 24 hours");
    for (const tab of ["Telemetry", "Timeline"]) {
      fireEvent.click(screen.getByRole("tab", { name: tab }));
      await waitFor(() => expect(screen.getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
      expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 24 hours");
    }
    expect(window.location.search).not.toContain("range=");
    fireEvent.click(screen.getByRole("tab", { name: "Configure" }));
    await waitFor(() => expect(screen.queryByTestId("time-range-trigger")).toBeNull());
  });

  it("a pick moves every tab's range together", async () => {
    await mountPage(`/web/systems/${SID}`, stubHealth().table);
    fireEvent.click(await screen.findByTestId("time-range-trigger"));
    fireEvent.click(await screen.findByTestId("time-range-preset-7d"));
    await waitFor(() => expect(window.location.search).toContain("range=7d"));
    expect(screen.getByTestId("uptime-kpi").textContent).toContain("of the last 30 days");
    fireEvent.click(screen.getByRole("tab", { name: "Timeline" }));
    await waitFor(() => expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 7 days"));
  });

  // #4050: the header says no since-when, whatever the range. How long it has
  // lasted is each alarm's age and the history strip.
  it("the header says no since-when, whatever the range", async () => {
    const opened = NOW - 3 * HOUR;
    const bare = { ...hourly, carried_in: undefined, transitions: [{ ts: iso(NOW - 40 * 24 * HOUR), health: "healthy" }, { ts: iso(opened), health: "outage" }] };
    await mountPage(`/web/systems/${SID}?range=1h`, stubHealth(bare).table);
    const header = await screen.findByTestId("system-header");
    expect(within(header).queryByTestId("since-line")).toBeNull();
    expect(header.textContent).not.toMatch(/since/);
  });

  // The current report follows the system's topic on every tab (#2731), never
  // a timer: no read repeats on its own.
  it("does not poll the unranged current report on Configure", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    vi.setSystemTime(new Date(NOW));
    const { reads, table } = stubHealth();
    await mountPage(`/web/systems/${SID}?tab=configure`, table);
    const bare = () => reads.filter((q) => !q.has("since")).length;
    // The mount's own first reads are not a poll.
    await vi.advanceTimersByTimeAsync(0);
    const atMount = bare();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(bare()).toBe(atMount);
  });
});

// A system's own alarms (#3200, #3211): a standard rule's evaluation over its
// slots together is in the Alarms box as "This system", folded under the alarm
// that caused it, acts on the system, and names its rule and slots in the panel.
describe("the Alarms box holds the system's own alarms", () => {
  const sys = (over: Record<string, unknown>) => ({
    id: "sa-1", owner_kind: "system", component: "", component_id: "", system: "boardroom", system_id: SID,
    severity: "high", message: "No picture", dedup_key: "no-picture", raised_at: "2026-08-15T14:30:00Z",
    active: true, acknowledged: false, raised_by_rule: "no-picture", raised_by_rule_kind: "system_event_rule",
    slots: [{ slot: "display", component: "proj-1", component_id: uuidFor("proj-1") }, { slot: "source" }],
    ...over,
  });
  // The system's own rows, among its members' (the fixture's ids say whose).
  const ownRows = (box: HTMLElement) => [...box.querySelectorAll<HTMLElement>("[data-alarm^=sa-]")];
  const root = sys({ id: "sa-root", message: "Routing mismatch", severity: "warning", raised_by_rule: "routing-mismatch" });
  const kid = sys({ id: "sa-kid", caused: true, root_alarm: { id: "sa-root", component: "", component_id: "", message: "Routing mismatch", raised_at: "2026-08-15T14:29:00Z" } });
  const seeded = () =>
    world({
      health: { ...health, alarms: [kid, root] },
      standards: [{ id: stdRef, namespace: "local", name: "huddle-room", label: "Huddle Room Standard" }],
      rules: [
        { rule: "no-picture", rule_namespace: "local", label: "No picture on the display", severity: "high", enabled: true, fire_criteria: { expr: "x" }, fire_sustain: "0s", clear_sustain: "0s", explains: [], reads: [], standard: "huddle-room", created_at: "", updated_at: "" },
      ],
    });

  it("folds an alarm under the one that caused it, and opens it on a click", async () => {
    await mountPage(undefined, seeded());
    const box = await screen.findByTestId("alarms-box");
    expect(ownRows(box).map((r) => r.getAttribute("data-alarm"))).toEqual(["sa-root"]);
    expect(within(ownRows(box)[0]).getByTestId("alarm-on")).toHaveTextContent(/^proj-1 · This system · display, source$/);
    // The folded one is worse than its cause, so the cause's row says how bad.
    expect(within(ownRows(box)[0]).getByTestId("alarm-worse")).toHaveTextContent("High");
    fireEvent.click(within(box).getByRole("button", { name: "caused 1 alarm" }));
    const rows = ownRows(box);
    expect(rows.map((r) => r.getAttribute("data-alarm"))).toEqual(["sa-root", "sa-kid"]);
    expect(rows[1].getAttribute("data-caused")).toBe("true");
  });

  it("folds every alarm a component's alarm caused under it, the system's own with the members'", async () => {
    const on = (id: string, component: string, over = {}) => ({ ...health.slots![0].alarms![0], id, component, component_id: uuidFor(component), severity: "high", message: "Reachability lost", ...over });
    const cause = { id: "sa-bar", component: "bar-1", component_id: uuidFor("bar-1"), message: "Reachability lost", raised_at: "2026-08-15T14:29:00Z" };
    await mountPage(undefined, world({ health: {
      ...health,
      slots: [{ ...health.slots![0], alarms: [on("sa-bar", "bar-1"), on("sa-panel", "panel-1", { caused: true, root_alarm: cause })] }],
      alarms: [sys({ id: "sa-slot", severity: "warning", caused: true, root_alarm: cause })],
    } }));
    const box = await screen.findByTestId("alarms-box");
    expect(ownRows(box).map((r) => r.getAttribute("data-alarm"))).toEqual(["sa-bar"]);
    fireEvent.click(within(box).getByRole("button", { name: "caused 2 alarms" }));
    expect(ownRows(box).map((r) => r.getAttribute("data-alarm"))).toEqual(["sa-bar", "sa-panel", "sa-slot"]);
    expect(ownRows(box).map((r) => within(r).getByTestId("alarm-on").textContent)).toEqual(["bar-1 · Room Microphone", "panel-1 · Room Microphone", "This system · display, source"]);
  });

  it("names the rule, the slots and the cause in the side panel, from the alarm's own record", async () => {
    await mountPage(undefined, { ...seeded(), "/systems/{name}/alarms": { alarms: [kid, root] } });
    const box = await screen.findByTestId("alarms-box");
    fireEvent.click(within(box).getByRole("button", { name: "caused 1 alarm" }));
    const panel = await openAlarm(box, "No picture");
    // The rule opens on its own catalog page, not the standard's (#3329).
    const rule = await within(panel).findByRole("link", { name: "no-picture" });
    expect(rule.getAttribute("href")).toMatch(/\/event-rules\?open=system%3A/);
    expect(within(panel).getByText("Raised by system rule")).toBeTruthy();
    expect(within(panel).getByText("Slots").parentElement).toHaveTextContent(/^Slotsdisplay \(proj-1\)source$/);
    expect(within(panel).getByTestId("alarm-root")).toHaveTextContent(/^Routing mismatch$/);
  });

  it("acknowledges a system's alarm on the system's route, never /components//", async () => {
    const { server } = await mountPage(undefined, { ...seeded(), "POST /systems/{name}/alarms/{id}:acknowledge": {} });
    const box = await screen.findByTestId("alarms-box");
    const row = ownRows(box)[0];
    fireEvent.click(within(row).getByRole("button", { name: "Acknowledge Routing mismatch" }));
    await waitFor(() => expect(server.callsTo("POST", `/systems/${SID}/alarms/sa-root:acknowledge`)).toHaveLength(1));
    expect(server.calls.some((c) => c.path.includes("/components//"))).toBe(false);
  });
});

// At a glance (#3163, #3069): the system's own starred values and each
// member's, from the one system glance view: the server picks them from each
// value's provenance, so the page reads no endpoint list and no driver catalog.
// What an alarm row says it is on (#4050): the component's label, its name in
// the hint, and the slot only where the label does not already say it.
describe("the Alarms card's on cell", () => {
  const cell = async (components: unknown[]) => {
    await mountPage(undefined, world({ components }));
    const box = await screen.findByTestId("alarms-box");
    return within(box.querySelector<HTMLElement>("[data-alarm=al-1]")!).getByTestId("alarm-on");
  };

  it("names the component by its label, then the slot", async () => {
    expect(await cell([{ id: MIC, name: "hq-mic-1", label: "Wall Mic", actions: [] }])).toHaveTextContent(/^Wall Mic · Room Microphone$/);
  });

  it("falls back to the name when the component has no label", async () => {
    expect(await cell([{ id: MIC, name: "mic-1", label: "", actions: [] }])).toHaveTextContent(/^mic-1 · Room Microphone$/);
  });

  it("leaves the slot out when the label says it, or says it with a number", async () => {
    expect(await cell([{ id: MIC, name: "hq-mic-1", label: "Room Microphone", actions: [] }])).toHaveTextContent(/^Room Microphone$/);
    cleanup();
    expect(await cell([{ id: MIC, name: "hq-mic-1", label: "Room Microphone 2", actions: [] }])).toHaveTextContent(/^Room Microphone 2$/);
  });

  it("keeps the component's name for the hint", async () => {
    const on = await cell([{ id: MIC, name: "hq-mic-1", label: "Wall Mic", actions: [] }]);
    // jsdom hover is unreliable: a Tab keydown, then the focus (the kobalte skill).
    fireEvent.keyDown(document.body, { key: "Tab" });
    on.querySelector("button")!.focus();
    expect(await screen.findByRole("tooltip")).toHaveTextContent("hq-mic-1");
  });
});

describe("a system's At a glance", () => {
  const mute = { property_type_name: "mute", label: "Mute", value: "on", is_set: false, from_contract: true, observed_at: ago(0) };
  const callState = { property_type_name: "call-state", label: "Call State", value: "active", is_set: false, from_contract: false, observed_at: ago(0) };
  const empty = { keys: [], properties: [], metrics: [], instances: [] };
  const glancing = (o: { own?: boolean; member?: boolean } = { member: true }, over: Parameters<typeof world>[0] = {}) =>
    world({
      ...over,
      glance: {
        ...(o.own ? { ...empty, keys: [{ key: "call-state", lane: "property", every_seconds: 30 }], properties: [callState] } : empty),
        members: o.member ? [{ ...empty, id: MIC, component: "mic-1", keys: [{ key: "mute", lane: "property", every_seconds: 30 }], properties: [mute] }] : [],
      },
    });

  it("lists each member's starred values under the member, below Alarms", async () => {
    await mountPage(`/web/systems/${SID}`, glancing());
    const outer = await screen.findByTestId("system-at-a-glance");
    const card = await within(outer).findByTestId("at-a-glance");
    expect([...card.querySelectorAll("[data-testid^=key-row-]")].map((r) => r.getAttribute("data-testid"))).toEqual(["key-row-mute"]);
    expect(within(card).getByText("mic-1")).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Open mic-1" })).toBeTruthy();
    expect(within(outer).getByText("At a glance")).toBeTruthy();
  });

  // A managing component's driver stars a value it fans out to the system (a meeting
  // platform's call state): the system's own card, first.
  it("leads with the system's own starred values", async () => {
    await mountPage(`/web/systems/${SID}`, glancing({ own: true, member: true }));
    const outer = await screen.findByTestId("system-at-a-glance");
    await waitFor(() => expect(within(outer).getAllByTestId("at-a-glance")).toHaveLength(2));
    const [own, member] = within(outer).getAllByTestId("at-a-glance");
    expect(own.querySelector("[data-testid^=key-row-]")?.getAttribute("data-testid")).toBe("key-row-call-state");
    // The system's own values sit straight under the heading, with no card titled by the system's name.
    expect(within(own).queryByText("Boardroom")).toBeNull();
    expect(own.querySelector(".eyebrow")).toBeNull();
    expect(within(member).getByText("mic-1")).toBeTruthy();
  });

  it("renders no card when nothing is starred", async () => {
    await mountPage(`/web/systems/${SID}`, glancing({}));
    await screen.findByTestId("overview-tab");
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByTestId("at-a-glance")).toBeNull();
  });

  it("keeps each member's card across a report that rebuilds the member rows", async () => {
    const { server } = await mountPage(`/web/systems/${SID}`, glancing());
    const card = await screen.findByTestId("at-a-glance");
    server.set("/systems/{name}/members", { members: [{ system: "boardroom", system_id: SID, component: "mic-1", component_id: MIC, primary: true, system_count: 1, component_health: "outage" }] });
    await revalidated();
    await server.settle();
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.getByTestId("at-a-glance")).toBe(card);
  });

  // The cards follow the system's one topic, never one per member: a topic
  // per member would pass the watch's topic cap on a large system and drop
  // the page's live notices (#3069 review).
  it("follows the system's topic, never one per member", async () => {
    const watch = vi.spyOn(ViewHub.prototype, "watch");
    await mountPage(`/web/systems/${SID}`, glancing());
    await screen.findByTestId("at-a-glance");
    await waitFor(() => expect(watch.mock.calls.some(([t]) => t.includes(`system:${SID}`))).toBe(true));
    expect(watch.mock.calls.flatMap(([t]) => t)).not.toContain(`component:${MIC}`);
  });

  // In a blade, the drawer has no Show on Timeline: leaving for the member's
  // page would drop the blade stack (ADR-0129); Open pushes the member instead.
  it("offers no Show on Timeline in a blade", async () => {
    await mountBlade("/web/explore", glancing());
    const card = await screen.findByTestId("at-a-glance");
    fireEvent.click(within(within(card).getByTestId("key-row-mute")).getAllByRole("cell")[0]);
    await screen.findByTestId("value-drawer");
    expect(screen.queryByRole("button", { name: "Show on Timeline" })).toBeNull();
  });

  // A reader who may not issue commands: an alarm row's Send command reads
  // both for one who may (#2466), and that is not the glance's.
  it("reads neither the endpoint list nor the driver catalog for the cards", async () => {
    const reader = { ...me, permissions: ["system:read", "component:read", "view:read", "location:read"] };
    const { server } = await mountPage(`/web/systems/${SID}`, glancing({ member: true }, { me: reader }));
    await screen.findByTestId("at-a-glance");
    await new Promise((r) => setTimeout(r, 50));
    expect(server.calls.filter((c) => /^\/(endpoints|drivers)$/.test(c.path))).toEqual([]);
  });

  it("renders the same in a blade", async () => {
    await mountBlade("/web/explore", glancing());
    const card = await screen.findByTestId("at-a-glance");
    expect(card.querySelectorAll("[data-testid^=key-row-]")).toHaveLength(1);
  });

  it("opens the system's Timeline lanes on its own starred keys", async () => {
    await mountPage(`/web/systems/${SID}?tab=timeline`, world({ glance: { ...empty, keys: [{ key: "room-temperature", lane: "metric", every_seconds: 60 }], members: [] } }));
    const lane = await screen.findByTestId("timeline-lane-metrics");
    await waitFor(() => expect(lane.textContent).toContain("1"));
    cleanup();
    await mountPage(`/web/systems/${SID}?tab=timeline`, glancing({}));
    expect((await screen.findByTestId("timeline-lane-metrics")).textContent).toContain("0");
  });
});

describe("a system's Relationships panel (#3632)", () => {
  const observed = {
    system: "boardroom",
    relationships: [
      { id: uuidFor("sd-rel"), type: "manages", upstream: "ucc-platform", upstream_id: uuidFor("sd-ucc"), upstream_kind: "component", upstream_instance: "R-415A", downstream: "boardroom", downstream_id: SID, downstream_kind: "system", key: "ucc-room-id", value: "R-415A", upstream_verb: "manages", downstream_verb: "managed by", by: "hand", created_at: ago(3600_000) },
    ],
  };

  it("lists on its own tab what manages the system, and no longer on the Overview", async () => {
    await mountPage(`/web/systems/${SID}`, world({ relationships: observed }));
    await screen.findByTestId("overview-tab");
    expect(screen.queryByTestId("relationships")).toBeNull();
    fireEvent.click(screen.getByRole("tab", { name: "Relationships" }));
    const tree = await screen.findByTestId("relationship-tree");
    expect(within(tree).getByText("ucc-platform")).toBeTruthy();
    // The one way it is joined, and the record the managing component knows it by.
    expect(tree.textContent).toContain("managed by");
    expect(tree.textContent).toContain("R-415A");
    expect(tree.textContent).toContain("not reported yet");
    // A system has no dependency of its own to add.
    expect(screen.queryByRole("button", { name: "Add relationship" })).toBeNull();
  });

  it("leaves the number off the tab for a reader who may not see it all (#4100)", async () => {
    const item = { id: "first_match~1", // an item's address, not a uuid
      kind: "first_match", subject: { kind: "record", name: "R-9", key: "ucc-room-id" }, upstream: { kind: "component", id: uuidFor("sd-ucc"), name: "ucc", label: "UCC Platform" },
      matched_on: { field: "UCC room id", value: "R-9", components: [] }, choices: [{ kind: "system", id: SID, name: "sys" }], found: 1, can_approve: true, permissions: [], missing: [], proposed_at: ago(60_000) };
    await mountPage(`/web/systems/${SID}`, world({ approvals: [item], me: { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["*:read", "component:update"], fleet_permissions: [], grants: [] } }));
    expect(await screen.findByRole("tab", { name: "Relationships (pending)" })).toBeTruthy();
  });

  it("wears the count of what is pending on its tab, and lists it there", async () => {
    const item = { id: "first_match~1", // an item's address, not a uuid
      kind: "first_match", subject: { kind: "record", name: "R-9", key: "ucc-room-id" }, upstream: { kind: "component", id: uuidFor("sd-ucc"), name: "ucc", label: "UCC Platform" },
      matched_on: { field: "UCC room id", value: "R-9", components: [] }, choices: [{ kind: "system", id: SID, name: "sys" }], found: 1, can_approve: true, permissions: [], missing: [], proposed_at: ago(60_000) };
    await mountPage(`/web/systems/${SID}`, world({ approvals: [item] }));
    const tab = await screen.findByRole("tab", { name: "Relationships (1)" });
    fireEvent.click(tab);
    expect((await screen.findByTestId("approval-first_match-R-9")).getAttribute("data-state")).toBe("pending");
  });

  it("says there are none on a system with none", async () => {
    await mountPage(`/web/systems/${SID}?tab=relationships`);
    expect(await screen.findByText("No relationships.")).toBeTruthy();
  });
});

describe("where a system inside another is", () => {
  // The outer system's location stands in for one the inner system does not have
  // (#4030), and the card says which it is.
  const cardOf = async (inherited: boolean) => {
    await mountPage(undefined, world({ fleet: { ...view, systems: [{ ...view.systems![0], location_inherited: inherited || undefined }, { ...view.systems![0], id: uuidFor("sd-outer"), name: "hall", label: "Hall", dots: [] }] } }));
    return screen.findByTestId("location-card");
  };

  it("marks the location as the outer system's", async () => {
    const card = await cardOf(true);
    expect(within(card).getByRole("link", { name: "Boardroom A" })).toBeTruthy();
    expect(within(card).getByTestId("location-provenance")).toHaveTextContent(/^from the system it is in$/);
  });

  it("marks nothing on a location of its own", async () => {
    expect(within(await cardOf(false)).queryByTestId("location-provenance")).toBeNull();
  });
});

// The page shows the health the server recorded, its reason and its root, and
// works nothing out from the slots (#3645). A child system in a slot is a
// system everywhere on the page.
describe("a system's recorded health on its page (#3645)", () => {
  const HALF = uuidFor("sd-half-a");
  const root = { id: "al-root", component: "half-display", component_id: uuidFor("sd-c-half-display"), message: "Power supply failed", raised_at: "2026-08-15T14:20:00Z" };
  const childAlarm = { id: "al-kid", component: "", component_id: "", system: "half-a", system_id: HALF, severity: "high", message: "A slot is short", raised_at: "2026-08-15T14:20:00Z", acknowledged: false };
  const halves = {
    name: "halves", label: "Halves", quorum: 2, satisfying: 0, healthy: 0, short: 2, spare: 0, impaired: true, active: true,
    assigned_to: ["half-a"], hidden: 0, down: ["half-a"], alarms: [childAlarm],
  };
  const parent = {
    ...health, owner_kind: "system", health: "outage", cause: "own", reason: "alarm on slot halves: A slot has fewer working members than it needs",
    slots: [halves],
    members: [{ kind: "system", id: HALF, name: "half-a", health: "outage", outside_slot: false, slot: "halves", alarms: [childAlarm] }],
    root_alarm: root,
    alarms: [{ id: "al-own", severity: "high", message: "A slot has fewer working members than it needs", raised_at: "2026-08-15T14:20:00Z", acknowledged: false, slots: [{ slot: "halves", system: "half-a", system_id: HALF }] }],
  };
  const slots = [{ name: "halves", label: "Halves", quorum: 2, assigned: 1, understaffed: 1, from_standard: true, holds: "systems", accepted_standards: [], accepted_types: [], pinned_products: [], assigned_to: ["half-a"], positions: [1], position_labels: [] }];
  const systems = [
    { id: SID, name: "boardroom", label: "Boardroom", standard: "huddle-room", location_id: room, actions: ["update"] },
    { id: HALF, name: "half-a", label: "Half A", parent_id: SID, actions: [] },
  ];
  const mountParent = (over: object = {}, declared = slots) => mountPage(undefined, world({ health: { ...parent, ...over }, slots: declared, systems }));

  // The header states the health and facts and stays the same size: what is
  // wrong, on which slot, and what caused it are the Alarms card's.
  it("states health and facts only: no reason, no cause, no since-when", async () => {
    await mountParent();
    const header = screen.getByTestId("system-header");
    expect(within(header).queryByTestId("health-reason")).toBeNull();
    expect(within(header).queryByTestId("impacted-by")).toBeNull();
    expect(within(header).queryByTestId("since-line")).toBeNull();
    expect(header.textContent).not.toMatch(/alarm on slot|caused by|impacted by|than it needs/);
  });

  it("reads the same healthy, degraded and out, apart from the health itself", async () => {
    const facts = async (over: object) => {
      await mountParent(over);
      const header = screen.getByTestId("system-header");
      const text = header.textContent!.replace(/healthy|degraded|outage/, "").replace(/\s+/g, " ");
      cleanup();
      return text;
    };
    const healthy = await facts({ health: "healthy", cause: undefined, reason: "", alarms: [], root_alarm: undefined });
    expect(await facts({ health: "degraded", cause: "own" })).toBe(healthy);
    expect(await facts({ health: "outage", cause: "impacted" })).toBe(healthy);
  });

  it("puts what is wrong, its slot and its cause in the Alarms card", async () => {
    await mountParent({
      alarms: [{
        id: "al-own", severity: "high", message: "A slot has fewer working members than it needs", raised_at: "2026-08-15T14:20:00Z", acknowledged: false,
        caused: true, root_alarm: { id: "al-root", component: "half-display", component_id: root.component_id, component_label: "Half Display", message: "Power supply failed" },
        slots: [{ slot: "halves", system: "half-a", system_id: HALF }],
      }],
    });
    const row = (await screen.findByTestId("alarms-box")).querySelector<HTMLElement>("[data-alarm=al-own]")!;
    expect(row).toHaveTextContent("A slot has fewer working members than it needs");
    expect(within(row).getByTestId("alarm-on")).toHaveTextContent("Halves");
    expect(within(row).getByTestId("alarm-cause")).toHaveTextContent("Half Display");
  });

  it("names a cause the reader may not open as plain text, with no link", async () => {
    await mountParent({
      alarms: [{
        id: "al-own", severity: "high", message: "A slot has fewer working members than it needs", raised_at: "2026-08-15T14:20:00Z", acknowledged: false,
        caused: true, root_alarm: { component: "half-display", component_label: "Half Display" },
        slots: [{ slot: "halves", system: "half-a", system_id: HALF }],
      }],
      root_alarm: { component: "half-display", component_label: "Half Display" },
    });
    const box = await screen.findByTestId("alarms-box");
    const cause = within(box.querySelector<HTMLElement>("[data-alarm=al-own]")!).getByTestId("alarm-cause");
    expect(cause).toHaveTextContent("Half Display");
    expect(cause.querySelector("a")).toBeNull();
    expect(screen.getByTestId("system-header").textContent).not.toMatch(/Half Display/);
  });

  it("shows a short slot in the Components list, not in the header", async () => {
    // Not healthy with no open alarm: a seat nobody has filled. The list shows the gap.
    await mountParent({
      health: "incomplete", reason: "slot halves is short 1 (never installed)", alarms: [], root_alarm: undefined,
      slots: [{ ...halves, alarms: [], down: [], satisfying: 1, short: 1, impaired: false }],
      members: [{ kind: "system", id: HALF, name: "half-a", health: "healthy", outside_slot: false, slot: "halves", alarms: [] }],
    });
    const header = screen.getByTestId("system-header");
    expect(header).not.toHaveTextContent("never installed");
    expect(within(header).queryByTestId("slots-short")).toBeNull();
    expect(screen.queryByTestId("alarms-box")).toBeNull();
    expect(within(screen.getByTestId("slotgroup-halves")).getByTestId("empty-slot")).toBeTruthy();
  });

  it("opens a child system from its row as a system, by its label", async () => {
    await mountParent();
    const row = screen.getByTestId(`member-${HALF}`);
    expect(row).toHaveTextContent("Half A");
    fireEvent.click(row);
    expect((await screen.findByRole("dialog")).getAttribute("aria-labelledby")).toBe(`blade-title-system-${HALF}`);
  });

  it("opens a child system from its alarm, and acknowledges it on that system", async () => {
    const { server } = await mountParent();
    server.set("POST /systems/{name}/alarms/{id}:acknowledge", { ...childAlarm, acknowledged: true });
    const strip = screen.getByTestId("alarms-box");
    const row = strip.querySelector<HTMLElement>("[data-alarm=al-kid]")!;
    fireEvent.click(within(row).getByRole("button", { name: /^Acknowledge/ }));
    await waitFor(() => expect(server.callsTo("POST", `/systems/${HALF}/alarms/al-kid:acknowledge`)).toHaveLength(1));
    fireEvent.click(within(strip).getByRole("button", { name: "Half A" }));
    expect((await screen.findByRole("dialog")).getAttribute("aria-labelledby")).toBe(`blade-title-system-${HALF}`);
  });

  it.each([
    ["outage", "border-error/40"],
    ["degraded", "border-warning/40"],
    ["healthy", "border-base-300"],
  ])("gives the Alarms box the tone of a recorded %s, whatever its alarms are", async (state, tone) => {
    await mountParent({ health: state });
    expect(screen.getByTestId("alarms-box").classList.contains(tone)).toBe(true);
  });

  it("names the list for what it holds, and the count too", async () => {
    await mountParent();
    expect(screen.getByText("Components and systems")).toBeTruthy();
    expect(screen.getByTestId("child-system-count")).toHaveTextContent("1 system");
  });

  it("counts no components on a system that holds only systems", async () => {
    const childrenOnly = { ...view, systems: [{ ...view.systems![0], dots: [] }] };
    await mountPage(undefined, world({ health: parent, slots, systems, fleet: childrenOnly }));
    expect(screen.getByTestId("child-system-count")).toHaveTextContent("1 system");
    expect(screen.queryByTestId("component-count")).toBeNull();
  });
});

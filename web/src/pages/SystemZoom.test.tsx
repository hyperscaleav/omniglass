import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within, renderRoutes } from "../testing/render";
import { query, useLocation } from "@solidjs/router";
import Systems from "./Systems";
import { withTopBar } from "../lib/testheader";
import { type FleetView } from "../lib/fleet";
import { systemHealthKeys, type FleetHealth } from "../lib/health";
import { type Me } from "../lib/auth";
import { SYSTEM_PAGE_READS } from "../lib/system_page_reads.gen";
import { uuidFor } from "../lib/testids";
import { SEEDED_LEVELS } from "../lib/testseverity";
import type { EffectiveSlot } from "../lib/system_zoom";
import { answerConfirms } from "../lib/confirm.testkit";
import { pageHeader } from "../lib/handover";
import { serve, reply, type Req, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { idleWatch } from "../testing/idle_watch";
import { revalidated } from "../lib/read";
import { ago, freezeClock, FROZEN_NOW } from "../testing/clock";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// The system zoom's chrome (#636): one card per slot with the server's own
// arithmetic, choices grouped with the active alternate marked and the losing
// build quiet, shared occupants chipped, and the no-slot strip a state rather
// than an error. The identity route's default face (ADR-0129).

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

const view: FleetView = {
  locations: [
    {
      id: uuidFor("szp-room"),
      name: "boardroom-a",
      label: "Boardroom A",
      location_type: "room",
      location_type_id: uuidFor("szpt-room"),
      parent: "",
      health: "degraded",
    },
  ],
  systems: [
    {
      id: uuidFor("szp-sys"),
      name: "boardroom",
      label: "Boardroom",
      location: uuidFor("szp-room"),
      health: "degraded",
      dots: [
        { component: uuidFor("szp-c-bar"), name: "videobar-1", health: "healthy", primary: true, shared: true },
        { component: uuidFor("szp-c-power"), name: "device-1", health: "healthy", primary: true, shared: false },
        { component: uuidFor("szp-c-mic"), name: "mic-1", health: "outage", primary: true, shared: false },
      ],
    },
    {
      id: uuidFor("szp-other"),
      name: "overflow",
      label: "Overflow Room",
      location: null,
      health: "healthy",
      dots: [{ component: uuidFor("szp-c-bar"), name: "videobar-1", health: "healthy", primary: false, shared: true }],
    },
  ],
} as unknown as FleetView;

const health: FleetHealth = {
  health: "healthy",
  slots: [
    {
      name: "main-display", label: "Main Display", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
      impaired: true, active: true, assigned_to: [], down: [], alarms: [],
    },
    {
      name: "room-mic", label: "Room Microphone", quorum: 2, satisfying: 1, healthy: 1, short: 1, spare: 1,
      impaired: true, active: true, assigned_to: ["videobar-1", "mic-1"], down: ["mic-1"],
      alarms: [{ id: "al-1", component: "mic-1", component_id: uuidFor("szp-c-mic"), severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" }],
    },
    {
      name: "conf-bar", label: "Conferencing Bar", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0,
      impaired: false, active: true, assigned_to: ["videobar-1"], down: [], alarms: [],
      choice: "conferencing", alternate: "all-in-one",
    },
    {
      name: "conf-codec", label: "conf-codec", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
      impaired: true, active: false, assigned_to: [], down: [], alarms: [],
      choice: "conferencing", alternate: "component-system",
    },
  ],
  systems: [],
  transitions: [
    { ts: "2026-08-01T09:00:00Z", health: "healthy" },
    { ts: "2026-08-15T14:20:00Z", health: "degraded" },
  ],
} as unknown as FleetHealth;

const declared = [
  {
    name: "main-display", label: "Main Display", quorum: 1, assigned: 0, understaffed: 1, from_standard: true,
    accepted_types: ["display"], pinned_products: [], assigned_to: [], positions: [], position_labels: [],
  },
  {
    name: "room-mic", label: "Room Microphone", quorum: 2, assigned: 2, from_standard: true,
    accepted_types: ["video-bar"], pinned_products: [], assigned_to: ["videobar-1", "mic-1"], positions: [1, 2], position_labels: [],
  },
  {
    name: "conf-bar", label: "Conferencing Bar", quorum: 1, assigned: 1, from_standard: true,
    accepted_types: ["video-bar"], pinned_products: [], assigned_to: ["videobar-1"], alternate: "conferencing/all-in-one",
    positions: [1], position_labels: [],
  },
  {
    name: "conf-codec", label: "conf-codec", quorum: 1, assigned: 0, from_standard: true,
    accepted_types: ["codec"], pinned_products: [], assigned_to: [], alternate: "conferencing/component-system",
    positions: [], position_labels: [],
  },
] as unknown as EffectiveSlot[];

const SYS = uuidFor("szp-sys");
const OTHER = uuidFor("szp-other");
const noGlance = { keys: [], properties: [], metrics: [], instances: [], members: [] };

type Reads = { health?: FleetHealth; metrics?: unknown[]; standards?: unknown[]; me?: Me; members?: unknown[]; over?: Table };

// What the API answers for these systems and their place. A test that wants the
// page to read something else passes it in `over`, or sets a route later.
function world(r: Reads = {}): Table {
  const report = r.health ?? health;
  return {
    "/auth/me": r.me ?? me,
    ...SCHEDULE_ROUTES,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/views/fleet": view,
    "/systems": { systems: [{ id: SYS, name: "boardroom", label: "Boardroom", standard: "huddle-room" }] },
    "/locations": { locations: [{ id: uuidFor("szp-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", actions: ["update"] }] },
    "/location-types": { location_types: [{ id: uuidFor("szpt-room"), name: "room", label: "Room", allowed_parent_types: [] }] },
    "/tags": { tags: [] },
    "/systems/{name}/health": (req: Req) => (req.params.name === OTHER ? { ...health, slots: [], transitions: [] } : report),
    "/systems/{name}/slots": (req: Req) => ({ slots: req.params.name === OTHER ? [] : declared }),
    "/systems/{name}/member-systems": { members: [] },
    "/systems/{name}/members": (req: Req) => ({ members: r.members ?? memberRowsOf(view, req.params.name) }),
    "/systems/{name}/metrics": (req: Req) => ({ metrics: req.params.name === OTHER ? [] : (r.metrics ?? []) }),
    "/systems/{name}/properties": {
      properties: [
        { property_type_name: "room-owner", label: "Room owner", value: "\"facilities\"", from_contract: true, source: "default" },
        // An off-contract value is one the system set: is_set, as the read returns it.
        { property_type_name: "asset-tag", label: "Asset tag", value: "\"A-100\"", set_value: "\"A-100\"", is_set: true, from_contract: false, source: "self" },
      ],
    },
    "/standards": { standards: r.standards ?? [] },
    "/system-types": { system_types: [] },
    "/components": { components: [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    "/endpoints": { endpoints: [] },
    "/drivers": { drivers: [] },
    "/auth/status": { setup_complete: true },
    "/auth/me/notifications": { notifications: [], unread: 0 },
    "/property-types": { properties: [] },
    "/event-rules": { event_rules: [] },
    "/calc-rules": { calc_rules: [] },
    "/system-event-rules": { system_event_rules: [] },
    "/system-calc-rules": { calc_rules: [] },
    "/systems/{name}/system-event-rules": { system_event_rules: [] },
    "/systems/{name}/relationships": { system: "", relationships: [], hidden: 0 },
    "/systems/{name}/connections": { connections: [] },
    "/views/systems/{name}/system-event-rules": { system_event_rules: [], actions: [] },
    "/views/systems/{name}/system-calc-rules": { calc_rules: [], actions: [] },
    "/views/systems/{name}/glance": noGlance,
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
    "/components/{name}/power": { component: "x", supplies: [] },
    "/components/{name}/relationships": { relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 },
    "/components/{name}/unmatched": { records: [] },
    "/approvals": { approvals: [] },
    "/components/{name}/instances": { keys: [] },
    "/components/{name}/memberships": { memberships: [] },
    "/components/{name}/metrics": { metrics: [] },
    "/components/{name}/properties": { properties: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/locations/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/outposts": { outposts: [] },
    "/components/{name}/reachability": { component: "mic-1", endpoints: [] },
    "/components/{name}/simulation": { component: "mic-1", surfaces: [] },
    "POST /views:run": { results: [], cursor: "" },
    "/views:watch": idleWatch,
    ...r.over,
  };
}

async function mount(path = `/web/systems/${SYS}`, healthOverride: FleetHealth = health, metrics: unknown[] = [], standards: unknown[] = [], meOverride: Me = me, membersOverride?: unknown[], over: Table = {}) {
  const server = serve(world({ health: healthOverride, metrics, standards, me: meOverride, members: membersOverride, over }));
  window.history.pushState({}, "", path);
  const Page = withTopBar(Systems);
  const r = renderRoutes([
    { path: "/systems/:id", component: () => <SignedIn><Page /></SignedIn> },
    { path: "/locations/:id", component: () => <div data-testid="location-page" /> },
    { path: "/explore", component: () => <div data-testid="fleet-page" /> },
    { path: "/components/:id", component: () => {
            const loc = useLocation();
            return <div data-testid="component-page">{loc.pathname + loc.search}</div>;
          } },
  ], { base: "/web" });
  await server.settle();
  return Object.assign(r, { server });
}

// The members read the fleet view's dots stand for: one row per member, each
// carrying the component's own health.
function memberRowsOf(v: FleetView, systemId: string, healths: Record<string, string> = {}) {
  const sys = (v.systems ?? []).find((s) => s.id === systemId);
  return (sys?.dots ?? []).map((d) => ({
    system: sys!.name, system_id: systemId, component: d.name, component_id: d.component,
    primary: d.primary, system_count: d.shared ? 2 : 1, component_health: healths[d.name] ?? d.health,
  }));
}

afterEach(cleanup);

// The clock stands still (#3499), so every age and range below is exact.
freezeClock();

// An alarm's row opens it in the side panel (#3671), which holds its full text,
// its rule, what caused it, its actions and its timeline.
const openAlarm = async (box: HTMLElement, message: string) => {
  fireEvent.click(within(box).getByText(message));
  return (await screen.findByTestId("alarm-full-message")).closest<HTMLElement>("[role=dialog]")!;
};

describe("the system zoom", () => {
  it("says once that the server is down, and keeps the page (#4398)", async () => {
    const { server } = await mount();
    const down = () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500);
    server.set("/views/fleet", down);
    server.set("/systems/{name}/health", down);
    await revalidated();
    await Promise.all(systemHealthKeys(SYS).map((k) => revalidated(k)));
    await server.settle();
    expect(screen.getAllByText(/the database is down/)).toHaveLength(1);
    expect(screen.getByTestId("system-detail")).toBeTruthy();
  });

  // #790 reshaped the body to components-first; the behaviors the retired
  // one-card-per-slot tests pinned live on in the group and card forms below.
  it("arithmetic renders only where a slot earned a group; the 1:1 case carries none", async () => {
    await mount();
    expect(within(screen.getByTestId("slotgroup-room-mic")).getByText(/1 of 2/)).toBeTruthy();
    expect(within(screen.getByTestId(`member-${uuidFor("szp-c-bar")}`)).queryByText(/of \d/)).toBeNull();
  });

  it("an unstaffed slot wears no health, and a slot the system's own alarm names wears that alarm's effect", async () => {
    await mount(undefined, { ...health, alarms: [{ id: "own", severity: "average", message: "A slot has no spare left", raised_at: "2026-08-15T14:20:00Z", slots: [{ slot: "room-mic" }] }] } as unknown as FleetHealth);
    expect(within(screen.getByTestId("slotgroup-main-display")).getByText("0 of 1").className).not.toContain("text-incomplete");
    expect(within(screen.getByTestId("slotgroup-room-mic")).getByText(/1 of 2/).className).toContain("text-warning");
    expect(within(screen.getByTestId(`member-${uuidFor("szp-c-mic")}`)).getByText("mic-1")).toBeTruthy();
  });

  it("the build not in use never renders", async () => {
    await mount();
    expect(screen.queryByText(/conf-codec/)).toBeNull();
  });

  it("an occupant serving another system carries a badge naming it", async () => {
    await mount();
    const row = screen.getByTestId(`member-${uuidFor("szp-c-bar")}`);
    expect(within(row).getByText(/also in Overflow Room/)).toBeTruthy();
  });

  it("a no-slot member's card opens its component blade too (#799)", async () => {
    await mount();
    fireEvent.click(screen.getByTestId(`member-${uuidFor("szp-c-power")}`));
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toBe(`blade-title-component-${uuidFor("szp-c-power")}`);
  });

  it("a spare beyond quorum reads on the group header", async () => {
    await mount();
    expect(within(screen.getByTestId("slotgroup-room-mic")).getByText(/1 spare/)).toBeTruthy();
  });


  // #4050: the header states the health and facts. Since when is the alarms'
  // age and the history strip's, and what is short is the alarms' to say.
  it("the header says no since-when and nothing about what is short", async () => {
    await mount();
    const header = screen.getByTestId("system-header");
    expect(within(header).queryByTestId("since-line")).toBeNull();
    expect(within(header).queryByText(/since/)).toBeNull();
    expect(within(header).queryByText(/slots filled/)).toBeNull();
  });

  it("a fully staffed room says nothing about slots: deployed is the norm, not an achievement", async () => {
    const full = {
      ...health,
      health: "healthy",
      slots: (health.slots ?? []).map((r) => ({
        ...r,
        satisfying: r.quorum,
        short: 0,
        impaired: false,
        down: [],
        alarms: [],
        assigned_to: Array.from({ length: Math.max(r.quorum, (r.assigned_to ?? []).length) }, (_, i) => (r.assigned_to ?? [])[i] ?? `filler-${r.name}-${i}`),
      })),
    } as FleetHealth;
    await mount(undefined, full);
    expect(within(screen.getByTestId("system-header")).queryByText(/slots filled/)).toBeNull();
  });

  it("renders the active alarms above the slots, each naming its component, and its slot in the side panel", async () => {
    await mount();
    const strip = screen.getByTestId("alarms-box");
    expect(within(strip).getByText("No route to host")).toBeTruthy();
    expect(within(strip).getByRole("button", { name: "mic-1" })).toBeTruthy();
    const panel = await openAlarm(strip, "No route to host");
    expect(within(panel).getByText(/Room Microphone/)).toBeTruthy();
    expect(await within(panel).findByRole("list", { name: "Timeline of No route to host" })).toBeTruthy();
  });

  // A component in no slot counts toward the system's health, since nothing
  // covers for it (#3697): its alarm is on the strip as "not in a slot", the
  // system's own alarm names it the same way, and the notice says it counts.
  it("shows an outside-a-slot member's alarm and the system alarm it raised", async () => {
    const outside = {
      ...health,
      slots: (health.slots ?? []).map((r) => ({ ...r, impaired: false, down: [], alarms: [] })),
      health: "outage",
      reason: "alarm on amp-1 (not in a slot): A component is down",
      alarms: [{ id: "sys-out", severity: "high", message: "A component is down", raised_at: "2026-08-15T15:00:01Z", raised_by_rule: "component-outage",
        slots: [{ slot: "", component: "amp-1", component_id: uuidFor("szp-c-amp") }] }],
      members: [{ name: "amp-1", id: uuidFor("szp-c-amp"), health: "outage", outside_slot: true,
        alarms: [{ id: "al-amp", component: "amp-1", component_id: uuidFor("szp-c-amp"), severity: "high", message: "Amplifier powered off", raised_at: "2026-08-15T15:00:00Z", acknowledged: false }] }],
    } as unknown as FleetHealth;
    await mount(undefined, outside);
    expect(within(screen.getByTestId("system-header")).getByText("outage")).toBeTruthy();
    const strip = screen.getByTestId("alarms-box");
    expect(within(strip).getByText("Amplifier powered off")).toBeTruthy();
    expect(within(strip).getByText("A component is down")).toBeTruthy();
    expect(within(await openAlarm(strip, "Amplifier powered off")).getByText(/not in a slot/)).toBeTruthy();
    const notice = screen.getByTestId("outside-slot-notice").textContent ?? "";
    expect(notice).toContain("1 component is not in a slot: amp-1.");
    expect(notice).toContain("Nothing covers for it");
    expect(notice).not.toContain("does not count");
  });

  // A half-built system reads healthy with the system-incomplete Warning open:
  // the Warning shows beside its other alarms and says it moves no health.
  it("shows the system-incomplete Warning with its other alarms, and the system reads healthy", async () => {
    const warned = {
      ...health,
      health: "healthy",
      alarms: [{ id: "sys-inc", severity: "warning", message: "A slot has fewer components than it needs", raised_at: "2026-08-15T15:00:01Z", raised_by_rule: "system-incomplete",
        slots: [{ slot: "main-display" }, { slot: "room-mic" }] }],
    } as unknown as FleetHealth;
    await mount(undefined, warned);
    expect(within(screen.getByTestId("system-header")).getByText("healthy")).toBeTruthy();
    expect(within(screen.getByTestId("system-header")).queryByText("incomplete")).toBeNull();
    const strip = screen.getByTestId("alarms-box");
    expect(within(strip).getByText("A slot has fewer components than it needs")).toBeTruthy();
    expect(within(await openAlarm(strip, "A slot has fewer components than it needs")).getByTestId("alarm-no-effect").textContent).toBe("does not affect health");
  });

  // The strip is where a storm is triaged from (#990): acknowledging a causing
  // alarm must not need the component's own page.
  describe("acknowledging from the Alarms box", () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["system:read", "component:read", "location:read"], grants: [] };
    const responder: Me = { ...viewer, permissions: [...(viewer.permissions ?? []), "alarm:acknowledge"] };
    const withAck = (ack: object): FleetHealth => ({
      ...health,
      slots: (health.slots ?? []).map((r) => ({ ...r, alarms: (r.alarms ?? []).map((a) => ({ ...a, ...ack })) })),
    }) as FleetHealth;

    it("offers Acknowledge on an unacknowledged causing alarm when the user may", async () => {
      await mount(undefined, health, [], [], responder);
      const strip = screen.getByTestId("alarms-box");
      expect(within(strip).getByRole("button", { name: "Acknowledge No route to host" })).toBeTruthy();
      expect(within(strip).queryByRole("img", { name: /^Acknowledged/ })).toBeNull();
    });

    it("hides Acknowledge from a user without alarm:acknowledge", async () => {
      await mount(undefined, health, [], [], viewer);
      expect(within(screen.getByTestId("alarms-box")).queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
    });

    it("shows who acknowledged and when, and no button, on an acknowledged alarm", async () => {
      await mount(undefined, withAck({ acknowledged: true, acknowledged_at: "2026-08-15T15:00:00Z", acknowledged_by: "alice" }), [], [], responder);
      const strip = screen.getByTestId("alarms-box");
      expect(within(strip).queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
      expect(within(strip).getAllByRole("img", { name: "Acknowledged by alice" }).length).toBeGreaterThan(0);
      expect(within(await openAlarm(strip, "No route to host")).getByText(/^by alice, /)).toBeTruthy();
    });

    it("refreshes the strip: acknowledging invalidates the system health read", async () => {
      const { server } = await mount(undefined, health, [], [], responder, undefined, { "POST /components/{name}/alarms/{id}:acknowledge": { id: "al-1", acknowledged: true } });
      const healthReads = () => server.calls.filter((c) => c.method === "GET" && c.path === `/systems/${uuidFor("szp-sys")}/health`).length;
      const before = healthReads();
      fireEvent.click(within(screen.getByTestId("alarms-box")).getByRole("button", { name: /^Acknowledge/ }));
      await waitFor(() => expect(server.calls.some((c) => c.method === "POST" && c.path.endsWith("/alarms/al-1:acknowledge"))).toBe(true));
      await waitFor(() => expect(healthReads()).toBeGreaterThan(before));
    });
  });

  // The report names an alarm's component by name and by uuid (#557): the
  // link and the card's message key on the uuid, the text is the name.
  it("an alarm opens its component's blade by uuid, and its message rides that component's card", async () => {
    await mount();
    expect(within(screen.getByTestId(`member-${uuidFor("szp-c-mic")}`)).getByText("No route to host")).toBeTruthy();
    fireEvent.click(within(screen.getByTestId("alarms-box")).getByRole("button", { name: "mic-1" }));
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toBe(`blade-title-component-${uuidFor("szp-c-mic")}`);
  });

  // The strip's tone and each marker's follow the catalog's outage flag (#917).
  it("tones the alarm strip by the health the server recorded, and each alarm by its own level", async () => {
    await mount(undefined, { ...health, health: "outage" } as FleetHealth);
    const strip = screen.getByTestId("alarms-box");
    expect(strip.classList.contains("border-error/40")).toBe(true);
    expect(within(strip).getByText("High").classList.contains("badge-error")).toBe(true);
    cleanup();
    const degrading = { ...health, health: "degraded", slots: (health.slots ?? []).map((r) => ({ ...r, alarms: (r.alarms ?? []).map((a) => ({ ...a, severity: "average" })) })) } as FleetHealth;
    await mount(undefined, degrading);
    const amber = screen.getByTestId("alarms-box");
    expect(amber.classList.contains("border-warning/40")).toBe(true);
    expect(within(amber).getByText("Average").classList.contains("badge-average")).toBe(true);
  });

  // The header says since when (#872); Overview's strip is the 30-day record
  // behind Uptime, and the Timeline's Health lane is the range's (#3097).
  it("draws the 30-day record on Overview and none of the retired Activity's history", async () => {
    await mount();
    expect(screen.getByTestId("health-history-30d")).toBeTruthy();
    expect(screen.queryByTestId("health-history-full")).toBeNull();
  });

  it("a legacy ?zoom=1 deep link still lands on the workspace: old links never break", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?zoom=1`);
    expect(screen.getByTestId("system-header")).toBeTruthy();
  });

});

describe("the components-first body (#790)", () => {
  it("a 1:1 occupant is one row naming its slot, no group and no arithmetic", async () => {
    await mount();
    const row = screen.getByTestId(`member-${uuidFor("szp-c-bar")}`);
    expect(within(row).getByText("videobar-1")).toBeTruthy();
    expect(within(row).getByText("Conferencing Bar")).toBeTruthy();
    expect(within(row).queryByText(/satisfying/)).toBeNull();
  });

  it("the choice jargon never renders: no 'built as', no choice eyebrow", async () => {
    await mount();
    expect(screen.queryByText(/built as/)).toBeNull();
    expect(screen.queryByText(/conferencing$/i)).toBeNull();
  });

  it("an unstaffed slot renders as an empty group wearing its badge and arithmetic", async () => {
    await mount();
    const g = screen.getByTestId("slotgroup-main-display");
    expect(within(g).getByText("Main Display")).toBeTruthy();
    expect(within(g).getByText(/0 of 1/)).toBeTruthy();
    expect(within(g).getAllByTestId("empty-slot").length).toBe(1);
  });

  it("a short slot renders as a group with its occupants inside and the gap named", async () => {
    await mount();
    const g = screen.getByTestId("slotgroup-room-mic");
    expect(within(g).getByText(/1 of 2/)).toBeTruthy();
    expect(within(g).getByTestId(`member-${uuidFor("szp-c-mic")}`)).toBeTruthy();
    // Both seats are staffed; the down mic still holds its seat, so the gap
    // is the arithmetic's to name, and no slot is drawn empty.
    expect(within(g).queryAllByTestId("empty-slot").length).toBe(0);
  });

  it("a no-slot member is a row saying so, not a strip of chips", async () => {
    await mount();
    const row = screen.getByTestId(`member-${uuidFor("szp-c-power")}`);
    expect(within(row).getByText("no slot")).toBeTruthy();
    expect(screen.queryByTestId("no-slot-strip")).toBeNull();
  });

  it("clicking a row opens the component blade; Expand promotes to the leaf (#799)", async () => {
    await mount();
    fireEvent.click(screen.getByTestId(`member-${uuidFor("szp-c-bar")}`));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(within(blade).getByRole("button", { name: "Expand" }));
    const page = await screen.findByTestId("component-page");
    expect(page.textContent).toBe(`/web/components/${uuidFor("szp-c-bar")}`);
  });
});

describe("the metrics are said once (#872)", () => {
  // The KPI tiles retired into Data (#872) and Data into Telemetry (#3097):
  // two renderings of the same values was the audit's finding. Telemetry lists
  // every value once; Overview draws none.
  it("draws no tile row and no chart on Overview; Telemetry carries each metric's latest value once", async () => {
    await mount(undefined, health, [
      { metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", value: 23.5, is_sampled: true, from_contract: true, required: false },
    ]);
    expect(screen.queryByTestId("kpi-tiles")).toBeNull();
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
    expect(screen.queryByText("23.5")).toBeNull();
    cleanup();
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=telemetry`, health, [
      { metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", value: 23.5, is_sampled: true, from_contract: true, required: false },
    ]);
    const row = await screen.findByTestId("key-row-room-temperature");
    expect(within(row).getByText("23.5")).toBeTruthy();
    expect(screen.getAllByText("23.5").length).toBe(1);
  });
});

describe("the map tab (#791)", () => {
  const MAPPED = [{
    id: uuidFor("szp-std"), name: "huddle-room", label: "Huddle Room", official: false,
    map: { aspect: 1.5, positions: [
      { slot: "room-mic", position: 1, x: 0.32, y: 0.52 },
      { slot: "room-mic", position: 2, x: 0.68, y: 0.52 },
      { slot: "main-display", position: 1, x: 0.5, y: 0.06 },
    ] },
  }];

  it("a standard with a map draws it inside Overview; without one there is no map, and the rail has no tab for one", async () => {
    await mount(undefined, health, [], MAPPED);
    expect(screen.getByTestId("system-map")).toBeTruthy();
    expect(screen.queryByRole("tab", { name: "Map" })).toBeNull();
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Telemetry", "Timeline", "Relationships", "Configure"]);
    cleanup();
    await mount();
    expect(screen.getByTestId("tab-rail")).toBeTruthy();
    expect(screen.queryByTestId("system-map")).toBeNull();
  });

  it("the map tab renders one marker per declared position of the build in use, occupants by label and gaps by slot", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    const map = screen.getByTestId("system-map");
    const markers = within(map).getAllByTestId(/^mapmarker-/);
    expect(markers).toHaveLength(3);
    expect(within(screen.getByTestId("mapmarker-room-mic-2")).getByText("mic-1")).toBeTruthy();
    expect(within(screen.getByTestId("mapmarker-main-display-1")).getByText("Main Display")).toBeTruthy();
  });

  // A marker is its component's type icon in its own health's hue (#1074,
  // the #1071 colours), its label under it: the same icon, label and health
  // its row shows. An empty position is a dashed ring in the no-data grey,
  // named for its slot.
  it("draws each occupant as its type icon in its health's hue, label under it, and a gap as a grey ring", async () => {
    const glyph = (id: string) => screen.getByTestId(id).querySelector("[data-glyph]")!;
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    expect(glyph("mapmarker-room-mic-1").getAttribute("class")).toContain("text-healthy");
    expect(glyph("mapmarker-room-mic-1").querySelector("svg")).toBeTruthy();
    expect(glyph("mapmarker-room-mic-2").getAttribute("class")).toContain("text-error");
    expect(glyph("mapmarker-main-display-1").getAttribute("class")).toContain("text-faint");
    expect(screen.getByTestId("mapmarker-main-display-1").hasAttribute("data-empty")).toBe(true);
    // label sits under the icon: icon first, then the label, in a column
    const occ = screen.getByTestId("mapmarker-room-mic-1");
    expect(occ.className).toContain("flex-col");
    expect(occ.querySelector("[data-maplabel]")!.textContent).toBe("videobar-1");
    cleanup();
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED, me, memberRowsOf(view, uuidFor("szp-sys"), { "videobar-1": "degraded" }));
    expect(glyph("mapmarker-room-mic-1").getAttribute("class")).toContain("text-warning");
  });

  // The detail rides a tooltip (#1074, tooltips not prose): the slot and its
  // position, the product, the health word, and the alarm behind a red one.
  it("reveals a marker's slot, health and alarm on focus, never inline", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    const marker = screen.getByTestId("mapmarker-room-mic-2");
    expect(marker.textContent).not.toContain("Room Microphone");
    fireEvent.keyDown(document.body, { key: "Tab" });
    marker.focus();
    const tip = await screen.findByTestId("mapmarker-detail");
    expect(tip.textContent).toContain("Room Microphone 2");
    expect(tip.textContent).toContain("outage");
    expect(tip.textContent).toContain("No route to host");
  });

  // A health poll that lands a fresh payload must not rebuild the markers
  // (#1074 review): a rebuilt marker drops keyboard focus and closes an open
  // tooltip every few seconds. Markers are keyed by their slot in the
  // declaration, so the same position keeps its outpost across a poll.
  it("keeps each marker's outpost across a health poll, so focus and an open tooltip survive", async () => {
    const r = await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    const before = screen.getByTestId("mapmarker-room-mic-1");
    // A real change (a new transition), so structural sharing hands the page
    // a new payload and everything derived from it recomputes.
    r.server.set("/systems/{name}/health", {
      ...health,
      transitions: [...(health.transitions ?? []), { ts: "2026-08-16T09:00:00Z", health: "degraded" }],
    });
    await revalidated();
    await r.server.settle();
    expect(screen.getByTestId("mapmarker-room-mic-1")).toBe(before);
  });

  // An empty position is reachable by keyboard too: its tooltip says nobody
  // staffs it, and a mouse is not the only way to ask.
  it("lets the keyboard reach an empty position", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    expect(screen.getByTestId("mapmarker-main-display-1").getAttribute("tabindex")).toBe("0");
  });

  // The marker reads the row's own facts (#1074): once the component, product
  // and type catalogs land, the marker carries the component's display label
  // (not its name slug) and the very glyph its row leads with.
  it("shows the same display label and type icon as the component's row", async () => {
    const r = await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    r.server.set("/component-types", { component_types: [{ id: uuidFor("szp-t-bar"), name: "video-bar", label: "Video Bar", official: true, forked: false, resolved_icon: "video", default_tags: [] }] });
    r.server.set("/products", { products: [{ id: uuidFor("szp-p-bar"), name: "bar-pro", label: "Bar Pro", kind: "device", component_type: "video-bar", component_type_id: uuidFor("szp-t-bar") }] });
    r.server.set("/components", { components: [{ id: uuidFor("szp-c-bar"), name: "videobar-1", label: "Video Bar 1", product: "bar-pro" }] });
    await revalidated();
    await r.server.settle();
    const marker = screen.getByTestId("mapmarker-room-mic-1");
    await waitFor(() => expect(marker.querySelector("[data-maplabel]")?.textContent).toBe("Video Bar 1"));
    const row = screen.getByTestId(`member-${uuidFor("szp-c-bar")}`);
    expect(marker.querySelector("[data-maplabel]")!.textContent).toBe(row.querySelector("[data-label]")!.textContent);
    const rowGlyph = row.querySelector("svg")!;
    const markerGlyph = marker.querySelector("[data-glyph] svg")!;
    expect(markerGlyph.innerHTML).toBe(rowGlyph.innerHTML);
    // and it is the type's glyph, not the fallback a component with no known
    // type wears (mic-1, holding room-mic 2, has no product here)
    expect(markerGlyph.innerHTML).not.toBe(screen.getByTestId("mapmarker-room-mic-2").querySelector("[data-glyph] svg")!.innerHTML);
  });

  // A marker near an edge hangs inward (#1074, toward #1072): a left-edge
  // position anchors at its icon's left, a right-edge one at its right, and one
  // near the bottom puts its label above the icon, so the marker stays inside
  // the box. One in the open stays centred under its point, label below.
  it("anchors a transition marker inward and keeps an open one centred", async () => {
    const EDGES = [{
      ...MAPPED[0],
      map: { aspect: 1.5, positions: [
        { slot: "room-mic", position: 1, x: 0.03, y: 0.5 },
        { slot: "room-mic", position: 2, x: 0.97, y: 0.95 },
        { slot: "main-display", position: 1, x: 0.5, y: 0.3 },
      ] },
    }];
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], EDGES);
    const cls = (id: string) => screen.getByTestId(id).getAttribute("class")!.split(/\s+/);
    expect(cls("mapmarker-room-mic-1")).toEqual(expect.arrayContaining(["items-start", "flex-col"]));
    expect(cls("mapmarker-room-mic-1")).not.toContain("-translate-x-1/2");
    expect(cls("mapmarker-room-mic-2")).toEqual(expect.arrayContaining(["items-end", "flex-col-reverse"]));
    expect(cls("mapmarker-main-display-1")).toEqual(expect.arrayContaining(["items-center", "-translate-x-1/2", "flex-col"]));
  });

  it("clicking an occupied marker opens its component blade (#799)", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    fireEvent.click(screen.getByTestId(`mapmarker-room-mic-2`));
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toBe(`blade-title-component-${uuidFor("szp-c-mic")}`);
  });
});

describe("the name-shaped address (#759's rule)", () => {
  it("keeps every search param through the uuid resolve, the tab included", async () => {
    await mount(`/web/systems/boardroom?tab=map`, health, [], [
      { id: uuidFor("szp-std"), name: "huddle-room", label: "Huddle Room", official: false,
        map: { aspect: 1.5, positions: [{ slot: "room-mic", position: 1, x: 0.3, y: 0.5 }] } },
    ]);
    await screen.findByTestId("system-map");
    expect(window.location.search).toContain("tab=map");
    expect(window.location.pathname).toContain(uuidFor("szp-sys"));
  });
});

// Uptime is Overview's since #3097 retired the Activity tab: the availability
// KPI over a fixed 30 days (#795, #2607) with the strip of recorded transitions
// behind it. The stretch list, raise markers and "Other alarms" went with
// Activity; the Timeline's Health and Alarms lanes draw that record over the
// page's range (#2425).
describe("Overview's Uptime (#795, #3097)", () => {
  // The KPI reads a thirty-day window back from the wall clock, and the
  // transitions below are dated: the clock is pinned to the day the fixture
  // describes. Only Date is faked: the testing library's own waits still run
  // on real timers.
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-08-20T16:00:00Z"));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("leads with the 30-day uptime beside the strip of recorded transitions, on Overview", async () => {
    await mount();
    const uptime = screen.getByTestId("uptime-kpi");
    expect(uptime.textContent).toMatch(/\d+(\.\d)?%/);
    expect(screen.getByTestId("health-history-30d")).toBeTruthy();
    // The Activity tab's stretch list and markers are gone with it.
    expect(screen.queryByTestId("stretch-list")).toBeNull();
    expect(screen.queryByTestId("history-tab")).toBeNull();
  });

  // A good uptime wears the muted healthy green (#1067), a figure that should
  // worry someone the trouble hue: the tone answers the number shown.
  it("tones a full uptime in the healthy green and a poor one in the trouble hue", async () => {
    const figure = () => within(screen.getByTestId("uptime-kpi")).getByText("%").parentElement!;
    const steady = { ...health, health: "healthy", transitions: [{ ts: "2026-01-01T00:00:00Z", health: "healthy" }] } as unknown as FleetHealth;
    const r = await mount(undefined, steady);
    expect(figure().textContent).toBe("100%");
    expect(figure().className).toContain("text-healthy");
    r.unmount();
    // Each mount had its own cache before; the router keeps one, and the second mount reads other data.
    query.clear();
    await mount();
    expect(figure().className).toContain("text-error");
    expect(figure().className).not.toContain("text-healthy");
  });

  // #2435: the share is over the time the system has existed, and the card
  // names that window. NOW is 2026-08-20T16:00Z here.
  describe("a system recorded minutes ago (#2435)", () => {
    const young = (over: Record<string, unknown>) =>
      ({ ...health, health: "healthy", transitions: [], first_recorded_at: "2026-08-20T15:56:00Z", ...over }) as unknown as FleetHealth;
    const card = () => screen.getByTestId("uptime-kpi");

    it("reads 100% over a window it names, not of the last 30 days", async () => {
      await mount(undefined, young({ transitions: [{ ts: "2026-08-20T15:56:00Z", health: "healthy" }] }));
      expect(card().textContent).toContain("100%");
      expect(card().textContent).toMatch(/since Aug 20/);
      expect(card().textContent).not.toContain("of the last 30 days");
    });

    it("a first-recorded owner with no transition in the range still reads 100%", async () => {
      await mount(undefined, young({}));
      expect(card().textContent).toContain("100%");
    });

    it("no health recorded says so and shows no percentage", async () => {
      await mount(undefined, young({ first_recorded_at: undefined, health: undefined }));
      expect(card().textContent).toContain("no health recorded yet");
      expect(card().textContent).not.toContain("%");
    });

    it("labels the strip's ends and each segment says verdict, from, to and duration", async () => {
      await mount(undefined, young({ health: "degraded", transitions: [{ ts: "2026-08-20T15:56:00Z", health: "healthy" }, { ts: "2026-08-20T15:58:00Z", health: "degraded" }] }));
      const strip = screen.getByTestId("health-history-30d");
      expect(within(strip).getByTestId("strip-start").textContent).toMatch(/Aug 20/);
      expect(within(strip).getByTestId("strip-end").textContent).toBe("now");
      const seg = strip.querySelectorAll("[data-segment]");
      expect(seg.length).toBe(2);
      expect(seg[0].getAttribute("data-segment")).toMatch(/healthy.*2m/);
    });
  });

  // The Uptime reads a coarse clock so a second's tick does not redraw it
  // (#940), but a coarse "now" must never fall behind the report's own last
  // transition: a stretch that opened seconds ago would have a negative length.
  it("draws a stretch that opened seconds ago, ongoing, on the strip", async () => {
    vi.setSystemTime(new Date("2026-08-20T16:00:40Z"));
    const fresh = { ...health, transitions: [{ ts: "2026-08-01T09:00:00Z", health: "healthy" }, { ts: "2026-08-20T16:00:30Z", health: "degraded" }] } as unknown as FleetHealth;
    await mount(undefined, fresh);
    const segs = [...screen.getByTestId("health-history-30d").querySelectorAll("[data-segment]")].map((el) => el.getAttribute("data-segment")!.split(":")[0]);
    expect(segs).toEqual(["healthy", "degraded"]);
  });
});

// The page's range (#2304) reads through views for an absolute range, which
// needs view:read; the grid that held these checks retired with Overview's
// charts (#3097), and the picker on the rail still owns them.
describe("the range picker on the system page (#2304)", () => {
  it("a custom range link opened without view:read reads the default and says so", async () => {
    const to = FROZEN_NOW - 3600_000;
    await mount(`/web/systems/${uuidFor("szp-sys")}?from=${new Date(to - 7200_000).toISOString()}&to=${new Date(to).toISOString()}`, health, [], [], { ...me, permissions: ["system:read"] });
    expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 24 hours");
    expect(screen.getByTestId("range-denied").textContent).toMatch(/view:read/);
  });

  it("offers no custom range to a caller who may not read views", async () => {
    await mount(undefined, health, [], [], { ...me, permissions: ["system:read"] });
    fireEvent.click(screen.getByTestId("time-range-trigger"));
    await screen.findByTestId("time-range-panel");
    expect(screen.queryByLabelText("From")).toBeNull();
  });
});

describe("the system card's header says each thing once (#872)", () => {
  // A counts line above the card repeated what its header said (slots, the
  // health's count); the header alone now carries the system's facts.
  it("carries the health, the standard's label and the component count, with no counts line", async () => {
    await mount(undefined, health, [], [{ id: uuidFor("std"), name: "huddle-room", label: "Huddle Room Standard" }]);
    const header = screen.getByTestId("system-header");
    expect(within(header).getByText("Huddle Room Standard")).toBeTruthy();
    expect(within(header).getByTestId("component-count").textContent).toBe("3 components");
    expect(within(header).queryByText(/slots filled/)).toBeNull();
    expect(screen.queryByTestId("counts-line")).toBeNull();
  });
});

describe("the location is context, the system the subject (#872)", () => {
  // The room's name is the system's label and the room's address its location
  // (#2757): a sole system's page is titled by the name with the address
  // beside it, and the path still ends at the location's parent, so the
  // address is named once.
  it("titles a sole system's view by its name with its location as the address, and ends the path at the location's parent", async () => {
    await mount();
    const h1 = within(screen.getByTestId("header-line-1")).getByRole("heading", { level: 1 });
    expect(within(h1).getByText("Boardroom", { selector: "[data-system-label]" })).toBeTruthy();
    expect(within(h1).getByText("Boardroom A", { selector: "[data-system-address]" })).toBeTruthy();
    expect(screen.queryByTestId("breadcrumb")?.textContent ?? "").not.toContain("Boardroom A");
    expect(within(screen.getByTestId("header-line-1")).getByRole("link", { name: "Systems" })).toBeTruthy();
  });

  it("says a system named for its room once", async () => {
    const r = await mount();
    r.server.set("/views/fleet", { ...view, systems: (view.systems ?? []).map((s) => (s.id === uuidFor("szp-sys") ? { ...s, label: "Boardroom A" } : s)) });
    await revalidated();
    await r.server.settle();
    // The label is the room's, so the system's own name rides beside it (#3314).
    await waitFor(() => expect(within(screen.getByTestId("header-line-1")).getByRole("heading", { level: 1 }).textContent).toBe("Boardroom A·boardroom"));
  });

  // #3314: a system left without a label reads as its place. The page must
  // still say which system it is, so its name sits where the address would.
  it("shows the system's own name when its label is its place's label", async () => {
    const r = await mount();
    r.server.set("/views/fleet", { ...view, systems: (view.systems ?? []).map((s) => (s.id === uuidFor("szp-sys") ? { ...s, label: "Boardroom A" } : s)) });
    await revalidated();
    await r.server.settle();
    const h1 = within(screen.getByTestId("header-line-1")).getByRole("heading", { level: 1 });
    await waitFor(() => expect(within(h1).getByText("boardroom", { selector: "[data-system-address]" })).toBeTruthy());
    expect(within(h1).getByText("Boardroom A", { selector: "[data-system-label]" })).toBeTruthy();
  });

  it("does not repeat the name when the label is already the name", async () => {
    const r = await mount();
    r.server.set("/views/fleet", { ...view, systems: (view.systems ?? []).map((s) => (s.id === uuidFor("szp-sys") ? { ...s, name: "Boardroom A", label: "Boardroom A" } : s)) });
    await revalidated();
    await r.server.settle();
    await waitFor(() => expect(within(screen.getByTestId("header-line-1")).getByRole("heading", { level: 1 }).textContent).toBe("Boardroom A"));
  });

  // The system page says how the system is doing; the location has a page of its
  // own (#4154), which the card links for a reader who may open it.
  it("shows the location as a card naming it and its type, linked to the location", async () => {
    await mount();
    const card = screen.getByTestId("location-card");
    expect(within(card).getByTestId("location-type").textContent).toBe("Room");
    fireEvent.click(within(card).getByRole("link", { name: "Boardroom A" }));
    expect(await screen.findByTestId("location-page")).toBeTruthy();
    expect(window.location.pathname).toBe(`/web/locations/${uuidFor("szp-room")}`);
  });

  it("offers the location's own panel from a one-system location's card", async () => {
    await mount();
    expect(within(screen.getByTestId("location-card")).getByRole("button", { name: "Location details" })).toBeTruthy();
  });

  it("links to the location's own Configure from its card", async () => {
    await mount();
    fireEvent.click(within(screen.getByTestId("location-card")).getByRole("link", { name: "Configure location" }));
    expect(await screen.findByTestId("location-page")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`/web/locations/${uuidFor("szp-room")}?tab=configure`);
  });

  // Going back up lands where you were (#872): the Explore crumb opens the
  // outline down to this system's row, not at the top of the fleet.
  it("links Explore back to this system's row in the outline", async () => {
    await mount();
    fireEvent.click(within(screen.getByTestId("breadcrumb")).getByRole("link", { name: "Explore" }));
    expect(await screen.findByTestId("fleet-page")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`/web/explore?node=${uuidFor("szp-sys")}`);
  });

  it("gives an unplaced system its own title and no location card", async () => {
    await mount(`/web/systems/${uuidFor("szp-other")}`);
    expect(pageHeader()?.title).toBe("Overflow Room");
    expect(screen.queryByTestId("location-card")).toBeNull();
  });

  // The reader of a system sees the name of the location it sits in, plain
  // text where they cannot open it (#3869): no id comes with it.
  it("names a location the reader cannot open as plain text", async () => {
    const other = uuidFor("szp-other");
    await mount(`/web/systems/${other}`, undefined, undefined, undefined, undefined, undefined, {
      "/views/fleet": { ...view, systems: view.systems!.map((s) => (s.id === other ? { ...s, above: [{ name: "vault", label: "Records Vault" }] } : s)) },
      "/systems": { systems: [{ id: other, name: "overflow", label: "Overflow Room", location: "vault", location_label: "Records Vault", member_count: 0 }] },
    });
    const card = await screen.findByTestId("location-card");
    expect(within(card).getByText("Records Vault")).toBeTruthy();
    expect(within(card).queryByRole("link")).toBeNull();
    expect(within(card).queryByRole("button", { name: "Location details" })).toBeNull();
  });

  it("offers Retry when a read fails, instead of a blank", async () => {
    await mount(undefined, health, [], [], me, undefined, { "/systems/{name}/health": () => reply({ title: "Internal Server Error", status: 500, detail: "boom" }, 500) });
    expect(await screen.findByRole("button", { name: "Retry" })).toBeTruthy();
  });
});


// The Configure facet (#800 slice 1): editing is one more tab of the
// workspace. Identity, Classification, Placement, Tags, the classic face's
// own save contract (rename first, then update, invalidate in finally), and
// the tab renders only for a caller who could change anything.
describe("the configure tab (#800)", () => {
  it("offers Configure to an owner and renders the sections from the row", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    expect(within(face).getByText("Identity")).toBeTruthy();
    expect(within(face).getByText("Classification")).toBeTruthy();
    expect(within(face).getByText("Placement")).toBeTruthy();
    expect(within(face).getAllByText("Tags").length).toBeGreaterThan(0);
    // The row's facts read back before any edit: the name in the data font,
    // the standard it conforms to.
    expect(within(face).getByText("boardroom")).toBeTruthy();
    expect(within(face).getAllByText(/huddle-room/).length).toBeGreaterThan(0);
  });

  it("saves the classic contract: label PATCHes by uuid, rename goes first", async () => {
    const { server } = await mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`, health, [], [], me, undefined, {
      "PATCH /systems/{name}": {},
      "POST /systems/{name}:rename": {},
    });
    const face = await screen.findByTestId("configure-face");
    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: "Edit" }));
    const name = await within(face).findByDisplayValue("boardroom");
    fireEvent.input(name, { target: { value: "exec-boardroom" } });
    fireEvent.input(within(face).getByPlaceholderText("Operator label"), { target: { value: "Exec boardroom" } });
    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: /save/i }));
    await waitFor(() => {
      expect(within(face).queryByRole("alert")?.textContent ?? "", "save error surfaced").toBe("");
      const calls = server.calls;
      const patch = calls.find((c) => c.method === "PATCH" && c.path.includes(`/systems/${uuidFor("szp-sys")}`));
      expect(patch, "the update PATCH by uuid").toBeTruthy();
      const rename = calls.find((c) => c.method === "POST" && c.path.includes(":rename"));
      expect(rename, "the rename custom method; saw " + JSON.stringify(calls.map((c) => c.method + " " + c.path))).toBeTruthy();
      expect((rename!.body as { name: string }).name).toBe("exec-boardroom");
      expect(calls.indexOf(rename!)).toBeLessThan(calls.indexOf(patch!));
    });
  });

  // #2471: a reader is offered the form too, named Details, with no Edit and no Delete.
  it("offers a caller with no edit verb the form as Details, read-only", async () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["system:read", "location:read", "component:read", "standard:read", "system_type:read", "metric_type:read"], grants: [] };
    await mount(`/web/systems/${uuidFor("szp-sys")}`, health, [], [], viewer);
    const rail = await screen.findByTestId("tab-rail");
    expect(screen.queryByRole("tab", { name: "Configure" })).toBeNull();
    fireEvent.click(within(rail).getByRole("tab", { name: "Details" }));
    const face = await screen.findByTestId("configure-face");
    await waitFor(() => expect(face.textContent).toContain("Classification"));
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(rail).queryByRole("button", { name: "More actions" })).toBeNull();
  });
});


// Slice 2 of #800: ?edit=1 means the one editor, wherever it is typed. The
// bare param lands the workspace on Configure, already editing.
// The location configures on its own page (#4154), so a system's Configure is
// the system's alone, even when it is the only system there.
describe("a system's Configure holds the system alone (#4154)", () => {
  it("has no Location section and no Beneath list on a one-system location's system", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    expect(await screen.findByTestId("configure-face")).toBeTruthy();
    expect(screen.queryByTestId("configure-face-location")).toBeNull();
    expect(screen.queryByTestId("beneath")).toBeNull();
    expect(screen.getByTestId("location-card")).toBeTruthy();
  });
});

// Leaving Configure drops the face, and its drafts with it. With drafts that
// differ from the row the operator is asked first; a clean edit leaves freely.
describe("leaving Configure with unsaved drafts", () => {
  afterEach(() => vi.restoreAllMocks());

  async function dirtyConfigure() {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: "Edit" }));
    const name = await within(face).findByDisplayValue("boardroom");
    return { face, name };
  }
  const overview = () => screen.getByRole("tab", { name: "Overview" });

  it("asks first, and confirming discards the drafts and leaves", async () => {
    const ask = answerConfirms(true);
    const { name } = await dirtyConfigure();
    fireEvent.input(name, { target: { value: "exec-boardroom" } });
    fireEvent.click(overview());
    expect(ask).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByTestId("configure-face")).toBeNull());
    expect(overview().getAttribute("aria-selected")).toBe("true");
  });

  it("cancelling stays on Configure with the drafts intact", async () => {
    const ask = answerConfirms(false);
    const { name } = await dirtyConfigure();
    fireEvent.input(name, { target: { value: "exec-boardroom" } });
    fireEvent.click(overview());
    expect(ask).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("configure-face")).toBeTruthy();
    expect((name as HTMLInputElement).value).toBe("exec-boardroom");
    expect(screen.getByRole("tab", { name: "Configure" }).getAttribute("aria-selected")).toBe("true");
  });

  it("does not ask when editing but nothing changed, or when not editing", async () => {
    const ask = answerConfirms(false);
    await dirtyConfigure();
    fireEvent.click(overview());
    await waitFor(() => expect(screen.queryByTestId("configure-face")).toBeNull());
    expect(ask).not.toHaveBeenCalled();
  });
});

describe("?edit=1 lands on configure (#800)", () => {
  it("opens the configure tab editing from a bare ?edit=1 address", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?edit=1`);
    const face = await screen.findByTestId("configure-face");
    expect(await within(face).findByDisplayValue("boardroom")).toBeTruthy();
    expect(within(screen.getByTestId("tab-rail")).getByRole("button", { name: /save/i })).toBeTruthy();
  });
});


// The properties surface the classic face carried, re-homed on Configure
// (#800 slice 3): the standard's contract resolves with off-contract values
// apart, on the workspace.
describe("properties live on configure (#800)", () => {
  it("resolves the contract on the configure face", async () => {
    await mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    expect(await within(face).findByText("Room owner")).toBeTruthy();
    expect(within(face).getByText("Asset tag")).toBeTruthy();
  });
});

describe("the miss face (#800)", () => {
  // The create handoff lands here while the fleet view in the cache predates
  // the new row. The page refetches it on mount, and until that read lands
  // it cannot know the address is a miss: saying "you can't open this"
  // about the thing the operator created a second ago is the wrong answer.
  it("does not call a just-created system missing while the fleet view is still being read", async () => {
    let answer!: (r: unknown) => void;
    // The create left the fleet view stale: its read is in flight until the test answers it.
    await mount(`/web/systems/${uuidFor("szp-new")}`, health, [], [], me, undefined, { "/views/fleet": () => new Promise((res) => { answer = res; }) });
    await waitFor(() => expect(answer).toBeTypeOf("function"));
    // The read is held open until answer, so the miss clearing here is the page
    // seeing the read, not the read landing.
    await waitFor(() => expect(screen.queryByText(/can't open this system/)).toBeNull());
    const fresh = { ...view, systems: [...(view.systems ?? []), { id: uuidFor("szp-new"), name: "fresh", label: "Fresh Room", location: (view.systems ?? [])[0]?.location, health: "healthy", dots: [] }] };
    answer(fresh);
    await waitFor(() => expect(pageHeader()?.title).toBe("Fresh Room"));
    expect(screen.queryByText(/can't open this system/)).toBeNull();
  });

  it("an address matching no system renders the explicit miss, not a silent fallback", async () => {
    await mount("/web/systems/no-such-room");
    expect(await screen.findByText("You can't open this system. It may not exist, or you may not have access. If you think you should, ask an admin.")).toBeTruthy();
    expect(screen.queryByText("Room Microphone")).toBeNull();
  });
});

// #782 on the workspace: the Configure catalogs (standards, system types) are
// separate queries that can answer after ?edit=1 opened the editor. A <select>
// keeps no value it has no option for, so until the catalog landed the standard
// read "" (None), and a save in that window silently cleared it. The catalog is
// delivered by hand between two assertions, so the losing order is
// deterministic rather than a race.
describe("a configure select takes its value when its catalog lands (#782)", () => {
  it("keeps the stored standard when the standards catalog answers after edit opened", async () => {
    let land!: (r: unknown) => void;
    await mount(`/web/systems/${uuidFor("szp-sys")}?edit=1`, health, [], [], me, undefined, { "/standards": () => new Promise((res) => { land = res; }) });
    const face = await screen.findByTestId("configure-face");
    await within(face).findByDisplayValue("boardroom");
    const picker = () => within(face).getByLabelText("Standard") as HTMLSelectElement;
    expect(picker().options.length).toBe(1); // "None (a one-off system)" alone

    land({
      standards: [
        { id: uuidFor("szp-std-mr"), name: "mr55", label: "MR55" },
        { id: uuidFor("szp-std-huddle"), name: "huddle-room", label: "Huddle Room" },
      ],
    });

    await waitFor(() => expect(picker().options.length).toBe(3));
    expect(picker().value).toBe("huddle-room");
  });
});

// A monitoring console's system view moves as its members' health moves
// (#940): the system's own reads follow its topic on the tab's one live
// stream (#2731), so a member's alarm opening lands as the degraded health
// and the alarm in the Alarms box without a reload. A notice is one request per read,
// and nothing it refetches grows with the fleet. Nothing on them polls.
describe("the system view refreshes (#940)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  // The page's stream: every /views:watch the hub opens, the test writing
  // the server's events into the newest.
  const streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  const watchResponse = () =>
    new Response(new ReadableStream<Uint8Array>({ start: (c) => void streams.push(c) }), { status: 200, headers: { "content-type": "text/event-stream" } });
  const notify = (event: string, data: unknown, id: string) =>
    streams[streams.length - 1].enqueue(new TextEncoder().encode(`id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  const changed = () => notify("changed", { topic: `system:${uuidFor("szp-sys")}`, kind: "system", id: uuidFor("szp-sys"), op: "update", v: 9 }, "boot.9");

  // Quiet: every slot staffed, nobody down, nothing raised.
  const calm = {
    ...health,
    health: "healthy",
    slots: [
      {
        name: "room-mic", label: "Room Microphone", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0,
        impaired: false, active: true, assigned_to: ["mic-1"], down: [], alarms: [],
      },
    ],
    transitions: [{ ts: "2026-08-01T09:00:00Z", health: "healthy" }],
  } as unknown as FleetHealth;
  // A high alarm opened on the mic: it no longer occupies its slot, and the
  // slot's impact takes the system to degraded.
  const raisedAt = () => ago(0);
  const moved = () => ({
    ...calm,
    health: "degraded",
    slots: [
      {
        name: "room-mic", label: "Room Microphone", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
        impaired: true, active: true, assigned_to: ["mic-1"], down: ["mic-1"],
        alarms: [{ id: "al-9", component: "mic-1", component_id: uuidFor("szp-c-mic"), severity: "high", message: "Reachability lost", raised_at: raisedAt() }],
      },
    ],
    transitions: [...(calm.transitions ?? []), { ts: raisedAt(), health: "degraded" }],
  });
  const calmMembers = () => memberRowsOf(view, uuidFor("szp-sys"), { "mic-1": "healthy" });

  it("follows its topic, so a member's alarm moves the health and the Alarms box without a reload or a poll, one request per read", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.setSystemTime(FROZEN_NOW);
    let alarmed = false;
    const { server } = await mount(undefined, calm, [], [], me, calmMembers(), {
      "/views:watch": watchResponse,
      "/systems/{name}/health": () => (alarmed ? moved() : calm),
      "/systems/{name}/members": () => ({ system: "boardroom", members: memberRowsOf(view, uuidFor("szp-sys"), { "mic-1": alarmed ? "outage" : "healthy" }) }),
    });
    const gets = () => server.calls.map((c) => c.path);
    // The reads the mount made land on the page.
    await vi.advanceTimersByTimeAsync(100);
    // Before the notice: healthy, no alarm in the box, the mic's light quiet.
    expect(screen.getByTestId("system-header").textContent).toContain("healthy");
    expect(screen.queryByTestId("alarms-box")).toBeNull();
    const micLight = () => within(screen.getByTestId(`member-${uuidFor("szp-c-mic")}`)).getByRole("img").getAttribute("aria-label");
    expect(micLight()).toBe("healthy");

    // The stream opens; what was read before it refreshes once, then the
    // page waits on the stream, not a timer.
    await vi.advanceTimersByTimeAsync(100);
    notify("mark", { cursor: "boot.1" }, "boot.1");
    await vi.advanceTimersByTimeAsync(100);
    server.calls.length = 0;
    await vi.advanceTimersByTimeAsync(30_000);
    const count = (p: string) => gets().filter((g) => g.endsWith(p)).length;
    expect(count("/health") + count("/members") + count("/slots")).toBe(0);
    expect(screen.getByTestId("system-header").textContent).toContain("healthy");

    alarmed = true;
    changed();
    await vi.advanceTimersByTimeAsync(300);

    expect(screen.getByTestId("system-header").textContent).toContain("degraded");
    expect(screen.getByTestId("alarms-box").textContent).toContain("Reachability lost");
    expect(micLight()).toBe("outage");
    // Each of the system's own reads refetched once, as one request, not one
    // per member or per slot.
    for (const p of ["/health", "/members", "/slots"]) {
      expect(count(p)).toBe(1);
    }
    // Nothing the notice refetches grows with the fleet: no fleet view, no fleet-wide health results.
    expect(count("/views/fleet")).toBe(0);
    expect(count("/systems:health")).toBe(0);
  });

  // Activity explains its health history with the members' alarms. Read per
  // member, a refetch is one request per member; read per system it is one
  // request however big the room, so its size is fixed.
  it("refetches the page on a notice with a fixed number of requests, however many members the system has", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const big = {
      ...view,
      systems: (view.systems ?? []).map((sys) => sys.id !== uuidFor("szp-sys") ? sys : {
        ...sys,
        dots: [...(sys.dots ?? []), ...Array.from({ length: 12 }, (_, i) => ({ component: uuidFor(`szp-c-extra-${i}`), name: `extra-${i}`, health: "healthy", primary: true, shared: false }))],
      }),
    } as unknown as FleetView;
    const { server } = await mount(`/web/systems/${uuidFor("szp-sys")}`, calm, [], [], me, memberRowsOf(big, uuidFor("szp-sys")), { "/views:watch": watchResponse, "/views/fleet": big });
    const gets = () => server.calls.map((c) => c.path);
    // The mount's own first reads, and the stream's opening refresh, are not
    // the notice's.
    await vi.advanceTimersByTimeAsync(100);
    notify("mark", { cursor: "boot.1" }, "boot.1");
    await vi.advanceTimersByTimeAsync(100);
    server.calls.length = 0;

    changed();
    await vi.advanceTimersByTimeAsync(300);

    // No member is read on its own, and Overview reads no alarm history: the
    // Alarms box is the current report's.
    expect(gets().filter((g) => g.startsWith("/components/"))).toEqual([]);
    // The whole refetch: health (the current report, which Uptime and the
    // header both read), slots and members, and At a glance's one view read
    // for the system and every member (#3069). The Timeline's and Telemetry's
    // reads belong to the tabs that are open.
    expect([...gets()].sort()).toEqual(
      [...["/health", "/members", "/slots"].map((p) => `/systems/${uuidFor("szp-sys")}${p}`), `/views/systems/${uuidFor("szp-sys")}/glance`].sort(),
    );
  });

  it("holds what still polls while the tab is hidden", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const hidden = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    try {
      const { server } = await mount(undefined, calm, [], [], me, calmMembers(), { "/views:watch": watchResponse });
      const reads = () => server.calls.filter((c) => c.path !== "/views:watch").length;
      // The mount's own first reads are not a poll; nothing after them is.
      await vi.advanceTimersByTimeAsync(0);
      const atMount = reads();
      await vi.advanceTimersByTimeAsync(20_000);
      expect(reads()).toBe(atMount);
    } finally {
      hidden.mockRestore();
    }
  });

});

// The lab's system page load (lab measure --page-clients) replays the reads
// this page makes on a cold open from the list the Go side generates. This
// guard fails when the page gains or drops a read the list does not carry, so
// the timed load keeps matching what an operator's browser actually fetches.
describe("the lab's system page load", () => {
  it("makes exactly the reads a cold open of the page makes", async () => {
    const id = uuidFor("szp-sys");
    const open = serve({
      ...Object.fromEntries(SYSTEM_PAGE_READS.map((r) => [r.split("?")[0]!.replace("{system}", "{name}"), {}])),
      "/views/fleet": view,
      "/auth/me": { user: { id: "u-admin", kind: "person" }, person: { username: "admin" }, grants: [], permissions: ["*:*"], fleet_permissions: ["*:*"] },
      "/views:watch": idleWatch,
    });
    window.history.pushState({}, "", `/web/systems/${id}`);
    renderRoutes([
    { path: "/systems/:id", component: Systems },
  ], { base: "/web" });
    await waitFor(() => expect(open.calls.some((c) => c.path === `/systems/${id}/slots`)).toBe(true));
    await open.settle();
    // The page's live stream is its one held connection, not a read the lab's load times.
    const reads = new Set(open.calls.filter((c) => c.path !== "/views:watch").map((c) => c.path.replace(id, "{system}")));
    expect([...reads].sort()).toEqual(SYSTEM_PAGE_READS.map((r) => r.split("?")[0]).sort());
  });
});

describe("ambiguous name addresses (#853)", () => {
  it("a name-shaped address with two systems with same name shows ambiguous message", async () => {
    const ambigView: FleetView = {
      locations: [
        {
          id: uuidFor("szp-room"),
          name: "boardroom-a",
          label: "Boardroom A",
          location_type: "room",
          location_type_id: uuidFor("szpt-room"),
          parent: "",
          health: "degraded",
        },
      ],
      systems: [
        {
          id: uuidFor("szp-sys"),
          name: "boardroom",
          label: "Boardroom",
          location: uuidFor("szp-room"),
          health: "degraded",
          dots: [],
        },
        {
          id: uuidFor("szp-dup"),
          name: "boardroom",
          label: "Boardroom Duplicate",
          location: null,
          health: "healthy",
          dots: [],
        },
      ],
    } as unknown as FleetView;
    await mount(`/web/systems/boardroom`, health, [], [], me, [], {
      "/views/fleet": ambigView,
      "/systems": { systems: [] },
      "/locations": { locations: [] },
      "/location-types": { location_types: [{ id: uuidFor("szpt-room"), name: "room", label: "Room", icon: "door-open", official: true, forked: false, allowed_parent_types: [] }] },
    });
    await waitFor(() => {
      expect(screen.getByText(/More than one system/i)).toBeTruthy();
      expect(window.location.pathname).toBe(`/web/systems/boardroom`);
    });
  });
});

// Whoever may open a system and not its location reads every location above it,
// each a name and no more (#4029, ADR-3888).
describe("where a system is, for a reader who may not open its location (#4029)", () => {
  const above = [{ name: "hq", label: "Headquarters" }, { name: "hq-tower", label: "Tower" }, { name: "hq-hall", label: "Hall" }];
  const closed = { locations: [], systems: [{ id: SYS, name: "boardroom", label: "Boardroom", above, health: "healthy", dots: [] }] };
  const over = {
    "/views/fleet": closed,
    "/systems": { systems: [{ id: SYS, name: "boardroom", label: "Boardroom", location: "hq-hall", location_label: "Hall" }] },
    "/locations": { locations: [] },
  };

  it("names them in order in the path and on the Location card, as plain text", async () => {
    await mount(undefined, { ...health, slots: [], transitions: [] } as FleetHealth, [], [], me, [], over);
    const trail = await screen.findByTestId("breadcrumb");
    expect(trail.textContent).toBe("Explore/Headquarters/Tower/Hall");
    expect(within(trail).getAllByRole("link").map((a) => a.textContent)).toEqual(["Explore"]);
    const card = screen.getByTestId("location-card");
    expect(within(card).getByTestId("location-path").textContent).toBe("Headquarters / Tower / Hall");
    expect(within(card).queryByRole("link")).toBeNull();
    expect(within(card).queryByRole("button", { name: /Location details/ })).toBeNull();
    expect(card.textContent).not.toMatch(/healthy|degraded|outage|None/);
  });
});

// What is beneath a location is listed on the location's own page (#4154), so a
// system's page carries no list of it, smaller locations or not.
describe("a one-system location's smaller locations", () => {
  const nested = { ...view, locations: [...view.locations!, { id: uuidFor("szp-closet"), name: "closet", label: "Closet", location_type: "room", parent: uuidFor("szp-room"), health: "healthy" }] } as unknown as FleetView;
  const spare = { id: uuidFor("szp-c-spare"), name: "spare", label: "Spare Display", location_id: uuidFor("szp-room"), system_count: 0 };

  it("are not listed on the system's page", async () => {
    await mount(undefined, undefined, undefined, undefined, undefined, undefined, { "/views/fleet": nested, "/components": { components: [spare] } });
    expect(screen.getByTestId("system-card")).toBeTruthy();
    expect(screen.queryByTestId("beneath")).toBeNull();
    expect(screen.queryByText("Spare Display")).toBeNull();
  });
});

// #4398: a failed read of the system's own live data is said, with a Retry.
describe("the system page when its health or slots could not be read", () => {
  for (const [what, path] of [["health", "/systems/{name}/health"], ["slots", "/systems/{name}/slots"]] as const) {
    it(`says ${what} did not load, and Retry reads it again`, async () => {
      const down = () => reply({ status: 502, title: "Bad Gateway", detail: "upstream down" }, 502);
      const { server } = await mount(undefined, undefined, undefined, undefined, undefined, undefined, { [path]: down });
      expect(screen.getByRole("alert").textContent).toContain(`Could not load this system's ${what}: upstream down`);
      expect(screen.queryByTestId("detail-pending")).toBeNull();
      server.set(path, world()[path]);
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));
      await server.settle();
      expect(await screen.findByTestId("overview-tab")).toBeTruthy();
      expect(screen.queryByText(/Could not load this system/)).toBeNull();
    });
  }
});

import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, fireEvent, renderRoutes, screen, waitFor, within } from "../testing/render";
import { revalidate } from "@solidjs/router";
import ComponentLeaf from "../pages/ComponentLeaf";
import BladeStack from "./BladeStack";
import { BladesContext, createBladeController, type BladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { type FleetView } from "../lib/fleet";
import { SYSTEM_SLOTS_PREFIX } from "../lib/system_slots";
import { SYSTEM_HEALTH_PREFIX } from "../lib/health";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { clickDelete } from "./configure.testkit";
import { answerConfirms, resetAnswers } from "../lib/confirm.testkit";
import { type ComponentKeyInstances } from "../lib/component_instances";
import { serve, reply, type Req, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { idleWatch } from "../testing/idle_watch";
import { ago, freezeClock, FROZEN_NOW } from "../testing/clock";
import { tipOf } from "../testing/tip";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// revalidate answers as it always did; the mock only records what it was asked to read again.
vi.mock("@solidjs/router", async (orig) => {
  const real = await orig<typeof import("@solidjs/router")>();
  return { ...real, revalidate: vi.fn(real.revalidate) };
});

// ComponentDetail (#2423): the component page and the component blade render
// ONE body, so a blade shows every section, tab and action its page shows.
// The host decides only where the tab lives (the page's ?tab=, the blade's own
// signal), whether Edit answers ?edit=1, and where a Delete leaves to.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const CID = uuidFor("cd-c-bar");
const SID = uuidFor("cd-s-a");

const view: FleetView = {
  locations: [
    { id: uuidFor("cd-hq"), name: "hq", label: "Headquarters", location_type: "campus", parent: "", health: "healthy" },
    { id: uuidFor("cd-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", parent: uuidFor("cd-hq"), health: "healthy" },
  ],
  systems: [
    { id: SID, name: "boardroom", label: "Boardroom System", location: uuidFor("cd-room"), health: "degraded", dots: [{ component: CID, name: "videobar-1", health: "outage", primary: true, shared: false }] },
  ],
} as unknown as FleetView;

// The clock stands still (#3499), so every age below is exact.
freezeClock();
const iso = (secondsAgo: number) => ago(secondsAgo * 1000);

// What a test changes about the world: the viewer, the component row, the
// reads under the page. Anything else is a route in `over`.
type World = {
  memberships?: unknown;
  systems?: unknown[];
  actions?: string[];
  me?: Me;
  view?: FleetView;
  component?: Record<string, unknown>;
  properties?: unknown[];
  metrics?: unknown[];
  instances?: ComponentKeyInstances[];
  reach?: unknown;
  propertyTypes?: unknown[];
  endpoints?: unknown[];
  glance?: unknown;
  placement?: unknown;
  over?: Table;
};

// One endpoint an outpost reads.
const collected = { component: "videobar-1", endpoints: [{ id: uuidFor("cd-ep"), endpoint: "https", transport: "https", address: "10.0.0.9:443", driver: "kestrel-http", outpost: "edge-1", last_seen: iso(5), reachability: { value: "up", ts: iso(5) }, layers: [], history: [] }] };
const noGlance = { keys: [], properties: [], metrics: [], instances: [] };
// What its driver says identifies it, as the glance read answers it (#4039).
const serialNumber = { key: "serial-number", label: "Serial Number", lane: "property", value: "SN-1183", value_origin: { kind: "polled", label: "", summary: "" } };

function world(w: World = {}): Table {
  return {
    "/auth/me": w.me ?? me,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/views/fleet": w.view ?? view,
    "/components:health": { components: [] },
    "/components": { components: [{ id: CID, name: "videobar-1", label: "Video Bar 1", location_id: uuidFor("cd-room"), product: "kestrel-vroom", actions: w.actions ?? ["update", "delete"], ...w.component }] },
    "/products": { products: [{ id: uuidFor("cd-p"), name: "kestrel-vroom", label: "Kestrel VRoom", vendor: "kestrel", vendor_id: uuidFor("cd-v"), driver: "kestrel-http" }] },
    "/vendors": { vendors: [{ id: uuidFor("cd-v"), name: "kestrel", label: "Kestrel", support_phone: "+1 303 555 0104" }] },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/tags": { tags: [] },
    "/systems/{name}/slots": { slots: [{ name: "conf-bar", label: "Conferencing Bar", assigned_to: ["videobar-1"] }] },
    "/components/{name}/memberships": w.memberships ?? { memberships: [{ component: "videobar-1", system: "boardroom", system_id: SID, primary: true, system_count: 1 }] },
    "/components/{name}/reachability": w.reach ?? { component: "videobar-1", endpoints: [] },
    "/components/{name}/alarms": {
      alarms: [{ id: "al-1", component: "videobar-1", component_id: CID, severity: "high", message: "No route to host", raised_at: iso(9600), active: true, acknowledged: false, raised_by_rule: "icmp-unreachable" }],
    },
    "/components/{name}/alarms/{id}:timeline": { entries: [{ at: "2026-08-15T14:00:00Z", kind: "event", what: "icmp-unreachable", alarm: "al-1" }] },
    "/components/{name}/properties": { properties: w.properties ?? [{ property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true }] },
    "/components/{name}/metrics": { metrics: w.metrics ?? [{ metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false }] },
    "/components/{name}/commands": { commands: [] },
    "/components/{name}/events": { component: "videobar-1", events: [] },
    "/components/{name}/health": { health: "healthy", transitions: [] },
    "/components/{name}/simulation": { component: "videobar-1", surfaces: [] },
    "/components/{name}/instances": { keys: w.instances ?? [] },
    // What a service reported on others (#3739): a component that is no service answers none.
    "/components/{name}/reported/values": { component: "x", values: null, total: 0 },
    "/components/{name}/reported/events": { component: "x", events: null },
    "/components/{name}/reported/logs": { component: "x", logs: null },
    "/views/components/{name}/glance": { ...noGlance, identity: [serialNumber], ...(w.glance as object) },
    "/endpoints": { endpoints: w.endpoints ?? [] },
    "/drivers": { drivers: [] },
    "/outposts": { outposts: [] },
    "/outposts/{name}": (req: Req) => ({ name: req.params.name, enrolled: true, last_heartbeat_at: iso(5), tags: {} }),
    "/systems/{name}/health": { health: "healthy", slots: [] },
    "/systems/{name}/members": { members: [] },
    "/views/systems/{name}/glance": { ...noGlance, members: [] },
    "/standards": { standards: [] },
    "/component-types": { component_types: [] },
    "/transports": { transports: [] },
    "/systems": { systems: w.systems ?? [] },
    "/auth/status": { setup_complete: true },
    "/auth/me/notifications": { notifications: [], unread: 0 },
    "/views:watch": idleWatch,
    "POST /views:run": { results: [], cursor: "" },
    "/property-types": { properties: w.propertyTypes ?? [] },
    "/metric-types": { metric_types: [] },
    "/command-types": { command_types: [] },
    "/event-rules": { event_rules: [] },
    "/calc-rules": { calc_rules: [] },
    "/components/{name}:listTags": { tags: [] },
    "/components/{name}:previewDelete": { components_losing_history: 0, systems_losing_history: 0 },
    "/components/{name}/effective-tags": { tags: [] },
    "/components/{name}/effective-variables": { variables: [] },
    "/components/{name}/effective-secrets": { secrets: [] },
    "/components/{name}/effective-placement": w.placement ?? { placement: { source: "default" }, candidates: [] },
    "/components/{name}/dependencies": { upstream: [], downstream: [] },
    "/components/{name}/ports": { component: "x", ports: [] },
    "/components/{name}/power": { component: "x", supplies: [] },
    "/components/{name}/relationships": { relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 },
    "/components/{name}/unmatched": { records: [] },
    "/approvals": { approvals: [] },
    "/views/components/{name}/event-rules": { event_rules: [], actions: [] },
    "/views/components/{name}/calc-rules": { calc_rules: [], actions: [] },
    ...w.over,
  };
}

async function mountPage(path = `/web/components/${CID}`, w: World = {}) {
  window.history.pushState({}, "", path);
  const server = serve(world(w));
  renderRoutes([
    { path: "/components/:id", component: () => <SignedIn><ComponentLeaf /></SignedIn> },
    { path: "/explore", component: () => <div data-testid="explore-page" /> },
  ], { base: "/web" });
  await server.settle();
  return { server };
}

async function mountBlade(path = "/web/explore?tab=configure", w: World = {}) {
  window.history.pushState({}, "", path);
  const server = serve(world(w));
  let controller!: BladeController;
  renderRoutes([
    {
      path: "/explore",
      component: () => {
        controller = createBladeController();
        controller.push({ kind: "component", id: CID });
        return (
          <SignedIn>
            <BladesContext value={controller}>
              <BladeStack controller={controller} registry={fleetRegistry} />
            </BladesContext>
          </SignedIn>
        );
      },
    },
  ], { base: "/web" });
  await server.settle();
  return { server, controller: () => controller };
}

// The section ids a host renders for the body, in document order.
const sections = (root: HTMLElement) => [...root.querySelectorAll("[data-testid]")].map((e) => e.getAttribute("data-testid")!).filter((t) => !t.startsWith("vital-") && !t.startsWith("blade-"));

async function sectionsPerTab(root: () => HTMLElement) {
  const out: Record<string, string[]> = {};
  for (const tab of ["Overview", "Telemetry", "Timeline", "Relationships", "Configure"]) {
    fireEvent.click(within(root()).getByRole("tab", { name: tab }));
    await waitFor(() => expect(within(root()).getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
    if (tab === "Configure") await within(root()).findByTestId("entity-form");
    out[tab] = sections(root());
  }
  return out;
}

afterEach(() => {
  cleanup();
  resetAnswers();
  vi.restoreAllMocks();
});

// An alarm's row opens it in the side panel (#3671), which holds its full text,
// its rule, what caused it, its actions and its timeline.
const openAlarm = async (box: HTMLElement, message: string) => {
  fireEvent.click(within(box).getByText(message));
  return (await screen.findByTestId("alarm-full-message")).closest<HTMLElement>("[role=dialog]")!;
};

describe("a location the reader may not open (#3040, #3869)", () => {
  // A second system shares the room, so the room is not the component's
  // system's alone and its location card shows.
  const shared = { ...view, systems: [...(view.systems ?? []), { id: uuidFor("cd-s-b"), name: "huddle", label: "Huddle", location: uuidFor("cd-room"), health: "healthy", dots: [] }] } as unknown as FleetView;
  const unplaced = (extra: Record<string, unknown>): World => ({ view: shared, actions: [], component: { location_id: undefined, ...extra } });

  it("a component with no location of its own reads its primary system's", async () => {
    await mountPage(undefined, unplaced({}));
    const mark = await screen.findByTestId("location-provenance");
    expect(mark.textContent).toBe("from its system");
  });

  it("a location withheld from the reader is still its own: the system's is not put in its place", async () => {
    await mountPage(undefined, unplaced({ location: "vault", location_label: "Records Vault", location_withheld: true }));
    await screen.findByTestId("component-detail");
    expect(screen.queryByTestId("location-provenance")).toBeNull();
    expect(within(screen.getByTestId("location-card")).getByText("Records Vault")).toBeTruthy();
    expect(within(screen.getByTestId("location-card")).queryByRole("link")).toBeNull();
  });

  it("a component inside another reads that one's location, and says it is not its own", async () => {
    const above = [{ name: "hq", label: "Headquarters" }, { name: "vault", label: "Records Vault" }];
    await mountPage(undefined, unplaced({ location_inherited: true, above }));
    let card = await screen.findByTestId("location-card");
    expect(within(card).getByTestId("location-path").textContent).toBe("Headquarters / Records Vault");
    expect(within(card).getByTestId("location-provenance").textContent).toBe("from the component it is in");
    expect(within(card).queryByRole("link")).toBeNull();
    cleanup();
    // One the reader may open is a link, as it is anywhere else.
    await mountPage(undefined, unplaced({ location_inherited: true, above: [{ id: uuidFor("cd-room"), name: "room", label: "Room" }] }));
    card = await screen.findByTestId("location-card");
    expect(within(card).getAllByRole("link")[0].getAttribute("href")).toContain(`/locations/${uuidFor("cd-room")}`);
    expect(within(card).getByTestId("location-provenance").textContent).toBe("from the component it is in");
  });

  // Its system's location stands in for one it does not have, whether or not
  // the reader may open that (#4029).
  it("in a blade, names every location above, its own or its system's, one the reader may not open as text", async () => {
    const above = [{ name: "hq", label: "Headquarters" }, { name: "vault", label: "Records Vault" }];
    await mountBlade(undefined, unplaced({ location: "vault", location_label: "Records Vault", location_withheld: true, above }));
    let card = await within(await screen.findByRole("dialog")).findByTestId("location-card");
    expect(within(card).getByTestId("location-path").textContent).toBe("Headquarters / Records Vault");
    cleanup();
    await mountBlade(undefined, { ...unplaced({}), view: { locations: [], systems: [{ ...view.systems![0], location: undefined, above }] } as unknown as FleetView });
    card = await within(await screen.findByRole("dialog")).findByTestId("location-card");
    expect(within(card).getByTestId("location-path").textContent).toBe("Headquarters / Records Vault");
    expect(within(card).getByTestId("location-provenance").textContent).toBe("from its system");
    expect(within(card).queryByRole("link")).toBeNull();
  });
});

describe("one body in two hosts", () => {
  it("the blade renders every section, on every tab, that the page renders", async () => {
    await mountPage(undefined, { reach: collected });
    const onPage = await sectionsPerTab(() => screen.getByTestId("component-detail"));
    cleanup();
    await mountBlade(undefined, { reach: collected });
    const blade = await screen.findByRole("dialog");
    await within(blade).findByTestId("component-detail");
    const inBlade = await sectionsPerTab(() => within(blade).getByTestId("component-detail"));
    // The blade has no breadcrumb, so its location card also says where the location sits.
    for (const tab of Object.keys(inBlade)) inBlade[tab] = inBlade[tab].filter((t) => t !== "location-path");
    expect(inBlade).toEqual(onPage);
    expect(onPage.Overview).toEqual(expect.arrayContaining(["leaf-header", "component-identity", "tab-rail", "alarms-box", "leaf-collection"]));
    // #3093: no Vitals and no metrics grid on Overview; every value is on
    // Telemetry, the charts and Activity's lists on the Timeline.
    expect(onPage.Overview).not.toContain("leaf-vitals");
    expect(onPage.Overview).not.toContain("metrics-grid");
    expect(onPage.Telemetry).toContain("telemetry-tab");
    expect(onPage.Timeline).toEqual(expect.arrayContaining(["timeline-tab", "timeline-overlay"]));
    expect(onPage.Timeline).not.toContain("metrics-grid");
    expect(onPage.Configure).toEqual(expect.arrayContaining(["configure-face", "entity-form", "leaf-rules"]));
    expect(onPage.Relationships).toContain("relationships-tab");
  });

  it("the fleet blade is the wide variant", async () => {
    await mountBlade();
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("data-blade-width")).toBe("wide");
  });

  it("an alarm's row opens its rule, its actions and its timeline in the side panel, in both hosts", async () => {
    const check = async () => {
      const panel = await openAlarm(await screen.findByTestId("alarms-box"), "No route to host");
      expect(within(panel).getByRole("link", { name: "icmp-unreachable" }).getAttribute("href")).toContain("/event-rules?open=");
      expect(within(panel).getByRole("button", { name: "Ask omnibot" })).toBeTruthy();
      expect(within(panel).getByRole("button", { name: /^Acknowledge/ })).toBeTruthy();
      expect(within(panel).getByRole("button", { name: /^Snooze/ })).toBeTruthy();
      expect(await within(panel).findByRole("list", { name: "Timeline of No route to host" })).toBeTruthy();
    };
    await mountPage();
    await check();
    cleanup();
    await Promise.resolve(); // a live read of the same key, left in the same tick, would be reused
    await mountBlade();
    await check();
  });
});

// The component page's alarms are in the box a system page has (#3203).
describe("the Alarms box", () => {
  const alarms = (list: unknown[]): World => ({ over: { "/components/{name}/alarms": { health: list.length ? "outage" : "healthy", alarms: list } } });
  const alarm = (over: object = {}) => ({ id: "al-1", component: "videobar-1", component_id: CID, severity: "high", message: "No route to host", raised_at: iso(600), active: true, acknowledged: false, raised_by_rule: "icmp-unreachable", ...over });

  const failed = () => reply({ title: "Bad Gateway", status: 502, detail: "upstream down" }, 502);

  it("draws no section at all with no active alarms", async () => {
    await mountPage(undefined, alarms([alarm({ active: false, cleared_at: iso(60) })]));
    const page = await screen.findByTestId("component-detail");
    expect(within(page).getByTestId("component-identity")).toBeTruthy();
    expect(within(page).queryByText(/alarm/i)).toBeNull();
    expect(sections(page).filter((t) => t.startsWith("alarms-box"))).toEqual([]);
  });

  it("says the alarms could not be read, and reads them again on Retry: a failed read is not no alarms", async () => {
    const { server } = await mountPage(undefined, { over: { "/components/{name}/alarms": failed } });
    const box = await screen.findByTestId("alarms-box-unread");
    expect(within(box).getByRole("heading", { name: "Alarms" })).toBeTruthy();
    expect(within(box).getByRole("alert")).toHaveTextContent("The alarms could not be read: upstream down");
    server.set("/components/{name}/alarms", { health: "outage", alarms: [alarm()] });
    fireEvent.click(within(box).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("No route to host")).toBeTruthy();
    expect(screen.queryByTestId("alarms-box-unread")).toBeNull();
  });

  it("says it is loading until the alarms are read", async () => {
    window.history.pushState({}, "", `/web/components/${CID}`);
    serve(world({ over: { "/components/{name}/alarms": () => new Promise<never>(() => {}) } }));
    renderRoutes([{ path: "/components/:id", component: () => <SignedIn><ComponentLeaf /></SignedIn> }], { base: "/web" });
    expect(await screen.findByTestId("alarms-box-unread")).toHaveTextContent(/^AlarmsLoading…$/);
  });

  it("says who acknowledged an alarm and when, as a system page does", async () => {
    await mountPage(undefined, alarms([alarm({ acknowledged: true, acknowledged_by: "alice", acknowledged_at: iso(60) })]));
    const box = await screen.findByTestId("alarms-box");
    expect(within(box).getByRole("heading", { name: "Alarms (1)" })).toBeTruthy();
    expect(within(box).getAllByRole("img", { name: "Acknowledged by alice" }).length).toBeGreaterThan(0);
    expect(within(box).queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
    const panel = await openAlarm(box, "No route to host");
    expect(within(panel).getByText(/^by alice, /)).toBeTruthy();
  });

  it("names the alarm that caused this one, with no link when it is not on a component", async () => {
    await mountPage(undefined, alarms([alarm({ caused: true, root_alarm: { id: "r", component: "", component_id: "", message: "Routing mismatch", raised_at: iso(700) } })]));
    const root = within(await openAlarm(await screen.findByTestId("alarms-box"), "No route to host")).getByTestId("alarm-root");
    expect(root).toHaveTextContent(/^Routing mismatch$/);
    expect(within(root).queryByRole("link")).toBeNull();
  });
});

describe("a failed read in a blade", () => {
  it("says the read failed and offers Retry, never that it cannot be opened", async () => {
    await mountBlade("/web/explore", { over: { "/components": () => reply({ title: "Bad Gateway", status: 502, detail: "upstream down" }, 502) } });
    const blade = await screen.findByRole("dialog");
    expect(await within(blade).findByRole("button", { name: "Retry" })).toBeTruthy();
    expect(within(blade).queryByText(/can't open this component/)).toBeNull();
  });
});

describe("a fleet view that could not load, in a blade (#4398)", () => {
  const down = () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500);

  it("shows why on a component, and says None for nothing it could not read", async () => {
    await mountBlade("/web/explore", { over: { "/views/fleet": down } });
    const blade = await screen.findByRole("dialog");
    expect(await within(blade).findByText(/the database is down/)).toBeTruthy();
    expect(within(blade).getByRole("button", { name: "Retry" })).toBeTruthy();
    expect(blade.textContent).not.toContain("None");
  });

  it("shows why on a system too", async () => {
    const { controller, server } = await mountBlade("/web/explore", { over: { "/views/fleet": down, "/systems/{name}/slots": { slots: [] } } });
    controller().push({ kind: "system", id: uuidFor("any-system") });
    await server.settle();
    const open = screen.getAllByRole("dialog");
    expect(open[open.length - 1].textContent).toContain("the database is down");
  });
});

describe("the tab is the host's", () => {
  it("switching tabs in a blade leaves the page's address untouched", async () => {
    await mountBlade("/web/explore?node=x");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Telemetry" }));
    expect(within(blade).getByTestId("telemetry-tab")).toBeTruthy();
    // The list's grouping is the blade's own too.
    fireEvent.click(within(within(blade).getByTestId("group-by")).getByText("Kind"));
    await waitFor(() => expect(within(blade).getByTestId("telemetry-tab").dataset.group).toBe("kind"));
    expect(window.location.search).toBe("?node=x");
  });

  it("a page's ?tab= is not the blade's: the blade opens on Overview", async () => {
    await mountBlade("/web/explore?tab=configure");
    const blade = await screen.findByRole("dialog");
    expect((await within(blade).findByRole("tab", { name: "Overview" })).getAttribute("aria-selected")).toBe("true");
  });

  it("on a page, a tab writes ?tab= and an old address still lands", async () => {
    await mountPage(`/web/components/${CID}?tab=events`);
    expect((await screen.findByRole("tab", { name: "Timeline" })).getAttribute("aria-selected")).toBe("true");
    fireEvent.click(screen.getByRole("tab", { name: "Configure" }));
    await waitFor(() => expect(window.location.search).toBe("?tab=configure"));
  });

  // #3093: Activity retired into the Timeline, so its addresses land there.
  for (const old of ["activity", "logs"]) {
    it(`an old ?tab=${old} address opens the Timeline`, async () => {
      await mountPage(`/web/components/${CID}?tab=${old}`);
      expect((await screen.findByRole("tab", { name: "Timeline" })).getAttribute("aria-selected")).toBe("true");
      expect(screen.queryByRole("tab", { name: "Activity" })).toBeNull();
    });
  }

  it("has five tabs: Overview, Telemetry, Timeline, Relationships and Configure", async () => {
    await mountPage();
    await screen.findByTestId("component-detail");
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Telemetry", "Timeline", "Relationships", "Configure"]);
  });
});

describe("one edit model", () => {
  it("edits from the blade's Configure, and the leave guard asks before a tab switch drops drafts", async () => {
    const confirm = answerConfirms(false);
    await mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    const name = await within(blade).findByDisplayValue("videobar-1");
    fireEvent.input(name, { target: { value: "videobar-2" } });
    fireEvent.click(within(blade).getByRole("tab", { name: "Overview" }));
    expect(confirm).toHaveBeenCalled();
    expect(within(blade).getByRole("tab", { name: "Configure" }).getAttribute("aria-selected")).toBe("true");
    expect(window.location.search).toBe("");
  });

  it("closing or popping a blade with unsaved drafts asks first, and keeps the blade on No", async () => {
    // No to the Close, no to the Escape, then yes.
    const asked = answerConfirms(false, false, true);
    const r = await mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(blade).findByDisplayValue("videobar-1"), { target: { value: "videobar-2" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(1));
    expect(r.controller().stack().length).toBe(1);
    fireEvent.keyDown(window, { key: "Escape" });
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(2));
    expect(r.controller().stack().length).toBe(1);
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
  });

  // The tab's actions live on the tab rail's right end (#2439): a small Edit
  // and a ⋯ menu holding Delete, no separate row; editing swaps them for
  // Cancel and Save in the same place.
  it("Configure's Edit and ⋯ menu sit in the tab rail, on the page and in a blade", async () => {
    await mountPage(`/web/components/${CID}?tab=configure`);
    const rail = await screen.findByTestId("tab-rail");
    const edit = await within(rail).findByRole("button", { name: "Edit" });
    expect(within(rail).getByRole("button", { name: "More actions" })).toBeTruthy();
    expect(screen.queryByTestId("configure-rail")).toBeNull();
    const form = await screen.findByTestId("entity-form");
    expect(edit.compareDocumentPosition(form) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    cleanup();
    await mountBlade();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const brail = await within(blade).findByTestId("tab-rail");
    expect(await within(brail).findByRole("button", { name: "Edit" })).toBeTruthy();
    expect(within(brail).getByRole("button", { name: "More actions" })).toBeTruthy();
  });

  // #2471: the one form lives on the Configure tab, which only a caller with
  // update or delete was offered, so a viewer lost the label, classification
  // and tags in the blade and on the page. Every reader is offered it, named
  // Details, read-only: no Edit, no Delete.
  it("offers a read-only viewer the form as Details, in both hosts, with no Edit and no Delete", async () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["component:read", "system:read", "location:read", "product:read", "tag:read"], grants: [] };
    const asViewer = (): World => ({ actions: ["read"], me: viewer });
    await mountPage(`/web/components/${CID}`, asViewer());
    fireEvent.click(await screen.findByRole("tab", { name: "Details" }));
    const form = await screen.findByTestId("entity-form");
    expect(screen.queryByRole("tab", { name: "Configure" })).toBeNull();
    await waitFor(() => expect(form.textContent).toContain("Video Bar 1"));
    expect(form.textContent).toMatch(/ClassificationProductKestrel VRoom/);
    expect(form.textContent).toContain("Tags");
    const rail = screen.getByTestId("tab-rail");
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(rail).queryByRole("button", { name: "More actions" })).toBeNull();
    cleanup();
    await mountBlade("/web/explore", asViewer());
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Details" }));
    const bform = await within(blade).findByTestId("entity-form");
    await waitFor(() => expect(bform.textContent).toContain("Video Bar 1"));
    expect(bform.textContent).toMatch(/ClassificationProductKestrel VRoom/);
    expect(within(blade).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(blade).queryByRole("button", { name: "More actions" })).toBeNull();
  });

  it("Delete is in the ⋯ menu and still opens the confirmation; editing swaps to Cancel and Save in place", async () => {
    const asked = answerConfirms(false);
    await mountPage(`/web/components/${CID}?tab=configure`);
    const rail = await screen.findByTestId("tab-rail");
    expect(within(rail).queryByRole("button", { name: "Delete" })).toBeNull();
    fireEvent.click(await within(rail).findByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    fireEvent.click(await within(rail).findByRole("button", { name: "Edit" }));
    expect(await within(rail).findByRole("button", { name: "Cancel" })).toBeTruthy();
    expect(within(rail).getByRole("button", { name: "Save" })).toBeTruthy();
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(rail).queryByRole("button", { name: "More actions" })).toBeNull();
  });

  it("the page's ?edit=1 lands on Configure, already editing", async () => {
    await mountPage(`/web/components/${CID}?edit=1`);
    expect(await screen.findByDisplayValue("videobar-1")).toBeTruthy();
  });
});

describe("Delete, by the host's way out", () => {
  // Delete sits in the Configure face's rail, so a caller who may delete
  // but not update still gets the tab, read-only, with its Delete (#2463).
  it("a caller with delete but not update still reaches Delete", async () => {
    await mountPage(`/web/components/${CID}?tab=configure`, { actions: ["delete"], me: { ...me, permissions: ["*:read", "component:delete"] } });
    const rail = await screen.findByTestId("tab-rail");
    expect(await within(rail).findByRole("button", { name: "More actions" })).toBeTruthy();
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
  });

  it("in a blade, refreshes the slots and health reads and closes the stack", async () => {
    answerConfirms(true);
    const r = await mountBlade("/web/explore", { over: { "DELETE /components/{name}": () => reply(null, 204) } });
    vi.mocked(revalidate).mockClear();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    await clickDelete(blade);
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
    const keys = vi.mocked(revalidate).mock.calls.flatMap(([k]) => (Array.isArray(k) ? k : k === undefined ? [] : [k]));
    expect(keys).toContain(SYSTEM_SLOTS_PREFIX);
    expect(keys).toContain(SYSTEM_HEALTH_PREFIX);
  });

  // This test does not use answerConfirms(true) like its neighbours. The delete
  // runs inside the confirm dialog (entity_delete.ts), which owns the refusal:
  // it stays open and shows the 409's reason as its alert. answerConfirms runs
  // the act and answers false on a throw, so the dialog (and the alert this
  // test is about) would never render. The test drives the real dialog instead.
  it("a refused delete keeps the blade open and says why", async () => {
    const detail = "component is still referenced by another record, for example a system slot it staffs";
    const r = await mountBlade("/web/explore", { over: { "DELETE /components/{name}": () => reply({ title: "Conflict", status: 409, detail }, 409) } });
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    await clickDelete(blade);
    const ask = await screen.findByRole("alertdialog");
    const go = within(ask).getByRole("button", { name: "Delete component" }) as HTMLButtonElement;
    await waitFor(() => expect(go.disabled).toBe(false));
    fireEvent.click(go);
    expect((await within(ask).findByRole("alert")).textContent).toContain("system slot it staffs");
    expect(r.server.callsTo("DELETE", `/components/${CID}`)).toHaveLength(1);
    expect(r.controller().stack().length).toBe(1);
  });

  // A service keeps what it reported about other components, so its delete
  // takes their history (#3820). Asked when the dialog opens, never by the page.
  it("warns how many components lose history, asked only when the dialog opens", async () => {
    const r = await mountBlade("/web/explore", { over: { "/components/{name}:previewDelete": { components_losing_history: 7, systems_losing_history: 0 } } });
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    // Every read the open tab starts has answered before this looks, so one
    // that asked for the preview would be here.
    await r.server.settle();
    expect(r.server.callsTo("GET", `/components/${CID}:previewDelete`)).toHaveLength(0);
    await clickDelete(blade);
    const ask = await screen.findByRole("alertdialog");
    expect((await within(ask).findByTestId("delete-warning")).textContent).toContain("7 other components lose history if you delete this.");
    expect(r.server.callsTo("GET", `/components/${CID}:previewDelete`)).toHaveLength(1);
    expect(r.server.callsTo("DELETE", `/components/${CID}`)).toHaveLength(0);
  });

  it("on the page, leaves for Explore", async () => {
    answerConfirms(true);
    await mountPage(`/web/components/${CID}?tab=configure`, { over: { "DELETE /components/{name}": () => reply(null, 204) } });
    await clickDelete();
    expect(await screen.findByTestId("explore-page")).toBeTruthy();
  });
});

describe("a nested open stacks on the ambient stack", () => {
  it("a system it serves opens over the component's blade", async () => {
    const r = await mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    const serves = await within(blade).findByTestId("strip-systems");
    fireEvent.click(within(serves).getByRole("link", { name: /Boardroom System/ }));
    await waitFor(() => expect(r.controller().stack().map((x) => x.kind)).toEqual(["component", "system"]));
  });
});

// A key read as a table (#2889, ADR-2877) is listed by its instances, once:
// on Telemetry (#3093, where the instance table retired), and not again as
// one value among the component's facts.
describe("a key's instances", () => {
  const outlets: ComponentKeyInstances = {
    key: "outlet-state", lane: "property", label: "Outlet State", data_type: "string", table: true, static: false,
    tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 7 * 86400, read_at: iso(20) }], polls: [{ endpoint: "snmp", poll: "outlets", row: "outlet" }],
    instances: [
      { instance: "1", value: "on", ts: iso(600), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) },
      { instance: "3", value: "off", ts: iso(900), source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing", last_observed_at: iso(800),
        missing_since: iso(770), expiry_seconds: 7 * 86400, ends_at: ago(800_000 - 7 * 86400_000) },
    ],
  };
  const seeded = (permissions: string[]): World => ({
    me: { ...me, permissions },
    instances: [outlets],
    properties: [
      { property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true },
      { property_type_name: "outlet-state", label: "Outlet State", value: null, is_set: false, from_contract: false, reconciliation: { is: "off", is_instance: "3", drift: false } },
    ],
  });
  const menuOf = async (row: HTMLElement) => {
    fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
    return screen.findByRole("menu");
  };

  it("lists the key by its instances on Telemetry, once", async () => {
    await mountPage(`/web/components/${CID}?tab=telemetry`, seeded([">"]));
    const row = await screen.findByTestId("key-row-outlet-state");
    expect((await within(row).findAllByTestId(/^chip-face-/)).map((c) => c.textContent)).toEqual(["1on", "3off"]);
    // Listed once: by its instances, never again as the component's own value.
    expect(screen.queryByTestId("item-row-outlet-state")).toBeNull();
  });

  // The remove names its table read (the architect's ruling of 2026-11-30
  // on #2910): the outlet leaves the outlets table alone, and the confirm
  // speaks of that list only.
  it("removes a missing row from its own table read, and says so of that list alone", async () => {
    const asked = answerConfirms(true);
    try {
      const { server } = await mountPage(`/web/components/${CID}?tab=telemetry&group=none`, { ...seeded([">"]), over: { "DELETE /components/{name}/instances/{instance}": () => reply(null, 204) } });
      const menu = await menuOf(await screen.findByTestId("item-row-outlet-state-3"));
      const item = within(menu).getByRole("menuitem", { name: "Remove outlet 3" });
      item.focus();
      fireEvent.keyDown(item, { key: "Enter" });
      await waitFor(() => expect(server.callsTo("DELETE", `/components/${CID}/instances/3`)).toHaveLength(1));
      expect(new URLSearchParams(server.callsTo("DELETE", `/components/${CID}/instances/3`)[0].query).toString()).toBe("endpoint=snmp&poll=outlets");
      expect(asked).toHaveBeenCalledWith(expect.not.stringMatching(/also names?/));
    } finally {
      resetAnswers();
    }
  });

  it("offers a viewer the rows and no remove", async () => {
    await mountPage(`/web/components/${CID}?tab=telemetry&group=none`, seeded(["*:read"]));
    const row = await screen.findByTestId("item-row-outlet-state-3");
    const menu = await menuOf(row);
    expect(within(menu).queryByRole("menuitem", { name: /^Remove/ })).toBeNull();
  });
});

// The architect's ruling of 2026-11-29 on #2889: only a key read as a table,
// or one a driver declares static instances of, is a table's instances. A
// probe key's per-endpoint values are listed by endpoint (#1020), as the
// metrics read spreads them, never as a table.
describe("which keys are listed by their instances", () => {
  const probe: ComponentKeyInstances = {
    key: "icmp-rtt-avg", lane: "metric", label: "RTT avg", data_type: "float", table: false, static: false, tables: [], polls: [],
    instances: [
      { instance: "http", value: 6.1, ts: iso(20), source: "http", sources: ["http"], endpoint: true, presence: "live" },
      { instance: "snmp", value: 5.9, ts: iso(25), source: "snmp", sources: ["snmp"], endpoint: true, presence: "live" },
    ],
  };
  const fans: ComponentKeyInstances = {
    key: "fan-speed", lane: "metric", label: "Fan Speed", data_type: "float", table: false, static: true, tables: [], polls: [{ endpoint: "http", poll: "fans" }],
    instances: [
      { instance: "exhaust", value: 1300, ts: iso(20), source: "http", sources: ["http"], endpoint: false, presence: "live" },
      { instance: "intake", value: 1200, ts: iso(20), source: "http", sources: ["http"], endpoint: false, presence: "live" },
    ],
  };
  const outlets: ComponentKeyInstances = {
    key: "outlet-state", lane: "property", label: "Outlet State", data_type: "string", table: true, static: false,
    tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 7 * 86400, read_at: iso(20) }], polls: [{ endpoint: "snmp", poll: "outlets" }],
    instances: [{ instance: "1", value: "on", ts: iso(600), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) }],
  };

  // #1729: since #1595 a probe's up/down is a property the metric lane never
  // carries; Telemetry lists it beside the timings it explains.
  it("lists each probe's up or down state on Telemetry, observed at its last probe run (#3091)", async () => {
    const reach = {
      component: "videobar-1",
      endpoints: [{
        endpoint: "https", transport: "https", outpost: "edge-1", last_seen: iso(4), reachability: { value: "up", ts: iso(4) },
        layers: [
          { layer: "ping", check: "icmp-reachable", value: "down", ts: iso(95), observed_at: iso(5) },
          { layer: "port", check: "tcp-open", value: "open", ts: iso(7), detail: "0.4 ms" },
        ],
        history: [],
      }],
    };
    // The labels are the catalog's, whatever it says: not constants of the console.
    const propertyTypes = [
      { name: "icmp-reachable", label: "Ping Answers", data_type: "string", official: true },
      { name: "tcp-open", label: "Port Accepts", data_type: "string", official: true },
    ];
    await mountPage(`/web/components/${CID}?tab=telemetry`, { reach, propertyTypes });
    const icmp = await screen.findByTestId("key-row-probe:https:icmp-reachable");
    expect(icmp.textContent).toContain("Ping Answers");
    expect(within(icmp).getByTestId("value").textContent).toBe("down");
    // The last run that delivered the result, not when it last changed.
    expect(icmp.textContent).toContain("5s ago");
    expect(icmp.textContent).not.toContain("2m ago");
    const tcp = screen.getByTestId("key-row-probe:https:tcp-open");
    expect(tcp.textContent).toContain("Port Accepts");
    expect(within(tcp).getByTestId("value").textContent).toBe("open");
  });

  it("lists a probe key by its endpoints, and the table key and the static key by their instances", async () => {
    const metrics = [
      { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false,
        instance: "http", instance_count: 2, instances: [{ instance: "http", source: "http", value: 6.1, ts: iso(20), endpoint: true, presence: "live" }, { instance: "snmp", source: "snmp", value: 5.9, ts: iso(25), endpoint: true, presence: "live" }] },
    ];
    await mountPage(`/web/components/${CID}?tab=telemetry`, { instances: [probe, fans, outlets], metrics });
    const rtt = await screen.findByTestId("key-row-icmp-rtt-avg");
    expect(within(rtt).getByTestId("instance-tag").textContent).toBe("2 endpoints");
    expect(within(rtt).getAllByTestId(/^chip-face-/).map((c) => c.textContent)).toEqual(["http6.1", "snmp5.9"]);
    expect(within(screen.getByTestId("key-row-fan-speed")).getByTestId("instance-tag").textContent).toBe("2 instances");
    expect(within(screen.getByTestId("key-row-outlet-state")).getByTestId("instance-tag").textContent).toBe("1 instance");
  });

  // A table key's owner-level metric is one row of the table, not the
  // component's own value: the PoE switch drew "Link Speed 1000" under
  // Metrics, one port's speed standing in for all eight. Its rows are on
  // Telemetry; the switch's own total PoE draw keeps its card.
  it("has no metrics grid on Overview, and none under the Timeline overlay", async () => {
    const power: ComponentKeyInstances = {
      key: "port-poe-power", lane: "metric", label: "Port PoE Power", data_type: "float", table: true, static: false,
      tables: [{ endpoint: "snmp", poll: "ports", expiry_seconds: 7 * 86400, read_at: iso(20) }], polls: [{ endpoint: "snmp", poll: "ports" }],
      instances: [
        { instance: "ge1", value: 6.2, ts: iso(20), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) },
        { instance: "ge2", value: 58.08, ts: iso(20), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) },
      ],
    };
    const metrics = [
      { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false, instance: "" },
      { metric_type_name: "poe-power", label: "PoE Power", data_type: "float", value: 64.28, is_sampled: true, from_contract: true, required: false, instance: "" },
      { metric_type_name: "port-poe-power", label: "Port PoE Power", data_type: "float", value: 58.08, is_sampled: true, from_contract: true, required: false, instance: "ge2", instance_count: 2 },
    ];
    const withPower = { instances: [power], metrics, reach: collected };
    await mountPage(`/web/components/${CID}`, withPower);
    await screen.findByTestId("leaf-collection");
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
    cleanup();
    await mountPage(`/web/components/${CID}?tab=timeline`, withPower);
    const timeline = await screen.findByTestId("timeline-tab");
    // The Timeline is the overlay alone (#3096): no metrics grid below it.
    expect(within(timeline).queryByTestId("metrics-grid")).toBeNull();
  });

  // One noun per table read (the architect's rulings of 2026-11-29 on
  // #2910): the switch's ports poll emits link state and PoE power, so
  // grouped by instance its ports read "Ports", then each "Port ge1".
  it("groups the keys one poll reads under its row noun", async () => {
    const ports = [{ endpoint: "snmp", poll: "ports", row: "port" }];
    const tables = [{ endpoint: "snmp", poll: "ports", expiry_seconds: 7 * 86400, read_at: iso(20) }];
    const at = (instance: string, value: unknown) => ({ instance, value, ts: iso(20), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" as const, last_observed_at: iso(20) });
    const state: ComponentKeyInstances = { key: "link-state", lane: "property", label: "Link State", data_type: "string", table: true, static: false, tables, polls: ports, instances: [at("ge1", "up"), at("ge2", "down")] };
    const power: ComponentKeyInstances = { key: "port-poe-power", lane: "metric", label: "Port PoE Power", data_type: "float", unit: "W", table: true, static: false, tables, polls: ports, instances: [at("ge1", 6.2), at("ge2", 0)] };
    await mountPage(`/web/components/${CID}?tab=telemetry&group=instance`, { instances: [state, power] });
    await screen.findByTestId("group-head-noun:port");
    expect(screen.getAllByTestId(/^group-head-noun:port/).map((h) => h.textContent)).toEqual(["Ports · 2", "Port ge1", "Port ge2"]);
    expect(within(screen.getByTestId("item-row-port-poe-power-ge1")).getByTestId("value").textContent).toBe("6.2W");
  });
});

// The Driver row (#2901) names what the component actually runs: the drivers
// its endpoints were attached with, not the one its product merely suggests.
// Which component this is (#4039): the card's second line, above the tabs, so
// it is there whichever tab is open.
describe("what the component is", () => {
  const line = () => [...screen.getByTestId("component-identity").querySelectorAll("dt")].map((dt) => `${dt.textContent}: ${dt.nextElementSibling!.textContent}`);
  const all = ["Vendor: Kestrel", "Product: Kestrel VRoom", "Serial Number: SN-1183"];

  it("reads its vendor, product and serial number on every tab, on the page and in a blade", async () => {
    const { server } = await mountPage();
    for (const tab of ["Overview", "Telemetry", "Timeline", "Configure"]) {
      fireEvent.click(screen.getByRole("tab", { name: tab }));
      await server.settle();
      expect(line(), tab).toEqual(all);
    }
    cleanup();
    await mountBlade("/web/explore");
    await screen.findByTestId("component-identity");
    expect(line()).toEqual(all);
  });

  // The line rides the glance read; the card it replaced also polled every
  // table instance, on every tab.
  it("asks for nothing of its own but the vendor's label, once", async () => {
    const { server } = await mountPage();
    const asked = server.calls.map((c) => c.path);
    expect(asked.filter((p) => p === `/views/components/${CID}/glance`)).toHaveLength(1);
    expect(asked.filter((p) => p === "/vendors")).toHaveLength(1);
    expect(asked).not.toContain("/endpoints");
    expect(asked).not.toContain(`/components/${CID}/instances`);
  });

  it("reads the same line to someone who may only read, with what they may not open as a name", async () => {
    await mountPage(undefined, { me: { ...me, permissions: ["*:read"] }, actions: ["read"] });
    expect(line()).toEqual(all);
    cleanup();
    const { server } = await mountPage(undefined, { me: { ...me, permissions: ["component:read"] }, actions: ["read"], over: { "/products": () => reply({ title: "Forbidden", status: 403 }, 403) } });
    expect(line()).toEqual(["Product: kestrel-vroom", "Serial Number: SN-1183"]);
    expect(server.callsTo("GET", "/vendors")).toEqual([]);
  });

  it("says each endpoint's address and driver on Collection, and leaves states to At a glance and Telemetry", async () => {
    const reach = { component: "videobar-1", endpoints: [{ endpoint: "https", transport: "https", address: "10.4.12.7:443", driver: "kestrel-web", outpost: "edge-1", last_seen: iso(4), reachability: { value: "up", ts: iso(4) }, layers: [], history: [] }] };
    await mountPage(undefined, { reach, properties: [{ property_type_name: "video-input", label: "Video Input", is_set: false, from_contract: false, reconciliation: { is: "hdmi2", drift: false } }] });
    const row = await screen.findByTestId("leaf-collection");
    expect(within(row).getByText("10.4.12.7:443")).toBeTruthy();
    expect(within(row).getByText("kestrel-web")).toBeTruthy();
    expect(screen.queryByText("Video Input")).toBeNull();
    expect(screen.queryByText("Identity")).toBeNull();
  });
});

describe("value origins (#2864)", () => {
  it("names in each row's Source where its value came from", async () => {
    const metrics = [
      { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false,
        instance: "", value_origin: { kind: "polled", label: "ping-driver, poll rtt", summary: "Read by ping-driver's rtt poll over http.", driver: "ping-driver", polls: ["rtt"], endpoint: "http" } },
      { metric_type_name: "uptime", label: "Uptime", data_type: "float", value: 120, is_sampled: true, from_contract: false, required: false, instance: "",
        value_origin: { kind: "calculated", label: "calc rule up", summary: "Calculated by calc rule up.", rule: "up", rule_id: "r-up" } },
    ];
    await mountPage(`/web/components/${CID}?tab=telemetry`, { metrics });
    const source = async (testid: string) => {
      fireEvent.keyDown(within(await screen.findByTestId(testid)).getByTestId("row-menu"), { key: "Enter" });
      const item = await screen.findByRole("menuitem", { name: /Source/ });
      item.focus();
      fireEvent.keyDown(item, { key: "Enter" });
      const text = (await screen.findByTestId("menu-source-detail")).textContent;
      // A browser sends the key's release to the focused element, which the
      // swap has moved; Kobalte 2 ignores Escape while it thinks Enter is held.
      fireEvent.keyUp(document.activeElement ?? document.body, { key: "Enter" });
      fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      return text;
    };
    expect(await source("key-row-icmp-rtt-avg")).toBe("Read by ping-driver's rtt poll over http.");
    expect(await source("key-row-uptime")).toBe("Calculated by calc rule up.");
  });
});

// #2750: the Timeline offers the time picker, and its event and log lanes read the range.
describe("the Timeline follows the page's range (#2750, #3096)", () => {
  const reads: { primitive: string; from: string }[] = [];
  const views = (req: Req) => {
    const b = (req.body as { bindings: { primitive: string; from: string; to: string }[] }).bindings[0];
    reads.push({ primitive: b.primitive, from: b.from });
    return { cursor: "b", now: ago(0), results: [{ covered_from: b.from, cursor: "b", entities: [], from: b.from, to: b.to, events: [], logs: [] }] };
  };

  it("offers the picker, and its Events and Logs lanes read the picked range", async () => {
    reads.length = 0;
    await mountPage(`/web/components/${CID}?tab=activity&range=1h`, { over: { "POST /views:run": views } });
    expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 1 hour");
    expect((await screen.findByTestId("timeline-overlay")).isConnected).toBe(true);
    for (const primitive of ["event", "log"]) {
      await waitFor(() => expect(reads.some((r) => r.primitive === primitive)).toBe(true));
      const since = Date.parse(reads.find((r) => r.primitive === primitive)!.from);
      // The window ends at the next whole minute after now, so on the exact minute it ends a minute on.
      expect(since).toBe(FROZEN_NOW + 60_000 - 3600_000);
    }
  });
});

// At a glance (#3162) and the Timeline's default lanes (#3161): the starred
// values the component holds, as its glance view answers them (#3069): the
// server picks them from each value's provenance, so the page reads neither
// the endpoint list nor the driver catalog for them.
describe("the component's glance", () => {
  const serial = { property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true };
  const rtt = { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false };
  const glanceOf = (keys: { key: string; lane: "property" | "metric" }[]) => ({
    keys: keys.map((k) => ({ ...k, every_seconds: 30 })),
    properties: keys.some((k) => k.key === "serial-number") ? [serial] : [],
    metrics: keys.some((k) => k.key === "icmp-rtt-avg") ? [rtt] : [],
    instances: [],
  });
  const glancing = (keys: { key: string; lane: "property" | "metric" }[], perms: string[] = [">"]): World => ({ reach: collected, me: { ...me, permissions: perms }, glance: glanceOf(keys) });
  const both = [
    { key: "icmp-rtt-avg", lane: "metric" as const },
    { key: "serial-number", lane: "property" as const },
  ];

  it("lists the starred values below Alarms, in the glance's order", async () => {
    await mountPage(`/web/components/${CID}`, glancing(both));
    const glance = await screen.findByTestId("at-a-glance");
    const rows = [...glance.querySelectorAll("[data-testid^=key-row-]")].map((r) => r.getAttribute("data-testid"));
    expect(rows).toEqual(["key-row-icmp-rtt-avg", "key-row-serial-number"]);
    expect(within(glance).getByText("At a glance")).toBeTruthy();
    const order = sections(document.body);
    expect(order.indexOf("alarms-box")).toBeLessThan(order.indexOf("at-a-glance"));
    expect(order.indexOf("at-a-glance")).toBeLessThan(order.indexOf("leaf-collection"));
  });

  it("renders the same section in a blade", async () => {
    await mountBlade("/web/explore", glancing(both));
    const glance = await screen.findByTestId("at-a-glance");
    expect(glance.querySelectorAll("[data-testid^=key-row-]")).toHaveLength(2);
  });

  it("follows the glance as it changes, with no component row written", async () => {
    const { server } = await mountPage(`/web/components/${CID}`, glancing(both));
    await screen.findByTestId("at-a-glance");
    server.set("/views/components/{name}/glance", { keys: [{ key: "serial-number", lane: "property", every_seconds: 0 }], properties: [serial], metrics: [], instances: [] });
    revalidate();
    await server.settle();
    await waitFor(() => expect([...screen.getByTestId("at-a-glance").querySelectorAll("[data-testid^=key-row-]")].map((r) => r.getAttribute("data-testid"))).toEqual(["key-row-serial-number"]));
  });

  it("shows the glance to a reader without driver:read, and has no section when nothing is starred", async () => {
    await mountPage(`/web/components/${CID}`, glancing(both, ["component:read", "property:read", "metric:read"]));
    expect((await screen.findByTestId("at-a-glance")).querySelectorAll("[data-testid^=key-row-]")).toHaveLength(2);
    cleanup();
    await mountPage(`/web/components/${CID}`, glancing([]));
    await screen.findByTestId("leaf-collection");
    expect(screen.queryByTestId("at-a-glance")).toBeNull();
  });

  // A reader who may not issue commands: the Issue button reads the catalog
  // for one who may (#2466), and that is not the glance's.
  it("reads the glance view, never the driver catalog, for the section", async () => {
    const { server } = await mountPage(`/web/components/${CID}`, glancing(both, ["component:read", "property:read", "metric:read", "view:read"]));
    await screen.findByTestId("at-a-glance");
    await new Promise((r) => setTimeout(r, 50));
    expect(server.callsTo("GET", "/drivers")).toEqual([]);
  });

  it("opens the Timeline's Metrics lane on the starred metric it holds", async () => {
    await mountPage(`/web/components/${CID}?tab=timeline`, glancing(both));
    const lane = await screen.findByTestId("timeline-lane-metrics");
    await waitFor(() => expect(lane.textContent).toContain("1"));
    cleanup();
    await mountPage(`/web/components/${CID}?tab=timeline`, glancing([]));
    expect((await screen.findByTestId("timeline-lane-metrics")).textContent).toContain("0");
  });
});

// #3514: Overview reads who collects in the Collection section's header, by the
// owner's display name; the picker is on Configure.
describe("the component's outpost", () => {
  const inherited = {
    placement: { outpost: "outpost-a", source: "location", source_id: uuidFor("cd-campus"), source_name: "campus-a", source_label: "Campus A" },
    candidates: [{ id: uuidFor("cd-b1"), band: 1, depth: 1, owner_kind: "location", owner_id: uuidFor("cd-campus"), owner_name: "campus-a", outpost: "outpost-a", winner: true }],
  };
  // Reading one outpost takes a fleet-wide grant (#4376): a location-scoped viewer
  // holds outpost:read through *:read, and the server still refuses them.
  const hqViewer: Me = { ...me, permissions: ["*:read"], fleet_permissions: [] };

  it("asks for no outpost when the reader has no fleet-wide outpost read", async () => {
    const { server } = await mountPage(undefined, { me: hqViewer, reach: collected });
    await screen.findByTestId("leaf-collection");
    expect(server.callsTo("GET", "/outposts/edge-1")).toEqual([]);
  });

  it("asks for the endpoint's outpost when the reader has a fleet-wide outpost read", async () => {
    const { server } = await mountPage(undefined, { me: { ...me, permissions: ["*:read"], fleet_permissions: ["*:read"] }, reach: collected });
    await screen.findByTestId("leaf-collection");
    expect(server.callsTo("GET", "/outposts/edge-1").length).toBeGreaterThan(0);
  });

  it("says a sample is stale, not that no outpost collects it, when the reader may not read outposts", async () => {
    const stale = { ...collected, endpoints: [{ ...collected.endpoints[0], last_seen: iso(3600), reachability: { value: "up", ts: iso(3600) } }] };
    await mountPage(undefined, { me: hqViewer, reach: stale });
    const chip = await screen.findByTestId("collection-https");
    expect(chip.textContent).toBe("stale sample");
  });

  const campus = { "/locations": { locations: [{ id: uuidFor("cd-campus"), name: "campus-a", label: "Campus A", location_type: "site", actions: ["update"] }] } };

  it("has no Collection header line: each endpoint row says who collects, and where it was set is a tooltip", async () => {
    await mountPage(undefined, { reach: collected });
    await screen.findByTestId("leaf-collection");
    expect(screen.queryByTestId("collection-source")).toBeNull();
    expect(screen.queryByTestId("placement-panel")).toBeNull();
    expect(screen.queryByTestId("leaf-placement")).toBeNull();
  });

  it("says via the outpost on an endpoint row, and where it was set as a tooltip", async () => {
    const reach = {
      component: "videobar-1",
      endpoints: [{
        endpoint: "https", transport: "https", outpost: "edge-1", collected_by: "outpost", last_seen: iso(4), reachability: { value: "up", ts: iso(4) },
        placement: { outpost: "edge-1", source: "location", source_id: uuidFor("cd-tower"), source_name: "hq-tower", source_label: "Tower" },
        layers: [], history: [],
      }],
    };
    await mountPage(undefined, { reach });
    const via = await screen.findByTestId("via-https");
    expect(via.textContent).toBe("via edge-1");
    expect(await tipOf(via)).toBe("Set at Tower");
  });

  const configureWorld = { placement: inherited, over: { ...campus, "/outposts": { outposts: [{ name: "outpost-a", enrolled: true }, { name: "outpost-b", enrolled: true }] }, "PUT /components/{name}/outpost-binding": { id: uuidFor("cd-binding"), owner_kind: "component", owner_id: CID, outpost: "outpost-b" } } };

  it("lets a user with component:update set one on Configure", async () => {
    const { server } = await mountPage(`/web/components/${CID}?edit=1`, configureWorld);
    const panel = await screen.findByTestId("placement-panel");
    await server.settle();
    expect(within(panel).getByTestId("placement-phrase").textContent).toBe("outpost-a");
    // It sits in the Placement group, after where the component sits.
    expect(panel.parentElement!.textContent).toMatch(/Placement.*Location/s);
    fireEvent.change(within(panel).getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(within(panel).getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/components/${CID}/outpost-binding`)[0].body).toEqual({ outpost: "outpost-b" });
  });

  it("shows the server's refusal in plain words when the move needs secret:bind", async () => {
    const { server } = await mountPage(`/web/components/${CID}?edit=1`, configureWorld);
    const panel = await screen.findByTestId("placement-panel");
    await server.settle();
    const refusal = "Moving this component's endpoints needs secret:bind: the endpoint ping holds the secret lab-key.";
    server.set("PUT /components/{name}/outpost-binding", () => reply({ status: 403, title: "Forbidden", detail: refusal }, 403));
    fireEvent.change(within(panel).getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(within(panel).getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect((await within(panel).findByTestId("placement-error")).textContent).toBe(refusal);
  });

  it("offers no picker on a component the caller may not update", async () => {
    const { server } = await mountPage(`/web/components/${CID}?tab=configure`, { ...configureWorld, actions: [] });
    await screen.findByTestId("placement-panel");
    await server.settle();
    expect(screen.queryByLabelText("Outpost")).toBeNull();
  });
});

describe("what a service reported on others (#3739)", () => {
  const reportedCalls = (server: { calls: { path: string }[] }) => server.calls.filter((c) => c.path.includes("/reported/"));

  it("is never asked of a component that is not a service, on either tab", async () => {
    for (const tab of ["telemetry", "timeline"]) {
      const { server } = await mountPage(`/web/components/${CID}?tab=${tab}`);
      await screen.findByTestId(tab === "telemetry" ? "telemetry-tab" : "timeline-tab");
      await server.settle();
      expect(reportedCalls(server)).toEqual([]);
      cleanup();
    }
  });

  it("is asked of a component that is, or was, a service: values on Telemetry, events and lines on the Timeline", async () => {
    const telemetry = await mountPage(`/web/components/${CID}?tab=telemetry`, { component: { reports_on_others: true } });
    await screen.findByTestId("telemetry-tab");
    await telemetry.server.settle();
    expect(reportedCalls(telemetry.server).map((c) => c.path)).toEqual([`/components/${CID}/reported/values`]);
    cleanup();
    const timeline = await mountPage(`/web/components/${CID}?tab=timeline`, { component: { reports_on_others: true } });
    await screen.findByTestId("timeline-tab");
    await timeline.server.settle();
    expect(reportedCalls(timeline.server).map((c) => c.path).sort()).toEqual([`/components/${CID}/reported/events`, `/components/${CID}/reported/logs`]);
  });
});

// The Overview sums up, and the lists it used to hold are on two other tabs
// (#4036): what a component is linked to on Relationships, its rules on
// Configure.
describe("the Relationships tab (#4036)", () => {
  const pending = { id: "first_match~1", // an item's address, not a uuid
    kind: "first_match", subject: { kind: "record", name: "dev-9", key: "ucc-device-id" }, matched_on: { field: "Serial number", value: "SN9", components: [] },
    choices: [{ kind: "component", id: uuidFor("cd-codec"), name: "codec-1" }], found: 1, can_approve: true, permission: "component:update", proposed_at: iso(60) };
  const heard = { relationship_type: "manages", key: "ucc-device-id", value: "dev-9", count: 1, first_heard_at: iso(60), last_heard_at: iso(60), keys_carried: [] };
  const link = (name: string, kind: "component" | "system") => ({
    id: uuidFor(`cd-rel-${name}`), type: "manages", by: "hand", upstream_kind: "component", upstream: "videobar-1", upstream_id: CID, upstream_verb: "manages",
    downstream_kind: kind, downstream: name, downstream_id: uuidFor(name), downstream_verb: "managed by", key: "ucc-device-id", value: `rec-${name}`, comes_through: ["values"], created_at: iso(3600),
  });
  const cord = {
    id: uuidFor("cd-cord"), type: "connection", kind: "power-cord", by: "hand", upstream_kind: "component", upstream: "pdu-1", upstream_id: uuidFor("cd-pdu"), upstream_verb: "powers", upstream_instance: "", upstream_port: "3",
    downstream_kind: "component", downstream: "videobar-1", downstream_id: CID, downstream_verb: "powered by", carries: [{ protocol: "ac_power", direction: "forward", provider: "from" }], comes_through: [], presence: "live", created_at: iso(3600),
  };
  const proposed = {
    id: "proposed_connection~1~x",
    kind: "proposed_connection", subject: { kind: "port", name: "ge1" }, upstream: { kind: "component", id: uuidFor("cd-sw"), name: "switch-1" }, choices: [{ kind: "component", id: CID, name: "videobar-1" }],
    found: 1, can_approve: true, permissions: [], missing: [], locations: [], proposed_at: iso(60), connection: { kind: "network-link", upstream_port: "ge1", evidence: [], ends: [], also_proposed: [] } };
  const TAB = `/web/components/${CID}?tab=relationships`;
  const LISTS = [`/components/${CID}/relationships`, `/components/${CID}/dependencies`];
  const lost = { ...heard, value: "dev-lost" };
  // A platform: it manages a system and two components, and a PDU powers it. One of
  // its records is pending, and another matches nothing. The API's list has both.
  const platform: World = { component: { reports_on_others: true }, over: {
    "/components/{name}/relationships": { relationships: [link("room-1", "system"), link("codec-1", "component"), link("panel-1", "component"), cord] },
    "/components/{name}/unmatched": { component: "x", records: [heard, lost] },
    "/approvals": { approvals: [pending] },
  } };
  const railTab = (name: string | RegExp) => within(screen.getByTestId("tab-rail")).getByRole("tab", { name, hidden: true });
  // The rows of the tab, by what state each is in, in the order they are drawn.
  const lines = () => [...screen.getByTestId("relationships-tab").querySelectorAll("[role=row][data-key]")];
  const states = () => lines().map((r) => r.getAttribute("data-state"));

  // What is pending is read in the reader's scope, so its number is not whole (#4100).
  it.each([
    ["a reader of everything", ["*:read"], true],
    ["a reader of one location", [], false],
  ])("numbers the tab only for who sees it all: %s", async (_who, fleet, counted) => {
    await mountPage(TAB, { ...platform, me: { ...me, fleet_permissions: fleet } });
    await waitFor(() => expect(states()).toContain("pending"));
    expect(await waitFor(() => railTab(/^Relationships \(/))).toBeTruthy();
    expect(railTab(/^Relationships \(/).textContent).toBe(counted ? "Relationships (1)" : "Relationships (pending)");
  });

  it("holds what is pending, what is unmatched and the links in one list, and the Overview none of them", async () => {
    await mountPage(undefined, platform);
    for (const id of ["relationship-tree", "relationships", "leaf-rules"]) expect(screen.queryByTestId(id)).toBeNull();
    cleanup();
    await mountPage(TAB, { ...platform, over: { ...platform.over, "/approvals": { approvals: [pending, proposed] } } });
    await waitFor(() => expect(states()).toEqual(["pending", "pending", "unmatched", "linked", "linked", "linked", "linked"]));
    expect(screen.getAllByTestId("relationship-tree")).toHaveLength(1);
    expect(railTab("Relationships (2)")).toBeTruthy();
  });

  it("says there are none for a component with nothing, and lets someone who may add one", async () => {
    await mountPage(TAB, { over: { "/components/{name}/relationships": { relationships: [cord] } } });
    await waitFor(() => expect(states()).toEqual(["linked"]));
    expect(screen.queryByText("No relationships.")).toBeNull();
    cleanup();
    await mountPage(TAB);
    expect(await screen.findByText("No relationships.")).toBeTruthy();
    expect(screen.queryByTestId("relationship-tree")).toBeNull();
    // What the person may add, right there.
    fireEvent.click(within(screen.getByTestId("relationships-tab")).getByRole("button", { name: "Add relationship" }));
    expect(await screen.findByTestId("relationship-form")).toBeTruthy();
    cleanup();
    await mountPage(TAB, { actions: ["read"] });
    expect(await screen.findByText("No relationships.")).toBeTruthy();
    expect(within(screen.getByTestId("relationships-tab")).queryByRole("button")).toBeNull();
  });

  it("never says there are none while a read is out, or when one failed", async () => {
    const out = Promise.withResolvers<unknown>();
    const { server } = await mountPage(TAB, { over: { "/components/{name}/dependencies": () => out.promise } });
    expect(screen.queryByText("No relationships.")).toBeNull();
    out.resolve({ upstreams: [], dependents: [] });
    await server.settle();
    expect(await screen.findByText("No relationships.")).toBeTruthy();
    cleanup();
    await mountPage(TAB, { over: { "/components/{name}/dependencies": () => reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) } });
    expect((await screen.findByRole("alert")).textContent).toContain("Could not read its host");
    expect(screen.queryByText("No relationships.")).toBeNull();
  });

  it("reads its lists when it opens, and only what is pending with the page, for the count on the tab", async () => {
    const { server } = await mountPage();
    const asked = () => server.calls.map((c) => c.path).filter((p) => [...LISTS, "/approvals"].includes(p));
    expect(asked().sort()).toEqual(["/approvals"]);
    expect(server.callsTo("GET", "/approvals")[0]!.query).toBe(`?component=${CID}`);
    fireEvent.click(railTab("Relationships"));
    await server.settle();
    expect(asked().sort()).toEqual([...LISTS, "/approvals"].sort());
  });

  it("wears the count of what is pending, on every tab, and none when nothing is", async () => {
    await mountPage(`/web/components/${CID}?tab=telemetry`, platform);
    expect(await waitFor(() => railTab("Relationships (1)"))).toBeTruthy();
    cleanup();
    // A codec wears what a platform would link to it, too.
    await mountPage(undefined, { over: { "/approvals": { approvals: [{ ...pending, upstream: { kind: "component", id: uuidFor("cd-ucc"), name: "ucc", label: "UCC Platform" } }] } } });
    expect(await waitFor(() => railTab("Relationships (1)"))).toBeTruthy();
    cleanup();
    await mountPage(undefined, { ...platform, over: { ...platform.over, "/approvals": { approvals: [] } } });
    expect(railTab("Relationships")).toBeTruthy();
  });

  it("approving there makes the row a link, and updates the count and the Overview's counts, for a new platform too", async () => {
    let done = false;
    const { server } = await mountPage(TAB, { over: {
      "/components/{name}/unmatched": () => ({ component: "x", records: done ? [] : [heard] }),
      "/components/{name}/relationships": () => ({ relationships: done ? [link("codec-1", "component")] : [] }),
      "/approvals": (req: Req) => ({ approvals: !done && req.query.get("component") === CID ? [pending] : [] }),
      "POST /approvals:approve": () => ((done = true), { results: [{ id: pending.id, outcome: "approved" }] }),
    } });
    await waitFor(() => expect(states()).toEqual(["pending"]));
    expect(railTab("Relationships (1)")).toBeTruthy();
    // The record is pending, so it is not unmatched too, now or on its way out.
    const seen = new MutationObserver(() => { if (states().includes("unmatched")) flashed = true; });
    let flashed = false;
    seen.observe(document.body, { childList: true, subtree: true });
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick dev-9" }));
    fireEvent.click(screen.getByRole("button", { name: /^Approve 1/ }));
    await waitFor(() => expect(states()).toEqual(["linked"]));
    seen.disconnect();
    expect(flashed).toBe(false);
    expect(screen.getByTestId("approvals-said").textContent).toContain("1 approved.");
    expect(railTab("Relationships")).toBeTruthy();
    fireEvent.click(railTab("Overview"));
    await server.settle();
    const counts = await screen.findByTestId("relationship-counts");
    expect(within(counts).getAllByTestId(/^count-/).map((b) => b.getAttribute("aria-label"))).toEqual(["1 component"]);
  });

  it("asks for no approvals for someone who may update no component, and for no unmatched records of one they may not update", async () => {
    const viewer = await mountPage(TAB, { ...platform, actions: ["read"], me: { ...me, permissions: ["component:read", "system:read"] } });
    expect(viewer.server.calls.some((c) => c.path === "/approvals" || c.path.endsWith("/unmatched"))).toBe(false);
    // They read the links, and may change none of it.
    await waitFor(() => expect(states()).toEqual(["linked", "linked", "linked", "linked"]));
    expect(screen.queryByRole("button", { name: /^Add |^Remove/ })).toBeNull();
    cleanup();
    // One who may update another component may decide what links to theirs, and sees it here.
    const editor = await mountPage(TAB, { ...platform, actions: ["read"] });
    expect(editor.server.calls.some((c) => c.path === "/approvals")).toBe(true);
    expect(editor.server.calls.some((c) => c.path.endsWith("/unmatched"))).toBe(false);
  });

  it("opens for an address that opened a list on the old card, keeps the tab once the panel closes, and forgets the panel on another tab", async () => {
    const old = `/web/components/${CID}?related=${encodeURIComponent(`upstream:component:${uuidFor("codec-1")}`)}`;
    await mountPage(old, platform);
    expect(await screen.findByTestId("related-panel")).toBeTruthy();
    expect(railTab(/^Relationships/).getAttribute("aria-selected")).toBe("true");
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(window.location.search).toBe("?tab=relationships"));
    expect(screen.getByTestId("relationships-tab")).toBeTruthy();
    cleanup();
    await mountPage(old, platform);
    await screen.findByTestId("related-panel");
    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("tab", { name: "Overview", hidden: true }));
    await waitFor(() => expect(window.location.search).toBe(""));
    expect(screen.getByTestId("tab-rail").querySelector("[aria-selected=true]")!.textContent).toBe("Overview");
  });

  it("in a blade, a row's side panel leaves the page's address alone", async () => {
    await mountBlade(undefined, platform);
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: /^Relationships/ }));
    fireEvent.click(await within(blade).findByTestId(`relationship-${uuidFor("cd-rel-room-1")}`));
    expect(await screen.findByTestId("related-panel")).toBeTruthy();
    expect(window.location.search).toBe("?tab=configure");
  });

  describe("the counts on the Overview", () => {
    const counts = async () => within(await screen.findByTestId("relationship-counts")).getAllByTestId(/^count-/).map((b) => b.getAttribute("aria-label"));

    // The tab's rows are only what the reader may read (#4100).
    it("give a reader of one location the names with no numbers", async () => {
      await mountPage(undefined, { ...platform, me: { ...me, fleet_permissions: [] } });
      const card = await screen.findByTestId("relationship-counts");
      await waitFor(() => expect(within(card).getAllByTestId(/^count-/).map((b) => b.getAttribute("aria-label"))).toEqual(["systems", "components", "pending", "unmatched"]));
      expect(card.textContent).not.toMatch(/\d/);
      // With no number to press, the name is drawn as a link, or it reads as a
      // label whose value is missing.
      const words = [...card.querySelectorAll<HTMLElement>("button > span")];
      expect(words.length).toBeGreaterThan(0);
      for (const w of words) {
        expect(w.classList.contains("group-hover:underline")).toBe(true);
        expect(w.classList.contains("text-sm")).toBe(true);
        const todo = /count-(pending|unmatched)/.test(w.parentElement!.dataset.testid!);
        expect(w.classList.contains(todo ? "text-warning" : "text-primary")).toBe(true);
      }
    });

    it("say how many it is linked to, and what is pending or unmatched", async () => {
      await mountPage(undefined, platform);
      expect(await counts()).toEqual(["1 system", "3 components", "1 pending", "1 unmatched"]);
      cleanup();
      // To a reader who may not update it: what they may see on the tab.
      await mountPage(undefined, { ...platform, actions: ["read"], me: { ...me, permissions: ["component:read", "system:read"] } });
      expect(await counts()).toEqual(["1 system", "3 components"]);
      cleanup();
      // To one who cannot see that a record is pending, it is an unmatched one.
      await mountPage(undefined, { ...platform, over: { ...platform.over, "/approvals": { approvals: [] } } });
      expect(await counts()).toEqual(["1 system", "3 components", "2 unmatched"]);
      cleanup();
      // One of something else's own does not report on others, and has none.
      const codec = await mountPage(undefined, { over: { "/components/{name}/relationships": { relationships: [link("room-1", "system")] } } });
      expect(screen.queryByTestId("relationship-counts")).toBeNull();
      expect(codec.server.callsTo("GET", `/components/${CID}/relationships`)).toHaveLength(0);
    });

    it("say the relationships could not be read, and read them again on Retry: a failed read is not none", async () => {
      let fail = true;
      await mountPage(undefined, { ...platform, over: { ...platform.over, "/components/{name}/relationships": () => (fail ? reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) : { relationships: [link("room-1", "system"), cord] }) } });
      const alert = within(await screen.findByTestId("relationship-counts")).getByRole("alert");
      expect(alert.textContent).toContain("Could not read its relationships");
      fail = false;
      fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
      await waitFor(async () => expect(await counts()).toEqual(["1 system", "1 component", "1 pending", "1 unmatched"]));
      expect(screen.queryByRole("alert")).toBeNull();
    });

    // Each number opens the tab on the rows it counts, and Back returns to the Overview.
    it.each([["1 system", 1, "linked"], ["3 components", 3, "linked"], ["1 pending", 1, "pending"], ["1 unmatched", 1, "unmatched"]])("%s opens the tab on those rows", async (name, n, state) => {
      await mountPage(undefined, platform);
      fireEvent.click(within(await screen.findByTestId("relationship-counts")).getByRole("button", { name }));
      await waitFor(() => expect(states()).toEqual(Array.from({ length: n }, () => state)));
      expect(new URLSearchParams(window.location.search).get("tab")).toBe("relationships");
      expect(JSON.parse(new URLSearchParams(window.location.search).get("chips")!)[0].key).toBe("status");
      // The chips are the tab's own: another tab forgets them.
      fireEvent.click(railTab("Overview"));
      await waitFor(() => expect(window.location.search).toBe(""));
    });
  });
});

describe("the rules on Configure (#4036)", () => {
  const rule = { rule: "display-powered-off", rule_namespace: "official", sample_key: "power-state", enabled: true, severity: "warning", fire_criteria: { expr: "value == \"off\"" }, fire_sustain: "0s", clear_sustain: "0s", bound_via: ["product"], fields: {} };
  const rules = (actions: string[]): Table => ({
    "/views/components/{name}/event-rules": { event_rules: [rule], actions },
    "/views/components/{name}/calc-rules": { calc_rules: [], actions },
  });

  it("lists them there and no longer on the Overview, which does not read them", async () => {
    const { server } = await mountPage(undefined, { over: rules(["bind"]) });
    expect(screen.queryByTestId("leaf-rules")).toBeNull();
    expect(server.calls.some((c) => /-rules$/.test(c.path))).toBe(false);
    fireEvent.click(screen.getByRole("tab", { name: "Configure" }));
    const box = await screen.findByTestId("leaf-rules");
    expect(await within(box).findByTestId("effective-rule-display-powered-off")).toBeTruthy();
    expect(within(box).getAllByRole("button", { name: /^Bind a rule/ }).length).toBe(2);
  });

  it("reads the same to someone the server lets bind nothing, under Details", async () => {
    await mountPage(`/web/components/${CID}?tab=configure`, { actions: ["read"], me: { ...me, permissions: ["component:read"] }, over: rules([]) });
    const box = await screen.findByTestId("leaf-rules");
    expect(await within(box).findByTestId("effective-rule-display-powered-off")).toBeTruthy();
    expect(within(box).queryByRole("button", { name: /^Bind a rule/ })).toBeNull();
    // A kind with no rule is not drawn to someone who can add none.
    expect(within(box).queryByTestId("effective-component-calc")).toBeNull();
  });
});

describe("a component with nothing to show (#4036)", () => {
  const nothing: World = { over: { "/components/{name}/alarms": { alarms: [] } } };

  it("says so in one line, with a way to add an endpoint for someone who may", async () => {
    await mountPage(undefined, nothing);
    const line = await screen.findByTestId("overview-bare");
    expect(line.textContent).toContain("Nothing is collected from this component.");
    expect(within(line).getByRole("button", { name: "Add endpoint" })).toBeTruthy();
    expect(screen.queryByTestId("leaf-collection")).toBeNull();
    cleanup();
    await mountPage(undefined, { ...nothing, me: { ...me, permissions: ["component:read"] } });
    expect(within(await screen.findByTestId("overview-bare")).queryByRole("button")).toBeNull();
  });

  it("waits for what it manages before it says so", async () => {
    const out = Promise.withResolvers<unknown>();
    const { server } = await mountPage(undefined, { component: { reports_on_others: true }, over: { ...nothing.over, "/components/{name}/relationships": () => out.promise } });
    expect(screen.queryByTestId("overview-bare")).toBeNull();
    out.resolve({ relationships: [] });
    await server.settle();
    expect(await screen.findByTestId("overview-bare")).toBeTruthy();
  });

  it("says nothing when there is anything else, and does not call a failed read empty", async () => {
    await mountPage();
    expect(screen.getByTestId("alarms-box")).toBeTruthy();
    expect(screen.queryByTestId("overview-bare")).toBeNull();
    cleanup();
    await mountPage(undefined, { over: { ...nothing.over, "/components/{name}/reachability": () => reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) } });
    expect(within(await screen.findByTestId("leaf-collection")).getByRole("alert").textContent).toContain("Could not read its endpoints");
    expect(screen.queryByTestId("overview-bare")).toBeNull();
  });
});

// The Ports card (#3808) follows the page's poll, as the page's other reads
// do: a port the switch reports down shows without a reload.
describe("the Ports card", () => {
  const ports = (state: string) => ({
    component: "x",
    ports: [{ name: "ge2", row: "port", type: "rj45", type_label: "RJ45", protocols: [{ name: "network", label: "Network", fact: "link" }], presence: "live", state_key: "link-state",
      values: [{ key: "link-state", lane: "property", value: state, ts: FROZEN_NOW }], rows: [], plugged_in: [] }],
  });

  it("re-reads its ports on the page's poll, so a port going down shows", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      const { server } = await mountPage();
      server.set("/components/{name}/ports", ports("up"));
      revalidate();
      await server.settle();
      await waitFor(() => expect(screen.getByTestId("port-ge2").textContent).toContain("up"));
      server.set("/components/{name}/ports", ports("down"));
      vi.advanceTimersByTime(5_000);
      await server.settle();
      await waitFor(() => expect(screen.getByTestId("port-ge2").textContent).toContain("down"));
    } finally {
      vi.useRealTimers();
    }
  });
});

// #4398: only the server's refusal hides a component's systems.
describe("a component whose systems could not be read", () => {
  const fail = (status: number) => () => reply({ status, title: "x", detail: "the database is down" }, status);

  it("does not call them hidden, says why, and Retry reads them", async () => {
    const { server } = await mountPage(undefined, { component: { system_count: 1 }, memberships: fail(500) });
    expect(document.body.textContent).not.toContain("Hidden from you");
    expect(document.body.textContent).toContain("Could not load its systems: the database is down");
    server.set("/components/{name}/memberships", world()["/components/{name}/memberships"]);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await server.settle();
    expect(screen.getAllByTestId("strip-system")).toHaveLength(1);
  });

  it("calls them hidden when the server refuses", async () => {
    await mountPage(undefined, { component: { system_count: 1 }, memberships: fail(403) });
    expect(screen.getByTestId("strip-none").textContent).toBe("Hidden from you");
  });

  // The strip above says the same sentence, so these look at the field's own.
  const field = () => screen.getByRole("dialog").textContent!.split("Memberships")[1] ?? "";
  const writable = [{ id: SID, name: "boardroom", actions: ["update"] }];

  it("does not offer to edit them, or say it is in none", async () => {
    const r = await mountBlade("/web/explore?tab=configure", { memberships: fail(500), systems: writable });
    const blade = within(screen.getByRole("dialog"));
    fireEvent.click(blade.getByRole("tab", { name: "Configure" }));
    fireEvent.click(await blade.findByRole("button", { name: "Edit" }));
    await r.server.settle();
    expect(field()).toContain("Could not load its systems");
    expect(field()).not.toContain("In no system");
  });

  it.each([403, 404])("calls them hidden in the field too on a %i, with no Retry", async (status) => {
    const r = await mountBlade("/web/explore?tab=configure", { component: { system_count: 1 }, memberships: fail(status), systems: writable });
    const blade = within(screen.getByRole("dialog"));
    fireEvent.click(blade.getByRole("tab", { name: "Configure" }));
    await waitFor(() => expect(field()).toMatch(/^Hidden from you/));
    fireEvent.click(await blade.findByRole("button", { name: "Edit" }));
    await r.server.settle();
    expect(field()).toMatch(/^Hidden from you/);
    expect(screen.getByRole("dialog").textContent).not.toContain("Could not load its systems");
  });

  it("does not show a bare dash for them while they are being read", async () => {
    await mountBlade("/web/explore?tab=configure", { memberships: () => new Promise<never>(() => {}) });
    const blade = within(screen.getByRole("dialog"));
    fireEvent.click(blade.getByRole("tab", { name: "Configure" }));
    await waitFor(() => expect(field()).toMatch(/^Loading…/));
  });

  it("does not say it has no location when that would come from a system", async () => {
    await mountPage(undefined, { component: { location_id: undefined, system_count: 1 }, memberships: fail(500) });
    expect(screen.queryByTestId("location-card")).toBeNull();
  });

});

// A read that failed is named, not drawn as nothing (#4484).
describe("ComponentDetail, when a smaller read could not load", () => {
  const down = () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502);
  for (const [path, what, over] of [
    ["/views/components/{name}/glance", "starred values", {}],
    ["/components/{name}/properties", "lifecycle dates", { "/components/{name}/metrics": { metrics: [] } }],
  ] as const) {
    it(`names the ${what} and offers Retry`, async () => {
      const { server } = await mountPage(undefined, { over: { ...over, [path]: down } });
      const message = () => screen.queryAllByRole("alert").find((a) => a.textContent?.startsWith(`Could not load ${what}`));
      expect(message()).toBeDefined();
      server.set(path, path.endsWith("glance") ? { ...noGlance } : { properties: [] });
      fireEvent.click(within(message()!).getByRole("button", { name: "Retry" }));
      await server.settle();
      expect(message()).toBeUndefined();
    });
  }
});

// One of the two lifecycle reads answering must not hide that the other did not.
describe("ComponentDetail, when only the dates of the lifecycle could not load", () => {
  it("names them beside the card that drew", async () => {
    await mountPage(undefined, { over: {
      "/components/{name}/properties": () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502),
      "/components/{name}/metrics": { metrics: [{ metric_type_name: "replacement-cost", label: "Replacement cost", data_type: "float", value: 900, is_sampled: false, from_contract: true, required: false }] },
    } });
    expect(screen.getByTestId("leaf-lifecycle").textContent).toContain("900");
    expect(screen.queryAllByRole("alert").some((a) => a.textContent?.startsWith("Could not load lifecycle dates"))).toBe(true);
  });
});

// #4490: single values that stayed blank when their read failed.
describe.each([
  [502, "Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
  [403, "You may not see", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
] as const)("a component page read that fails (%i)", (_status, start, lost) => {
  const said = (what: string) => screen.queryAllByRole("alert").some((a) => a.textContent?.startsWith(`${start} ${what}`));

  it("says the slot names did not load", async () => {
    await mountPage(undefined, { over: { "/systems/{name}/slots": lost } });
    await waitFor(() => expect(said("slot names")).toBe(true));
  });

  it("says the endpoint's outpost did not load", async () => {
    await mountPage(undefined, { me: { ...me, fleet_permissions: [">"] }, reach: collected, over: { "/outposts/{name}": lost } });
    await waitFor(() => expect(said("its outpost")).toBe(true));
  });
});

// #4490: the edit face's systems did not load: named, and nothing said of scope.
describe("Also serves when the systems fail", () => {
  it.each([
    ["Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
    ["You may not see", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
  ] as const)("%s", async (start, lost) => {
    const r = await mountBlade("/web/explore?tab=configure", { over: { "/systems": lost } });
    const blade = within(screen.getByRole("dialog"));
    fireEvent.click(blade.getByRole("tab", { name: "Configure" }));
    fireEvent.click(await blade.findByRole("button", { name: "Edit" }));
    await r.server.settle();
    await waitFor(() => expect(screen.queryAllByRole("alert", { hidden: true }).some((a) => a.textContent?.startsWith(`${start} systems`))).toBe(true));
    expect(document.body.textContent).not.toContain("is inside your system:update scope");
  });
});

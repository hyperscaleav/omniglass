import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within, renderRoutes } from "../testing/render";
import Components from "./Components";
import { withTopBar } from "../lib/testheader";
import { type FleetView } from "../lib/fleet";
import { type Component } from "../lib/components";
import { type Reachability } from "../lib/reachability";
import { type Outpost } from "../lib/outposts";
import { type Me } from "../lib/auth";
import { type Command } from "../lib/commands";
import { uuidFor } from "../lib/testids";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { componentsQuery } from "../lib/components";
import { serve, reply, type Table, type Req } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { idleWatch } from "../testing/idle_watch";
import { tipOf } from "../test-tip";
import { pageHeader } from "../lib/handover";
import { revalidated } from "../lib/read";
import { ago as agoMs, freezeClock, FROZEN_NOW } from "../testing/clock";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

const acked: string[] = [];
vi.mock("../lib/alarms", async (orig) => {
  const real = await orig<typeof import("../lib/alarms")>();
  return { ...real, acknowledgeAlarm: vi.fn(async (name: string, id: string) => { acked.push(`${name}:${id}`); return {}; }) };
});

// The component leaf (#637): direct arrival renders the breadcrumb from the
// ancestor chain, memberships list with the primary marked, and the
// collection card states the distinction plainly: a stale sample under a
// healthy outpost blames the component or the path, never collection.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

const view: FleetView = {
  locations: [
    { id: uuidFor("cf-hq"), name: "hq", label: "Headquarters", location_type: "campus", location_type_id: uuidFor("cft-campus"), parent: "", health: "healthy" },
    { id: uuidFor("cf-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", location_type_id: uuidFor("cft-room"), parent: uuidFor("cf-hq"), health: "healthy" },
  ],
  systems: [
    { id: uuidFor("cf-s-a"), name: "boardroom", label: "Boardroom System", location: uuidFor("cf-room"), health: "degraded", dots: [{ component: uuidFor("cf-c-bar"), name: "videobar-1", health: "outage", primary: true, shared: false }] },
    { id: uuidFor("cf-s-b"), name: "overflow", label: "Overflow", location: null, health: "healthy", dots: [] },
  ],
} as unknown as FleetView;

const bar: Component = {
  id: uuidFor("cf-c-bar"),
  name: "videobar-1",
  label: "Video Bar 1",
  location: "boardroom-a",
  location_id: uuidFor("cf-room"),
  product: "kestrel-vroom",
} as unknown as Component;

// The clock stands still (#3499), so every age below is exact.
freezeClock();
const iso = (secondsAgo: number) => agoMs(secondsAgo * 1000);

const reach: Reachability = {
  component: "videobar-1",
  endpoints: [
    // A stale sample: last health long ago, but the outpost below is alive.
    { endpoint: "ssh", transport: "ssh", outpost: "edge-1", reachability: { value: "up", ts: iso(600) }, layers: [
      { layer: "ping", check: "icmp-reachable", value: "up", ts: iso(600) },
      { layer: "port", check: "tcp-open", value: "open", ts: iso(600) },
    ], history: [] },
  ],
} as unknown as Reachability;

const outposts: Outpost[] = [{ name: "edge-1", enrolled: true, last_heartbeat_at: iso(5), tags: {} } as Outpost];

// The fake server the last mount rendered from, so a test can land a poll.
let leafServer: ReturnType<typeof serve> | undefined;

type Seed = { reach?: Reachability; outposts?: Outpost[]; commands?: Command[]; metrics?: unknown[]; view?: FleetView; alarmsHealth?: string; routes?: Table };

const Page = withTopBar(Components);

async function mount(path = `/web/components/${uuidFor("cf-c-bar")}`, memberships?: unknown[], component: Component = bar, meOverride: Me = me, alarms?: unknown[], seed?: Seed, components?: Component[]) {
  const id = uuidFor("cf-c-bar");
  const server = serve({
    "/auth/me": meOverride,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/views/fleet": seed?.view ?? view,
    "/components": { components: components ?? [component] },
    "/products": { products: [{ id: uuidFor("cf-p"), name: "kestrel-vroom", label: "Kestrel VRoom", vendor: "kestrel", driver: "kestrel-http" }] },
    "/outposts/{name}": (r: Req) => (seed?.outposts ?? outposts).find((n) => n.name === r.params.name) ?? {},
    "/locations": { locations: [] },
    "/location-types": { location_types: [{ id: uuidFor("cft-room"), name: "room", label: "Room", allowed_parent_types: [] }] },
    "/systems/{name}/slots": (r: Req) => ({ slots: r.params.name === uuidFor("cf-s-a") ? [{ name: "conf-bar", label: "Conferencing Bar", assigned_to: ["videobar-1"] }] : [] }),
    "/tags": { tags: [] },
    "/components/{name}/memberships": {
      memberships: memberships ?? [
        { component: "videobar-1", system: "boardroom", system_id: uuidFor("cf-s-a"), primary: true, system_count: 2 },
        { component: "videobar-1", system: "overflow", system_id: uuidFor("cf-s-b"), primary: false, system_count: 2 },
      ],
    },
    "/components/{name}/reachability": seed?.reach ?? reach,
    "/components/{name}/alarms/{id}:timeline": { entries: [] },
    "/components/{name}/alarms": {
      ...(seed?.alarmsHealth ? { health: seed.alarmsHealth } : {}),
      alarms: alarms ?? [
        { id: "al-1", component: "videobar-1", component_id: id, severity: "high", message: "No route to host", raised_at: iso(9600), active: true, acknowledged: false },
        { id: "al-0", component: "videobar-1", component_id: id, severity: "warning", message: "Cleared last week", raised_at: iso(600000), active: false, acknowledged: true },
      ],
    },
    "/components/{name}/properties": {
      properties: [
        { property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true },
        { property_type_name: "firmware-version", value: "2.1.4", is_set: false, from_contract: true },
        { property_type_name: "mac-address", value: null, is_set: false, from_contract: true },
      ],
    },
    "/components/{name}/metrics": {
      metrics: seed?.metrics ?? [
        { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false },
      ],
    },
    "/components/{name}/commands": { commands: seed?.commands ?? [] },
    "/components/{name}/events": { component: "videobar-1", events: [] },
    "/components/{name}/health": { health: "healthy", transitions: [] },
    "/components/{name}/simulation": { component: "videobar-1", surfaces: [] },
    "/endpoints": { endpoints: [] },
    "/drivers": { drivers: [] },
    "/outposts": { outposts: (seed?.outposts ?? outposts).map((n) => ({ ...n, effective_tags: {} })) },
    "/transports": { transports: [] },
    "/systems": { systems: [] },
    "/auth/status": { setup_complete: true },
    "/auth/me/notifications": { notifications: [], unread: 0 },
    "/views:watch": idleWatch,
    "POST /views:run": { results: [], cursor: "" },
    "/property-types": { properties: [] },
    "/metric-types": { metric_types: [] },
    "/command-types": { command_types: [] },
    "/event-rules": { event_rules: [] },
    "/calc-rules": { calc_rules: [] },
    "/components/{name}:listTags": { tags: [] },
    "/components/{name}/effective-tags": { tags: [] },
    "/components/{name}/effective-variables": { variables: [] },
    "/components/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/components/{name}/effective-secrets": { secrets: [] },
    "/components/{name}/dependencies": { upstream: [], downstream: [] },
    "/components/{name}/ports": { component: "x", ports: [] },
    "/components/{name}/power": { component: "x", supplies: [] },
    "/components/{name}/relationships": { relationships: [], hidden_upstreams: 0, hidden_downstreams: 0 },
    "/components/{name}/unmatched": { records: [] },
    "/approvals": { approvals: [] },
    "/components/{name}/instances": { keys: [] },
    "/components/{name}/reported/values": { component: "x", values: null, total: 0, hidden: 0 },
    "/components/{name}/reported/events": { component: "x", events: null, hidden: 0 },
    "/components/{name}/reported/logs": { component: "x", logs: null, hidden: 0 },
    "/views/components/{name}/glance": { keys: [], properties: [], metrics: [], instances: [], identity: [] },
    "/views/components/{name}/event-rules": { event_rules: [], actions: [] },
    "/views/components/{name}/calc-rules": { calc_rules: [], actions: [] },
    ...seed?.routes,
  });
  leafServer = server;
  window.history.pushState({}, "", path);
  const r = renderRoutes([
    { path: "/components/:id", component: () => <SignedIn><Page /></SignedIn> },
    { path: "/explore", component: () => <div data-testid="fleet-page" /> },
  ], { base: "/web" });
  await server.settle();
  return Object.assign(r, { server });
}

afterEach(cleanup);

describe("the component leaf", () => {
  // The Timeline view (#2425, #3096): the overlay alone, under the page's one
  // time range.
  it("says once that the components could not load again, and keeps the page (#4398)", async () => {
    const { server } = await mount();
    server.set("/components", () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500));
    await revalidated(componentsQuery.key);
    await server.settle();
    expect(screen.getAllByText(/the database is down/)).toHaveLength(1);
    expect(screen.getByTestId("component-detail")).toBeTruthy();
  });

  it("says once that the server is down (#4398)", async () => {
    const { server } = await mount();
    const down = () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500);
    server.set("/components", down);
    server.set("/views/fleet", down);
    await revalidated();
    await server.settle();
    expect(screen.getAllByText(/the database is down/)).toHaveLength(1);
    expect(screen.getByTestId("component-detail")).toBeTruthy();
  });

  it("offers a Timeline view with the time range and the overlay", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=timeline`);
    expect(screen.getByRole("tab", { name: "Timeline" })).toBeTruthy();
    expect(screen.getByTestId("timeline-overlay")).toBeTruthy();
    expect(screen.getByTestId("time-range-trigger")).toBeTruthy();
  });

  it("links Explore back to this component's row in the outline, first crumb of line 2", async () => {
    await mount();
    const trail = screen.getByTestId("breadcrumb");
    expect(within(trail).getByRole("link", { name: "Explore" })).toBeTruthy();
    expect(within(trail).getAllByRole("link")[0].textContent).toBe("Explore");
    fireEvent.click(within(trail).getByRole("link", { name: "Explore" }));
    expect(await screen.findByTestId("fleet-page")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`/web/explore?node=${uuidFor("cf-c-bar")}`);
  });

  // The two-line header (#2575): line 1 is the kind's list, the label as the one
  // h1; line 2 is the location path, as links. The systems ride the strip
  // under the header (#3803), not the title.
  it("line 1 reads Components / label, line 2 the location path, one h1, no body breadcrumb", async () => {
    await mount();
    const bar = document.querySelector("header")!;
    const line1 = within(bar).getByTestId("header-line-1");
    expect(within(line1).getByRole("link", { name: "Components" })).toBeTruthy();
    expect(within(line1).queryByRole("link", { name: "Boardroom System" })).toBeNull();
    expect(line1.textContent).toBe("Components/Video Bar 1");
    const trail = within(bar).getByTestId("breadcrumb");
    expect(line1.contains(trail)).toBe(false);
    expect(within(trail).getByRole("link", { name: "Headquarters" })).toBeTruthy();
    expect(within(trail).queryByText("Video Bar 1")).toBeNull();
    const h1s = screen.getAllByRole("heading", { level: 1 });
    expect(h1s).toHaveLength(1);
    expect(h1s[0].textContent).toBe("Video Bar 1");
    expect(pageHeader()?.title).toBe("Video Bar 1");
    expect(screen.getAllByTestId("breadcrumb")).toHaveLength(1);
    expect(document.querySelector("section")!.querySelector('[data-testid="breadcrumb"]')).toBeNull();
  });

  // The page has the same shape every time (#3803): the SYSTEM card, then the
  // LOCATION card, even where the location is the room of its one system.
  it("shows both the system and the location card where its location is the room of its system", async () => {
    await mount();
    expect(within(screen.getByTestId("strip-systems")).getByText("Boardroom System")).toBeTruthy();
    const card = screen.getByTestId("location-card");
    expect(within(card).getByText("Boardroom A")).toBeTruthy();
    const strip = screen.getByTestId("strip-systems");
    expect(strip.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // A system is its name and its address (#2757): "Boardroom System" at the
  // room "Boardroom A" reads as the two, the address beside the name.
  it("names each system with its address beside it", async () => {
    await mount();
    const row = within(screen.getByTestId("strip-systems")).getByText("Boardroom System", { selector: "[data-system-label]" }).closest("[data-testid=system-name]") as HTMLElement;
    expect(within(row).getByText("Boardroom A", { selector: "[data-system-address]" })).toBeTruthy();
    // An unplaced system has no address to add.
    const overflow = within(screen.getByTestId("strip-systems")).getByText("Overflow", { selector: "[data-system-label]" }).closest("[data-testid=system-name]") as HTMLElement;
    expect(overflow.querySelector("[data-system-address]")).toBeNull();
  });

  it("shows a location card, marked as its own, where it sits apart from the systems it serves", async () => {
    await mount(undefined, undefined, { ...bar, location: "hq", location_id: uuidFor("cf-hq") } as unknown as Component);
    const card = screen.getByTestId("location-card");
    expect(within(card).getByText("Headquarters")).toBeTruthy();
    expect(within(card).getByTestId("location-provenance").textContent).toBe("set here");
  });

  // The systems strip (#3803): the plain noun, a row for each system, its health,
  // the slot this component fills, and PRIMARY where there are several.
  describe("the systems strip (#3803)", () => {
    const sid = (n: string) => uuidFor(n);
    const one = [{ component: "videobar-1", system: "boardroom", system_id: sid("cf-s-a"), primary: true, system_count: 1 }];
    const two = [
      { component: "videobar-1", system: "boardroom", system_id: sid("cf-s-a"), primary: true, system_count: 2 },
      { component: "videobar-1", system: "overflow", system_id: sid("cf-s-b"), primary: false, system_count: 2 },
    ];

    it("labels one system System, with its icon, name as a link, health and slot", async () => {
      await mount(undefined, one);
      const strip = screen.getByTestId("strip-systems");
      expect(within(strip).getByText("System")).toBeTruthy();
      expect(within(strip).queryByText("Systems")).toBeNull();
      expect(within(strip).getAllByTestId("strip-system")).toHaveLength(1);
      expect(within(strip).getByRole("img", { name: "System" })).toBeTruthy();
      const a = within(strip).getByRole("link", { name: /Boardroom System/ });
      expect(a.getAttribute("href")).toBe(`/web/systems/${sid("cf-s-a")}`);
      expect(within(strip).getByText("degraded")).toBeTruthy();
      expect(await within(strip).findByText("Conferencing Bar slot")).toBeTruthy();
      expect(within(strip).queryByText("primary")).toBeNull();
    });

    it("says Systems once for several, a row each, the primary marked, each with its own health", async () => {
      await mount(undefined, two);
      const strip = screen.getByTestId("strip-systems");
      expect(within(strip).getAllByText("Systems")).toHaveLength(1);
      const rows = within(strip).getAllByTestId("strip-system");
      expect(rows).toHaveLength(2);
      expect(within(rows[0]).getByRole("link", { name: /Boardroom System/ })).toBeTruthy();
      expect(within(rows[0]).getByText("degraded")).toBeTruthy();
      expect(within(rows[0]).getByText("primary")).toBeTruthy();
      expect(within(rows[1]).getByRole("link", { name: /Overflow/ })).toBeTruthy();
      expect(within(rows[1]).getByText("healthy")).toBeTruthy();
      expect(within(rows[1]).queryByText("primary")).toBeNull();
    });

    // A read that fails is not a read still loading: the card falls through to
    // what it can say from the component's own count, never a blank forever.
    // A refused fleet read stops the whole page at its error, so the System
    // card never gets to say None about a component that is in systems.
    it("never shows the System card when the fleet view read is refused", async () => {
      const inTwo = { ...bar, system_count: 2 } as Component;
      await mount(undefined, undefined, inTwo, me, undefined, { routes: { "/views/fleet": () => reply({ title: "Forbidden", status: 403 }, 403) } });
      await waitFor(() => expect(screen.getByRole("alert")).toBeTruthy());
      expect(screen.queryByTestId("strip-systems")).toBeNull();
      expect(screen.queryByText("None")).toBeNull();
    });

    it("says Hidden from you, not a blank, when the memberships read is refused", async () => {
      const denied = { ...bar, system_count: 1 } as Component;
      await mount(undefined, [], denied, me, undefined, { routes: { "/components/{name}/memberships": () => reply({ title: "Forbidden", status: 403 }, 403) } });
      const strip = screen.getByTestId("strip-systems");
      await waitFor(() => expect(within(strip).getByText("Hidden from you")).toBeTruthy());
      expect(within(strip).queryByTestId("strip-loading")).toBeNull();
    });

    it("never says Part of, and the Systems it serves card is gone", async () => {
      await mount(undefined, two);
      expect(screen.queryByText(/part of/i)).toBeNull();
      expect(screen.queryByTestId("leaf-memberships")).toBeNull();
      expect(screen.queryByText("Systems it serves")).toBeNull();
    });

    // A plain click opens the system over the view (covered on the blade in ComponentDetail.test);
    // a modified click leaves the link alone, so the browser opens it in a new tab.
    it("leaves a modified click on a system to the browser", async () => {
      await mount(undefined, one);
      const a = within(screen.getByTestId("strip-systems")).getByRole("link", { name: /Boardroom System/ });
      expect(fireEvent.click(a, { ctrlKey: true })).toBe(true);
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("is its own strip above the location strip, which then names only the location", async () => {
      await mount(undefined, two, { ...bar, location: "hq", location_id: uuidFor("cf-hq") } as unknown as Component);
      const card = screen.getByTestId("location-card");
      expect(within(card).getByText("Headquarters")).toBeTruthy();
      expect(within(card).queryByTestId("strip-systems")).toBeNull();
      const strip = screen.getByTestId("strip-systems");
      expect(strip.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      expect(screen.getAllByTestId("strip-systems")).toHaveLength(1);
    });

    it("keeps the system card, reading None, when it is in no system", async () => {
      await mount(undefined, []);
      const strip = screen.getByTestId("strip-systems");
      expect(within(strip).getByText("System")).toBeTruthy();
      expect(within(strip).getByText("None")).toBeTruthy();
      expect(within(strip).queryAllByTestId("strip-system")).toHaveLength(0);
    });

    it("keeps the location card beside a None system card when it is in no system", async () => {
      await mount(undefined, [], { ...bar, location: "hq", location_id: uuidFor("cf-hq") } as unknown as Component);
      expect(screen.getByTestId("location-card")).toBeTruthy();
      expect(within(screen.getByTestId("strip-systems")).getByText("None")).toBeTruthy();
    });

    it("keeps the location card, reading None, when it has no location and no system", async () => {
      await mount(undefined, [], { ...bar, location: undefined, location_id: undefined } as unknown as Component);
      const card = screen.getByTestId("location-card");
      expect(within(card).getByText("Location")).toBeTruthy();
      expect(within(card).getByText("None")).toBeTruthy();
      expect(within(card).queryByRole("link")).toBeNull();
    });

    // Whoever reads a component sees the name of its location and of each system it is in
    // (#3869). One they cannot open has no id on the wire, so its name is plain text.
    it("names a location the reader cannot open as plain text, with no link and no button", async () => {
      await mount(undefined, one, { ...bar, location: "vault", location_label: "Records Vault", location_id: undefined, location_withheld: true } as unknown as Component);
      const card = screen.getByTestId("location-card");
      expect(within(card).getByText("Records Vault")).toBeTruthy();
      expect(within(card).queryByRole("link")).toBeNull();
      expect(within(card).queryByRole("button", { name: /Location details/ })).toBeNull();
      expect(within(card).queryByText(/Configure location/)).toBeNull();
      expect(card.textContent).not.toMatch(/hidden from you|None/i);
    });

    // Every location above it is named too, in the path and on the card (#4029).
    it("names every location above it, in order, as plain text", async () => {
      const above = [{ name: "hq", label: "Headquarters" }, { name: "hq-tower", label: "Tower" }, { name: "vault", label: "Records Vault" }];
      await mount(undefined, one, { ...bar, location: "vault", location_label: "Records Vault", location_id: undefined, location_withheld: true, above } as unknown as Component);
      const trail = await screen.findByTestId("breadcrumb");
      expect(trail.textContent).toBe("Explore/Headquarters/Tower/Records Vault");
      expect(within(trail).getAllByRole("link").map((a) => a.textContent)).toEqual(["Explore"]);
      const card = screen.getByTestId("location-card");
      expect(within(card).getByTestId("location-path").textContent).toBe("Headquarters / Tower / Records Vault");
      expect(within(card).queryByRole("link")).toBeNull();
    });

    it("names its only system as plain text when the reader cannot open it", async () => {
      await mount(undefined, [{ component: "videobar-1", system: "vault-av", system_label: "Vault AV", primary: true, system_count: 1 }], { ...bar, system_count: 1 } as unknown as Component);
      const strip = screen.getByTestId("strip-systems");
      expect(within(strip).getByText("System")).toBeTruthy();
      expect(within(strip).getByText("Vault AV", { selector: "[data-system-label]" })).toBeTruthy();
      expect(within(strip).queryByRole("link")).toBeNull();
      expect(within(strip).queryByText(/healthy|degraded|outage/)).toBeNull();
      expect(strip.textContent).not.toMatch(/hidden from you|None/i);
    });

    it("names every system it is in, a link only on the ones the reader can open", async () => {
      await mount(undefined, [
        { ...one[0], system_count: 3 },
        { component: "videobar-1", system: "vault-av", system_label: "Vault AV", primary: false, system_count: 3 },
        { component: "videobar-1", system: "annex", primary: false, system_count: 3 },
      ], { ...bar, system_count: 3 } as unknown as Component);
      const strip = screen.getByTestId("strip-systems");
      expect(within(strip).getByText("Systems")).toBeTruthy();
      expect(within(strip).getAllByTestId("strip-system")).toHaveLength(3);
      expect(within(strip).getAllByRole("link")).toHaveLength(1);
      expect(within(strip).getByText("Vault AV", { selector: "[data-system-label]" })).toBeTruthy();
      // A system with no label reads by its name.
      expect(within(strip).getByText("annex", { selector: "[data-system-label]" })).toBeTruthy();
      expect(strip.textContent).not.toMatch(/hidden from you/i);
    });

    // A system the reader cannot open may share its name with one they can: the
    // name alone never links to the other.
    it("does not link a system it cannot open to one of the same name it can", async () => {
      await mount(undefined, [{ component: "videobar-1", system: "boardroom", system_label: "Annex Boardroom", primary: true, system_count: 1 }]);
      const strip = screen.getByTestId("strip-systems");
      expect(within(strip).getByText("Annex Boardroom", { selector: "[data-system-label]" })).toBeTruthy();
      expect(within(strip).queryByRole("link")).toBeNull();
    });

    it("says nothing hidden when it can read every system", async () => {
      await mount(undefined, one, { ...bar, system_count: 1 } as unknown as Component);
      expect(within(screen.getByTestId("strip-systems")).queryByText(/hidden from you/)).toBeNull();
    });

    it("reads None only when system_count is 0", async () => {
      await mount(undefined, [], { ...bar, system_count: 0 } as unknown as Component);
      expect(within(screen.getByTestId("strip-systems")).getByText("None")).toBeTruthy();
    });

    it("lets a long system name truncate inside its strip, the full name on hover", async () => {
      const long = "A very long system name that would otherwise push the strip past its card ".repeat(2).trim();
      const longView = { ...view, systems: [{ ...view.systems![0], label: long }, view.systems![1]] } as unknown as FleetView;
      await mount(undefined, one, bar, me, undefined, { view: longView });
      const strip = screen.getByTestId("strip-systems");
      const label = within(strip).getByText(long, { selector: "[data-system-label]" });
      expect(label.className).toMatch(/truncate/);
      // Every box between the label and the strip may shrink, or the name pushes past the card.
      const link = within(strip).getByRole("link");
      expect(link.className).toMatch(/\bmin-w-0\b/);
      expect(link.className).toMatch(/\bmax-w-full\b/);
      expect(label.closest("[data-testid=system-name]")!.className).toMatch(/\bmax-w-full\b/);
      expect(strip.className).not.toMatch(/overflow-visible/);
    });
  });

  it("names its product once, in the card's first lines", async () => {
    await mount();
    expect(screen.getAllByText("Kestrel VRoom")).toHaveLength(1);
    expect(within(screen.getByTestId("component-identity")).getByText("Kestrel VRoom")).toBeTruthy();
  });

  it("carries no counts line counting itself (#872)", async () => {
    await mount();
    expect(screen.queryByTestId("counts-line")).toBeNull();
    expect(screen.queryByTestId("fleet-summary")).toBeNull();
  });

  it("names the slot it fills in each system, the primary marked, in no inline prose", async () => {
    await mount();
    const strip = screen.getByTestId("strip-systems");
    expect(within(strip).getByText("Boardroom System")).toBeTruthy();
    expect(within(strip).getByText("Overflow")).toBeTruthy();
    expect(await within(strip).findByText("Conferencing Bar slot")).toBeTruthy();
    expect(within(strip).getByText("primary")).toBeTruthy();
    expect(within(strip).queryByText(/Location follows/)).toBeNull();
  });

  it("distinguishes a stale sample under a healthy outpost from an offline outpost", async () => {
    await mount();
    const chip = screen.getByTestId("collection-ssh");
    expect(chip.textContent).toContain("check the component or the path");
    // A component that answers badly is a component fact, in the product's
    // own word for it.
    expect(screen.getByTestId("leaf-collection").textContent).not.toMatch(/device/);
  });

  it("a component filling no slot renders without error", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}`, []);
    // The system card still shows, reading None (#3803).
    expect(within(screen.getByTestId("strip-systems")).getByText("None")).toBeTruthy();
    expect(screen.queryByText(/Not in any system yet/)).toBeNull();
    expect(screen.getByTestId("leaf-collection")).toBeTruthy();
  });

  it("a name-shaped address with two components named mic-1 shows ambiguous message instead of redirecting", async () => {
    const mic1_a: Component = {
      id: uuidFor("cf-c-mic1-a"),
      name: "mic-1",
      label: "Mic 1 A",
      location: "boardroom-a",
      location_id: uuidFor("cf-room"),
      product: "kestrel-vroom",
    } as unknown as Component;
    const mic1_b: Component = {
      id: uuidFor("cf-c-mic1-b"),
      name: "mic-1",
      label: "Mic 1 B",
      location: "boardroom-a",
      location_id: uuidFor("cf-room"),
      product: "kestrel-vroom",
    } as unknown as Component;
    await mount(`/web/components/mic-1`, undefined, mic1_a, me, undefined, undefined, [mic1_a, mic1_b]);
    expect(screen.getByText(/More than one component/i)).toBeTruthy();
  });

  // The ambiguous face lists the candidates (#2858): each by label, with the
  // location it sits at in that location's label, linking to its own id.
  it("lists each candidate of an ambiguous name, linked to its own page, with its location", async () => {
    const mic = (key: string, label: string): Component =>
      ({ id: uuidFor(key), name: "mic-1", label, location: "boardroom-a", location_id: uuidFor("cf-room"), product: "kestrel-vroom" }) as unknown as Component;
    const a = mic("cf-c-mic1-a", "Mic 1 A");
    const b = mic("cf-c-mic1-b", "Mic 1 B");
    await mount(`/web/components/mic-1`, undefined, a, me, undefined, undefined, [a, b]);
    const list = screen.getByTestId("ambiguous-candidates");
    const links = within(list).getAllByRole("link");
    expect(links.map((l) => l.textContent)).toEqual(["Mic 1 A", "Mic 1 B"]);
    expect(links.map((l) => l.getAttribute("href"))).toEqual([`/web/components/${uuidFor("cf-c-mic1-a")}`, `/web/components/${uuidFor("cf-c-mic1-b")}`]);
    expect(list.textContent).toContain("Headquarters / Boardroom A");
    expect(list.textContent).not.toContain("boardroom-a");
  });

  it("a name-shaped address with one component named mic-1 redirects to its id", async () => {
    const mic1: Component = {
      id: uuidFor("cf-c-mic1"),
      name: "mic-1",
      label: "Mic 1",
      location: "boardroom-a",
      location_id: uuidFor("cf-room"),
      product: "kestrel-vroom",
    } as unknown as Component;
    await mount(`/web/components/mic-1`, undefined, mic1, me, undefined, undefined, [mic1]);
    await waitFor(() => {
      expect(window.location.pathname).toBe(`/web/components/${uuidFor("cf-c-mic1")}`);
    });
  });
});

// A device nothing has ever collected from reads the same on every surface
// (#1454): an unknown health, no outpost offline when no outpost exists, and no
// ladder chip standing in for a probe that never ran. The outline reads the
// same device as a health-less row, which the badge words as unknown.
describe("a device nothing has collected from (#1454)", () => {
  const looseView = { ...view, systems: [] } as unknown as FleetView;
  const neverProbed = {
    component: "videobar-1",
    endpoints: [{ endpoint: "icmp", transport: "icmp", reachability: null, layers: [], history: [] }],
  } as unknown as Reachability;
  const mountNever = () => mount(undefined, [], bar, me, [], { reach: neverProbed, outposts: [], view: looseView, alarmsHealth: "unknown" });

  it("wears an unknown badge, not healthy, as the outline does", async () => {
    await mountNever();
    const header = screen.getByTestId("leaf-header");
    expect(within(header).getByText("unknown")).toBeTruthy();
    expect(within(header).queryByText("healthy")).toBeNull();
  });

  it("says no outpost collects it, never that an outpost is offline", async () => {
    await mountNever();
    const chip = screen.getByTestId("collection-icmp");
    expect(chip.textContent).toBe("no outpost collecting it");
    expect(screen.queryByText("outpost offline")).toBeNull();
  });

  it("shows no reachability rung without a stored health", async () => {
    await mountNever();
    const card = screen.getByTestId("leaf-collection");
    expect(within(card).queryByText("reachable")).toBeNull();
    expect(within(card).queryAllByTestId("ladder-rung")).toHaveLength(0);
  });

  it("shows the rung once a probe has answered", async () => {
    await mount(undefined, [], bar, me, [], {
      reach: { ...neverProbed, endpoints: [{ endpoint: "icmp", transport: "icmp", reachability: { value: "up", ts: iso(5) }, last_seen: iso(5), layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: iso(5) }], history: [] }] } as unknown as Reachability,
      outposts: [], view: looseView, alarmsHealth: "healthy",
    });
    expect(within(screen.getByTestId("leaf-collection")).getByText("reachable")).toBeTruthy();
  });
});

describe("the leaf's dispatch facts (#786)", () => {
  it("the header wears the component's health and no since-when: the alarm's age is its row's", async () => {
    await mount();
    const header = screen.getByTestId("leaf-header");
    expect(within(header).getByText("outage")).toBeTruthy();
    expect(within(header).queryByTestId("since-line")).toBeNull();
    expect(within(header).queryByTestId("impacted-by")).toBeNull();
    expect(within(header).queryByText(/since/)).toBeNull();
  });

  it("renders the active alarms with severity, message and ack state, and never the cleared history", async () => {
    await mount();
    const card = screen.getByTestId("alarms-box");
    expect(within(card).getByText("No route to host")).toBeTruthy();
    expect(within(card).getByText("High")).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Acknowledge No route to host" })).toBeTruthy();
    expect(within(card).queryByRole("img", { name: /^Acknowledged/ })).toBeNull();
    expect(within(card).queryByText("Cleared last week")).toBeNull();
  });

  // The strip's tone follows the catalog's outage flag (#917), not a level name:
  // high and disaster take the component out and read red, average only degrades.
  it.each([
    ["high", "High", true],
    ["disaster", "Disaster", true],
    ["average", "Average", false],
  ])("tones the Alarms box by the outage flag of %s", async (severity, label, outage) => {
    await mount(undefined, undefined, undefined, undefined, [
      { id: "al-x", component: "videobar-1", component_id: uuidFor("cf-c-bar"), severity, message: "Something", raised_at: iso(60), active: true, acknowledged: false },
    ]);
    const card = screen.getByTestId("alarms-box");
    expect(card.classList.contains("border-error/40")).toBe(outage);
    expect(card.classList.contains("border-warning/40")).toBe(!outage);
    expect(within(card).getByText(label)).toBeTruthy();
  });

  // #3093: the values Vitals listed are on the Telemetry tab, one row each.
  it("lists the effective metrics that carry a value on Telemetry", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`);
    const row = await screen.findByTestId("key-row-icmp-rtt-avg");
    expect(within(row).getByText("RTT avg")).toBeTruthy();
    expect(within(row).getByTestId("value").textContent).toBe("6.1");
    expect(screen.queryByTestId("leaf-vitals")).toBeNull();
  });

  // #2424, moved by #3093, folded into the overlay by #3096: the Timeline lays
  // the metrics on its own axis over the page's range (the address's ?range),
  // with no grid of cards below it; Overview charts nothing.
  it("draws no metrics grid under the Timeline overlay, and the picker moves the page's range", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=timeline&range=1h`);
    expect(await screen.findByTestId("timeline-overlay")).toBeTruthy();
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
    fireEvent.click(screen.getByTestId("time-range-trigger"));
    fireEvent.click(await screen.findByTestId("time-range-preset-7d"));
    await waitFor(() => expect(window.location.search).toContain("range=7d"));
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
  });

  it("charts nothing on Overview", async () => {
    await mount();
    await screen.findByTestId("leaf-collection");
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
  });

  // #2432: a value's ⋯ menu offers "Alarm on this", which opens the new-rule
  // form reading that metric on this component.
  it("a Telemetry row's Alarm on this opens a new rule reading that metric on this component", async () => {
    const admin: Me = { ...me, fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`, undefined, undefined, admin, undefined, {
      metrics: [{ metric_type_name: "uptime", label: "Uptime", data_type: "float", unit: "s", value: 306, is_sampled: true, from_contract: false, required: false }],
    });
    fireEvent.keyDown(within(await screen.findByTestId("key-row-uptime")).getByTestId("row-menu"), { key: "Enter" });
    const item = await screen.findByRole("menuitem", { name: "Alarm on this" });
    item.focus();
    fireEvent.keyDown(item, { key: "Enter" });
    await waitFor(() => expect(`${window.location.pathname}${window.location.search}`).toBe(`/web/event-rules?new=1&reads=uptime&component=${uuidFor("cf-c-bar")}`));
  });

  // #1550: a metric's unit rides after its name and its value in the muted
  // style, and a float is rounded to a sane precision with the raw value one
  // hover or focus away.
  it("a Telemetry value carries its unit, rounded, with the raw value in its tooltip", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`, undefined, undefined, undefined, undefined, {
      metrics: [
        { metric_type_name: "uptime", label: "Uptime", data_type: "float", unit: "s", value: 306, is_sampled: true, from_contract: false, required: false },
        { metric_type_name: "poll-duration", label: "Poll Duration", data_type: "float", unit: "ms", value: 0.1527895, is_sampled: true, from_contract: false, required: false },
        { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false },
      ],
    });
    expect(within(await screen.findByTestId("key-row-uptime")).getByTestId("value").textContent).toBe("306s");
    const poll = within(screen.getByTestId("key-row-poll-duration")).getByTestId("value");
    expect(poll.textContent).toBe("0.15ms");
    expect(await tipOf(within(poll).getByTestId("value-raw"))).toBe("0.1527895");
    // A type with no unit reads as a bare number, with no raw value to show.
    const rtt = screen.getByTestId("key-row-icmp-rtt-avg");
    expect(within(rtt).getByTestId("value").textContent).toBe("6.1");
    expect(within(rtt).queryByTestId("name-unit")).toBeNull();
    expect(within(rtt).queryByTestId("value-raw")).toBeNull();
  });

  // #3089: a ratio reads as a percent, as the metrics grid card does, with
  // the raw value in its tooltip.
  it("a ratio reads as a percent on Telemetry", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`, undefined, undefined, undefined, undefined, {
      metrics: [{ metric_type_name: "packet-loss-ratio", label: "Packet Loss", data_type: "float", unit: "ratio", value: 0.04, is_sampled: true, from_contract: false, required: false }],
    });
    const row = await screen.findByTestId("key-row-packet-loss-ratio");
    expect(within(row).getByTestId("value").textContent).toBe("4%");
    expect(within(row).getByTestId("name-unit").textContent).toBe("%");
    expect(row.textContent).not.toContain("ratio");
    expect(await tipOf(within(row).getByTestId("value-raw"))).toBe("0.04");
  });

  // #1379's alignment, in a table now: every value sits in the one Value
  // column, whatever its row's name, kind or unit.
  it("every Telemetry value sits in the one Value column", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`);
    await screen.findByTestId("key-row-icmp-rtt-avg");
    const col = [...screen.getAllByRole("columnheader")].findIndex((h) => h.textContent === "Value");
    for (const row of screen.getAllByTestId(/^key-row-/)) {
      const cell = row.children[col];
      expect(cell.querySelector("[data-testid=value], [data-testid=chip-strip]")).toBeTruthy();
    }
  });

  // The same rows in the identity card: a monospace driver or model number
  // beside the card's text label (#1379's review).
  // #1020: a metric two endpoints collect is listed by each endpoint's
  // latest, the row naming how many and every one a hover away; a
  // single-instance metric reads as one value.
  const spreadMetrics = (connect: number) => [
    {
      metric_type_name: "tcp-connect-time", label: "TCP Connect Time", data_type: "float", value: connect, is_sampled: true, from_contract: false, required: false,
      instance: "tcp", instance_count: 2,
      instances: [{ instance: "tcp", value: connect, ts: iso(30), endpoint: true }, { instance: "http", value: 2.2, ts: iso(45), endpoint: true }],
    },
    { metric_type_name: "icmp-rtt-avg", label: "ICMP RTT (avg)", data_type: "float", value: 1, is_sampled: true, from_contract: false, required: false, instance: "icmp", instance_count: 1 },
  ];

  it("a metric two endpoints collect lists each endpoint's latest", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`, undefined, bar, me, undefined, { metrics: spreadMetrics(4.8) });
    const row = await screen.findByTestId("key-row-tcp-connect-time");
    expect(within(row).getByTestId("instance-tag").textContent).toBe("2 endpoints");
    expect(within(row).getAllByTestId(/^chip-face-/).map((c) => c.textContent)).toEqual(["http2.2", "tcp4.8"]);
    // The single-instance metric is one value.
    expect(within(screen.getByTestId("key-row-icmp-rtt-avg")).queryByTestId("instance-tag")).toBeNull();
    fireEvent.click(within(row).getByRole("button", { name: /^Expand TCP Connect Time/ }));
    expect(screen.getAllByTestId(/^sub-row-tcp-connect-time-/).map((r) => r.textContent?.slice(0, 12))).toEqual(["Endpoint htt", "Endpoint tcp"]);
  });

  it("the open endpoint list survives a poll that brings new values", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`, undefined, bar, me, undefined, { metrics: spreadMetrics(4.8) });
    const row = await screen.findByTestId("key-row-tcp-connect-time");
    fireEvent.click(within(row).getByRole("button", { name: /^Expand TCP Connect Time/ }));
    leafServer!.set("/components/{name}/metrics", { metrics: spreadMetrics(5.1) });
    await revalidated();
    await leafServer!.settle();
    await waitFor(() => expect(within(screen.getByTestId("sub-row-tcp-connect-time-tcp")).getByTestId("value").textContent).toBe("5.1"));
    expect(screen.getByTestId("key-row-tcp-connect-time")).toBe(row);
    expect(within(row).getByTestId("key-expand").getAttribute("aria-expanded")).toBe("true");
  });

  it("the chips' popover names each endpoint and its value", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=telemetry`, undefined, bar, me, undefined, { metrics: spreadMetrics(4.8) });
    fireEvent.click(within(await screen.findByTestId("key-row-tcp-connect-time")).getByTestId("chip-strip"));
    const pop = await screen.findByTestId("chip-popover");
    expect(within(pop).getAllByRole("button").map((b) => b.getAttribute("aria-label"))).toEqual(["TCP Connect Time, Endpoint http: 2.2", "TCP Connect Time, Endpoint tcp: 4.8"]);
  });

  it("the collection card shows each endpoint's ladder, bottom up", async () => {
    await mount();
    const card = screen.getByTestId("leaf-collection");
    const rungs = within(card).getAllByTestId("ladder-rung").map((r) => `${r.dataset.rung}:${r.dataset.status}`);
    expect(rungs).toEqual(["reachable:pass", "responsive:pass"]);
  });

  // A held session on the component's view (#1059): the pill, and a rejected
  // session's reason with Retry, where a viewer reads Retry greyed with why.
  const rejectedReach = {
    component: "videobar-1",
    endpoints: [{
      id: uuidFor("cf-ep-telnet"), endpoint: "telnet", transport: "telnet", outpost: "edge-1", last_seen: iso(2),
      reachability: { value: "up", ts: iso(60) }, responsive: { value: "up", ts: iso(60) }, authenticated: { value: "no", ts: iso(30) },
      session: { state: "rejected", ts: iso(30), reason: "auth: auth rejected" }, rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
      layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: iso(2) }], history: [],
    }],
  } as unknown as Reachability;

  it("the collection card reads a rejected session, its reason, and Retry", async () => {
    await mount(undefined, undefined, bar, me, undefined, { reach: rejectedReach });
    const card = screen.getByTestId("leaf-collection");
    expect(within(card).getByTestId("session-pill").dataset.state).toBe("rejected");
    expect(within(card).getByTestId("session-reason").textContent).toBe("auth: auth rejected");
    expect(within(card).getByTestId("collection-telnet").textContent).toBe("polls stopped");
    expect((within(card).getByRole("button", { name: /retry/i }) as HTMLButtonElement).disabled).toBe(false);
  });

  // #1110: an endpoint gated by its reachability probe alone holds no
  // session, and its refusal reads on the card all the same.
  const probeGatedReach = {
    component: "videobar-1",
    endpoints: [{
      id: uuidFor("cf-ep-snmp"), endpoint: "snmp", transport: "snmp", outpost: "edge-1", last_seen: iso(2),
      reachability: { value: "down", ts: iso(60) }, responsive: { value: "down", ts: iso(60) }, authenticated: { value: "no", ts: iso(60) },
      rejection: { rung: "authenticated", class: "auth", ts: iso(60), reason: "auth: the agent answered authorizationError for the community" },
      layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: iso(2) }], history: [],
    }],
  } as unknown as Reachability;

  it("the collection card reads a probe's refusal with no held session, its reason, and Retry", async () => {
    await mount(undefined, undefined, bar, me, undefined, { reach: probeGatedReach });
    const card = screen.getByTestId("leaf-collection");
    expect(within(card).queryByTestId("session-pill")).toBeNull();
    expect(within(card).getByTestId("session-reason").textContent).toBe("auth: the agent answered authorizationError for the community");
    // Beneath the community's gate no get is sent, the poll's included.
    expect(within(card).getByTestId("collection-snmp").textContent).toBe("polls stopped");
    expect((within(card).getByRole("button", { name: /retry/i }) as HTMLButtonElement).disabled).toBe(false);
  });

  // The view polls the read and every poll hands back fresh objects (last
  // seen moves): rows are kept by endpoint id, so a rung's open tooltip is
  // not torn out from under the pointer by the next poll.
  it("keeps a collection row's elements across a poll that hands back fresh objects", async () => {
    const { container } = await mount(undefined, undefined, bar, me, undefined, { reach: rejectedReach });
    const card = screen.getByTestId("leaf-collection");
    const rung = within(card).getAllByTestId("ladder-rung")[0];
    const qcReach = { ...rejectedReach, endpoints: rejectedReach.endpoints.map((e) => ({ ...e, last_seen: agoMs(-5_000) })) };
    // The server answers the next poll with fresh objects.
    leafServer!.set("/components/{name}/reachability", qcReach);
    await revalidated();
    await leafServer!.settle();
    expect(container.contains(rung)).toBe(true);
  });

  it("a viewer reads the rejected session with Retry greyed and its reason", async () => {
    const viewerMe = { user: { id: "vw", kind: "person" }, permissions: ["*:read"], grants: [] } as unknown as Me;
    await mount(undefined, undefined, bar, viewerMe, undefined, { reach: rejectedReach });
    const card = screen.getByTestId("leaf-collection");
    expect((within(card).getByRole("button", { name: /retry/i }) as HTMLButtonElement).disabled).toBe(true);
    expect(within(card).getByLabelText(/needs the endpoint:retry permission/i)).toBeTruthy();
  });
});


// The leaf grows the Configure facet too (#800 slice 1): identity with the
// reset-to-generated affordance, the product read-only (fixed at creation),
// tags. Placement reads where it sits; movers are not part of the classic
// contract this slice reproduces.
describe("the component configure tab (#800)", () => {
  it("offers Configure with identity, the fixed product, and tags", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    expect(within(face).getByText("Identity")).toBeTruthy();
    expect(within(face).getByText("Classification")).toBeTruthy();
    expect(within(face).getAllByText("Tags").length).toBeGreaterThan(0);
    // The product reads as its label (#870); fixed-at-creation is its tooltip.
    expect(within(face).getByText("Kestrel VRoom")).toBeTruthy();
  });
});


// The interfaces surface the classic face carried, re-homed on the leaf's
// Configure (#800 slice 3): the reachability panel with its add and open
// affordances wiring the interface blades onto the leaf's own stack.
describe("endpoints live on the leaf configure (#800)", () => {
  it("offers Add endpoint and opens the create blade on this stack", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    const add = await within(face).findByRole("button", { name: /add endpoint/i });
    fireEvent.click(add);
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toContain("endpoint-create");
  });
});

describe("the miss face (#800)", () => {
  // What it was told (#1155): the Timeline's commands lane carries them, for
  // a caller who may read them, and opens the one an issue's toast asks for,
  // whose link still says activity (it lands on the Timeline).
  const settled = () =>
    ({
      id: 12, component: "videobar-1", component_id: uuidFor("cf-c-bar"), command_type: "set-volume", intended: 42,
      target_kind: "metric", target: "volume", status: "settled", phase: "settled", settle_mode: "reply", settled_by: "reply",
      reason: "the reply carried 42, the intended value", reply: '{"type":"result","value":42}', settle_window_seconds: 15,
      deadline: iso(0), issued_at: iso(15), settled_at: iso(14), issuer: "root", issuer_id: "u-root",
    }) as unknown as Command;
  it("carries its commands on the Timeline, opening the one an Activity address asks for", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=activity&command=12`, undefined, bar, me, undefined, { commands: [settled()] });
    const item = await screen.findByTestId("command-12");
    await waitFor(() => expect(within(item).getByTestId("command-reply").textContent).toBe('{"type":"result","value":42}'));
    expect(within(screen.getByTestId("timeline-tab")).getByTestId("timeline-overlay")).toBeTruthy();
  });

  it("reads no commands for a caller who may not read them, and the lane says why", async () => {
    const { server } = await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=activity`, undefined, bar, { ...me, permissions: ["component:read", "event:read", "location:read", "system:read", "product:read"] }, undefined, { commands: [settled()] });
    expect((await screen.findByTestId("timeline-commands-row")).textContent).toContain("needs command:read");
    expect(server.calls.some((c) => c.path.endsWith("/commands"))).toBe(false);
    expect(screen.queryByRole("button", { name: "Issue a command" })).toBeNull();
  });

  it("an address matching no component renders the explicit miss, not a silent fallback", async () => {
    await mount("/web/components/no-such-widget");
    expect(await screen.findByText("You can't open this component. It may not exist, or you may not have access. If you think you should, ask an admin.")).toBeTruthy();
    expect(screen.queryByText("Reachability")).toBeNull();
  });
});

// Acknowledging is outside the update gate (ADR-0109): it records that the
// reader looked and writes none of the component's data. With the alarms
// panel on Configure only, a caller holding alarm:acknowledge without
// component:update had no way left to acknowledge (#872 review). Why carries
// it, on its own permission.
describe("acknowledging from the Alarms box (#872)", () => {
  const ackOnly: Me = { user: { id: "u-ack", kind: "person" }, person: { username: "ack" }, permissions: ["component:read", "system:read", "location:read", "alarm:read", "alarm:acknowledge"], grants: [] };

  it("offers Acknowledge on an unacknowledged alarm to a caller holding only the acknowledge permission", async () => {
    acked.length = 0;
    await mount(undefined, undefined, bar, ackOnly);
    const box = screen.getByTestId("alarms-box");
    fireEvent.click(within(box).getByRole("button", { name: "Acknowledge No route to host" }));
    await waitFor(() => expect(acked).toEqual([`${uuidFor("cf-c-bar")}:al-1`]));
  });

  // A row is one line (#3671): a long message is cut, and the panel has it all.
  it("cuts a long message to its line, and says it in full in the side panel", async () => {
    await mount(undefined, undefined, bar, ackOnly);
    const msg = within(screen.getByTestId("alarms-box")).getByTestId("alarm-message");
    expect(msg.className).toContain("truncate");
    fireEvent.click(msg);
    expect((await screen.findByTestId("alarm-full-message")).className).toContain("break-words");
  });

  // Acknowledge and Snooze each keep a place of their own, so the buttons line up
  // down the rows whichever of them an alarm still offers.
  it("gives Acknowledge and Snooze a fixed place each, with nothing else on the row to press", async () => {
    const withSnooze: Me = { ...ackOnly, permissions: [...ackOnly.permissions, "alarm:snooze"] };
    await mount(undefined, undefined, bar, withSnooze);
    const box = screen.getByTestId("alarms-box");
    const controls = within(box).getByTestId("alarm-controls");
    expect([...controls.querySelectorAll("[data-slot]")].map((e) => within(e as HTMLElement).getByRole("button").getAttribute("aria-label"))).toEqual(["Acknowledge No route to host", "Snooze No route to host"]);
    expect(within(box).getAllByRole("button")).toHaveLength(3); // the message opens the panel
  });

  it("offers nothing to a caller without the acknowledge permission", async () => {
    const readOnly: Me = { ...ackOnly, permissions: ["component:read", "system:read", "location:read"] };
    await mount(undefined, undefined, bar, readOnly);
    expect(within(screen.getByTestId("alarms-box")).queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
  });
});

// Two alarms on one component each carry a Snooze control (#1404): a screen
// reader's list of buttons, and a script's locator, must tell them apart by the
// alarm each acts on, not by a bare "Snooze" twice over.
describe("snoozing from the Alarms box (#1404)", () => {
  const twoAlarms = [
    { id: "al-1", component: "videobar-1", component_id: uuidFor("cf-c-bar"), severity: "high", message: "No route to host", raised_at: iso(9600), active: true, acknowledged: false },
    { id: "al-2", component: "videobar-1", component_id: uuidFor("cf-c-bar"), severity: "high", message: "Touch input lost", raised_at: iso(600), active: true, acknowledged: false },
  ];

  it("names each alarm's Snooze button for the alarm, so two are never both plainly Snooze", async () => {
    await mount(undefined, undefined, bar, me, twoAlarms);
    const box = screen.getByTestId("alarms-box");
    const names = within(box).getAllByRole("button", { name: /^Snooze/ }).map((b) => b.getAttribute("aria-label")).sort();
    expect(names).toEqual(["Snooze No route to host", "Snooze Touch input lost"]);
    expect(within(box).getByRole("button", { name: "Snooze Touch input lost" })).toBeTruthy();
  });

  it("names a snoozed alarm's Unsnooze button for the alarm too", async () => {
    const snoozed = twoAlarms.map((a, i) => (i === 1 ? { ...a, snoozed_until: agoMs(-3600_000) } : a));
    await mount(undefined, undefined, bar, me, snoozed);
    const box = screen.getByTestId("alarms-box");
    expect(within(box).getByRole("button", { name: "Unsnooze Touch input lost" })).toBeTruthy();
    expect(within(box).getByRole("button", { name: "Snooze No route to host" })).toBeTruthy();
  });
});

// A monitoring console's component view moves as collection arrives (#934):
// its own reads poll, so a fresh sample, a vital and an alarm land without a
// reload, each read one request however many endpoints the component has.
describe("the component leaf refreshes (#934)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });


  it("polls its reachability, properties, vitals, alarms and health, one request per read", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.setSystemTime(FROZEN_NOW);
    const later = agoMs(0);
    let polled = false;
    const { server } = await mount(undefined, undefined, undefined, undefined, undefined, {
      routes: {
        "/components/{name}/reachability": () =>
          polled
            ? { component: "videobar-1", endpoints: [{ endpoint: "ssh", transport: "ssh", outpost: "edge-1", reachability: { value: "up", ts: iso(600) }, last_seen: later, layers: [], history: [] }] }
            : reach,
        "/components/{name}/metrics": () =>
          polled ? { metrics: [{ metric_type_name: "uptime", label: "Uptime", data_type: "float", value: 77, is_sampled: true, from_contract: false, required: false }] } : { metrics: [{ metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false }] },
        "/components/{name}/alarms": () =>
          polled
            ? { health: "degraded", alarms: [{ id: "al-2", component: "videobar-1", component_id: uuidFor("cf-c-bar"), severity: "warning", message: "Reachability lost", raised_at: later, active: true, acknowledged: false }] }
            : { alarms: [{ id: "al-1", component: "videobar-1", component_id: uuidFor("cf-c-bar"), severity: "high", message: "No route to host", raised_at: iso(9600), active: true, acknowledged: false }] },
        // The device answers its serial number on the later poll, and it is not the one someone typed.
        "/views/components/{name}/glance": () => ({
          keys: [], properties: [], metrics: [], instances: [],
          identity: [{ key: "serial-number", label: "Serial number", lane: "property", value: "SN-1183", ...(polled ? { reported: "SN-5D36" } : {}) }],
        }),
        "/outposts/{name}": { name: "edge-1", enrolled: true, last_heartbeat_at: later },
      },
    });
    const atMount = server.calls.length;
    // Before the poll: the stale sample, no Uptime, the old alarm.
    expect(screen.getByTestId("collection-ssh").textContent).toContain("check the component or the path");
    expect(within(screen.getByTestId("identity-serial-number")).queryByRole("img")).toBeNull();

    polled = true;
    await vi.advanceTimersByTimeAsync(10_000);
    await server.settle();

    // What the component newly reports lands in its first lines without a reload.
    expect(within(screen.getByTestId("identity-serial-number")).getByRole("img", { name: "Differs from the reported SN-5D36" })).toBeTruthy();
    expect(screen.getByTestId("collection-ssh").textContent).toBe("collecting");
    expect(screen.getByTestId("alarms-box").textContent).toContain("Reachability lost");
    // The health is the component's own, off its alarms read.
    expect(screen.getByTestId("leaf-header").textContent).toContain("degraded");
    const gets = server.calls.slice(atMount).filter((c) => c.method === "GET").map((c) => c.path);
    const count = (p: string) => gets.filter((g) => g.endsWith(p)).length;
    // Each read polled, as one request, not one per endpoint or per series.
    for (const p of ["/reachability", "/glance", "/properties", "/metrics", "/alarms", "/outposts/edge-1"]) {
      expect(count(p)).toBeGreaterThanOrEqual(1);
      expect(count(p)).toBeLessThanOrEqual(2);
    }
    // Nothing the tab polls grows with the fleet: no fleet view, no outpost list.
    expect(count("/views/fleet")).toBe(0);
    expect(count("/outposts")).toBe(0);
    // The polled metric lands on Telemetry, which reads the same cache.
    fireEvent.click(screen.getByRole("tab", { name: "Telemetry" }));
    await server.settle();
    expect(within(screen.getByTestId("key-row-uptime")).getByTestId("value").textContent).toBe("77");
  });

  // #2006: a name address redirects to the uuid; the reads keyed on the
  // resolved uuid are already cached, so the redirect must not refetch them
  // (a refetch sent the sections back to loading and collapsed them).
  it("does not refetch its reads when a name address resolves to the uuid", async () => {
    const { server } = await mount("/web/components/videobar-1");
    await vi.waitFor(() => expect(window.location.pathname).toBe(`/web/components/${uuidFor("cf-c-bar")}`));
    await server.settle();
    const paths = server.calls.map((c) => c.path);
    // Every read keyed on the component is made once, under its uuid, and
    // the redirect from the name does not send it again.
    for (const p of ["/memberships", "/reachability", "/alarms", "/properties", "/metrics"]) {
      expect(paths.filter((x) => x.startsWith("/components/") && x.endsWith(p)).length).toBeLessThanOrEqual(1);
    }
    expect(paths.some((x) => x.includes("videobar-1"))).toBe(false);
    expect(screen.getByTestId("alarms-box").textContent).toContain("No route to host");
  });

  it("holds the poll while the tab is hidden", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const hidden = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    try {
      const { server } = await mount();
      // The mount's own first reads are not a poll; nothing after them is.
      const atMount = server.calls.length;
      await vi.advanceTimersByTimeAsync(20_000);
      // The live stream the Power card follows may open a moment after the
      // mount; it is one stream, not a read on a timer.
      expect(server.calls.slice(atMount).map((c) => c.path).filter((p) => p !== "/views:watch")).toEqual([]);
    } finally {
      hidden.mockRestore();
    }
  });

  // A poll that returns the same data changes nothing the page can see, so
  // the card's ages must move with a clock of their own: an outpost that dies
  // leaves the last answer standing, and only time says it is old.
  it("ages the card with the clock when the polled data stays the same", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    vi.setSystemTime(FROZEN_NOW);
    const t0 = agoMs(0);
    const frozen = { component: "videobar-1", endpoints: [{ endpoint: "ssh", transport: "ssh", outpost: "edge-1", reachability: { value: "up", ts: t0 }, last_seen: t0, layers: [], history: [] }] };
    // The server answers every poll with the same data, so nothing the
    // queries hold ever changes and only a clock can move the card.
    await mount(undefined, undefined, undefined, undefined, [], { reach: frozen as unknown as Reachability, outposts: [{ name: "edge-1", enrolled: true, last_heartbeat_at: t0, tags: {} } as Outpost] });
    expect(screen.getByTestId("collection-ssh").textContent).toBe("collecting");
    await vi.advanceTimersByTimeAsync(200_000);
    expect(screen.getByTestId("collection-ssh").textContent).toBe("outpost offline");
  });
});

// The Timeline carries the component's own words beside its occurrences
// (#1145; Activity's until #3093): its events and its log lines are lanes on
// the overlay, each mark opening the rows it stands for (#3096).
describe("the leaf's activity", () => {
  it("lays the component's events and its log lines on the Timeline, a mark opening each", async () => {
    await mount(`/web/components/${uuidFor("cf-c-bar")}?tab=activity`, undefined, undefined, undefined, undefined, {
      routes: {
        "POST /views:run": (req: Req) => {
          const b = (req.body as { bindings: { from: string; to: string; primitive: string }[] }).bindings[0];
          const result: Record<string, unknown> = { covered_from: b.from, cursor: "b", entities: [], from: b.from, to: b.to };
          if (b.primitive === "event") result.events = [{ ts: iso(30), key: "call-started", message: "Call started", provenance: "observed", origin: "caught", entity: "videobar-1" }];
          if (b.primitive === "log") result.logs = [{ ts: iso(20), source: "https", severity: "warning", message: "uplink degraded", instance: "https", entity: "videobar-1" }];
          return { cursor: "b", now: agoMs(0), results: [result] };
        },
      },
    });
    const events = await screen.findByTestId("timeline-events-row");
    await waitFor(() => expect(events.querySelector("[role=button]")).toBeTruthy());
    fireEvent.click(events.querySelector("[role=button]")!);
    expect(await within(await screen.findByTestId("timeline-detail")).findByText("Call started")).toBeTruthy();
    const logs = screen.getByTestId("timeline-logs-row");
    await waitFor(() => expect(logs.querySelector("[role=button]")).toBeTruthy());
    fireEvent.click(logs.querySelector("[role=button]")!);
    expect(await within(screen.getByTestId("timeline-detail")).findByText("uplink degraded")).toBeTruthy();
  });
});

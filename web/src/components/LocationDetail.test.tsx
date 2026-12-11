import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, fireEvent, renderRoutes, screen, waitFor, within } from "../testing/render";
import LocationZoom from "../pages/LocationZoom";
import BladeStack from "./BladeStack";
import { BladesContext, createBladeController, type BladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { type FleetView } from "../lib/fleet";
import { type FleetHealth } from "../lib/health";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { reply, serve, type Req } from "../testing/server";
import { clickDelete } from "./configure.testkit";
import { answerConfirms } from "../lib/confirm.testkit";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// LocationDetail (#2423): the location page and the location blade render ONE
// body, so a blade shows every section, tab and action its page shows: the
// type, health, since-when and tags in the header, what it holds, the systems
// bound here, the outline beneath, and the one form.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const FLOOR = uuidFor("ld-floor");
const ROOM = uuidFor("ld-room");
const HALL = uuidFor("ld-hall");

const view: FleetView = {
  locations: [
    { id: FLOOR, name: "level-2", label: "Level 2", location_type: "floor", parent: "", health: "degraded" },
    { id: ROOM, name: "boardroom-a", label: "Boardroom A", location_type: "room", parent: FLOOR, health: "degraded" },
    { id: HALL, name: "hall", label: "Hall", location_type: "room", parent: FLOOR, health: "healthy" },
  ],
  systems: [
    { id: uuidFor("ld-s1"), name: "boardroom", label: "Boardroom", location: ROOM, health: "degraded", dots: [] },
    { id: uuidFor("ld-s2"), name: "boardroom-b", label: "Boardroom Overflow", location: ROOM, health: "healthy", dots: [] },
  ],
} as unknown as FleetView;

const health = (h: string) => ({ health: h, slots: [], systems: [], transitions: [{ ts: "2026-08-15T14:20:00Z", health: h }] }) as unknown as FleetHealth;

let server!: ReturnType<typeof serve>;
// The placement bindings the fake API holds (#3514).
let bindings: { id: string; owner_kind: string; owner_id?: string; owner_name?: string; outpost?: string }[] = [];

// What the API answers for these locations.
function api(as: Me = me) {
  server = serve({
    "/auth/me": as,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/views/fleet": view,
    "/locations/{name}/health": (req: Req) => health(req.params.name === HALL ? "healthy" : "degraded"),
    "/locations": {
      locations: [
        { id: FLOOR, name: "level-2", label: "Level 2", location_type: "floor", actions: ["update", "delete"], effective_tags: { environment: "prod" } },
        { id: ROOM, name: "boardroom-a", label: "Boardroom A", location_type: "room", parent_id: FLOOR, actions: ["update", "delete"] },
        { id: HALL, name: "hall", label: "Hall", location_type: "room", parent_id: FLOOR, actions: [] },
      ],
    },
    "/location-types": {
      location_types: [
        { id: uuidFor("ld-t-floor"), name: "floor", label: "Floor", allowed_parent_types: [] },
        { id: uuidFor("ld-t-room"), name: "room", label: "Room", allowed_parent_types: [] },
      ],
    },
    "/systems": { systems: [] },
    "/components": { components: [] },
    "/standards": { standards: [] },
    "/products": { products: [] },
    "/tags": { tags: [] },
    "/component-types": { component_types: [] },
    "/locations/{name}/properties": { properties: [] },
    "/locations/{name}:listTags": { tags: [] },
    "/systems/{name}/health": health("healthy"),
    "/systems/{name}/slots": { slots: [] },
    "/systems/{name}/members": { members: [] },
    "/views/systems/{name}/glance": { members: [] },
    "DELETE /locations/{name}": () => reply(null, 204),
    "/outposts": { outposts: [{ name: "outpost-a", enrolled: true }, { name: "outpost-b", enrolled: true }] },
    "/outpost-bindings": () => ({ bindings }),
    "PUT /locations/{name}/outpost-binding": (req: Req) => {
      const body = req.body as { outpost?: string };
      bindings = [...bindings.filter((b) => b.owner_id !== req.params.name), { id: "nb", owner_kind: "location", owner_id: req.params.name, owner_name: "level-2", outpost: body.outpost }];
      return bindings[bindings.length - 1];
    },
    "DELETE /locations/{name}/outpost-binding": (req: Req) => {
      bindings = bindings.filter((b) => b.owner_id !== req.params.name);
      return reply(null, 204);
    },
  });
  return server;
}

async function mountPage(id: string, as: Me = me) {
  window.history.pushState({}, "", `/web/locations/${id}`);
  const server = api(as);
  renderRoutes(
    [
      { path: "/locations/:id", component: LocationZoom },
      { path: "/explore", component: () => <div data-testid="explore-page" /> },
    ],
    { base: "/web" },
  );
  await server.settle();
}

async function mountBlade(id: string, path = "/web/explore", as: Me = me) {
  window.history.pushState({}, "", path);
  const server = api(as);
  let controller!: BladeController;
  renderRoutes(
    [
      {
        path: "/explore",
        component: () => {
          controller = createBladeController();
          controller.push({ kind: "location", id });
          return (
            <BladesContext value={controller}>
              <BladeStack controller={controller} registry={fleetRegistry} />
            </BladesContext>
          );
        },
      },
    ],
    { base: "/web" },
  );
  await server.settle();
  return { controller: () => controller };
}

const sections = (root: HTMLElement) => [...root.querySelectorAll("[data-testid]")].map((e) => e.getAttribute("data-testid")!);

async function sectionsPerTab(root: () => HTMLElement) {
  const out: Record<string, string[]> = {};
  for (const tab of ["Overview", "Configure"]) {
    fireEvent.click(within(root()).getByRole("tab", { name: tab }));
    await waitFor(() => expect(within(root()).getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
    if (tab === "Configure") await within(root()).findByTestId("entity-form");
    await server.settle();
    out[tab] = sections(root());
  }
  return out;
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  bindings = [];
});

// #3514: a location names the outpost that collects what is under it, and says
// what it takes from above when it names none.
describe("the location's outpost", () => {
  it("says what an unbound location inherits, and where it was set", async () => {
    bindings = [{ id: "b1", owner_kind: "location", owner_id: FLOOR, owner_name: "level-2", outpost: "outpost-a" }];
    await mountPage(ROOM);
    const panel = await screen.findByTestId("placement-panel");
    await server.settle();
    expect(within(panel).getByTestId("placement-phrase").textContent).toBe("Collected by outpost-a, set at the location level-2");
  });

  it("lets a user with location:update set it and then remove it", async () => {
    await mountPage(ROOM);
    const panel = await screen.findByTestId("placement-panel");
    await server.settle();
    expect(within(panel).getByTestId("placement-phrase").textContent).toBe("Collected by the server (the default)");
    fireEvent.change(within(panel).getByLabelText("Outpost"), { target: { value: "outpost-b" } });
    fireEvent.click(within(panel).getByRole("button", { name: "Set outpost" }));
    await server.settle();
    expect(server.callsTo("PUT", `/locations/${ROOM}/outpost-binding`)[0].body).toEqual({ outpost: "outpost-b" });
    await waitFor(() => expect(within(panel).getByTestId("placement-phrase").textContent).toBe("Collected by outpost-b, set at this location"));
    fireEvent.click(within(panel).getByRole("button", { name: "Remove" }));
    await server.settle();
    expect(server.callsTo("DELETE", `/locations/${ROOM}/outpost-binding`)).toHaveLength(1);
    await waitFor(() => expect(within(panel).getByTestId("placement-phrase").textContent).toBe("Collected by the server (the default)"));
  });

  it("is read-only for a location the caller may not update", async () => {
    await mountPage(HALL);
    const panel = await screen.findByTestId("placement-panel");
    await server.settle();
    expect(within(panel).getByTestId("placement-phrase")).toBeTruthy();
    expect(within(panel).queryByLabelText("Outpost")).toBeNull();
  });
});

describe("one body in two hosts", () => {
  it("the blade renders every section, on every tab, that the page renders", async () => {
    await mountPage(FLOOR);
    const onPage = await sectionsPerTab(() => screen.getByTestId("location-detail"));
    cleanup();
    await mountBlade(FLOOR);
    const blade = await screen.findByRole("dialog");
    const inBlade = await sectionsPerTab(() => within(blade).getByTestId("location-detail"));
    // The blade's header adds the path the page's breadcrumb says.
    const strip = (r: Record<string, string[]>) => Object.fromEntries(Object.entries(r).map(([k, v]) => [k, v.filter((t) => t !== "location-path")]));
    expect(strip(inBlade)).toEqual(onPage);
    expect(onPage.Overview).toEqual(expect.arrayContaining(["location-header", "since-line", "location-holds", "beneath"]));
    expect(blade.getAttribute("data-blade-width")).toBe("wide");
  });

  it("the header leads with the type, health, since-when and tags, in both hosts", async () => {
    await mountBlade(FLOOR);
    const blade = await screen.findByRole("dialog");
    const header = await within(blade).findByTestId("location-header");
    expect(within(header).getByText("Floor")).toBeTruthy();
    expect(within(header).getByText("degraded")).toBeTruthy();
    expect(within(header).getByTestId("since-line")).toBeTruthy();
    expect(within(header).getByText("environment")).toBeTruthy();
  });

  it("says what it holds by type, and nothing about locations beneath a room that holds none", async () => {
    await mountBlade(FLOOR);
    const blade = await screen.findByRole("dialog");
    expect((await within(blade).findByTestId("location-holds")).textContent).toContain("2 rooms");
    cleanup();
    await mountBlade(ROOM);
    const room = await screen.findByRole("dialog");
    await within(room).findByTestId("location-systems");
    expect(within(room).queryByTestId("location-holds")).toBeNull();
  });

  it("in a blade, a system card opens the system over the location, on the same stack", async () => {
    const r = await mountBlade(ROOM);
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByTestId(`system-summary-${uuidFor("ld-s1")}`));
    await waitFor(() => expect(r.controller().stack().map((x) => x.kind)).toEqual(["location", "system"]));
  });

  it("a blade's header says where the location sits; the page leaves that to the breadcrumb", async () => {
    await mountBlade(ROOM);
    const blade = await screen.findByRole("dialog");
    expect((await within(blade).findByTestId("location-path")).textContent).toBe("Level 2");
    expect(within(blade).queryByTestId("location-card")).toBeNull();
    cleanup();
    await mountPage(HALL);
    await screen.findByTestId("location-detail");
    expect(screen.queryByTestId("location-path")).toBeNull();
  });
});

// #2471: the one form is offered to a reader too, named Details, read-only.
describe("a read-only viewer's form (#2471)", () => {
  const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["location:read", "system:read", "component:read", "tag:read"], grants: [] };
  it("is a Details tab with the classification, and no Edit or Delete, in both hosts", async () => {
    await mountPage(HALL, viewer);
    fireEvent.click(await screen.findByRole("tab", { name: "Details" }));
    const form = await screen.findByTestId("entity-form");
    await server.settle();
    expect(screen.queryByRole("tab", { name: "Configure" })).toBeNull();
    expect(form.textContent).toContain("Classification");
    expect(within(screen.getByTestId("tab-rail")).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(screen.getByTestId("tab-rail")).queryByRole("button", { name: "More actions" })).toBeNull();
    cleanup();
    await mountBlade(HALL, "/web/explore", viewer);
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Details" }));
    const bladeForm = await within(blade).findByTestId("entity-form");
    await server.settle();
    expect(bladeForm.textContent).toContain("Classification");
    expect(within(blade).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(blade).queryByRole("button", { name: "More actions" })).toBeNull();
  });
});

describe("the outline inside a blade stacks", () => {
  it("a row in a blade's outline opens over the blade, not in place of it", async () => {
    const r = await mountBlade(FLOOR);
    const blade = await screen.findByRole("dialog");
    const beneath = await within(blade).findByTestId("beneath");
    fireEvent.click(await within(beneath).findByRole("treeitem", { name: /Hall/ }));
    await waitFor(() => expect(r.controller().stack().length).toBe(2));
    expect(r.controller().stack()[0]).toEqual({ kind: "location", id: FLOOR });
  });
});

describe("the blade's tab, filter and edit are its own", () => {
  it("switching tabs and filtering the outline in a blade leave the page's address untouched", async () => {
    await mountBlade(FLOOR, "/web/explore?node=x");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    expect(window.location.search).toBe("?node=x");
  });

  it("closing the blade with unsaved drafts asks first", async () => {
    const asked = answerConfirms(false);
    const r = await mountBlade(ROOM);
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(blade).findByDisplayValue("boardroom-a"), { target: { value: "boardroom-z" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    expect(r.controller().stack().length).toBe(1);
  });

  it("edits the parent from the blade's Configure, and deletes there", async () => {
    answerConfirms(true);
    const r = await mountBlade(ROOM);
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const form = await within(blade).findByTestId("entity-form");
    await server.settle();
    expect(within(form).getByText("Parent")).toBeTruthy();
    await clickDelete(blade);
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
  });
});

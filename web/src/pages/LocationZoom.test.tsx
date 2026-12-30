import { afterEach, describe, expect, it, vi } from "vitest";
import { screen, fireEvent, within, cleanup, waitFor, renderRoutes } from "../testing/render";
import Locations from "./Locations";
import { withTopBar } from "../lib/testheader";
import { type FleetView } from "../lib/fleet";
import { type FleetHealth } from "../lib/health";
import { type LocationType } from "../lib/location_types";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickTree, treeChoices, treeOptions, treeValue } from "../components/TreeSelect.testkit";
import { pageHeader } from "../lib/handover";
import { serve, reply, type Table, type Req } from "../testing/server";
import { withBase } from "../lib/base";
import { revalidated } from "../lib/read";
import { SCHEDULE_ROUTES } from "../testing/schedule";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// A location's detail view (#872, #4154): a location always shows its own card
// with its tabs: a brief card per system it holds, then what is beneath it as
// the outline rooted here.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

const loc = (handle: string, name: string, label: string, type: string, parent: string, health: string) => ({
  id: uuidFor(handle),
  name,
  label,
  location_type: type,
  location_type_id: uuidFor(`lzt-${type}`),
  parent: parent ? uuidFor(parent) : "",
  health: health,
});

const view: FleetView = {
  locations: [
    loc("lz-hq", "hq", "Headquarters", "campus", "", "degraded"),
    loc("lz-b1", "west", "West Building", "building", "lz-hq", "degraded"),
    loc("lz-yard", "yard", "The Yard", "area", "lz-hq", "healthy"),
    loc("lz-room", "boardroom-a", "Boardroom A", "room", "lz-b1", "degraded"),
    // A leaf directly under hq holding nothing: the anchor's own hole.
    loc("lz-shed", "shed", "The Shed", "room", "lz-hq", "healthy"),
  ],
  systems: [
    // Attached to hq itself: the placed-here band.
    {
      id: uuidFor("lz-s-lobby"),
      name: "lobby-av",
      label: "Lobby AV",
      location: uuidFor("lz-hq"),
      health: "healthy",
      dots: [{ component: uuidFor("lz-c-sign"), name: "display-1", health: "healthy", primary: true, shared: false }],
    },
    // A second system at hq, so hq is a location shared by two and keeps its
    // own view.
    {
      id: uuidFor("lz-s-sign"),
      name: "lobby-signage",
      label: "Lobby Signage",
      location: uuidFor("lz-hq"),
      health: "healthy",
      dots: [],
    },
    // Deep under west, alone in its room: that room lands on it.
    {
      id: uuidFor("lz-s-board"),
      name: "boardroom",
      label: "Boardroom",
      location: uuidFor("lz-room"),
      health: "degraded",
      dots: [{ component: uuidFor("lz-c-bar"), name: "videobar-1", health: "degraded", primary: true, shared: false }],
    },
    // At the yard, an AREA type: a child band regardless of type.
    {
      id: uuidFor("lz-s-yard"),
      name: "yard-av",
      label: "Yard AV",
      location: uuidFor("lz-yard"),
      health: "healthy",
      dots: [{ component: uuidFor("lz-c-horn"), name: "speaker-1", health: "healthy", primary: true, shared: false }],
    },
  ],
} as unknown as FleetView;

// The lobby system's health: an unstaffed slot. The system reads healthy and
// carries the system-incomplete Warning, which the card lists in the server's
// own words.
const lobbyHealth: FleetHealth = {
  health: "healthy",
  alarms: [{ id: "lobby-inc", severity: "warning", message: "A slot has fewer components than it needs", raised_at: "2026-10-18T10:00:00Z", slots: [{ slot: "signage" }] }],
  slots: [
    {
      name: "signage",
      label: "Signage",
      quorum: 2,
      satisfying: 1, healthy: 1,
      short: 1,
      spare: 0,
      impaired: true,
      active: true,
      assigned_to: ["display-1"],
      down: [],
      alarms: [],
    },
  ],
  systems: [],
  transitions: [],
} as unknown as FleetHealth;

const types: LocationType[] = [
  { id: uuidFor("lzt-campus"), name: "campus", label: "Campus", icon: "landmark", official: true, forked: false, allowed_parent_types: ["root"] },
  { id: uuidFor("lzt-building"), name: "building", label: "Building", icon: "building", official: true, forked: false, allowed_parent_types: ["root", "campus"] },
  { id: uuidFor("lzt-area"), name: "area", label: "Area", icon: "map-pin", official: false, forked: false, allowed_parent_types: [] },
  { id: uuidFor("lzt-room"), name: "room", label: "Room", icon: "door-open", official: true, forked: false, allowed_parent_types: ["building", "floor"] },
] as unknown as LocationType[];

// The locations read as the face self-fetches it; the same rows answer every
// read, so a save's invalidation re-reads what the page holds.
const locationRows = [
  { id: uuidFor("lz-hq"), name: "hq", label: "Headquarters", location_type: "campus", parent_id: null, actions: ["update", "delete", "move", "rename"] },
  { id: uuidFor("lz-b1"), name: "west", label: "West Building", location_type: "building", parent_id: uuidFor("lz-hq"), actions: ["update", "delete", "move", "rename"] },
  { id: uuidFor("lz-hq2"), name: "lab", label: "Lab", location_type: "campus", parent_id: null, actions: ["update"] },
];

// lateTypes starts the location-type catalog EMPTY, so a test can deliver it
// after the editor is open and reproduce the order a deep link actually hits:
// the row is in hand well before the catalog answers (#782).
const hqHealth = {
  health: "degraded",
  slots: [],
  systems: [],
  transitions: [
    { ts: "2026-08-01T09:00:00Z", health: "healthy" },
    { ts: "2026-08-15T14:20:00Z", health: "degraded" },
  ],
} as unknown as FleetHealth;
const calmHealth = { health: "healthy", slots: [], systems: [], transitions: [] } as unknown as FleetHealth;

// What the API answers for the zoom: the fleet view, the catalogs the faces
// read, and each system's and location's health.
function api(over: Table = {}, fleet: unknown = view, lateTypes = false) {
  return serve({
    "/auth/me": me,
    // The top bar's bell and the severity colours it and the cards read.
    "/auth/me/notifications": { notifications: [], unread: 0 },
    ...SCHEDULE_ROUTES,
    "/severity-levels": { severity_levels: [] },
    "/views/fleet": fleet,
    "/locations/{name}/properties": { properties: [] },
    "/locations/{name}:listTags": { tags: [] },
    "/location-types": { location_types: lateTypes ? [] : types },
    // The configure face self-fetches its row and parent options from this
    // list; a test that strips it renders the face as a skeleton (#800-1).
    "/locations": { locations: locationRows },
    "/systems": { systems: [] },
    "/tags": { tags: [] },
    "/components": { components: [] },
    "/outposts": { outposts: [] },
    "/locations/{name}/effective-placement": { placement: { source: "default" }, candidates: [] },
    "/standards": { standards: [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    "/systems/{name}/health": (req: Req) => (req.params.name === uuidFor("lz-s-lobby") ? lobbyHealth : calmHealth),
    "/locations/{name}/health": (req: Req) => (req.params.name === uuidFor("lz-hq") ? hqHealth : calmHealth),
    ...over,
  });
}

// lateTypes starts the location-type catalog EMPTY, so a test can deliver it
// after the editor is open and reproduce the order a deep link actually hits:
// the row is in hand well before the catalog answers (#782).
async function mount(path = `/web/locations/${uuidFor("lz-hq")}`, opts: { lateTypes?: boolean; over?: Table; fleet?: unknown } = {}) {
  localStorage.removeItem("fleet-sumopen");
  const server = api(opts.over, opts.fleet ?? view, opts.lateTypes ?? false);
  window.history.pushState({}, "", path);
  const r = renderRoutes([
    { path: "/locations/:id", component: withTopBar(Locations) },
    { path: "/explore", component: () => <div data-testid="fleet-page" /> },
    { path: "/start", component: () => <a data-testid="configure-link" href={withBase(`/locations/${uuidFor("lz-room")}?tab=configure`)}>Configure location</a> },
    { path: "/systems/:id", component: () => <div data-testid="system-page" /> },
    { path: "/locations/create", component: () => <div data-testid="create-page" /> },
  ], { base: "/web" });
  await server.settle();
  return Object.assign(r, { server });
}

afterEach(cleanup);

// A location's address opens the location, however many systems it holds (#4154,
// ADR-4129): a system's address is the one that opens a system.
describe("a location that could not load again (#4398)", () => {
  it("says so once, and keeps the page", async () => {
    const { server } = await mount();
    server.set("/views/fleet", () => reply({ title: "Internal Server Error", status: 500, detail: "the database is down" }, 500));
    await revalidated();
    await server.settle();
    expect(screen.getAllByText(/the database is down/)).toHaveLength(1);
    expect(screen.getByTestId("location-detail")).toBeTruthy();
  });
});

describe("a location's address opens the location (#4154)", () => {
  const second = { id: uuidFor("lz-s-second"), name: "second", label: "Second", location: uuidFor("lz-room"), health: "healthy", dots: [] };
  const twoSystems = { ...view, systems: [...view.systems!, second] } as unknown as FleetView;
  const room = `/web/locations/${uuidFor("lz-room")}`;

  for (const [count, fleet] of [["one system", view], ["two systems", twoSystems]] as const) {
    it(`stays on the location holding ${count}, query kept`, async () => {
      await mount(`${room}?chips=x`, { fleet });
      expect(await screen.findByTestId("location-subject")).toBeTruthy();
      expect(window.location.pathname + window.location.search).toBe(`${room}?chips=x`);
      expect(screen.queryByTestId("system-page")).toBeNull();
    });
  }

  it("shows the one system it holds as a card that opens it", async () => {
    await mount(room);
    const here = await screen.findByTestId("location-systems");
    fireEvent.click(within(here).getByTestId(`system-summary-${uuidFor("lz-s-board")}`));
    expect(await screen.findByTestId("system-page")).toBeTruthy();
    expect(window.location.pathname).toBe(`/web/systems/${uuidFor("lz-s-board")}`);
  });

  it("opens the location's own Configure, editing, from a configure address", async () => {
    const rows = [{ id: uuidFor("lz-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", parent_id: uuidFor("lz-b1"), actions: ["update"] }];
    await mount(`${room}?edit=1`, { over: { "/locations": { locations: rows } } });
    const face = await screen.findByTestId("configure-face");
    expect(await within(face).findByDisplayValue("boardroom-a")).toBeTruthy();
    expect(window.location.pathname).toBe(room);
  });

  it("follows a configure link clicked in the console to the location", async () => {
    await mount(`/web/start`);
    fireEvent.click(await screen.findByTestId("configure-link"));
    expect(await screen.findByTestId("configure-face")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`${room}?tab=configure`);
  });

  // The location's Delete was offered on its system's page (#2463); it is offered
  // here, to the same people: location:delete, with or without location:update.
  for (const [who, permissions, actions, offered] of [
    ["may delete it and not change it", ["location:read", "location:delete", "system:read"], ["delete"], true],
    ["may only read it", ["location:read", "system:read"], [], false],
  ] as const) {
    it(`offers Delete on a one-system location by what the reader may do: ${who}`, async () => {
      const reader: Me = { ...me, permissions: [...permissions], fleet_permissions: [...permissions] };
      const rows = [{ id: uuidFor("lz-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", parent_id: uuidFor("lz-b1"), actions }];
      await mount(`${room}?tab=configure`, { over: { "/auth/me": reader, "/locations": { locations: rows } } });
      await screen.findByTestId("configure-face");
      expect(screen.queryByRole("button", { name: "More actions" }) !== null).toBe(offered);
    });
  }

  it("a name-shaped address resolves to the uuid, keeping the param (#759's rule)", async () => {
    await mount(`/web/locations/west`);
    await waitFor(() => expect(window.location.pathname).toBe(`/web/locations/${uuidFor("lz-b1")}`));
    expect(window.location.search).toBe("");
    expect(screen.getByTestId("location-subject")).toBeTruthy();
  });
});

describe("a folder location (#872)", () => {
  it("is titled by the location, names its type in the catalog's words, and ends the path at its parent", async () => {
    await mount(`/web/locations/${uuidFor("lz-b1")}`);
    expect(pageHeader()?.title).toBe("West Building");
    expect(within(screen.getByTestId("location-header")).getByTestId("location-type").textContent).toBe("Building");
    const crumbs = within(screen.getByTestId("breadcrumb"));
    expect(crumbs.getByText("Headquarters")).toBeTruthy();
    expect(crumbs.queryByText("West Building")).toBeNull();
    expect(within(screen.getByTestId("header-line-1")).getByRole("link", { name: "Locations" })).toBeTruthy();
  });

  it("links Explore back to this location's row in the outline", async () => {
    await mount(`/web/locations/${uuidFor("lz-b1")}`);
    fireEvent.click(within(screen.getByTestId("breadcrumb")).getByRole("link", { name: "Explore" }));
    expect(await screen.findByTestId("fleet-page")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`/web/explore?node=${uuidFor("lz-b1")}`);
  });

  it("gives each system it holds a brief card, with its health and its gap, opening the system", async () => {
    await mount();
    const lobby = screen.getByTestId(`system-summary-${uuidFor("lz-s-lobby")}`);
    expect(within(lobby).getByText("Lobby AV")).toBeTruthy();
    expect(within(lobby).getByText("healthy")).toBeTruthy();
    expect(within(lobby).queryByText("incomplete")).toBeNull();
    expect(within(lobby).getByText("A slot has fewer components than it needs")).toBeTruthy();
    expect(screen.getByTestId(`system-summary-${uuidFor("lz-s-sign")}`)).toBeTruthy();
    fireEvent.click(lobby);
    expect(await screen.findByTestId("system-page")).toBeTruthy();
    expect(window.location.pathname).toBe(`/web/systems/${uuidFor("lz-s-lobby")}`);
  });

  // A fresh fleet read can hand back a new object for the same system.
  // Iterating the objects re-created each brief card, whose queries refetched
  // on mount, whose answers were new objects again: a request storm the live
  // console found (hundreds of /views/fleet reads a second). The cards key on
  // ids, so a system's card is updated in place, never rebuilt.
  it("keeps each system's card, updated in place, through a fresh fleet read", async () => {
    const r = await mount();
    const before = screen.getByTestId(`system-summary-${uuidFor("lz-s-lobby")}`);
    const next = structuredClone(view);
    next.systems!.find((x) => x.id === uuidFor("lz-s-lobby"))!.health = "degraded";
    r.server.set("/views/fleet", next);
    await revalidated();
    await r.server.settle();
    await waitFor(() => expect(within(screen.getByTestId(`system-summary-${uuidFor("lz-s-lobby")}`)).getByText("degraded")).toBeTruthy());
    expect(screen.getByTestId(`system-summary-${uuidFor("lz-s-lobby")}`)).toBe(before);
  });

  it("lists what is beneath it as the outline rooted here, counted by systems", async () => {
    await mount();
    const beneath = screen.getByTestId("beneath");
    const rows = within(beneath).getAllByRole("treeitem").map((r) => r.querySelector("[data-label]")?.textContent);
    // Sorted by name; West Building folds with Boardroom A (it holds only that
    // room), so that row sorts as West and names its deepest location.
    expect(rows).toEqual(["The Shed", "The Yard", "Boardroom A"]);
    expect(rows).toContain("The Yard");
    expect(rows).toContain("The Shed");
    // Counted over what the list shows: the locations beneath, not hq's own two
    // systems, which have their cards above (a count the filter could not
    // narrow to was the review's finding).
    expect(within(beneath).getByTestId("explore-counts").textContent).toMatch(/^2\s*systems/);
  });

  it("offers the create path under an empty folder", async () => {
    await mount(`/web/locations/${uuidFor("lz-shed")}`);
    const beneath = screen.getByTestId("beneath");
    expect(within(beneath).getByText("Nothing here yet.")).toBeTruthy();
    expect(within(beneath).getAllByRole("button", { name: /^New / }).length).toBeGreaterThan(0);
  });

  it("offers Retry when the fleet read fails", async () => {
    await mount(undefined, { fleet: reply({ title: "Internal Server Error", detail: "boom" }, 500) });
    expect(await screen.findByRole("button", { name: "Retry" })).toBeTruthy();
  });
});

describe("the location configure tab (#800)", () => {
  it("offers Configure and renders identity, the parent mover, and tags", async () => {
    await mount(`/web/locations/${uuidFor("lz-hq")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    expect(within(face).getByText("Identity")).toBeTruthy();
    expect(within(face).getByText("Placement")).toBeTruthy();
    expect(within(face).getAllByText("Tags").length).toBeGreaterThan(0);
    expect(within(face).getByText("hq")).toBeTruthy();
  });

  it("keeps the Overview the default facet", async () => {
    await mount();
    const rail = await screen.findByTestId("tab-rail");
    expect(within(rail).getByRole("tab", { name: "Overview" }).getAttribute("aria-selected")).toBe("true");
    expect(within(rail).getByRole("tab", { name: "Configure" })).toBeTruthy();
    expect(screen.getByTestId("location-header")).toBeTruthy();
  });
});


// The mover behaviors the classic face carried, re-homed on Configure
// (#800 slice 3): narrowed candidates, uuid-valued options, self-exclusion,
// root only when currently root, and the refused move surfacing in place.
describe("the configure mover keeps the classic contract (#800)", () => {
  it("narrows to allowed_parent_types, excludes the subtree, uuid-valued", async () => {
    await mount(`/web/locations/${uuidFor("lz-b1")}?tab=configure&edit=1`);
    const face = await screen.findByTestId("configure-face");
    const picker = await within(face).findByLabelText("Parent");
    // building allows [root, campus]: both campuses are choices, never itself
    // or its subtree, and no root option since it already has a parent.
    const choices = await treeChoices(picker);
    expect(choices).toContain("Headquarters");
    expect(choices).toContain("Lab");
    expect(choices).not.toContain("Root (current)");
    const drawn = await treeOptions(picker);
    fireEvent.keyDown(picker, { key: "Escape" });
    expect(drawn).toEqual(["Headquarters", "Lab"]);
    // seeded from the stored parent's uuid (#627)
    expect(treeValue(picker)).toBe("Headquarters");
    await pickTree(picker, "Lab");
    expect(treeValue(picker)).toBe("Lab");
  });

  it("offers only the current-root placeholder when nothing matches the allowed set", async () => {
    await mount(`/web/locations/${uuidFor("lz-hq")}?tab=configure&edit=1`);
    const face = await screen.findByTestId("configure-face");
    const picker = await within(face).findByLabelText("Parent");
    // campus allows [root] only: no location is of type root, so the only
    // choice is the current-root placeholder.
    expect(await treeChoices(picker)).toEqual(["Root (current)"]);
  });

  it("sends the move by uuid on save and surfaces a refusal in place", async () => {
    const r = await mount(`/web/locations/${uuidFor("lz-b1")}?tab=configure&edit=1`, {
      over: {
        "PATCH /locations/{name}": (req: Req) => locationRows.find((l) => l.id === req.params.name) ?? {},
        "POST /locations/{name}:move": reply({ title: "Unprocessable Entity", detail: "a building cannot contain a campus" }, 422),
      },
    });
    const face = await screen.findByTestId("configure-face");
    await pickTree(await within(face).findByLabelText("Parent"), "Lab");
    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: /save/i }));
    await waitFor(() => {
      const move = r.server.callsTo("POST", `/locations/${uuidFor("lz-b1")}:move`)[0];
      expect(move, "the :move custom method").toBeTruthy();
      expect((move.body as { parent: string }).parent).toBe(uuidFor("lz-hq2"));
      // the refusal keeps edit mode and says why, in place
      expect(within(face).getByRole("alert").textContent).toContain("cannot contain");
    });
  });
});

// The face owns its edit slot and drafts, so another location under the same route
// must be another face: left alone, west would open already editing, holding
// hq's half-typed name under its own page (#854).
describe("moving to another location while editing (#854)", () => {
  it("resets the edit slot and the drafts instead of carrying hq's over", async () => {
    await mount(`/web/locations/${uuidFor("lz-hq")}?tab=configure&edit=1`);
    const face = await screen.findByTestId("configure-face");
    const name = (await within(face).findByDisplayValue("hq")) as HTMLInputElement;
    fireEvent.input(name, { target: { value: "hq-renamed" } });
    expect(within(screen.getByTestId("tab-rail")).getByRole("button", { name: /save/i })).toBeTruthy();

    window.history.pushState({}, "", `/web/locations/${uuidFor("lz-b1")}?tab=configure`);
    window.dispatchEvent(new PopStateEvent("popstate"));

    // The route changes a moment after the popstate, so wait for the new face, not the old one.
    const next = await waitFor(() => {
      const f = screen.getByTestId("configure-face");
      expect(f).not.toBe(face);
      return f;
    });
    await within(next).findByText("west");
    expect(within(screen.getByTestId("tab-rail")).queryByRole("button", { name: /save/i })).toBeNull();
    expect(within(screen.getByTestId("tab-rail")).getByRole("button", { name: "Edit" })).toBeTruthy();

    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: "Edit" }));
    const field = (await within(next).findByDisplayValue("west")) as HTMLInputElement;
    expect(field.value).toBe("west");
    expect(within(next).queryByDisplayValue("hq-renamed")).toBeNull();
  });
});

describe("the miss face (#800)", () => {
  it("an address matching no location renders the explicit miss, not a silent fallback", async () => {
    await mount("/web/locations/no-such-location");
    expect(await screen.findByText("You can't open this location. It may not exist, or you may not have access. If you think you should, ask an admin.")).toBeTruthy();
    expect(screen.queryByText("Contained systems")).toBeNull();
  });
});

// #782 on the workspace: the location-type catalog is a separate query that
// can answer after ?edit=1 opened the editor, and this select carries no
// placeholder option, so the fallback is not even empty: the browser picks the
// FIRST type, and a save in that window silently retypes the building as a
// campus. The parent picker's option pool also churns when the catalog lands
// (the allowed_parent_types filter arrives with it), so the chosen parent must
// survive that too. Delivered by hand between two assertions, never a race.
describe("a configure select takes its value when its catalog lands (#782)", () => {
  it("keeps the stored type and parent when the type catalog answers after edit opened", async () => {
    const { server } = await mount(`/web/locations/${uuidFor("lz-b1")}?tab=configure&edit=1`, { lateTypes: true });
    const face = await screen.findByTestId("configure-face");
    const typePicker = (await within(face).findByLabelText("Location type")) as HTMLSelectElement;
    expect(typePicker.options.length).toBe(0);
    const parentPicker = () => within(face).getByLabelText("Parent");
    expect(treeValue(parentPicker())).toBe("Headquarters");

    server.set("/location-types", { location_types: types });
    await revalidated();
    await server.settle();

    await waitFor(() => expect(typePicker.options.length).toBe(types.length));
    expect(typePicker.value).toBe("building");
    // The filter that arrived with the catalog narrowed the parent pool to
    // campuses; the stored parent is one, and stays chosen through the churn.
    await waitFor(async () => expect(await treeChoices(parentPicker())).toEqual(["Headquarters", "Lab"]));
    expect(treeValue(parentPicker())).toBe("Headquarters");
  });
});

describe("ambiguous name addresses (#853)", () => {
  it("a name-shaped address with two locations with same name shows ambiguous message", async () => {
    const ambigView: FleetView = {
      locations: [
        loc("lz-hq", "hq", "Headquarters", "campus", "", "degraded"),
        loc("lz-dup", "hq", "Headquarters Duplicate", "campus", "", "healthy"),
      ],
      systems: [],
    } as unknown as FleetView;
    await mount(`/web/locations/hq`, { fleet: ambigView, over: { "/locations": { locations: [] } } });
    await waitFor(() => {
      expect(screen.getByText(/More than one location/i)).toBeTruthy();
      expect(window.location.pathname).toBe(`/web/locations/hq`);
    });
  });
});

// The path starts at the top of the tree, not at the highest location the
// reader may open (#4029, ADR-3888).
describe("the locations above one, for a reader who may not open them (#4029)", () => {
  it("names each as plain text, then links the ones the reader may open", async () => {
    const floor = { ...loc("lz-floor", "floor-1", "Floor 1", "floor", "", "healthy"), above: [{ name: "hq", label: "Headquarters" }, { name: "west", label: "West Building" }] };
    await mount(`/web/locations/${uuidFor("lz-den")}`, { fleet: { locations: [floor, loc("lz-den", "den", "The Den", "room", "lz-floor", "healthy")], systems: [] } });
    const trail = await screen.findByTestId("breadcrumb");
    expect(trail.textContent).toBe("Explore/Headquarters/West Building/Floor 1");
    expect(within(trail).getAllByRole("link").map((a) => a.textContent)).toEqual(["Explore", "Floor 1"]);
  });
});

// A component in no system is a row of the location it sits in, as Explore
// draws it: without it the page of a store room said "Nothing here yet." (#4099).
describe("a location's loose components (#4099)", () => {
  const spare = (handle: string, label: string, at: string) => ({ id: uuidFor(handle), name: handle, label, location_id: uuidFor(at), system_count: 0 });
  // Boardroom A with a second system, and nothing beneath.
  const twoSystems = { ...view, systems: [...view.systems!, { id: uuidFor("lz-s-second"), name: "second", label: "Second", location: uuidFor("lz-room"), health: "healthy", dots: [] }] } as unknown as FleetView;
  const rows = () => within(screen.getByTestId("beneath")).getAllByRole("treeitem").map((r) => r.querySelector("[data-label]")?.textContent);

  it("lists the one component of a location that holds nothing else, and does not say there is nothing", async () => {
    await mount(`/web/locations/${uuidFor("lz-shed")}`, { over: { "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-shed")] } } });
    expect(rows()).toEqual(["Spare Display"]);
    expect(screen.queryByText("Nothing here yet.")).toBeNull();
  });

  it("lists it after the locations beneath, on a location that has systems too", async () => {
    await mount(`/web/locations/${uuidFor("lz-hq")}`, { over: { "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-hq")] } } });
    expect(rows()).toEqual(["The Shed", "The Yard", "Boardroom A", "Spare Display"]);
  });

  it("lists it under the system cards where there is no location beneath, and counts no systems there", async () => {
    await mount(`/web/locations/${uuidFor("lz-room")}`, { fleet: twoSystems, over: { "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-room")] } } });
    expect(rows()).toEqual(["Spare Display"]);
    expect(within(screen.getByTestId("beneath")).getByTestId("explore-counts").textContent).not.toMatch(/systems?/);
  });

  it("draws no outline under the system cards when there is nothing to put in it", async () => {
    await mount(`/web/locations/${uuidFor("lz-room")}`, { fleet: twoSystems });
    expect(screen.getByTestId("location-systems")).toBeTruthy();
    expect(screen.queryByTestId("beneath")).toBeNull();
  });

  it("is found by the outline's filter", async () => {
    const chips = encodeURIComponent(JSON.stringify([{ key: "name", op: "contains", values: ["spare"] }]));
    await mount(`/web/locations/${uuidFor("lz-shed")}?chips=${chips}`, { over: { "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-shed")] } } });
    expect(within(screen.getByRole("list", { name: "Matches" })).getAllByRole("listitem").map((r) => r.textContent).join()).toContain("Spare Display");
  });

  // The panel makes reads of its own, and only its opening is under test here.
  const gone = reply({ title: "Not Found", status: 404 }, 404);
  const panelReads: Table = Object.fromEntries(
    [
      "/property-types", "/auth/status", "/approvals", "/dependency-proposals", "/event-rules", "/calc-rules",
      ...["memberships", "reachability", "alarms", "properties", "metrics", "ports", "unmatched", "simulation", "dependencies", "relationships"].map((r) => `/components/{id}/${r}`),
      ...["glance", "event-rules", "calc-rules"].map((r) => `/views/components/{id}/${r}`),
    ].map((path) => [path, gone]),
  );

  it("opens the component's panel", async () => {
    await mount(`/web/locations/${uuidFor("lz-shed")}`, { over: { ...panelReads, "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-shed")] } } });
    fireEvent.click(within(screen.getByTestId("beneath")).getByRole("treeitem", { name: /Spare Display/ }));
    expect(await screen.findByRole("dialog")).toBeTruthy();
  });

  // The case that had no page at all: one system, no smaller location (#4114).
  it("lists and opens a component in no system on a location holding one system", async () => {
    await mount(`/web/locations/${uuidFor("lz-room")}`, { over: { ...panelReads, "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-room")] } } });
    expect(rows()).toEqual(["Spare Display"]);
    fireEvent.click(within(screen.getByTestId("beneath")).getByRole("treeitem", { name: /Spare Display/ }));
    expect(await screen.findByRole("dialog")).toBeTruthy();
  });

  it("tells a reader who may not read components nothing about it", async () => {
    const places: Me = { ...me, permissions: ["location:read", "system:read"], fleet_permissions: [] };
    const { server } = await mount(`/web/locations/${uuidFor("lz-shed")}`, { over: { "/auth/me": places, "/components": { components: [spare("lz-c-spare", "Spare Display", "lz-shed")] } } });
    expect(screen.queryByText("Spare Display")).toBeNull();
    expect(screen.queryByText("Nothing here yet.")).toBeNull();
    expect(server.callsTo("GET", "/components")).toHaveLength(0);
  });

  it("does not say there is nothing while the components could not be read", async () => {
    await mount(`/web/locations/${uuidFor("lz-shed")}`, { over: { "/components": reply({ title: "Bad Gateway", status: 502 }, 502) } });
    expect(screen.queryByText("Nothing here yet.")).toBeNull();
  });
});

// A component sits in the location it is placed in, whatever system it is in.
// The page listed only those in no system, and said "Nothing here yet." (#4115).
describe("a location's component whose system is elsewhere (#4115)", () => {
  const horn = { id: uuidFor("lz-c-horn"), name: "speaker-1", label: "Speaker", location_id: uuidFor("lz-shed"), system_id: uuidFor("lz-s-yard"), system: "yard-av", system_label: "Yard AV", system_count: 1 };
  const places: Me = { ...me, permissions: ["location:read", "component:read"], fleet_permissions: ["location:read", "component:read"] };
  const row = () => within(screen.getByTestId("beneath")).getByRole("treeitem", { name: /Speaker/ });

  it("lists it, says which system it is in, and does not say there is nothing", async () => {
    await mount(`/web/locations/${uuidFor("lz-shed")}`, { over: { "/components": { components: [horn] } } });
    expect(row().querySelector("[data-in-system]")?.textContent).toBe("in system Yard AV");
    expect(screen.queryByText("Nothing here yet.")).toBeNull();
  });

  it("says it in the filter's matches too", async () => {
    const chips = encodeURIComponent(JSON.stringify([{ key: "name", op: "contains", values: ["speaker"] }]));
    await mount(`/web/locations/${uuidFor("lz-shed")}?chips=${chips}`, { over: { "/components": { components: [horn] } } });
    expect(within(screen.getByRole("list", { name: "Matches" })).getByRole("listitem").querySelector("[data-in-system]")?.textContent).toBe("in system Yard AV");
  });

  it("names a system the reader may not open as plain text, with no link", async () => {
    const hidden = { ...horn, system_id: undefined };
    await mount(`/web/locations/${uuidFor("lz-shed")}`, { fleet: { ...view, systems: [] } as unknown as FleetView, over: { "/auth/me": places, "/components": { components: [hidden] } } });
    expect(row().querySelector("[data-in-system]")?.textContent).toBe("in system Yard AV");
    expect(row().querySelector("a")).toBeNull();
  });
});

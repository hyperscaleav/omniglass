import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "../testing/render";
import { useLocation } from "@solidjs/router";
import Home from "./Home";
import { type PlatformView } from "../lib/platformhealth";
import { type FleetView } from "../lib/fleet";
import { OUTPOST_DOWN_AFTER_MS, type Outpost } from "../lib/outposts";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { serve, reply } from "../testing/server";

// Home's Platform tile (#1644): the platform system's health and how many
// outposts are not up, opening Platform health, and shown only to a caller who
// can read outposts (the page's own door).
const readAt = "2026-11-09T12:00:00Z";
const ago = (ms: number) => new Date(Date.parse(readAt) - ms).toISOString();
const view: PlatformView = {
  read_at: readAt,
  lab: false,
  figures_read: true,
  system: { id: uuidFor("platform"), name: "omniglass-platform", health: "degraded" },
  servers: [],
  groups: [],
  loss_hops: ["outpost"],
  outposts: [
    { name: "edge-a", label: "", enrolled: true, last_heartbeat_at: ago(1000) },
    { name: "edge-b", label: "", enrolled: true, last_heartbeat_at: ago(OUTPOST_DOWN_AFTER_MS + 1) },
    { name: "edge-c", label: "", enrolled: false },
  ],
};
// meWith is a user whose grants are fleet-wide; scopedWith one whose grants
// reach only some locations, so none of its permissions is fleet-wide.
const meWith = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, person: { username: "ada" }, permissions, fleet_permissions: permissions, grants: [] });
const scopedWith = (permissions: string[]): Me => ({ ...meWith(permissions), fleet_permissions: [] });

const fleet = (openAlarms?: number): FleetView => ({
  locations: [],
  systems: ["hq-huddle", "depot-huddle", "lab-rack"].map((name) => ({ id: uuidFor(name), name, label: "", health: "healthy", dots: [] })),
  ...(openAlarms === undefined ? {} : { open_alarms: openAlarms }),
});
const outpostRows: Outpost[] = ["edge-a", "edge-b"].map((name) => ({ name, enrolled: true, tags: {} }));

// A refused platform view (null) mounts on the production retry default, so
// only the tile's own retry policy can surface the refusal promptly.
let extraSystems: { id: string; name: string; system_type: string }[] = [];
// A held /systems answer: while set, mount does not wait for the page to settle.
let systemsGate: Promise<void> | null = null;
async function mount(me: Me, platform: PlatformView | null = view, fleetData: FleetView | null = fleet(4)) {
  const server = serve({
    "/auth/me": me,
    "/locations": { locations: [] },
    "/outposts": { outposts: outpostRows },
    "/systems": async () => {
      if (systemsGate) await systemsGate;
      return { systems: extraSystems, total: extraSystems.length };
    },
    "/views/fleet": fleetData ?? reply({ title: "Boom", status: 500 }, 500),
    "/views/platform": platform ?? reply({ title: "Forbidden", status: 403, detail: "forbidden" }, 403),
  });
  let path = () => "";
  let search = () => "";
  const Probe = () => {
    const loc = useLocation();
    path = () => loc.pathname;
    search = () => loc.search;
    return <Home />;
  };
  render(() => <Probe />);
  if (!systemsGate) await server.settle();
  return { server, path: () => path(), search: () => search() };
}

afterEach(() => {
  window.history.pushState({}, "", "/");
});

describe("Home Platform tile", () => {
  it("shows the platform health and the outposts not up, and opens Platform health", async () => {
    const { path } = await mount(meWith(["outpost:read", "platform:read", "system:read"]));
    const tile = screen.getByTestId("home-platform");
    expect(tile).toHaveTextContent("degraded");
    expect(tile).toHaveTextContent("2 outposts not up");
    fireEvent.click(tile);
    await waitFor(() => expect(path()).toBe("/platform"));
  });

  it("is absent for a caller without outpost:read", async () => {
    await mount(meWith(["location:read"]));
    expect(screen.queryByTestId("home-platform")).toBeNull();
    expect(screen.queryByText("Outposts")).toBeNull();
  });

  // outpost:read held only for some locations is refused by the view: the tile says
  // which read it needs rather than reading the platform forever.
  it("on a refusal reads that it needs a fleet-wide platform read", async () => {
    await mount(meWith(["outpost:read", "platform:read"]), null);
    const tile = screen.getByTestId("home-platform");
    await waitFor(() => expect(tile).toHaveTextContent("needs a fleet-wide platform read"));
    expect(tile).not.toHaveTextContent("reading the platform");
  });
});

// The count tiles (#983): Open alarms, Systems and Outposts read the scoped
// counts the console already has, and a tile that cannot say so reads an honest
// state, never a dash under "collection pending".
describe("Home count tiles", () => {
  it("show the seeded counts and none reads as collection pending", async () => {
    await mount(meWith(["location:read", "outpost:read", "system:read"]));
    await waitFor(() => expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("4"));
    expect(screen.getByTestId("home-systems")).toHaveTextContent("3");
    expect(screen.getByTestId("home-outposts")).toHaveTextContent("2");
    expect(screen.queryByText(/collection pending/)).toBeNull();
  });

  // The outposts list is fleet-wide (#3449): the server refuses it to an
  // outpost read that reaches only some locations, so the home page neither
  // asks for it nor shows the tile.
  it("leaves out the Outposts tile, and its request, for a location-scoped outpost read", async () => {
    const { server } = await mount(scopedWith(["location:read", "outpost:read", "system:read"]));
    await waitFor(() => expect(screen.getByTestId("home-systems")).toHaveTextContent("3"));
    expect(screen.queryByTestId("home-outposts")).toBeNull();
    expect(server.calls.filter((c) => c.path.includes("/outposts"))).toEqual([]);
  });

  // The platform system has its own tile and Explore leaves it out, so the
  // two pages must count the same set (#3575).
  it("leaves the platform system out of the Systems count, as Explore does", async () => {
    const f = fleet(0);
    f.systems = [...(f.systems ?? []), { id: uuidFor("platform"), name: "platform", label: "", health: "healthy", dots: [] }];
    extraSystems = [{ id: uuidFor("platform"), name: "platform", system_type: "platform" }];
    try {
      await mount(meWith(["location:read", "system:read"]), view, f);
      await waitFor(() => expect(screen.getByTestId("home-systems")).toHaveTextContent("3"));
      expect(screen.getByTestId("home-systems")).not.toHaveTextContent("4");
    } finally {
      extraSystems = [];
    }
  });

  // The count must not read 4 and then fall to 3: until the systems list
  // answers, the tile shows no number.
  it("shows no Systems count until the systems list has answered", async () => {
    const f = fleet(0);
    f.systems = [...(f.systems ?? []), { id: uuidFor("platform"), name: "platform", label: "", health: "healthy", dots: [] }];
    extraSystems = [{ id: uuidFor("platform"), name: "platform", system_type: "platform" }];
    let release!: () => void;
    systemsGate = new Promise<void>((r) => (release = r));
    try {
      const { server } = await mount(meWith(["location:read", "system:read"]), view, f);
      await waitFor(() => expect(server.calls.some((c) => c.path.includes("/views/fleet"))).toBe(true));
      await new Promise((r) => setTimeout(r, 50));
      expect(screen.getByTestId("home-systems")).not.toHaveTextContent(/[34]/);
      release();
      await waitFor(() => expect(screen.getByTestId("home-systems")).toHaveTextContent("3"));
    } finally {
      release();
      systemsGate = null;
      extraSystems = [];
    }
  });

  // Explore leaves the platform system out, so the tile's link matches its count.
  it("opens the Systems and Outposts lists on click", async () => {
    const { path } = await mount(meWith(["location:read", "outpost:read"]));
    fireEvent.click(await screen.findByRole("button", { name: /Systems/ }));
    await waitFor(() => expect(path()).toBe("/explore"));
    fireEvent.click(await screen.findByRole("button", { name: /Outposts/ }));
    await waitFor(() => expect(path()).toBe("/outposts"));
  });

  // The alarm queue is live (#2333), so the tile opens it.
  it("opens the alarm queue from the Open alarms tile", async () => {
    const { path } = await mount(meWith(["location:read"]));
    await waitFor(() => expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("4"));
    fireEvent.click(screen.getByTestId("home-open-alarms"));
    await waitFor(() => expect(path()).toBe("/alarms"));
  });

  it("says why the alarm count is missing when the view carries none", async () => {
    await mount(meWith(["location:read"]), view, fleet());
    await waitFor(() => expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("needs a component read"));
    expect(screen.getByTestId("home-open-alarms")).not.toHaveTextContent("0");
  });

  it("reads an error, not a dash, when the fleet view cannot be read", async () => {
    await mount(meWith(["location:read"]), view, null);
    await waitFor(() => expect(screen.getByTestId("home-systems")).toHaveTextContent("could not be read"));
    expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("could not be read");
  });
});

// #2438: the Need attention card says what Explore's chip says, from the same
// pure count, and opens Explore with that chip pressed.
describe("Home Need attention card", () => {
  const troubled: FleetView = {
    locations: [],
    systems: [
      { id: uuidFor("a"), name: "a", label: "", health: "outage", dots: [{ component: uuidFor("c1"), name: "c1", health: "outage", primary: true, shared: false }, { component: uuidFor("c2"), name: "c2", health: "healthy", primary: true, shared: false }] },
      { id: uuidFor("b"), name: "b", label: "", health: "degraded", dots: [{ component: uuidFor("c1"), name: "c1", health: "outage", primary: true, shared: true }, { component: uuidFor("c3"), name: "c3", health: "degraded", primary: true, shared: false }] },
      { id: uuidFor("c"), name: "c", label: "", health: "healthy", dots: [] },
    ],
  } as unknown as FleetView;

  it("names the systems and components that need attention, a shared component once", async () => {
    await mount(meWith(["outpost:read", "system:read", "component:read"]), view, troubled);
    const card = screen.getByTestId("home-attention");
    expect(card).toHaveTextContent("2 systems, 2 components need attention");
  });

  // The fleet view lists only what the person may read (#4101).
  const calm = { locations: [], systems: [{ id: uuidFor("calm"), name: "calm", label: "", health: "healthy", dots: [] }] } as unknown as FleetView;
  it("says nothing needs attention to a person who may read every system and component", async () => {
    await mount(meWith(["system:read", "component:read"]), view, calm);
    expect(screen.getByTestId("home-attention")).toHaveTextContent("Nothing needs attention");
    expect(screen.getByTestId("home-attention")).not.toHaveTextContent("in your scope");
  });

  it.each([
    ["no system or component", []],
    ["every system but not every component", ["system:read"]],
    ["every component but not every system", ["component:read"]],
  ])("keeps the words to their scope for a person who reads %s fleet-wide", async (_what, fleetPerms) => {
    await mount({ ...meWith(["system:read", "component:read"]), fleet_permissions: fleetPerms }, view, calm);
    expect(screen.getByTestId("home-attention")).toHaveTextContent("Nothing needs attention in your scope");
  });

  it.each([
    ["no system or component", []],
    ["every system but not every component", ["system:read"]],
  ])("gives no number to a person who reads %s fleet-wide (#4100)", async (_what, fleetPerms) => {
    await mount({ ...meWith(["system:read", "component:read"]), fleet_permissions: fleetPerms }, view, troubled);
    const card = screen.getByTestId("home-attention");
    expect(card).toHaveTextContent("Something needs attention in your scope");
    expect(card.textContent).not.toMatch(/\d/);
  });

  it("opens Explore with the attention chip pressed", async () => {
    const { path, search } = await mount(meWith(["outpost:read"]), view, troubled);
    fireEvent.click(screen.getByTestId("home-attention"));
    await waitFor(() => expect(path()).toBe("/explore"));
    expect(JSON.parse(new URLSearchParams(search()).get("chips")!)).toEqual([{ key: "health", op: "eq", values: ["outage", "degraded"] }]);
  });
});

import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "../testing/render";
import { Router, Route, useLocation } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Home from "./Home";
import { PLATFORM_VIEW_KEY, type PlatformView } from "../lib/platformhealth";
import { LOCATIONS_KEY } from "../lib/locations";
import { FLEET_VIEW_KEY, type FleetView } from "../lib/fleet";
import { OUTPOST_DOWN_AFTER_MS, OUTPOSTS_KEY, type Outpost } from "../lib/outposts";
import { ME_KEY, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";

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
function mount(me: Me, platform: PlatformView | null = view, fleetData: FleetView | null = fleet(4)) {
  const qc = new QueryClient({ defaultOptions: { queries: platform ? { staleTime: Infinity, retry: false } : { staleTime: Infinity } } });
  qc.setQueryData([...ME_KEY], me);
  qc.setQueryData([...LOCATIONS_KEY], []);
  qc.setQueryData([...OUTPOSTS_KEY], outpostRows);
  if (fleetData) qc.setQueryData([...FLEET_VIEW_KEY], fleetData);
  if (platform) qc.setQueryData([...PLATFORM_VIEW_KEY], platform);
  let path = () => "";
  let search = () => "";
  const Probe = () => {
    const loc = useLocation();
    path = () => loc.pathname;
    search = () => loc.search;
    return <Home />;
  };
  render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={Probe} />
      </Router>
    </QueryClientProvider>
  ));
  return { path: () => path(), search: () => search() };
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  window.history.pushState({}, "", "/");
});

describe("Home Platform tile", () => {
  it("shows the platform health and the outposts not up, and opens Platform health", async () => {
    const { path } = mount(meWith(["outpost:read", "platform:read", "system:read"]));
    const tile = screen.getByTestId("home-platform");
    expect(tile).toHaveTextContent("degraded");
    expect(tile).toHaveTextContent("2 outposts not up");
    fireEvent.click(tile);
    await waitFor(() => expect(path()).toBe("/platform"));
  });

  it("is absent for a caller without outpost:read", () => {
    mount(meWith(["location:read"]));
    expect(screen.queryByTestId("home-platform")).toBeNull();
    expect(screen.queryByText("Outposts")).toBeNull();
  });

  // outpost:read held only for some locations is refused by the view: the tile says
  // which read it needs rather than reading the platform forever.
  it("on a refusal reads that it needs a fleet-wide platform read", async () => {
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const url = input instanceof Request ? input.url : String(input);
      const refused = url.includes("/views/platform");
      return Promise.resolve(new Response(refused ? JSON.stringify({ title: "Forbidden", status: 403, detail: "forbidden" }) : "[]", {
        status: refused ? 403 : 200,
        headers: { "content-type": "application/json" },
      }));
    }));
    mount(meWith(["outpost:read", "platform:read"]), null);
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
    mount(meWith(["location:read", "outpost:read", "system:read"]));
    await waitFor(() => expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("4"));
    expect(screen.getByTestId("home-systems")).toHaveTextContent("3");
    expect(screen.getByTestId("home-outposts")).toHaveTextContent("2");
    expect(screen.queryByText(/collection pending/)).toBeNull();
  });

  // The outposts list is fleet-wide (#3449): the server refuses it to an
  // outpost read that reaches only some locations, so the home page neither
  // asks for it nor shows the tile.
  it("leaves out the Outposts tile, and its request, for a location-scoped outpost read", async () => {
    const fetched: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      fetched.push(input instanceof Request ? input.url : String(input));
      return Promise.resolve(new Response("{}", { status: 200, headers: { "content-type": "application/json" } }));
    }));
    mount(scopedWith(["location:read", "outpost:read", "system:read"]));
    await waitFor(() => expect(screen.getByTestId("home-systems")).toHaveTextContent("3"));
    expect(screen.queryByTestId("home-outposts")).toBeNull();
    expect(fetched.filter((u) => u.includes("/outposts"))).toEqual([]);
  });

  it("opens the Systems and Outposts lists on click", async () => {
    const { path } = mount(meWith(["location:read", "outpost:read"]));
    fireEvent.click(await screen.findByRole("button", { name: /Systems/ }));
    await waitFor(() => expect(path()).toBe("/systems"));
    fireEvent.click(await screen.findByRole("button", { name: /Outposts/ }));
    await waitFor(() => expect(path()).toBe("/outposts"));
  });

  // The alarm queue is live (#2333), so the tile opens it.
  it("opens the alarm queue from the Open alarms tile", async () => {
    const { path } = mount(meWith(["location:read"]));
    await waitFor(() => expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("4"));
    fireEvent.click(screen.getByTestId("home-open-alarms"));
    await waitFor(() => expect(path()).toBe("/alarms"));
  });

  it("says why the alarm count is missing when the view carries none", async () => {
    mount(meWith(["location:read"]), view, fleet());
    await waitFor(() => expect(screen.getByTestId("home-open-alarms")).toHaveTextContent("needs a component read"));
    expect(screen.getByTestId("home-open-alarms")).not.toHaveTextContent("0");
  });

  it("reads an error, not a dash, when the fleet view cannot be read", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(new Response(JSON.stringify({ title: "Boom", status: 500 }), {
      status: 500,
      headers: { "content-type": "application/json" },
    }))));
    mount(meWith(["location:read"]), view, null);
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
      { id: uuidFor("b"), name: "b", label: "", health: "degraded", dots: [{ component: uuidFor("c1"), name: "c1", health: "outage", primary: true, shared: true }, { component: uuidFor("c3"), name: "c3", health: "incomplete", primary: true, shared: false }] },
      { id: uuidFor("c"), name: "c", label: "", health: "healthy", dots: [] },
    ],
  } as unknown as FleetView;

  it("names the systems and components that need attention, a shared component once", () => {
    mount(meWith(["outpost:read"]), view, troubled);
    const card = screen.getByTestId("home-attention");
    expect(card).toHaveTextContent("2 systems, 2 components need attention");
  });

  it("opens Explore with the attention chip pressed", async () => {
    const { path, search } = mount(meWith(["outpost:read"]), view, troubled);
    fireEvent.click(screen.getByTestId("home-attention"));
    await waitFor(() => expect(path()).toBe("/explore"));
    expect(JSON.parse(new URLSearchParams(search()).get("chips")!)).toEqual([{ key: "health", op: "eq", values: ["outage", "degraded", "incomplete"] }]);
  });
});

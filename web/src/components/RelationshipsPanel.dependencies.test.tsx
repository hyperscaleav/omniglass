import { describe, it, expect } from "vitest";
import { tipOf } from "../test-tip";
import { render, fireEvent, waitFor, within, screen } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import { type Dependencies, type Dependency, type Proposal } from "../lib/dependencies";
import { type Component as Comp } from "../lib/components";
import { type FleetView } from "../lib/fleet";
import { uuidFor } from "../lib/testids";
import { createRelationshipFilter } from "../lib/relationship_filter";
import { serve, reply, type Table } from "../testing/server";

// The dependencies on a component's Relationships tab (#2428, #4036), and the ones
// discovery proposes: the trio is the seeded one, a bar with one upstream (the power
// conditioner) and two components that need it (the touch panel and the display). A
// fake server answers the reads from a small state; a write changes that state, so
// the refetch answers with the server's state after and a test sees the list move
// as an operator does.
const BAR = uuidFor("bar-a");
const PDU = uuidFor("power-1");
const PANEL = uuidFor("panel-1");
const DISPLAY = uuidFor("display-1");
const SWITCH = uuidFor("switch-1");
const now = Date.now();

const edge = (component: string, upstream: string, kind: Dependency["kind"], outlet?: string): Dependency => ({
  component,
  component_id: uuidFor(component),
  upstream,
  upstream_id: uuidFor(upstream),
  kind,
  outlet,
  created_at: new Date(now).toISOString(),
});

const trio: Dependencies = {
  component: "bar-a",
  upstreams: [edge("bar-a", "power-1", "power", "1")],
  dependents: [edge("panel-1", "bar-a", "host"), edge("display-1", "bar-a", "path"), edge("panel-1", "bar-a", "path")],
  hidden: 0,
};

const comps: Comp[] = [
  { id: BAR, name: "bar-a", label: "Video bar A", system_count: 1, actions: ["update"] },
  { id: PDU, name: "power-1", label: "Power conditioner", system_count: 0, actions: ["update"] },
  { id: PANEL, name: "panel-1", label: "Touch panel", system_count: 1, actions: ["update"] },
  { id: DISPLAY, name: "display-1", label: "Room display", system_count: 1, actions: ["update"] },
  { id: SWITCH, name: "switch-1", label: "Core switch", system_count: 0, actions: ["update"] },
];

const fleet = {
  locations: [],
  systems: [
    {
      id: uuidFor("sys"),
      name: "boardroom-a",
      health: "degraded",
      dots: [
        { component: BAR, health: "healthy" },
        { component: PANEL, health: "degraded" },
        { component: DISPLAY, health: "outage" },
      ],
    },
  ],
} as unknown as FleetView;

type State = { deps: Dependencies; proposals: Proposal[] };

async function mount(opts: { deps?: Dependencies; fleet?: string[]; canUpdate?: boolean; canDecide?: boolean; holdBy?: string; holder?: { component?: string; component_label?: string }; proposals?: Proposal[]; routes?: (state: State) => Table } = {}) {
  const state: State = { deps: opts.deps ?? trio, proposals: opts.proposals ?? [] };
  const server = serve({
    "/components/{name}/dependencies": () => state.deps,
    "/dependency-proposals": () => ({ proposals: state.proposals }),
    "/components": { components: comps },
    "/components/{name}/relationships": { relationships: [] },
    "/systems": { systems: [] },
    "/locations": { locations: [] },
    "/approvals": { approvals: [] },
    "/components/{name}/unmatched": { component: "bar-a", records: [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    "/auth/me": { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: opts.fleet ?? [">"], grants: [] },
    "/views/fleet": fleet,
    "/components:health": { components: [] },
    "/components/{name}/reachability": {
      component: "bar-a",
      endpoints: opts.holdBy !== undefined ? [{ endpoint: "tcp", gate_reasons: [{ kind: "upstream", source: opts.holdBy, since: new Date(now).toISOString(), ...(opts.holder ?? { component: "power-1" }) }] }] : [],
    },
    ...opts.routes?.(state),
  });
  const Tab = () => {
    const filter = createRelationshipFilter("page", () => {});
    return <RelationshipsPanel kind="component" id={BAR} canUpdate={opts.canUpdate ?? true} canDecide={opts.canDecide ?? opts.canUpdate ?? true} host="page" filter={filter} />;
  };
  const result = render(() => <Tab />);
  await server.settle();
  return { ...result, server, state };
}

type Mounted = Awaited<ReturnType<typeof mount>>;
// What an element reads on a wide page: jsdom has no layout, so the line a narrow
// one puts under the name is left out.
const flat = (el: Element) => {
  const wide = el.cloneNode(true) as Element;
  for (const x of wide.querySelectorAll("[data-testid=under]")) x.remove();
  return wide.textContent!.replace(/\s+/g, " ").trim();
};
const rows = (q: Mounted) => [...q.container.querySelectorAll<HTMLElement>("[role=row][data-key]")];
const cell = (el: Element, col: string) => el.querySelectorAll<HTMLElement>("[role=gridcell]")[[...el.closest("[role=treegrid]")!.querySelectorAll("[role=columnheader]")].map(flat).indexOf(col)]!;
// The row of one component, by its name and how it is joined.
const lineOf = (q: Mounted, name: string, how: RegExp) => rows(q).find((r) => flat(cell(r, "Name")).startsWith(name) && how.test(flat(cell(r, "Relationship"))))!;
const rowOf = (q: Mounted, name: string, how: RegExp) => within(lineOf(q, name, how));
const open = async (q: Mounted, name: string, how: RegExp, panel = "dependency-panel") => {
  fireEvent.click(lineOf(q, name, how));
  return await screen.findByTestId(panel);
};
const inPanel = (name: string | RegExp) => within(screen.getByRole("dialog")).getByRole("button", { name });
const add = (q: Mounted) => q.getByRole("button", { name: "Add relationship" }) as HTMLButtonElement;

describe("the dependencies on a Relationships tab", () => {
  it("lists what it relies on and then what relies on it, a row for each way, with how each one is", async () => {
    const q = await mount();
    expect(rows(q).map((r) => ["Name", "Relationship", "Status"].map((c) => flat(cell(r, c))))).toEqual([
      ["Power conditioner", "power from, outlet 1", ""],
      ["Room display", "path for", "outage"],
      ["Touch panel", "hosts", "degraded"],
      ["Touch panel", "path for", "degraded"],
    ]);
    // Nothing here has a place or a record.
    expect(q.getAllByRole("columnheader").map(flat)).toEqual(["Name", "Relationship", "Status"]);
  });

  it("states what the dependency is in the panel, keeps what it means on the (i), and links the other's page", async () => {
    const q = await mount();
    const panel = await open(q, "Room display", /path for/);
    expect(flat(panel)).toBe("Relationshippath forStatusoutage");
    expect(await tipOf(within(panel).getByRole("button", { name: "More about Relationship" }))).toContain("It is reached through this component, at that port.");
    expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${DISPLAY}?tab=relationships`);
  });

  it("finds a row by the words for how it is joined", async () => {
    const dependents = Array.from({ length: 6 }, (_, i) => edge(`amp-${i}`, "bar-a", "signal"));
    const q = await mount({ deps: { ...trio, dependents } });
    fireEvent.input(q.getByRole("combobox"), { target: { value: "power from" } });
    expect(rows(q).map((r) => flat(cell(r, "Name")))).toEqual(["Power conditioner"]);
  });

  it("keeps the rows it could read when the other read failed, and reads that one again on Retry", async () => {
    let fail = true;
    const q = await mount({ routes: () => ({ "/components/{name}/relationships": () => (fail ? reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) : { relationships: [] }) }) });
    expect(rows(q)).toHaveLength(4);
    expect(q.getByRole("alert").textContent).toContain("Could not read its relationships");
    fail = false;
    fireEvent.click(q.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(q.queryByRole("alert")).toBeNull());
    expect(rows(q)).toHaveLength(4);
  });

  it("marks the upstream that is holding this component right now, and says so in its panel", async () => {
    const q = await mount({ holdBy: PDU });
    expect(rowOf(q, "Power conditioner", /power/).getByTestId("dep-holding")).toBeTruthy();
    expect(q.getAllByTestId("dep-holding")).toHaveLength(1);
    const panel = await open(q, "Power conditioner", /power/);
    expect(flat(panel)).toContain("holding this");
    expect(await tipOf(within(panel).getByRole("button", { name: "More about holding this" }))).toBe("It does not answer, so this component's endpoints wait until it does.");
  });

  it("names a holder further up the chain that is not a direct upstream", async () => {
    const q = await mount({ holdBy: SWITCH });
    expect(q.queryByTestId("dep-holding")).toBeNull();
    const note = q.getByTestId("dep-held-through");
    expect(within(note).getByRole("link", { name: "Core switch" }).getAttribute("href")).toBe(`/components/${SWITCH}?tab=relationships`);
  });

  it("names the holder as plain text when the reader cannot open it (#3869)", async () => {
    const q = await mount({ holdBy: "", holder: { component: "core-1", component_label: "Core Switch" } });
    const note = q.getByTestId("dep-held-through");
    expect(note.textContent).toContain("Held through Core Switch");
    expect(within(note).queryByRole("link")).toBeNull();
  });

  it("says a deleted component holds it when the holder has no name left", async () => {
    const q = await mount({ holdBy: "", holder: {} });
    expect(q.getByTestId("dep-held-through").textContent).toContain("Held through a deleted component");
  });

  it("shows no hold when nothing gates it", async () => {
    const q = await mount();
    expect(q.queryByTestId("dep-holding")).toBeNull();
  });

  it("counts edges the caller cannot read, never naming them", async () => {
    const q = await mount({ deps: { ...trio, hidden: 3 } });
    expect(q.getByText("and 3 more you cannot see")).toBeTruthy();
  });

  it("does not say it has none when an edge is hidden", async () => {
    const q = await mount({ deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 1 } });
    expect(q.getByTestId("dep-hidden").textContent).toBe("1 more you cannot see");
    expect(q.queryByText(/No relationships/)).toBeNull();
  });

  // Any other relationship out of the reader's reach is left out and not counted.
  it.each([
    ["every component and system", ["component:read", "system:read"], "No relationships."],
    ["every component, but not every system", ["component:read"], "No relationships you can see."],
    ["neither", [], "No relationships you can see."],
  ])("says there are none only to a reader of them all: %s", async (_who, fleet, says) => {
    const q = await mount({ canUpdate: false, fleet, deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.container.textContent).toBe(says);
  });

  it("is read-only for a viewer: no add, no remove", async () => {
    const q = await mount({ canUpdate: false });
    expect(q.queryByRole("button", { name: "Add relationship" })).toBeNull();
    await open(q, "Power conditioner", /power/);
    expect(screen.queryByRole("button", { name: /^Remove / })).toBeNull();
  });

  it("says there are none to a viewer when the component has none", async () => {
    const q = await mount({ canUpdate: false, deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.container.textContent).toBe("No relationships.");
  });

  it("is only a way to add one when it has none, and keeps the form in its place", async () => {
    const q = await mount({ deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.container.textContent).toBe("No relationships.Add relationship");
    fireEvent.click(add(q));
    expect(within(q.getByTestId("relationships")).getByTestId("relationship-form")).toBeTruthy();
    fireEvent.click(q.getByRole("button", { name: "Cancel" }));
    expect(q.queryByTestId("relationships")).toBeNull();
  });

  it("has one Add relationship at a time, opens on how the two are joined, and gives the focus back", async () => {
    const q = await mount();
    fireEvent.click(add(q));
    expect(q.getByTestId("relationship-form").contains(add(q))).toBe(true);
    const how = q.getByLabelText("Relationship") as HTMLSelectElement;
    await waitFor(() => expect(document.activeElement).toBe(how));
    expect([...how.options].map((o) => o.textContent)).toEqual(["power from", "hosted by", "path through", "signal from"]);
    fireEvent.click(q.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(document.activeElement).toBe(add(q)));
  });

  it("filters the picker and never offers the component itself", async () => {
    const q = await mount();
    fireEvent.click(add(q));
    const picker = q.getByLabelText("Component") as HTMLSelectElement;
    const names = () => Array.from(picker.options).map((o) => o.textContent);
    expect(names()).not.toContain("Video bar A");
    expect(names()).toContain("Core switch");
    fireEvent.input(q.getByLabelText("Filter components"), { target: { value: "switch" } });
    expect(names().filter((n) => n && !n.startsWith("Pick"))).toEqual(["Core switch"]);
  });

  it("adds a dependency, sends the kind and outlet, and the list gains the row", async () => {
    const q = await mount({
      routes: (state) => ({
        "POST /components/{name}/dependencies": () => {
          state.deps = { ...trio, upstreams: [...trio.upstreams!, edge("bar-a", "switch-1", "path")] };
          return reply(edge("bar-a", "switch-1", "path"), 201);
        },
      }),
    });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "path" } });
    // A path edge has no outlet.
    expect(q.queryByLabelText("Outlet")).toBeNull();
    fireEvent.click(add(q));
    const posts = () => q.server.callsTo("POST", `/components/${BAR}/dependencies`);
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(posts()[0].body).toEqual({ upstream: SWITCH, kind: "path" });
    await waitFor(() => expect(lineOf(q, "Core switch", /^path through$/)).toBeTruthy());
    expect(q.queryByTestId("relationship-form")).toBeNull();
  });

  it("holds Add until a power edge names its outlet", async () => {
    const q = await mount();
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    const submit = add(q);
    expect(submit.disabled).toBe(true);
    fireEvent.input(q.getByLabelText("Outlet"), { target: { value: "4" } });
    expect(submit.disabled).toBe(false);
  });

  it("shows the server's refusal of a cycle in place and keeps the form open", async () => {
    const q = await mount({
      routes: () => ({
        "POST /components/{name}/dependencies": reply({ status: 422, title: "Unprocessable Entity", detail: "the upstream already depends on this component through edges of this kind, so this edge would close a cycle" }, 422),
      }),
    });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: PANEL } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "host" } });
    fireEvent.click(add(q));
    const alert = await q.findByRole("alert");
    expect(alert.textContent).toContain("would close a cycle");
    expect(q.getByTestId("relationship-form")).toBeTruthy();
  });

  it("removes an upstream after a confirm, and the list loses the row", async () => {
    const q = await mount({
      routes: (state) => ({
        "DELETE /components/{name}/dependencies/{kind}/{upstream}": () => {
          state.deps = { ...trio, upstreams: [] };
          return reply(null, 204);
        },
      }),
    });
    await open(q, "Power conditioner", /power/);
    fireEvent.click(inPanel("Remove Power conditioner"));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/stops being a power upstream/)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(q.server.callsTo("DELETE", `/components/${BAR}/dependencies/power/${PDU}`)).toHaveLength(1));
    await waitFor(() => expect(rows(q)).toHaveLength(3));
    expect(screen.queryByTestId("dependency-panel")).toBeNull();
  });

  it("removes nothing when the confirm is cancelled", async () => {
    const q = await mount();
    await open(q, "Power conditioner", /power/);
    fireEvent.click(inPanel("Remove Power conditioner"));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(q.server.calls.filter((c) => c.method !== "GET")).toHaveLength(0);
    expect(rows(q)).toHaveLength(4);
  });

  it("shows a refused remove in the confirm and keeps the row", async () => {
    const q = await mount({
      routes: () => ({
        "DELETE /components/{name}/dependencies/{kind}/{upstream}": reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403),
      }),
    });
    await open(q, "Power conditioner", /power/);
    fireEvent.click(inPanel("Remove Power conditioner"));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(within(dialog).getByRole("alert").textContent).toContain("Not allowed: outside your component:update scope"));
    expect(rows(q)).toHaveLength(4);
  });

  it("offers no remove on what relies on it: that one is the other component's own", async () => {
    const q = await mount();
    await open(q, "Room display", /path for/);
    expect(screen.queryByRole("button", { name: /^Remove / })).toBeNull();
  });

  // A signal edge (#3099): the component's function depends on the upstream,
  // and the edge names the role of what flows.
  it("shows a signal edge with its role", async () => {
    const up = { ...edge("bar-a", "switch-1", "signal"), role: "media" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    expect(lineOf(q, "Core switch", /^signal from, media$/)).toBeTruthy();
  });

  it("adds a signal edge naming its role, and offers neither outlet nor port", async () => {
    const q = await mount({
      routes: () => ({ "POST /components/{name}/dependencies": reply({ ...edge("bar-a", "switch-1", "signal"), role: "audio" }, 201) }),
    });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "signal" } });
    expect(q.queryByLabelText("Outlet")).toBeNull();
    expect(q.queryByLabelText("Port")).toBeNull();
    fireEvent.change(q.getByLabelText("Signal role"), { target: { value: "audio" } });
    fireEvent.click(add(q));
    await waitFor(() => expect(q.server.callsTo("POST", `/components/${BAR}/dependencies`)[0]?.body).toEqual({ upstream: SWITCH, kind: "signal", role: "audio" }));
  });

  // A switch port (#2875): a path edge names the port the component is
  // plugged into, and a port the switch reports down explains it.
  it("shows the port of a path edge, and marks a port the switch reports down", async () => {
    const up = { ...edge("bar-a", "switch-1", "path"), port: "ge3", port_state: "down" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    expect(rowOf(q, "Core switch", /^path through, port ge3$/).getByTestId("dep-port-down")).toBeTruthy();
    const panel = await open(q, "Core switch", /^path through/);
    expect(flat(panel)).toContain("Portge3port down");
    expect(await tipOf(within(panel).getByRole("button", { name: "More about port down" }))).toContain("Core switch reports it down");
  });

  it("marks no port down while the switch reports it up", async () => {
    const up = { ...edge("bar-a", "switch-1", "path"), port: "ge3", port_state: "up" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    expect(q.queryByTestId("dep-port-down")).toBeNull();
    expect(q.queryByTestId("dep-port-unknown")).toBeNull();
  });

  it("says so when the switch reports no link on the named port, so a mistyped port is visible", async () => {
    const up = { ...edge("bar-a", "switch-1", "path"), port: "Ge3", port_state: "unknown" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    expect(q.queryByTestId("dep-port-down")).toBeNull();
    expect(rowOf(q, "Core switch", /^path through, port Ge3$/).getByTestId("dep-port-unknown")).toBeTruthy();
    expect(flat(await open(q, "Core switch", /^path through/))).toContain("PortGe3no link reported");
  });

  it("marks a dependent's port the switch reports down or no link on, on the switch's own page", async () => {
    const down = { ...edge("panel-1", "bar-a", "path"), port: "ge2", port_state: "down" } as Dependency;
    const unknown = { ...edge("display-1", "bar-a", "path"), port: "ge33", port_state: "unknown" } as Dependency;
    const q = await mount({ deps: { ...trio, dependents: [down, unknown] } });
    expect(rowOf(q, "Touch panel", /^path for, port ge2/).getByTestId("dep-port-down")).toBeTruthy();
    expect(rowOf(q, "Room display", /^path for, port ge33/).getByTestId("dep-port-unknown")).toBeTruthy();
  });

  it("offers an optional port on a path edge and sends it", async () => {
    const q = await mount({
      routes: () => ({ "POST /components/{name}/dependencies": reply({ ...edge("bar-a", "switch-1", "path"), port: "ge3" }, 201) }),
    });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "path" } });
    const submit = add(q);
    expect(submit.disabled).toBe(false);
    fireEvent.input(q.getByLabelText("Port"), { target: { value: "ge3" } });
    fireEvent.click(submit);
    await waitFor(() => expect(q.server.callsTo("POST", `/components/${BAR}/dependencies`)[0]?.body).toEqual({ upstream: SWITCH, kind: "path", port: "ge3" }));
  });

  const proposal = (over: Partial<Proposal> = {}): Proposal =>
    ({
      id: uuidFor("prop-1"),
      component: "bar-a",
      component_id: BAR,
      upstream: "switch-1",
      upstream_id: SWITCH,
      kind: "path",
      port: "ge1",
      source: "switch-tables",
      state: "open",
      evidence: [
        { table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "bar-a", port: "ge1" },
        { table: "dot1qTpFdbTable", row: "1.2.0.0.0.0.1", field: "dot1qTpFdbAddress", value: "02:00:00:00:00:01", port: "ge1" },
      ],
      proposed_at: new Date(now).toISOString(),
      observed_at: new Date(now).toISOString(),
      ...over,
    }) as Proposal;

  it("lists an open proposal as pending, with its evidence in its panel", async () => {
    const q = await mount({ proposals: [proposal()] });
    const [first] = rows(q);
    expect(["Name", "Relationship", "Status"].map((c) => flat(cell(first!, c)))).toEqual(["Core switch", "path through, port ge1", "pending"]);
    const panel = within(await open(q, "Core switch", /path through/, "pending-panel"));
    expect(panel.getByText(/names itself bar-a/)).toBeTruthy();
    expect(panel.getByText(/learned this component's MAC address 02:00:00:00:00:01 on ge1/)).toBeTruthy();
  });

  it("flags an entry that puts the component on another port", async () => {
    const p = proposal();
    p.evidence![1].port = "ge4";
    const q = await mount({ proposals: [p] });
    expect(within(await open(q, "Core switch", /path through/, "pending-panel")).getByTestId("dep-proposal-disagrees").textContent).toContain("ge4");
  });

  it("approves a proposal from the list, and the link it records takes its place", async () => {
    const recorded = { ...edge("bar-a", "switch-1", "path"), port: "ge1", port_state: "up" } as Dependency;
    const q = await mount({
      proposals: [proposal()],
      routes: (state) => ({
        "POST /dependency-proposals/{id}:accept": () => {
          state.proposals = [];
          state.deps = { ...trio, upstreams: [...trio.upstreams!, recorded] };
          return { proposal: { ...proposal(), state: "accepted" }, dependency: recorded };
        },
      }),
    });
    fireEvent.click(q.getByRole("checkbox", { name: "Pick Core switch" }));
    fireEvent.click(q.getByRole("button", { name: "Approve 1" }));
    await waitFor(() => expect(q.server.callsTo("POST", `/dependency-proposals/${uuidFor("prop-1")}:accept`)).toHaveLength(1));
    await waitFor(() => expect(lineOf(q, "Core switch", /^path through, port ge1$/).getAttribute("data-state")).toBe("linked"));
  });

  it("rejects a proposal from its panel, recording no edge", async () => {
    const q = await mount({
      proposals: [proposal()],
      routes: (state) => ({
        "POST /dependency-proposals/{id}:dismiss": () => {
          state.proposals = [];
          return { ...proposal(), state: "dismissed" };
        },
      }),
    });
    await open(q, "Core switch", /path through/, "pending-panel");
    fireEvent.click(inPanel("Reject"));
    await waitFor(() => expect(q.server.callsTo("POST", `/dependency-proposals/${uuidFor("prop-1")}:dismiss`)).toHaveLength(1));
    await waitFor(() => expect(screen.queryByTestId("pending-panel")).toBeNull());
    expect(rows(q)).toHaveLength(4);
  });

  it("shows a refused decision in place and keeps the proposal", async () => {
    const q = await mount({
      proposals: [proposal()],
      routes: () => ({
        "POST /dependency-proposals/{id}:accept": reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403),
      }),
    });
    const panel = await open(q, "Core switch", /path through/, "pending-panel");
    fireEvent.click(inPanel("Approve"));
    await waitFor(() => expect(within(panel).getByRole("status").textContent).toContain("Not allowed"));
    expect(rows(q)).toHaveLength(5);
  });

  it("shows proposals read-only to a viewer who cannot decide them", async () => {
    const q = await mount({ canUpdate: false, canDecide: false, proposals: [proposal()] });
    expect(q.queryByRole("checkbox")).toBeNull();
    await open(q, "Core switch", /path through/, "pending-panel");
    expect(screen.queryByRole("button", { name: /^(Approve|Reject)/ })).toBeNull();
  });
});

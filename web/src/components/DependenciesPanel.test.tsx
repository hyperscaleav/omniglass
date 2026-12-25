import { describe, it, expect } from "vitest";
import { render, fireEvent, waitFor, within, screen } from "../testing/render";
import DependenciesPanel from "./DependenciesPanel";
import { type Dependencies, type Dependency, type Proposal } from "../lib/dependencies";
import { type Component as Comp } from "../lib/components";
import { type FleetView } from "../lib/fleet";
import { uuidFor } from "../lib/testids";
import { serve, reply, type Table } from "../testing/server";

// The Dependencies panel on a component's page (#2428): the trio is the
// seeded one, a bar with one upstream (the power conditioner) and two
// downstreams (the touch panel and the display). A fake server
// answers the reads from a small state; a write changes that state, so the
// refetch answers with the server's state after and a test sees the list move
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

async function mount(opts: { deps?: Dependencies; canUpdate?: boolean; canDecide?: boolean; holdBy?: string; holder?: { component?: string; component_label?: string }; proposals?: Proposal[]; routes?: (state: State) => Table } = {}) {
  const state: State = { deps: opts.deps ?? trio, proposals: opts.proposals ?? [] };
  const server = serve({
    "/components/{name}/dependencies": () => state.deps,
    "/dependency-proposals": () => ({ proposals: state.proposals }),
    "/components": { components: comps },
    "/views/fleet": fleet,
    "/components/{name}/reachability": {
      component: "bar-a",
      endpoints: opts.holdBy !== undefined ? [{ endpoint: "tcp", gate_reasons: [{ kind: "upstream", source: opts.holdBy, since: new Date(now).toISOString(), ...(opts.holder ?? { component: "power-1" }) }] }] : [],
    },
    ...opts.routes?.(state),
  });
  const result = render(() => <DependenciesPanel component={BAR} canUpdate={opts.canUpdate ?? true} canDecide={opts.canDecide ?? opts.canUpdate ?? true} />);
  await server.settle();
  return { ...result, server, state };
}

describe("DependenciesPanel", () => {
  it("lists the upstream and both downstreams, each linked and with its health", async () => {
    const q = await mount();
    const up = within(q.getByTestId("dep-upstream"));
    const link = up.getByRole("link", { name: "Power conditioner" });
    expect(link.getAttribute("href")).toBe(`/components/${PDU}?tab=relationships`);
    expect(up.getByText(/outlet 1/).textContent).toContain("Power");
    const down = within(q.getByTestId("dep-downstream"));
    expect(down.getByRole("link", { name: "Touch panel" }).getAttribute("href")).toBe(`/components/${PANEL}?tab=relationships`);
    expect(down.getByRole("link", { name: "Room display" })).toBeTruthy();
    expect(down.getByText("degraded")).toBeTruthy();
    expect(down.getByText("outage")).toBeTruthy();
    // The panel is hosted by the bar and reached through it: one row, two kinds.
    expect(down.getAllByRole("link").length).toBe(2);
    expect(within(down.getByTestId(`dep-down-${PANEL}`)).getAllByText(/^(Host|Path)$/).length).toBe(2);
    // The power conditioner sits in no system, so it has no health to show.
    expect(up.getByText("unknown")).toBeTruthy();
  });

  it("marks the upstream that is holding this component right now", async () => {
    const q = await mount({ holdBy: PDU });
    expect(within(q.getByTestId("dep-upstream")).getByTestId("dep-holding")).toBeTruthy();
    expect(within(q.getByTestId("dep-downstream")).queryByTestId("dep-holding")).toBeNull();
  });

  it("names a holder further up the chain that is not a direct upstream", async () => {
    const q = await mount({ holdBy: SWITCH });
    expect(within(q.getByTestId("dep-upstream")).queryByTestId("dep-holding")).toBeNull();
    const note = q.getByTestId("dep-held-through");
    expect(within(note).getByRole("link", { name: "Core switch" }).getAttribute("href")).toBe(`/components/${SWITCH}`);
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
    expect(within(q.getByTestId("dep-downstream")).getByText("and 3 more you cannot see")).toBeTruthy();
  });

  it("is read-only for a viewer: no add, no remove", async () => {
    const q = await mount({ canUpdate: false });
    expect(q.queryByRole("button", { name: "Add dependency" })).toBeNull();
    expect(q.queryByRole("button", { name: /^Remove / })).toBeNull();
    expect(q.getByText("Power conditioner")).toBeTruthy();
  });

  it("renders nothing for a viewer when the component has no edges", async () => {
    const q = await mount({ canUpdate: false, deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.queryByTestId("leaf-dependencies")).toBeNull();
  });

  it("is only a way to add one when it has no edges, and becomes the card once that opens", async () => {
    const q = await mount({ deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.queryByTestId("leaf-dependencies")).toBeNull();
    expect(q.container.textContent).toBe("Add dependency");
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    expect(within(q.getByTestId("leaf-dependencies")).getByTestId("dep-form")).toBeTruthy();
    fireEvent.click(q.getByRole("button", { name: "Cancel" }));
    expect(q.queryByTestId("leaf-dependencies")).toBeNull();
  });

  it("draws only the side that has something", async () => {
    const q = await mount({ deps: { ...trio, upstreams: [] } });
    expect(q.queryByText(/^Upstream/)).toBeNull();
    expect(q.getByText("Downstream (2)")).toBeTruthy();
    expect(q.getByRole("button", { name: "Add dependency" })).toBeTruthy();
  });

  it("counts each side in its heading, those the caller cannot read among them", async () => {
    const q = await mount({ deps: { ...trio, hidden: 3 } });
    expect(q.getByText("Upstream (1)")).toBeTruthy();
    expect(q.getByText("Downstream (5)")).toBeTruthy();
    expect(q.getByTestId("leaf-dependencies").textContent).not.toMatch(/\d (up|down)stream/);
  });

  it("has one Add dependency at a time, and the focus follows it into the form and back", async () => {
    const q = await mount();
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    const submit = q.getByRole("button", { name: "Add dependency" });
    expect(q.getByTestId("dep-form").contains(submit)).toBe(true);
    expect(submit.textContent).toBe("Add dependency");
    await waitFor(() => expect(document.activeElement).toBe(q.getByLabelText("Filter components")));
    fireEvent.click(q.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(document.activeElement).toBe(q.getByRole("button", { name: "Add dependency" })));
  });

  it("links to the other component's Relationships tab, from both sides", async () => {
    const q = await mount();
    expect(q.getByRole("link", { name: "Power conditioner" }).getAttribute("href")).toBe(`/components/${PDU}?tab=relationships`);
    expect(q.getByRole("link", { name: "Room display" }).getAttribute("href")).toBe(`/components/${DISPLAY}?tab=relationships`);
  });

  it("filters the picker and never offers the component itself", async () => {
    const q = await mount();
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    const picker = q.getByLabelText("Upstream component") as HTMLSelectElement;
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
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Dependency kind"), { target: { value: "path" } });
    // A path edge has no outlet.
    expect(q.queryByLabelText("Outlet")).toBeNull();
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    const posts = () => q.server.callsTo("POST", `/components/${BAR}/dependencies`);
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(posts()[0].body).toEqual({ upstream: SWITCH, kind: "path" });
    await waitFor(() => expect(within(q.getByTestId("dep-upstream")).getByRole("link", { name: "Core switch" })).toBeTruthy());
    expect(q.queryByTestId("dep-form")).toBeNull();
  });

  it("holds Add until a power edge names its outlet", async () => {
    const q = await mount();
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
    const add = q.getByRole("button", { name: "Add dependency" }) as HTMLButtonElement;
    expect(add.disabled).toBe(true);
    fireEvent.input(q.getByLabelText("Outlet"), { target: { value: "4" } });
    expect(add.disabled).toBe(false);
  });

  it("shows the server's refusal of a cycle in place and keeps the form open", async () => {
    const q = await mount({
      routes: () => ({
        "POST /components/{name}/dependencies": reply({ status: 422, title: "Unprocessable Entity", detail: "the upstream already depends on this component through edges of this kind, so this edge would close a cycle" }, 422),
      }),
    });
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: PANEL } });
    fireEvent.change(q.getByLabelText("Dependency kind"), { target: { value: "host" } });
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    const alert = await q.findByRole("alert");
    expect(alert.textContent).toContain("would close a cycle");
    expect(q.getByTestId("dep-form")).toBeTruthy();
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
    fireEvent.click(q.getByRole("button", { name: "Remove Power conditioner as power upstream" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/stops being a power upstream/)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(q.server.callsTo("DELETE", `/components/${BAR}/dependencies/power/${PDU}`)).toHaveLength(1));
    await waitFor(() => expect(q.queryByTestId("dep-upstream")).toBeNull());
    expect(q.getByTestId("dep-downstream")).toBeTruthy();
  });

  it("removes nothing when the confirm is cancelled", async () => {
    const q = await mount();
    fireEvent.click(q.getByRole("button", { name: "Remove Power conditioner as power upstream" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(q.server.calls.filter((c) => c.method !== "GET")).toHaveLength(0);
    expect(q.getByText("Power conditioner")).toBeTruthy();
  });

  it("shows a refused remove in the confirm and keeps the row", async () => {
    const q = await mount({
      routes: () => ({
        "DELETE /components/{name}/dependencies/{kind}/{upstream}": reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403),
      }),
    });
    fireEvent.click(q.getByRole("button", { name: "Remove Power conditioner as power upstream" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(within(dialog).getByRole("alert").textContent).toContain("Not allowed: outside your component:update scope"));
    expect(q.getByTestId("dep-upstream")).toBeTruthy();
  });

  it("offers no remove on a downstream row: that edge is the dependent's own", async () => {
    const q = await mount();
    expect(within(q.getByTestId("dep-downstream")).queryByRole("button")).toBeNull();
  });

  // A signal edge (#3099): the component's function depends on the upstream,
  // and the edge names the role of what flows.
  it("shows a signal edge with its role", async () => {
    const up = { ...edge("bar-a", "switch-1", "signal"), role: "media" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    expect(within(q.getByTestId("dep-upstream")).getByText(/Signal · media/)).toBeTruthy();
  });

  it("adds a signal edge naming its role, and offers neither outlet nor port", async () => {
    const q = await mount({
      routes: () => ({ "POST /components/{name}/dependencies": reply({ ...edge("bar-a", "switch-1", "signal"), role: "audio" }, 201) }),
    });
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Dependency kind"), { target: { value: "signal" } });
    expect(q.queryByLabelText("Outlet")).toBeNull();
    expect(q.queryByLabelText("Port")).toBeNull();
    fireEvent.change(q.getByLabelText("Signal role"), { target: { value: "audio" } });
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    await waitFor(() => expect(q.server.callsTo("POST", `/components/${BAR}/dependencies`)[0]?.body).toEqual({ upstream: SWITCH, kind: "signal", role: "audio" }));
  });

  // A switch port (#2875): a path edge names the port the component is
  // plugged into, and a port the switch reports down explains it.
  it("shows the port of a path edge, and marks a port the switch reports down", async () => {
    const up = { ...edge("bar-a", "switch-1", "path"), port: "ge3", port_state: "down" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    const row = within(q.getByTestId("dep-upstream"));
    expect(row.getByText(/Path · port ge3/)).toBeTruthy();
    expect(row.getByTestId("dep-port-down").textContent).toContain("port ge3 down");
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
    expect(q.getByTestId("dep-port-unknown").textContent).toContain("Ge3: no link reported");
  });

  it("marks a dependent's port the switch reports down or no link on, on the switch's own card", async () => {
    const down = { ...edge("panel-1", "bar-a", "path"), port: "ge2", port_state: "down" } as Dependency;
    const unknown = { ...edge("display-1", "bar-a", "path"), port: "ge33", port_state: "unknown" } as Dependency;
    const q = await mount({ deps: { ...trio, dependents: [down, unknown] } });
    const rows = within(q.getByTestId("dep-downstream"));
    expect(within(rows.getByTestId(`dep-down-${PANEL}`)).getByTestId("dep-port-down").textContent).toContain("port ge2 down");
    expect(within(rows.getByTestId(`dep-down-${DISPLAY}`)).getByTestId("dep-port-unknown").textContent).toContain("ge33: no link reported");
  });

  it("offers an optional port on a path edge and sends it", async () => {
    const q = await mount({
      routes: () => ({ "POST /components/{name}/dependencies": reply({ ...edge("bar-a", "switch-1", "path"), port: "ge3" }, 201) }),
    });
    fireEvent.click(q.getByRole("button", { name: "Add dependency" }));
    fireEvent.change(q.getByLabelText("Upstream component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Dependency kind"), { target: { value: "path" } });
    const add = q.getByRole("button", { name: "Add dependency" }) as HTMLButtonElement;
    expect(add.disabled).toBe(false);
    fireEvent.input(q.getByLabelText("Port"), { target: { value: "ge3" } });
    fireEvent.click(add);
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

  it("lists an open proposal with its evidence, applied to nothing yet", async () => {
    const q = await mount({ proposals: [proposal()] });
    const list = within(q.getByTestId("dep-proposals"));
    expect(list.getByText(/port ge1/)).toBeTruthy();
    expect(list.getByText(/names itself bar-a/)).toBeTruthy();
    expect(list.getByText(/learned this component's MAC address 02:00:00:00:00:01 on ge1/)).toBeTruthy();
    expect(list.getByRole("link", { name: "Core switch" }).getAttribute("href")).toBe(`/components/${SWITCH}`);
    // Proposed is not recorded: the upstream list still holds the PDU alone.
    expect(within(q.getByTestId("dep-upstream")).queryByText("Core switch")).toBeNull();
  });

  it("flags an entry that puts the component on another port", async () => {
    const p = proposal();
    p.evidence![1].port = "ge4";
    const q = await mount({ proposals: [p] });
    expect(within(q.getByTestId("dep-proposals")).getByTestId("dep-proposal-disagrees").textContent).toContain("ge4");
  });

  it("accepts a proposal, and the edge it records replaces it in the card", async () => {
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
    fireEvent.click(within(q.getByTestId("dep-proposals")).getByRole("button", { name: "Accept Video bar A on Core switch port ge1" }));
    await waitFor(() => expect(q.server.callsTo("POST", `/dependency-proposals/${uuidFor("prop-1")}:accept`)).toHaveLength(1));
    await waitFor(() => expect(q.queryByTestId("dep-proposals")).toBeNull());
    expect(within(q.getByTestId("dep-upstream")).getByRole("link", { name: "Core switch" })).toBeTruthy();
  });

  it("dismisses a proposal, recording no edge", async () => {
    const q = await mount({
      proposals: [proposal()],
      routes: (state) => ({
        "POST /dependency-proposals/{id}:dismiss": () => {
          state.proposals = [];
          return { ...proposal(), state: "dismissed" };
        },
      }),
    });
    fireEvent.click(within(q.getByTestId("dep-proposals")).getByRole("button", { name: "Dismiss Video bar A on Core switch port ge1" }));
    await waitFor(() => expect(q.server.callsTo("POST", `/dependency-proposals/${uuidFor("prop-1")}:dismiss`)).toHaveLength(1));
    await waitFor(() => expect(q.queryByTestId("dep-proposals")).toBeNull());
    expect(within(q.getByTestId("dep-upstream")).queryByText("Core switch")).toBeNull();
  });

  it("shows a refused decision in place and keeps the proposal", async () => {
    const q = await mount({
      proposals: [proposal()],
      routes: () => ({
        "POST /dependency-proposals/{id}:accept": reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403),
      }),
    });
    fireEvent.click(within(q.getByTestId("dep-proposals")).getByRole("button", { name: "Accept Video bar A on Core switch port ge1" }));
    await waitFor(() => expect(within(q.getByTestId("dep-proposals")).getByRole("alert").textContent).toContain("Not allowed"));
    expect(q.getByTestId("dep-proposals")).toBeTruthy();
  });

  it("shows proposals read-only to a viewer who cannot decide them", async () => {
    const q = await mount({ canUpdate: false, canDecide: false, proposals: [proposal()] });
    expect(within(q.getByTestId("dep-proposals")).queryByRole("button")).toBeNull();
  });
});

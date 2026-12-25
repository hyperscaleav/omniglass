import { describe, it, expect } from "vitest";
import { render, fireEvent, waitFor, within, screen } from "../testing/render";
import ProposedRelationships from "./ProposedRelationships";
import RelationshipsPanel from "./RelationshipsPanel";
import { type Dependencies, type Dependency, type Proposal } from "../lib/dependencies";
import { type Component as Comp } from "../lib/components";
import { type FleetView } from "../lib/fleet";
import { uuidFor } from "../lib/testids";
import { serve, reply, type Table } from "../testing/server";

// The dependencies in a component's Relationships card (#2428, #4036), and the ones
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

async function mount(opts: { deps?: Dependencies; canUpdate?: boolean; canDecide?: boolean; holdBy?: string; holder?: { component?: string; component_label?: string }; proposals?: Proposal[]; routes?: (state: State) => Table } = {}) {
  const state: State = { deps: opts.deps ?? trio, proposals: opts.proposals ?? [] };
  const server = serve({
    "/components/{name}/dependencies": () => state.deps,
    "/dependency-proposals": () => ({ proposals: state.proposals }),
    "/components": { components: comps },
    "/components/{name}/relationships": { relationships: [] },
    "/systems": { systems: [] },
    "/locations": { locations: [] },
    "/auth/me": { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] },
    "/views/fleet": fleet,
    "/components/{name}/reachability": {
      component: "bar-a",
      endpoints: opts.holdBy !== undefined ? [{ endpoint: "tcp", gate_reasons: [{ kind: "upstream", source: opts.holdBy, since: new Date(now).toISOString(), ...(opts.holder ?? { component: "power-1" }) }] }] : [],
    },
    ...opts.routes?.(state),
  });
  const result = render(() => (
    <>
      <ProposedRelationships component={BAR} canDecide={opts.canDecide ?? opts.canUpdate ?? true} />
      <RelationshipsPanel kind="component" id={BAR} canUpdate={opts.canUpdate ?? true} host="page" />
    </>
  ));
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
const rows = (q: Mounted) => [...q.container.querySelectorAll<HTMLElement>("[data-testid=relationships] tbody tr")];
const cell = (el: Element, col: string) => el.querySelectorAll("td")[[...el.closest("table")!.querySelectorAll("th")].map(flat).indexOf(col)] as HTMLElement;
// The row of one component, by its name and how it is joined.
const rowOf = (q: Mounted, name: string, how: RegExp) => within(rows(q).find((r) => flat(cell(r, "Name")) === name && how.test(flat(cell(r, "Relationship"))))!);
const add = (q: Mounted) => q.getByRole("button", { name: "Add relationship" }) as HTMLButtonElement;

describe("the dependencies in the Relationships card", () => {
  it("lists what it relies on and then what relies on it, a row for each way, linked and with its health", async () => {
    const q = await mount();
    expect(rows(q).map((r) => ["Name", "Relationship", "Health"].map((c) => flat(cell(r, c))))).toEqual([
      ["Power conditioner", "power from, outlet 1", ""],
      ["Room display", "path for", "outage"],
      ["Touch panel", "hosts", "degraded"],
      ["Touch panel", "path for", "degraded"],
    ]);
    expect(q.getByRole("link", { name: "Power conditioner" }).getAttribute("href")).toBe(`/components/${PDU}?tab=relationships`);
    expect(q.getByRole("link", { name: "Room display" }).getAttribute("href")).toBe(`/components/${DISPLAY}?tab=relationships`);
    // Nothing here has a place, a record or anything coming through it.
    expect(q.getAllByRole("columnheader").map(flat)).toEqual(["Name", "Relationship", "Health", "Remove"]);
  });

  it("finds a row by the words for how it is joined", async () => {
    const dependents = Array.from({ length: 6 }, (_, i) => edge(`amp-${i}`, "bar-a", "signal"));
    const q = await mount({ deps: { ...trio, dependents } });
    fireEvent.input(q.getByRole("searchbox", { name: "Search relationships" }), { target: { value: "power from" } });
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

  it("marks the upstream that is holding this component right now", async () => {
    const q = await mount({ holdBy: PDU });
    expect(rowOf(q, "Power conditioner", /power/).getByTestId("dep-holding")).toBeTruthy();
    expect(q.getAllByTestId("dep-holding")).toHaveLength(1);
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

  it("is read-only for a viewer: no add, no remove", async () => {
    const q = await mount({ canUpdate: false });
    expect(q.queryByRole("button", { name: "Add relationship" })).toBeNull();
    expect(q.queryByRole("button", { name: /^Remove / })).toBeNull();
    expect(q.getByText("Power conditioner")).toBeTruthy();
  });

  it("renders nothing for a viewer when the component has none", async () => {
    const q = await mount({ canUpdate: false, deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.queryByTestId("relationships")).toBeNull();
  });

  it("is only a way to add one when it has none, and becomes the card once that opens", async () => {
    const q = await mount({ deps: { component: "bar-a", upstreams: [], dependents: [], hidden: 0 } });
    expect(q.container.textContent).toBe("Add relationship");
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
    await waitFor(() => expect(rowOf(q, "Core switch", /^path through$/).getByRole("link")).toBeTruthy());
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
    fireEvent.click(q.getByRole("button", { name: "Remove Power conditioner as power upstream" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/stops being a power upstream/)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(q.server.callsTo("DELETE", `/components/${BAR}/dependencies/power/${PDU}`)).toHaveLength(1));
    await waitFor(() => expect(q.queryByRole("link", { name: "Power conditioner" })).toBeNull());
    expect(rows(q)).toHaveLength(3);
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
    expect(rows(q)).toHaveLength(4);
  });

  it("offers no remove on what relies on it: that one is the other component's own", async () => {
    const q = await mount();
    expect(q.getAllByRole("button", { name: /^Remove / })).toHaveLength(1);
  });

  // A signal edge (#3099): the component's function depends on the upstream,
  // and the edge names the role of what flows.
  it("shows a signal edge with its role", async () => {
    const up = { ...edge("bar-a", "switch-1", "signal"), role: "media" } as Dependency;
    const q = await mount({ deps: { ...trio, upstreams: [up] } });
    expect(rowOf(q, "Core switch", /^signal from, media$/)).toBeTruthy();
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
    expect(rowOf(q, "Core switch", /^path through, port ge3 ?port down$/).getByTestId("dep-port-down")).toBeTruthy();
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
    expect(rowOf(q, "Core switch", /^path through, port Ge3 ?no link reported$/).getByTestId("dep-port-unknown")).toBeTruthy();
  });

  it("marks a dependent's port the switch reports down or no link on, on the switch's own card", async () => {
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

  it("lists an open proposal with its evidence, applied to nothing yet", async () => {
    const q = await mount({ proposals: [proposal()] });
    const list = within(q.getByTestId("dep-proposals"));
        expect(list.getByText(/names itself bar-a/)).toBeTruthy();
    expect(list.getByText(/learned this component's MAC address 02:00:00:00:00:01 on ge1/)).toBeTruthy();
    expect(flat(list.getByRole("link", { name: "Core switch" }).parentElement!)).toBe("Video bar A path through Core switch, port ge1");
    expect(list.getByRole("link", { name: "Core switch" }).getAttribute("href")).toBe(`/components/${SWITCH}?tab=relationships`);
    // Proposed is not recorded: no row of the card has it.
    expect(rows(q).some((r) => flat(cell(r, "Name")) === "Core switch")).toBe(false);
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
    fireEvent.click(within(q.getByTestId("dep-proposals")).getByRole("button", { name: "Accept Video bar A path through Core switch, port ge1" }));
    await waitFor(() => expect(q.server.callsTo("POST", `/dependency-proposals/${uuidFor("prop-1")}:accept`)).toHaveLength(1));
    await waitFor(() => expect(q.queryByTestId("dep-proposals")).toBeNull());
    expect(rowOf(q, "Core switch", /^path through, port ge1$/)).toBeTruthy();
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
    fireEvent.click(within(q.getByTestId("dep-proposals")).getByRole("button", { name: "Dismiss Video bar A path through Core switch, port ge1" }));
    await waitFor(() => expect(q.server.callsTo("POST", `/dependency-proposals/${uuidFor("prop-1")}:dismiss`)).toHaveLength(1));
    await waitFor(() => expect(q.queryByTestId("dep-proposals")).toBeNull());
    expect(rows(q)).toHaveLength(4);
  });

  it("shows a refused decision in place and keeps the proposal", async () => {
    const q = await mount({
      proposals: [proposal()],
      routes: () => ({
        "POST /dependency-proposals/{id}:accept": reply({ status: 403, title: "Forbidden", detail: "outside your component:update scope" }, 403),
      }),
    });
    fireEvent.click(within(q.getByTestId("dep-proposals")).getByRole("button", { name: "Accept Video bar A path through Core switch, port ge1" }));
    await waitFor(() => expect(within(q.getByTestId("dep-proposals")).getByRole("alert").textContent).toContain("Not allowed"));
    expect(q.getByTestId("dep-proposals")).toBeTruthy();
  });

  it("shows proposals read-only to a viewer who cannot decide them", async () => {
    const q = await mount({ canUpdate: false, canDecide: false, proposals: [proposal()] });
    expect(within(q.getByTestId("dep-proposals")).queryByRole("button")).toBeNull();
  });
});

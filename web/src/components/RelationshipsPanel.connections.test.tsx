import { describe, it, expect } from "vitest";
import { tipOf } from "../test-tip";
import { render, fireEvent, waitFor, within, screen } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import { type Approval, type ProposedConnection } from "../lib/approvals";
import { type Dependencies, type Dependency } from "../lib/dependencies";
import { type Relationship } from "../lib/relationships";
import { type Component as Comp } from "../lib/components";
import { type FleetView } from "../lib/fleet";
import { uuidFor } from "../lib/testids";
import { createRelationshipFilter } from "../lib/relationship_filter";
import { answerConfirms } from "../lib/confirm.testkit";
import { serve, reply, type Table } from "../testing/server";

// The connections and host links on a component's Relationships tab (#2428, #4036,
// #4165), and the connections discovery proposes: a bar a power conditioner feeds, which
// hosts a touch panel and has that panel and a display plugged into it. A fake server answers the reads from a small state; a write changes that state, so
// the refetch answers with the server's state after and a test sees the list move
// as an operator does.
const BAR = uuidFor("bar-a");
const PDU = uuidFor("power-1");
const PANEL = uuidFor("panel-1");
const DISPLAY = uuidFor("display-1");
const SWITCH = uuidFor("switch-1");
const now = Date.now();

type Over = Partial<Relationship>;
const CARRIES: Record<string, string[]> = { "power-cord": ["ac_power"], "network-link": ["network"], "hdmi-cable": ["audio", "video"] };
const conn = (upstream: string, downstream: string, kind: string, port?: string, over: Over = {}): Relationship =>
  ({
    id: uuidFor(`${kind}:${upstream}:${downstream}`), type: "connection", kind, by: "hand", presence: "live", comes_through: [], created_at: new Date(now).toISOString(),
    upstream_kind: "component", upstream, upstream_id: uuidFor(upstream), upstream_label: comps.find((c) => c.name === upstream)?.label, upstream_verb: "", upstream_instance: "", upstream_port: port,
    downstream_kind: "component", downstream, downstream_id: uuidFor(downstream), downstream_label: comps.find((c) => c.name === downstream)?.label, downstream_verb: "",
    carries: (CARRIES[kind] ?? []).map((protocol) => ({ protocol, direction: "forward", provider: "from" })), ...over,
  }) as Relationship;
const hosted = (component: string, upstream: string): Dependency => ({
  component,
  component_id: uuidFor(component),
  upstream,
  upstream_id: uuidFor(upstream),
  kind: "host",
  created_at: new Date(now).toISOString(),
});

const comps: Comp[] = [
  { id: BAR, name: "bar-a", label: "Video bar A", system_count: 1, actions: ["update"] },
  { id: PDU, name: "power-1", label: "Power conditioner", system_count: 0, actions: ["update"] },
  { id: PANEL, name: "panel-1", label: "Touch panel", system_count: 1, actions: ["update"] },
  { id: DISPLAY, name: "display-1", label: "Room display", system_count: 1, actions: ["update"] },
  { id: SWITCH, name: "switch-1", label: "Core switch", system_count: 0, actions: ["update"] },
];

const cord = conn("power-1", "bar-a", "power-cord", "1");
const cables = [cord, conn("bar-a", "display-1", "network-link"), conn("bar-a", "panel-1", "network-link")];
const hosts: Dependencies = { component: "bar-a", upstreams: [], dependents: [hosted("panel-1", "bar-a")] };
const noHosts: Dependencies = { component: "bar-a", upstreams: [], dependents: [] };
// Only what the bar relies on, through one connection.
const fedBy = (r: Relationship) => ({ rels: [r, ...cables.slice(1)] });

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

type State = { rels: Relationship[]; deps: Dependencies; approvals: Approval[] };

async function mount(opts: { rels?: Relationship[]; deps?: Dependencies; fleetView?: FleetView; fleet?: string[]; canUpdate?: boolean; canDecide?: boolean; holdBy?: string; holder?: { component?: string; component_label?: string }; approvals?: Approval[]; routes?: (state: State) => Table } = {}) {
  const state: State = { rels: opts.rels ?? cables, deps: opts.deps ?? hosts, approvals: opts.approvals ?? [] };
  const server = serve({
    "/components/{name}/dependencies": () => state.deps,
    "/components": { components: comps },
    "/components/{name}/relationships": () => ({ relationships: state.rels }),
    "/systems": { systems: [] },
    "/locations": { locations: [] },
    "/approvals": () => ({ approvals: state.approvals }),
    "/components/{name}/unmatched": { component: "bar-a", records: [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    "/auth/me": { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: opts.fleet ?? [">"], grants: [] },
    "/views/fleet": opts.fleetView ?? fleet,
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
// What the connection cell says to a screen reader, and on its tip.
const said = (el: Element) => cell(el, "Connection").querySelector("[role=img]")?.getAttribute("aria-label") ?? "";
// What the cell shows: the way it is joined, which way the arrow points, the port, and a bolt.
const drawn = (el: Element) => {
  const mark = cell(el, "Connection").querySelector<HTMLElement>("[data-way]")!;
  return [mark.dataset.way, mark.dataset.arrow ?? "", flat(mark), mark.querySelector("[data-poe]") ? "poe" : ""];
};
const lineOf = (q: Mounted, name: string, how: RegExp) => rows(q).find((r) => flat(cell(r, "Name")).startsWith(name) && how.test(said(r)))!;
const rowOf = (q: Mounted, name: string, how: RegExp) => within(lineOf(q, name, how));
const open = async (q: Mounted, name: string, how: RegExp, panel = "connection-panel") => {
  fireEvent.click(lineOf(q, name, how));
  return await screen.findByTestId(panel);
};
const inPanel = (name: string | RegExp) => within(screen.getByRole("dialog")).getByRole("button", { name });
const add = (q: Mounted) => q.getByRole("button", { name: "Add relationship" }) as HTMLButtonElement;

describe("the connections on a Relationships tab", () => {
  it("lists what it relies on and then what relies on it, a row for each way, with how each one is", async () => {
    const q = await mount();
    expect(rows(q).map((r) => [flat(cell(r, "Name")), said(r), flat(cell(r, "Status"))])).toEqual([
      ["Power conditioner", "Powered by Power conditioner, outlet 1. Power cord: AC power", ""],
      ["Room display", "Connected to Room display. Network link: Network", "outage"],
      ["Touch panel", "Connected to Touch panel. Network link: Network", "degraded"],
      ["Touch panel", "Hosts Touch panel", "degraded"],
    ]);
    // Nothing here has a record.
    expect(q.getAllByRole("columnheader").map(flat)).toEqual(["Name", "Connection", "Status"]);
  });

  it("draws the kind, an arrow toward the end that is fed, and the port", async () => {
    const q = await mount({ rels: [cord, conn("bar-a", "display-1", "network-link", "ge2"), conn("bar-a", "panel-1", "rs232-control", "1")] });
    expect(rows(q).map(drawn)).toEqual([
      ["power-cord", "in", "1", ""],
      // A control cable feeds neither end.
      ["rs232-control", "", "1", ""],
      ["network-link", "out", "ge2", ""],
      ["host", "out", "", ""],
    ]);
  });

  it("says the full words on a tip that the keyboard reaches, from the row that has the focus", async () => {
    const q = await mount();
    const marks = rows(q).map((r) => cell(r, "Connection").querySelector<HTMLElement>("[role=img]")!);
    // One tab stop: the row the arrow keys are on.
    expect(marks.map((m) => m.tabIndex)).toEqual([0, -1, -1, -1]);
    fireEvent.keyDown(document.body, { key: "Tab" });
    marks[0]!.focus();
    expect((await screen.findByRole("tooltip")).textContent).toBe("Powered by Power conditioner, outlet 1. Power cord: AC power");
  });

  it("states what the connection is in the panel, keeps what it means on the (i), and links the other's page", async () => {
    const q = await mount();
    const panel = await open(q, "Room display", /^Connected to/);
    expect(flat(panel)).toBe("RelationshipConnected to Room displayConnectionNetwork linkCarriesNetworkStatusoutage");
    expect(await tipOf(within(panel).getByRole("button", { name: "More about Relationship" }))).toContain("Room display gets its network from this component.");
    expect(screen.getByTestId("related-open-page").getAttribute("href")).toBe(`/components/${DISPLAY}?tab=relationships`);
  });

  it("reads as a sentence in the panel: what feeds it, and from which port", async () => {
    const q = await mount({ rels: [cord, conn("switch-1", "bar-a", "network-link", "ge2", { port_state: "up" })] });
    expect(flat(await open(q, "Power conditioner", /^Powered/))).toContain("Powered by Power conditioner, outlet 1");
    fireEvent.click(inPanel("Close"));
    await waitFor(() => expect(screen.queryByTestId("connection-panel")).toBeNull());
    expect(flat(await open(q, "Core switch", /^Connected/))).toContain("Connected to Core switch, port ge2");
  });

  it("says a link carries PoE when the port gives power", async () => {
    const q = await mount({ rels: [conn("switch-1", "bar-a", "network-link", "ge2", { port_state: "up", carries: ["network", "poe"].map((protocol) => ({ protocol, direction: "forward", provider: "from" })) as Relationship["carries"] })] });
    expect(drawn(rows(q)[0]!)).toEqual(["network-link", "in", "ge2", "poe"]);
    expect(said(rows(q)[0]!)).toBe("Connected to Core switch, port ge2. Network link: Network, PoE");
  });

  it("names what feeds it when the reader cannot open that, with its port, and nothing to open or end", async () => {
    const q = await mount({ canUpdate: false, rels: [conn("pdu-9", "bar-a", "power-cord", "3", { upstream_id: undefined, upstream_label: "Rack PDU" })], deps: noHosts });
    expect(rows(q).map((r) => [flat(cell(r, "Name")), said(r), flat(cell(r, "Status"))])).toEqual([["Rack PDU", "Powered by Rack PDU, outlet 3. Power cord: AC power", ""]]);
    expect(q.queryByRole("link")).toBeNull();
    const panel = await open(q, "Rack PDU", /^Powered/);
    expect(flat(panel)).toContain("Powered by Rack PDU, outlet 3");
    expect(screen.queryByTestId("related-open-page")).toBeNull();
    expect(screen.queryByRole("button", { name: /^End / })).toBeNull();
    // Its health is not asked for, by an empty id or otherwise.
    expect(q.server.calls.filter((c) => c.path === "/components:health")).toHaveLength(0);
  });

  it("marks a holder the reader cannot open on its own row, by its name", async () => {
    const q = await mount({ rels: [conn("pdu-9", "bar-a", "power-cord", "3", { upstream_id: undefined, upstream_label: "Rack PDU" })], holdBy: "", holder: { component: "pdu-9", component_label: "Rack PDU" } });
    expect(rowOf(q, "Rack PDU", /^Powered/).getByTestId("holding")).toBeTruthy();
    expect(q.queryByTestId("held-through")).toBeNull();
  });

  it("is one row for a component in two systems, and names the other one", async () => {
    const view = structuredClone(fleet);
    view.systems!.push({ ...view.systems![0]!, id: uuidFor("sys-2"), name: "lobby", dots: [view.systems![0]!.dots![2]!] });
    const q = await mount({ fleetView: view, routes: () => ({ "/components": { components: comps.map((c) => (c.id === DISPLAY ? { ...c, system_id: uuidFor("sys") } : c)) } }) });
    const at = rows(q).filter((r) => flat(cell(r, "Name")).startsWith("Room display"));
    expect(at).toHaveLength(1);
    expect(at[0]!.querySelector("[data-also-in]")!.textContent).toContain("also in lobby");
    expect(rows(q).filter((r) => r.querySelector("[data-also-in]"))).toHaveLength(1);
  });

  it("finds a row by the words for how it is joined", async () => {
    const q = await mount({ rels: [cord, ...Array.from({ length: 6 }, (_, i) => conn("bar-a", `amp-${i}`, "hdmi-cable"))] });
    fireEvent.input(q.getByRole("combobox"), { target: { value: "powered by" } });
    expect(rows(q).map((r) => flat(cell(r, "Name")))).toEqual(["Power conditioner"]);
  });

  it("keeps the rows it could read when the other read failed, and reads that one again on Retry", async () => {
    let fail = true;
    const q = await mount({ routes: () => ({ "/components/{name}/dependencies": () => (fail ? reply({ status: 500, title: "Internal Server Error", detail: "boom" }, 500) : hosts) }) });
    expect(rows(q)).toHaveLength(3);
    expect(q.getByRole("alert").textContent).toContain("Could not read its host");
    fail = false;
    fireEvent.click(q.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(q.queryByRole("alert")).toBeNull());
    expect(rows(q)).toHaveLength(4);
  });

  it("marks the upstream that is holding this component right now, and says so in its panel", async () => {
    const q = await mount({ holdBy: PDU });
    expect(rowOf(q, "Power conditioner", /^Powered/).getByTestId("holding")).toBeTruthy();
    expect(q.getAllByTestId("holding")).toHaveLength(1);
    const panel = await open(q, "Power conditioner", /^Powered/);
    expect(flat(panel)).toContain("holding this");
    expect(await tipOf(within(panel).getByRole("button", { name: "More about holding this" }))).toBe("It does not answer, so checks on this component pause until it does.");
  });

  it("names a holder further up the chain that is not a direct upstream", async () => {
    const q = await mount({ holdBy: SWITCH });
    expect(q.queryByTestId("holding")).toBeNull();
    const note = q.getByTestId("held-through");
    expect(within(note).getByRole("link", { name: "Core switch" }).getAttribute("href")).toBe(`/components/${SWITCH}?tab=relationships`);
  });

  it("names the holder as plain text when the reader cannot open it (#3869)", async () => {
    const q = await mount({ holdBy: "", holder: { component: "core-1", component_label: "Core Switch" } });
    const note = q.getByTestId("held-through");
    expect(note.textContent).toContain("Held through Core Switch");
    expect(within(note).queryByRole("link")).toBeNull();
  });

  it("says a deleted component holds it when the holder has no name left", async () => {
    const q = await mount({ holdBy: "", holder: {} });
    expect(q.getByTestId("held-through").textContent).toContain("Held through a deleted component");
  });

  it("shows no hold when nothing gates it", async () => {
    const q = await mount();
    expect(q.queryByTestId("holding")).toBeNull();
  });

  // Any other relationship out of the reader's reach is left out and not counted.
  it.each([
    ["every component and system", ["component:read", "system:read"], "No relationships."],
    ["every component, but not every system", ["component:read"], "No relationships you can see."],
    ["neither", [], "No relationships you can see."],
  ])("says there are none only to a reader of them all: %s", async (_who, fleet, says) => {
    const q = await mount({ canUpdate: false, fleet, rels: [], deps: noHosts });
    expect(q.container.textContent).toBe(says);
  });

  it("is read-only for a viewer: no add, no remove", async () => {
    const q = await mount({ canUpdate: false, routes: () => ({ "/components": { components: comps.map((c) => ({ ...c, actions: ["read"] })) } }) });
    expect(q.queryByRole("button", { name: "Add relationship" })).toBeNull();
    await open(q, "Power conditioner", /^Powered/);
    expect(screen.queryByRole("button", { name: /^(End|Remove) / })).toBeNull();
  });

  it("says there are none to a viewer when the component has none", async () => {
    const q = await mount({ canUpdate: false, rels: [], deps: noHosts });
    expect(q.container.textContent).toBe("No relationships.");
  });

  it("is only a way to add one when it has none, and keeps the form in its place", async () => {
    const q = await mount({ rels: [], deps: noHosts });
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
    expect([...how.options].map((o) => o.textContent)).toEqual(["Power cord", "Network link", "HDMI cable", "RS-232 control", "Speaker wire", "Host"]);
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

  it("adds a connection from this side, sends the kind and the port, and the list gains the row", async () => {
    const made = conn("switch-1", "bar-a", "network-link", "ge3", { port_state: "up" });
    const q = await mount({
      routes: (state) => ({
        "POST /relationships": () => {
          state.rels = [...cables, made];
          return reply(made, 201);
        },
      }),
    });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "network-link" } });
    expect(q.queryByLabelText("Outlet")).toBeNull();
    // The port is optional on a network link.
    expect(add(q).disabled).toBe(false);
    fireEvent.input(q.getByLabelText("Port"), { target: { value: "ge3" } });
    fireEvent.click(add(q));
    const posts = () => q.server.callsTo("POST", "/relationships");
    await waitFor(() => expect(posts()).toHaveLength(1));
    expect(posts()[0].body).toEqual({ type: "connection", kind: "network-link", upstream: SWITCH, downstream_kind: "component", downstream: BAR, upstream_port: "ge3" });
    await waitFor(() => expect(lineOf(q, "Core switch", /^Connected to Core switch, port ge3\./)).toBeTruthy());
    expect(q.queryByTestId("relationship-form")).toBeNull();
  });

  it("adds a host on its own route, with no port to name", async () => {
    const q = await mount({ routes: () => ({ "POST /components/{name}/dependencies": reply(hosted("bar-a", "switch-1"), 201) }) });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "host" } });
    expect(q.queryByLabelText("Outlet")).toBeNull();
    expect(q.queryByLabelText("Port")).toBeNull();
    fireEvent.click(add(q));
    await waitFor(() => expect(q.server.callsTo("POST", `/components/${BAR}/dependencies`)[0]?.body).toEqual({ upstream: SWITCH, kind: "host" }));
  });

  it("holds Add until a power cord names its outlet", async () => {
    const q = await mount();
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: SWITCH } });
    const submit = add(q);
    expect(submit.disabled).toBe(true);
    fireEvent.input(q.getByLabelText("Outlet"), { target: { value: "4" } });
    expect(submit.disabled).toBe(false);
  });

  it("shows the server's refusal in place, which names the right that is missing and keeps the form open", async () => {
    const q = await mount({
      routes: () => ({
        "POST /relationships": reply({ status: 403, title: "Forbidden", detail: "you need command:issue on panel-1 too. Ask for a grant that covers it." }, 403),
      }),
    });
    fireEvent.click(add(q));
    fireEvent.change(q.getByLabelText("Component"), { target: { value: PANEL } });
    fireEvent.change(q.getByLabelText("Relationship"), { target: { value: "network-link" } });
    fireEvent.click(add(q));
    const alert = await q.findByRole("alert");
    expect(alert.textContent).toBe("Not allowed: you need command:issue on panel-1 too. Ask for a grant that covers it.");
    expect(q.getByTestId("relationship-form")).toBeTruthy();
  });

  // Update on either end ends one, so the bar's own editor may end what it feeds too.
  it.each([
    ["what feeds it", "Power conditioner", /^Powered/, cord, 'End "Powered by Power conditioner, outlet 1"?'],
    ["what it feeds", "Room display", /^Connected/, cables[1]!, 'End "Connected to Room display"?'],
  ])("ends the connection to %s after a confirm, and the list loses the row", async (_which, name, how, gone, asks) => {
    const asked = answerConfirms(true);
    const q = await mount({
      routes: (state) => ({
        "DELETE /relationships/{id}": () => {
          state.rels = state.rels.filter((r) => r.id !== gone.id);
          return reply(null, 204);
        },
      }),
    });
    await open(q, name, how);
    fireEvent.click(inPanel(`End ${name}`));
    await waitFor(() => expect(q.server.callsTo("DELETE", `/relationships/${gone.id}`)).toHaveLength(1));
    expect(asked.mock.calls[0]![0]).toContain(asks);
    await waitFor(() => expect(rows(q)).toHaveLength(3));
    expect(screen.queryByTestId("connection-panel")).toBeNull();
  });

  it("offers End to someone who may update the other end alone", async () => {
    const q = await mount({ canUpdate: false });
    await open(q, "Room display", /^Connected/);
    expect(inPanel("End Room display")).toBeTruthy();
  });

  it("ends nothing when the confirm is cancelled, and shows a refusal in the panel", async () => {
    answerConfirms(false);
    const q = await mount({ routes: () => ({ "DELETE /relationships/{id}": reply({ status: 403, title: "Forbidden", detail: "You are missing component:update on either end." }, 403) }) });
    const panel = await open(q, "Power conditioner", /^Powered/);
    fireEvent.click(inPanel("End Power conditioner"));
    await q.server.settle();
    expect(q.server.calls.filter((c) => c.method !== "GET")).toHaveLength(0);
    answerConfirms(true);
    fireEvent.click(inPanel("End Power conditioner"));
    await waitFor(() => expect(within(panel).getByRole("alert").textContent).toContain("Not allowed: You are missing component:update"));
    expect(rows(q)).toHaveLength(4);
  });

  it("removes its own host after a confirm, and offers no way to on what it hosts", async () => {
    const q = await mount({
      deps: { ...hosts, upstreams: [hosted("bar-a", "switch-1")] },
      routes: (state) => ({
        "DELETE /components/{name}/dependencies/{kind}/{upstream}": () => {
          state.deps = hosts;
          return reply(null, 204);
        },
      }),
    });
    await open(q, "Touch panel", /^Hosts/);
    expect(screen.queryByRole("button", { name: /^(End|Remove) / })).toBeNull();
    fireEvent.click(inPanel("Close"));
    await waitFor(() => expect(screen.queryByTestId("connection-panel")).toBeNull());
    await open(q, "Core switch", /^Hosted by/);
    fireEvent.click(inPanel("Remove Core switch"));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/is no longer shown as what this component runs on/)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole("button", { name: "Remove" }));
    await waitFor(() => expect(q.server.callsTo("DELETE", `/components/${BAR}/dependencies/host/${SWITCH}`)).toHaveLength(1));
    await waitFor(() => expect(rows(q)).toHaveLength(4));
  });

  // A network link names the port the component is plugged into, and a port the switch
  // reports down explains it (#2875).
  it("marks a port the switch reports down, in the row and in the panel", async () => {
    const q = await mount(fedBy(conn("switch-1", "bar-a", "network-link", "ge3", { port_state: "down" })));
    expect(rowOf(q, "Core switch", /^Connected to Core switch, port ge3\./).getByTestId("port-down")).toBeTruthy();
    const panel = await open(q, "Core switch", /^Connected to/);
    expect(flat(panel)).toContain("Portge3port down");
    expect(await tipOf(within(panel).getByRole("button", { name: "More about port down" }))).toContain("Core switch reports it down");
  });

  it("marks no port down while the switch reports it up", async () => {
    const q = await mount(fedBy(conn("switch-1", "bar-a", "network-link", "ge3", { port_state: "up" })));
    expect(q.queryByTestId("port-down")).toBeNull();
    expect(q.queryByTestId("port-unknown")).toBeNull();
  });

  it("says so when the switch reports no link on the named port, so a mistyped port is visible", async () => {
    const q = await mount(fedBy(conn("switch-1", "bar-a", "network-link", "Ge3", { port_state: "unknown" })));
    expect(q.queryByTestId("port-down")).toBeNull();
    expect(rowOf(q, "Core switch", /^Connected to Core switch, port Ge3\./).getByTestId("port-unknown")).toBeTruthy();
    expect(flat(await open(q, "Core switch", /^Connected to/))).toContain("PortGe3no link reported");
  });

  it("marks the ports of what is plugged into it, on the switch's own page", async () => {
    const q = await mount({ rels: [conn("bar-a", "panel-1", "network-link", "ge2", { port_state: "down" }), conn("bar-a", "display-1", "network-link", "ge33", { port_state: "unknown" })] });
    expect(rowOf(q, "Touch panel", /^Connected to Touch panel, on port ge2/).getByTestId("port-down")).toBeTruthy();
    expect(rowOf(q, "Room display", /^Connected to Room display, on port ge33/).getByTestId("port-unknown")).toBeTruthy();
  });

  it("lists what is on a switch's ports in port order, not by the name of what is plugged in", async () => {
    const q = await mount({ deps: noHosts, rels: [conn("bar-a", "power-1", "network-link", "ge10"), conn("bar-a", "display-1", "network-link", "ge2"), conn("bar-a", "panel-1", "network-link", "ge1")] });
    expect(rows(q).map((r) => [flat(cell(r, "Name")), flat(cell(r, "Connection"))])).toEqual([
      ["Touch panel", "ge1"],
      ["Room display", "ge2"],
      ["Power conditioner", "ge10"],
    ]);
  });

  // The bar on the switch's port ge1, as the switch proposes it.
  const pendingOn = (over: Partial<Approval> = {}, connection: Partial<ProposedConnection> = {}): Approval =>
    ({
      id: "proposed_connection~1~x", kind: "proposed_connection", subject: { kind: "port", name: "ge1" }, upstream: { kind: "component", id: SWITCH, name: "switch-1", label: "Core switch" },
      choices: [{ kind: "component", id: BAR, name: "bar-a", label: "Video bar A" }], found: 1, more: false, current_hidden: false, can_approve: true, permissions: [], missing: [], locations: [],
      proposed_at: new Date(now).toISOString(),
      connection: {
        kind: "network-link", upstream_port: "ge1", ends: [], also_proposed: [],
        evidence: [
          { table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "bar-a", port: "ge1" },
          { table: "dot1qTpFdbTable", row: "1.2.0.0.0.0.1", field: "dot1qTpFdbAddress", value: "02:00:00:00:00:01", port: "ge1" },
        ],
        ...connection,
      },
      ...over,
    }) as Approval;

  it("lists a proposed connection as pending, with its evidence in its panel", async () => {
    const q = await mount({ approvals: [pendingOn()] });
    const [first] = rows(q);
    expect([flat(cell(first!, "Name")), said(first!), flat(cell(first!, "Status"))]).toEqual(["Core switch", "Connected to Core switch, port ge1. Network link", "pending"]);
    const panel = within(await open(q, "Core switch", /^Connected to/, "pending-panel"));
    expect(panel.getByText(/names itself bar-a/)).toBeTruthy();
    expect(panel.getByText(/learned this component's MAC address 02:00:00:00:00:01 on ge1/)).toBeTruthy();
    // It is no record a match looked up.
    expect(panel.queryByText("Matched on")).toBeNull();
  });

  it("flags an entry that puts the component on another port", async () => {
    const q = await mount({ approvals: [pendingOn({}, { evidence: [{ table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "m", port: "ge4" }] })] });
    expect(within(await open(q, "Core switch", /^Connected to/, "pending-panel")).getByTestId("proposal-disagrees").textContent).toContain("ge4");
  });

  it("says in its panel which connection a move ends, and what the reader is missing", async () => {
    const missing = [{ end: "upstream" as const, permission: "command:issue" as const, on: { kind: "component", id: SWITCH, name: "switch-1", label: "Core switch" } }];
    const q = await mount({ approvals: [pendingOn({ can_approve: false, missing: missing as Approval["missing"] }, { ends: [{ relationship_id: uuidFor("old"), kind: "network-link", upstream_port: "ge7" }] })] });
    expect(q.queryByRole("checkbox")).toBeNull();
    const panel = await open(q, "Core switch", /^Connected to/, "pending-panel");
    expect(within(panel).getByTestId("approval-ends").textContent).toContain("on port ge7");
    expect(within(panel).getByTestId("approval-missing").textContent).toBe("Missing command:issue on Core switch");
    expect(screen.queryByRole("button", { name: /^(Approve|Reject)$/ })).toBeNull();
  });

  // Rows are picked and approved from the list too, with no panel open.
  it("says on the row's status what a move ends and what else is proposed on the port", async () => {
    const q = await mount({
      approvals: [pendingOn({}, { ends: [{ relationship_id: uuidFor("old"), kind: "network-link", upstream_port: "ge7" }], also_proposed: [{ kind: "component", id: PANEL, name: "panel-1", label: "Touch panel" }] })],
    });
    const tip = await tipOf(cell(rows(q)[0]!, "Status").querySelector(".badge")!);
    expect(tip).toContain("Ends: connected to, on port ge7");
    expect(tip).toContain("One device on this port, also proposed: Touch panel");
  });

  it("approves one from the list, and the connection takes its place", async () => {
    const made = conn("switch-1", "bar-a", "network-link", "ge1", { port_state: "up" });
    const q = await mount({
      approvals: [pendingOn()],
      routes: (state) => ({
        "POST /approvals:approve": () => {
          state.approvals = [];
          state.rels = [...cables, made];
          return { results: [{ id: pendingOn().id, outcome: "approved", relationship_id: made.id }] };
        },
      }),
    });
    fireEvent.click(q.getByRole("checkbox", { name: "Pick Core switch" }));
    fireEvent.click(q.getByRole("button", { name: "Approve 1" }));
    await waitFor(() => expect(q.server.callsTo("POST", "/approvals:approve").map((c) => c.body)).toEqual([{ items: [{ id: pendingOn().id, choice: BAR }] }]));
    await waitFor(() => expect(lineOf(q, "Core switch", /^Connected to Core switch, port ge1\./).getAttribute("data-state")).toBe("linked"));
  });

  it("rejects one from its panel, making nothing", async () => {
    const q = await mount({
      approvals: [pendingOn()],
      routes: (state) => ({
        "POST /approvals:reject": () => {
          state.approvals = [];
          return { results: [{ id: pendingOn().id, outcome: "rejected" }] };
        },
      }),
    });
    await open(q, "Core switch", /^Connected to/, "pending-panel");
    fireEvent.click(inPanel("Reject"));
    await waitFor(() => expect(q.server.callsTo("POST", "/approvals:reject")).toHaveLength(1));
    await waitFor(() => expect(screen.queryByTestId("pending-panel")).toBeNull());
    expect(rows(q)).toHaveLength(4);
  });

  it("shows a refused decision in place and keeps the row", async () => {
    const q = await mount({
      approvals: [pendingOn()],
      routes: () => ({ "POST /approvals:approve": { results: [{ id: pendingOn().id, outcome: "refused", status: 403, reason: "you need command:issue on switch-1" }] } }),
    });
    const panel = await open(q, "Core switch", /^Connected to/, "pending-panel");
    fireEvent.click(inPanel("Approve"));
    await waitFor(() => expect(within(panel).getByRole("status").textContent).toContain("you need command:issue on switch-1"));
    expect(rows(q)).toHaveLength(5);
  });

  it("asks for nothing pending for a reader who may update no component", async () => {
    const q = await mount({ canUpdate: false, canDecide: false, approvals: [pendingOn()] });
    expect(rows(q)).toHaveLength(4);
    expect(q.server.callsTo("GET", "/approvals")).toHaveLength(0);
  });
});

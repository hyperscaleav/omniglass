import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import RuleBindings from "./RuleBindings";
import { useRead } from "../lib/read";
import { systemHealthQuery } from "../lib/health";
import { fleetAlarmsQuery } from "../lib/alarms";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pickInPicker } from "./ui/Picker.testkit";
import { type RuleBinding, type RuleKind } from "../lib/rule_bindings";
import { reply, serve, type Req } from "../testing/server";

// A rule's bindings (#3257): where it applies, listed on its blade, each with
// what it names and what it overrides there; bound and unbound here, each
// point on its own permission. The same component for every rule kind.
const RULE = { namespace: "local", name: "too-hot" };
// Each binding carries its point's uuid and what the caller may do to it, and
// the list the points the caller may bind at: the server's answers.
const rows: RuleBinding[] = [
  { id: uuidFor("b1"), address: "product:kestrel", point: "product", pointId: uuidFor("kestrel"), name: "kestrel", official: false, overrides: {}, actions: ["update", "delete"] },
  { id: uuidFor("b2"), address: "component:display-1", point: "component", pointId: uuidFor("display-1"), name: "display-1", official: false, overrides: { severity: "high", fire_sustain: "1m0s" }, actions: ["update", "delete"] },
  { id: uuidFor("b3"), address: "transport:icmp", point: "transport", name: "icmp", official: true, overrides: {}, actions: ["update"] },
];
// Everyone below holds every permission: what is offered is the server's
// answer alone, never worked out from the caller's grants.
const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

// The route each kind's rules live under.
const BASE: Record<RuleKind, string> = {
  "component-event": "/event-rules",
  "system-event": "/system-event-rules",
  "component-calc": "/calc-rules",
  "system-calc": "/system-calc-rules",
};

// wire is a binding as the bindings view sends it: the row and what the caller may do.
const wire = (b: RuleBinding) => ({
  binding: { id: b.id, address: b.address, point: b.point, point_id: b.pointId, point_name: b.name, official: b.official, overrides: b.overrides },
  actions: b.actions,
});

// offered is the bind-options view's answer per point: the points the rule
// fits, by its bind's own fit, that the caller may bind at.
async function mount(opts: { me?: Me; bindings?: RuleBinding[]; kind?: RuleKind; bindPoints?: string[]; offered?: { product: string[]; component: string[]; transport?: string[] } } = {}) {
  const kind = opts.kind ?? "component-event";
  const offered = opts.offered ?? { product: [uuidFor("kestrel"), uuidFor("kestrel-local")], component: [uuidFor("display-1")] };
  const ids: Record<string, string[]> = { product: offered.product, component: offered.component, transport: offered.transport ?? ["icmp"] };
  const rule = `${BASE[kind]}/{namespace}/{name}`;
  const server = serve({
    "/auth/me": opts.me ?? owner,
    [`/views${rule}/bindings`]: { bindings: (opts.bindings ?? rows).map(wire), bind_points: opts.bindPoints ?? ["product", "component"] },
    [`/views${rule}/bind-options`]: (req: Req) => ({ ids: ids[req.query.get("point") ?? ""] ?? [] }),
    [`POST ${rule}/bindings`]: {},
    [`DELETE ${rule}/bindings/{binding}`]: () => reply(null, 204),
    "/transports": {
      transports: [
        { name: "icmp", description: "ICMP echo / ping reachability and RTT.", held: false, built: true },
        { name: "tcp", description: "Raw TCP.", held: true, built: true },
      ],
    },
    "/products": {
      products: [
        { id: uuidFor("kestrel"), namespace: "builtin", name: "kestrel", label: "Kestrel VRoom", official: true },
        { id: uuidFor("kestrel-local"), namespace: "local", name: "kestrel", label: "Kestrel VRoom (ours)", official: false },
      ],
    },
    "/components": {
      components: [
        { id: uuidFor("display-1"), name: "display-1", label: "Display 1", location: "HQ", actions: ["update"] },
        { id: uuidFor("display-2"), name: "display-2", label: "Display 2", location: "Branch", actions: [] },
      ],
    },
  });
  render(() => (
    <RuleBindings kind={kind} rule={RULE} label="Too hot" />
  ));
  await server.settle();
  return server;
}

describe("a rule's bindings (#3257)", () => {
  it("lists each binding with its point, what it names and what it overrides", async () => {
    await mount();
    const product = screen.getByTestId("binding-product:kestrel");
    expect(within(product).getByText("product")).toBeInTheDocument();
    // A binding that overrides nothing takes no line: only what differs shows.
    expect(product.textContent).not.toContain("inherits");
    const comp = screen.getByTestId("binding-component:display-1");
    expect(within(comp).getByText("Display 1")).toBeInTheDocument();
    expect(within(comp).getByText("severity high, fire after 1m0s")).toBeInTheDocument();
    expect(within(screen.getByTestId("binding-transport:icmp")).getByText("shipped")).toBeInTheDocument();
  });

  // The list holds only the bindings the reader may read (#4100).
  it.each([
    ["a reader of everything", ["*:read"], true],
    ["a reader of one location", [], false],
  ])("counts bindings only for who sees them all: %s", async (_who, fleet, counted) => {
    await mount({ me: { ...owner, fleet_permissions: fleet } });
    await screen.findByTestId("binding-product:kestrel");
    expect(screen.getByTestId("rule-bindings").textContent!.includes("Bound to (3)")).toBe(counted);
  });

  it("says once that every binding shipped with the platform, not on each row", async () => {
    const shipped = ["http", "https", "icmp"].map((n, i): RuleBinding => ({ id: uuidFor(`s${i}`), address: `transport:${n}`, point: "transport", name: n, official: true, overrides: {}, actions: [] }));
    await mount({ bindings: shipped });
    // The point and shipped, alike on every row, are each said once.
    for (const n of ["http", "https", "icmp"]) {
      expect(within(screen.getByTestId(`binding-transport:${n}`)).queryByText("shipped")).toBeNull();
      expect(within(screen.getByTestId(`binding-transport:${n}`)).queryByText("transport")).toBeNull();
    }
    expect(screen.getByTestId("bindings-shared")).toHaveTextContent("Each on a transport, shipped with the platform.");
  });

  it("names a binding to every system in words, with nothing to open or unbind (#3645)", async () => {
    await mount({ kind: "system-event", bindings: [{ id: uuidFor("pf"), address: "platform", point: "platform", name: "platform", official: true, overrides: {}, actions: ["update"] }] });
    const row = screen.getByTestId("binding-platform");
    expect(row).toHaveTextContent(/^every systemshipped$/);
    expect(within(row).queryByRole("link")).toBeNull();
    expect(within(row).queryByRole("button")).toBeNull();
  });

  it("offers to unbind only the bindings the server says the caller may delete", async () => {
    await mount();
    expect(within(screen.getByTestId("binding-transport:icmp")).queryByRole("button")).toBeNull();
    expect(within(screen.getByTestId("binding-product:kestrel")).getByRole("button", { name: "Unbind from product kestrel" })).toBeInTheDocument();
  });

  it("teaches a rule bound nowhere and offers the bind", async () => {
    await mount({ bindings: [] });
    const empty = screen.getByTestId("bindings-empty");
    expect(empty).toHaveTextContent("Bound nowhere, so it evaluates nothing. Bind it to a product to cover every component built from it, to a transport to cover every component with an endpoint on it, or to one component.");
    expect(within(empty).getByRole("button", { name: "Bind" })).toBeInTheDocument();
  });

  // The list holds only the bindings the reader may read, so an empty one says
  // the rule is bound nowhere only to who may read them all (#4137).
  for (const kind of ["component-event", "system-event"] as const) {
    it.each([
      ["a reader of everything who may bind", ["*:read"], ["component"], "Bound nowhere, so it evaluates nothing.", true],
      ["a reader of everything who may not", ["*:read"], [], "Bound nowhere, so it evaluates nothing.", false],
      ["a reader of one location who may bind", [], ["component"], "No binding you can see.", true],
      ["a reader of one location who may not", [], [], "No binding you can see.", false],
    ])(`says a ${kind} rule's empty bindings to %s`, async (_who, fleet, bindPoints, claim, advised) => {
      await mount({ kind, bindings: [], bindPoints, me: { ...owner, fleet_permissions: fleet } });
      const text = screen.getByTestId("bindings-empty").querySelector("span")!.textContent!;
      expect(text.startsWith(claim)).toBe(true);
      expect(text.includes("Bind it to")).toBe(advised);
      if (!advised) expect(text).toBe(claim);
    });
  }

  it("says the same for a system rule, in a standard's words", async () => {
    await mount({ bindings: [], kind: "system-calc" });
    expect(screen.getByTestId("bindings-empty")).toHaveTextContent("Bind it to a standard to cover every system built to it, or to one system.");
  });

  it("binds the rule to a product", async () => {
    const server = await mount();
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    await pickInPicker(screen.getByLabelText("Bind to product"), "Kestrel VRoom");
    fireEvent.click(within(screen.getByTestId("bind-form")).getByRole("button", { name: "Bind" }));
    await waitFor(() => expect(server.callsTo("POST", "/event-rules/local/too-hot/bindings")).toHaveLength(1));
    // By uuid: the builtin kestrel, never the local row of the same name.
    expect(server.callsTo("POST", "/event-rules/local/too-hot/bindings")[0]).toMatchObject({ body: { product: uuidFor("kestrel") } });
  });

  // A transport is a point like the others (#3224): offered where the view
  // says the rule fits (its probe lands the key) and the caller may bind,
  // and bound by its name.
  it("binds the rule to a transport the view offers", async () => {
    const server = await mount({ bindPoints: ["product", "component", "transport"] });
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    fireEvent.click(screen.getByRole("radio", { name: "A transport" }));
    const input = screen.getByLabelText("Bind to transport");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).queryByText("tcp")).toBeNull();
    await pickInPicker(screen.getByLabelText("Bind to transport"), "icmp");
    fireEvent.click(within(screen.getByTestId("bind-form")).getByRole("button", { name: "Bind" }));
    await waitFor(() => expect(server.callsTo("POST", "/event-rules/local/too-hot/bindings")).toHaveLength(1));
    expect(server.callsTo("POST", "/event-rules/local/too-hot/bindings")[0]).toMatchObject({ body: { transport: "icmp" } });
  });

  // A binding opens and clears alarms, and they move health: both are read
  // again, so a page behind the blade never shows what the binding ended.
  it("reads system health and the fleet's alarms again after a write", async () => {
    answerConfirms(true);
    const server = await mount();
    server.set("/systems/{name}/health", { owner: "boardroom", health: "healthy", members: [], slots: [], systems: [], transitions: [] });
    server.set("/alarms", { alarms: [] });
    render(() => {
      const h = useRead(systemHealthQuery, () => ["boardroom"] as const);
      const a = useRead(fleetAlarmsQuery, () => [{}] as const);
      return <span data-testid="reads">{h.data ? "health" : ""}{a.data ? "alarms" : ""}</span>;
    });
    await server.settle();
    expect(screen.getByTestId("reads").textContent).toBe("healthalarms");
    const reads = () => [server.callsTo("GET", "/systems/boardroom/health").length, server.callsTo("GET", "/alarms").length];
    const before = reads();
    fireEvent.click(screen.getByRole("button", { name: "Unbind from product kestrel" }));
    await waitFor(() => expect(reads()).toEqual(before.map((n) => n + 1)));
  });

  it("unbinds once confirmed", async () => {
    answerConfirms(true);
    const server = await mount();
    fireEvent.click(screen.getByRole("button", { name: "Unbind from component display-1" }));
    await waitFor(() => expect(server.callsTo("DELETE", `/event-rules/local/too-hot/bindings/${uuidFor("b2")}`)).toHaveLength(1));
  });

  it("offers only the points the server says the caller may bind at", async () => {
    await mount({ bindPoints: ["component"] });
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    expect(screen.getByLabelText("Bind to component")).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: "A product" })).toBeNull();
  });

  it("lists only the components the view offers in the picker", async () => {
    await mount({ bindPoints: ["component"] });
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    const input = screen.getByLabelText("Bind to component");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).getByText("Display 1")).toBeInTheDocument();
    expect(within(list).queryByText("Display 2")).toBeNull();
  });

  // The rule does not fit the local kestrel (no component answers the
  // transport its key needs): the view leaves it out, and so does the picker.
  it("lists only the products the rule fits, as the view says", async () => {
    await mount({ offered: { product: [uuidFor("kestrel")], component: [] } });
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    const input = screen.getByLabelText("Bind to product");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).getByText("Kestrel VRoom")).toBeInTheDocument();
    expect(within(list).queryByText("Kestrel VRoom (ours)")).toBeNull();
  });

  it("offers nothing to change where the server says nothing may be", async () => {
    await mount({ bindPoints: [], bindings: rows.map((r) => ({ ...r, actions: [] })) });
    expect(screen.queryByRole("button", { name: "Bind" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Unbind/ })).toBeNull();
  });
});

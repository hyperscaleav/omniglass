import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import RuleBindings from "./RuleBindings";
import { ME_KEY, type Me } from "../lib/auth";
import { PRODUCTS_KEY } from "../lib/products";
import { COMPONENTS_KEY } from "../lib/components";
import { TRANSPORTS_KEY } from "../lib/endpoints";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pickInPicker } from "./ui/Picker.testkit";
import { bindOptionsKey, bindingsKey, type RuleBinding, type RuleKind } from "../lib/rule_bindings";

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

type Call = { method: string; path: string; body: unknown };
let calls: Call[] = [];
function stub() {
  calls = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const req = input as Request;
    const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.clone().text();
    const path = decodeURIComponent(new URL(req.url).pathname);
    calls.push({ method: req.method, path, body: text ? JSON.parse(text) : undefined });
    if (req.method === "DELETE") return new Response(null, { status: 204 });
    return new Response(JSON.stringify(req.method === "GET" ? { bindings: [] } : {}), { status: 200, headers: { "Content-Type": "application/json" } });
  });
}

// offered is the bind-options view's answer per point: the points the rule
// fits, by its bind's own fit, that the caller may bind at.
function mount(opts: { me?: Me; bindings?: RuleBinding[]; kind?: RuleKind; bindPoints?: string[]; offered?: { product: string[]; component: string[]; transport?: string[] } } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], opts.me ?? owner);
  const kind = opts.kind ?? "component-event";
  qc.setQueryData([...bindingsKey(kind, RULE)], { bindings: opts.bindings ?? rows, bindPoints: opts.bindPoints ?? ["product", "component"] });
  const offered = opts.offered ?? { product: [uuidFor("kestrel"), uuidFor("kestrel-local")], component: [uuidFor("display-1")] };
  qc.setQueryData([...bindOptionsKey(kind, RULE, "product")], offered.product);
  qc.setQueryData([...bindOptionsKey(kind, RULE, "component")], offered.component);
  qc.setQueryData([...bindOptionsKey(kind, RULE, "transport")], offered.transport ?? ["icmp"]);
  qc.setQueryData([...TRANSPORTS_KEY], [
    { name: "icmp", description: "ICMP echo / ping reachability and RTT.", held: false, built: true },
    { name: "tcp", description: "Raw TCP.", held: true, built: true },
  ]);
  qc.setQueryData([...PRODUCTS_KEY], [
    { id: uuidFor("kestrel"), namespace: "builtin", name: "kestrel", label: "Kestrel VRoom", official: true },
    { id: uuidFor("kestrel-local"), namespace: "local", name: "kestrel", label: "Kestrel VRoom (ours)", official: false },
  ]);
  qc.setQueryData([...COMPONENTS_KEY], [
    { id: uuidFor("display-1"), name: "display-1", label: "Display 1", location: "HQ", actions: ["update"] },
    { id: uuidFor("display-2"), name: "display-2", label: "Display 2", location: "Branch", actions: [] },
  ]);
  render(() => (
    <QueryClientProvider client={qc}>
      <Router root={(props) => <>{props.children}</>}>
        <Route path="*" component={() => <RuleBindings kind={kind} rule={RULE} label="Too hot" />} />
      </Router>
    </QueryClientProvider>
  ));
}

afterEach(() => vi.restoreAllMocks());

describe("a rule's bindings (#3257)", () => {
  it("lists each binding with its point, what it names and what it overrides", () => {
    stub();
    mount();
    const product = screen.getByTestId("binding-product:kestrel");
    expect(within(product).getByText("product")).toBeInTheDocument();
    // A binding that overrides nothing takes no line: only what differs shows.
    expect(product.textContent).not.toContain("inherits");
    const comp = screen.getByTestId("binding-component:display-1");
    expect(within(comp).getByText("Display 1")).toBeInTheDocument();
    expect(within(comp).getByText("severity high, fire after 1m0s")).toBeInTheDocument();
    expect(within(screen.getByTestId("binding-transport:icmp")).getByText("shipped")).toBeInTheDocument();
  });

  it("says once that every binding shipped with the platform, not on each row", () => {
    stub();
    const shipped = ["http", "https", "icmp"].map((n, i): RuleBinding => ({ id: uuidFor(`s${i}`), address: `transport:${n}`, point: "transport", name: n, official: true, overrides: {}, actions: [] }));
    mount({ bindings: shipped });
    // The point and shipped, alike on every row, are each said once.
    for (const n of ["http", "https", "icmp"]) {
      expect(within(screen.getByTestId(`binding-transport:${n}`)).queryByText("shipped")).toBeNull();
      expect(within(screen.getByTestId(`binding-transport:${n}`)).queryByText("transport")).toBeNull();
    }
    expect(screen.getByTestId("bindings-shared")).toHaveTextContent("Each on a transport, shipped with the platform.");
  });

  it("offers to unbind only the bindings the server says the caller may delete", () => {
    stub();
    mount();
    expect(within(screen.getByTestId("binding-transport:icmp")).queryByRole("button")).toBeNull();
    expect(within(screen.getByTestId("binding-product:kestrel")).getByRole("button", { name: "Unbind from product kestrel" })).toBeInTheDocument();
  });

  it("teaches a rule bound nowhere and offers the bind", () => {
    stub();
    mount({ bindings: [] });
    const empty = screen.getByTestId("bindings-empty");
    expect(empty).toHaveTextContent("Bound nowhere, so it evaluates nothing. Bind it to a product to cover every component built from it, to a transport to cover every component with an endpoint on it, or to one component.");
    expect(within(empty).getByRole("button", { name: "Bind" })).toBeInTheDocument();
  });

  it("says the same for a system rule, in a standard's words", () => {
    stub();
    mount({ bindings: [], kind: "system-calc" });
    expect(screen.getByTestId("bindings-empty")).toHaveTextContent("Bind it to a standard to cover every system built to it, or to one system.");
  });

  it("binds the rule to a product", async () => {
    stub();
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    await pickInPicker(screen.getByLabelText("Bind to product"), "Kestrel VRoom");
    fireEvent.click(within(screen.getByTestId("bind-form")).getByRole("button", { name: "Bind" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    // By uuid: the builtin kestrel, never the local row of the same name.
    expect(calls.find((c) => c.method === "POST")).toMatchObject({ path: "/api/v1/event-rules/local/too-hot/bindings", body: { product: uuidFor("kestrel") } });
  });

  // A transport is a point like the others (#3224): offered where the view
  // says the rule fits (its probe lands the key) and the caller may bind,
  // and bound by its name.
  it("binds the rule to a transport the view offers", async () => {
    stub();
    mount({ bindPoints: ["product", "component", "transport"] });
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
    await waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(calls.find((c) => c.method === "POST")).toMatchObject({ path: "/api/v1/event-rules/local/too-hot/bindings", body: { transport: "icmp" } });
  });

  it("unbinds once confirmed", async () => {
    stub();
    answerConfirms(true);
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Unbind from component display-1" }));
    await waitFor(() => expect(calls.some((c) => c.method === "DELETE")).toBe(true));
    expect(calls.find((c) => c.method === "DELETE")!.path).toBe(`/api/v1/event-rules/local/too-hot/bindings/${uuidFor("b2")}`);
  });

  it("offers only the points the server says the caller may bind at", async () => {
    stub();
    mount({ bindPoints: ["component"] });
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    expect(screen.getByLabelText("Bind to component")).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: "A product" })).toBeNull();
  });

  it("lists only the components the view offers in the picker", async () => {
    stub();
    mount({ bindPoints: ["component"] });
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
    stub();
    mount({ offered: { product: [uuidFor("kestrel")], component: [] } });
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    const input = screen.getByLabelText("Bind to product");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).getByText("Kestrel VRoom")).toBeInTheDocument();
    expect(within(list).queryByText("Kestrel VRoom (ours)")).toBeNull();
  });

  it("offers nothing to change where the server says nothing may be", () => {
    stub();
    mount({ bindPoints: [], bindings: rows.map((r) => ({ ...r, actions: [] })) });
    expect(screen.queryByRole("button", { name: "Bind" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Unbind/ })).toBeNull();
  });
});

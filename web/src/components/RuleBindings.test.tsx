import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import RuleBindings from "./RuleBindings";
import { ME_KEY, type Me } from "../lib/auth";
import { PRODUCTS_KEY } from "../lib/products";
import { COMPONENTS_KEY } from "../lib/components";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pickInPicker } from "./ui/Picker.testkit";
import { bindingsKey, type RuleBinding, type RuleKind } from "../lib/rule_bindings";

// A rule's bindings (#3257): where it applies, listed on its blade, each with
// what it names and what it overrides there; bound and unbound here, each
// point on its own permission. The same component for every rule kind.
const RULE = { namespace: "local", name: "too-hot" };
const rows: RuleBinding[] = [
  { id: uuidFor("b1"), address: "product:kestrel", point: "product", name: "kestrel", official: false, overrides: {} },
  { id: uuidFor("b2"), address: "component:display-1", point: "component", name: "display-1", official: false, overrides: { severity: "high", fire_sustain: "1m0s" } },
  { id: uuidFor("b3"), address: "transport:icmp", point: "transport", name: "icmp", official: true, overrides: {} },
];
const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
// A technician whose grant reaches some components: no all-scope product update.
const tech: Me = { user: { id: "t", kind: "person" }, permissions: ["*:read", "component:update"], fleet_permissions: ["*:read"], grants: [] };
const viewer: Me = { user: { id: "v", kind: "person" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [] };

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

function mount(opts: { me?: Me; bindings?: RuleBinding[]; kind?: RuleKind } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], opts.me ?? owner);
  const kind = opts.kind ?? "component-event";
  qc.setQueryData([...bindingsKey(kind, RULE)], opts.bindings ?? rows);
  qc.setQueryData([...PRODUCTS_KEY], [{ id: uuidFor("kestrel"), namespace: "builtin", name: "kestrel", label: "Kestrel VRoom", official: true }]);
  qc.setQueryData([...COMPONENTS_KEY], [{ id: uuidFor("display-1"), name: "display-1", label: "Display 1", location: "HQ" }]);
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
    expect(within(product).getByText("inherits every field")).toBeInTheDocument();
    const comp = screen.getByTestId("binding-component:display-1");
    expect(within(comp).getByText("Display 1")).toBeInTheDocument();
    expect(within(comp).getByText("severity high, fire after 1m0s")).toBeInTheDocument();
    expect(within(screen.getByTestId("binding-transport:icmp")).getByText("shipped")).toBeInTheDocument();
  });

  it("never offers to unbind a shipped binding", () => {
    stub();
    mount();
    expect(within(screen.getByTestId("binding-transport:icmp")).queryByRole("button")).toBeNull();
    expect(within(screen.getByTestId("binding-product:kestrel")).getByRole("button", { name: "Unbind from product kestrel" })).toBeInTheDocument();
  });

  it("teaches a rule bound nowhere and offers the bind", () => {
    stub();
    mount({ bindings: [] });
    const empty = screen.getByTestId("bindings-empty");
    expect(empty).toHaveTextContent("Bound nowhere, so it evaluates nothing. Bind it to a product to cover every component built from it, or to one component.");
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
    expect(calls.find((c) => c.method === "POST")).toMatchObject({ path: "/api/v1/event-rules/local/too-hot/bindings", body: { product: "builtin/kestrel" } });
  });

  it("unbinds once confirmed", async () => {
    stub();
    answerConfirms(true);
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Unbind from component display-1" }));
    await waitFor(() => expect(calls.some((c) => c.method === "DELETE")).toBe(true));
    expect(calls.find((c) => c.method === "DELETE")!.path).toBe(`/api/v1/event-rules/local/too-hot/bindings/${uuidFor("b2")}`);
  });

  it("offers a technician one component, never a product", async () => {
    stub();
    mount({ me: tech });
    expect(within(screen.getByTestId("binding-product:kestrel")).queryByRole("button")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Bind" }));
    expect(screen.getByLabelText("Bind to component")).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: "A product" })).toBeNull();
  });

  it("offers a viewer nothing to change", () => {
    stub();
    mount({ me: viewer });
    expect(screen.queryByRole("button", { name: "Bind" })).toBeNull();
    expect(screen.queryByRole("button", { name: /Unbind/ })).toBeNull();
  });
});

import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import EffectiveRules from "./EffectiveRules";
import { type Me } from "../lib/auth";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pickInPicker } from "./ui/Picker.testkit";
import { type RuleBinding } from "../lib/rule_bindings";
import { reply, serve, type Req } from "../testing/server";

// An entity's effective rules (#3257): every rule that applies to a component
// (or product, standard, system: the same component, configured by the entity),
// how it reaches, and field by field what is inherited and what is overridden
// here. An author overrides a field here, hands it back, binds a rule here or
// unbinds it; a reader sees the same rows read-only. The reads and the writes
// are answered by the fake server.
const COMP = uuidFor("display-1");
const PB = uuidFor("binding-product");
const CB = uuidFor("binding-component");
const tooHot = {
  rule: "too-hot", rule_namespace: "local", sample_key: "temperature-c", enabled: true, severity: "high",
  fire_criteria: { expr: "value > 40" }, fire_sustain: "30s", clear_sustain: "0s",
  fields: { severity: { from: "product", binding_id: PB }, fire_sustain: { from: "component", binding_id: CB } },
  bound_via: ["product", "component"], here_binding_id: CB,
};
const lampHours = {
  rule: "lamp-hours", rule_namespace: "builtin", sample_key: "lamp-hours", enabled: true,
  fire_criteria: { expr: "value > 2000" }, fire_sustain: "0s", clear_sustain: "0s", fields: {}, bound_via: ["product"],
};
// A twin: another room's component of the same name, bound on its own.
const TWIN = uuidFor("display-1-room-b");
const TB = uuidFor("binding-twin");
const bindings: RuleBinding[] = [
  { id: PB, address: "product:kestrel", point: "product", pointId: uuidFor("kestrel"), name: "kestrel", official: false, overrides: { severity: "high" }, actions: ["update", "delete"] },
  { id: CB, address: "component:display-1", point: "component", pointId: COMP, name: "display-1", official: false, overrides: { fire_sustain: "30s" }, actions: ["update", "delete"] },
];
const twinBindings: RuleBinding[] = [
  bindings[0],
  { id: TB, address: "component:display-1", point: "component", pointId: TWIN, name: "display-1", official: false, overrides: { severity: "warning" }, actions: ["update", "delete"] },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

// A binding as the bindings view sends it.
const wireBinding = (b: RuleBinding) => ({
  binding: { id: b.id, address: b.address, point: b.point, point_id: b.pointId, point_name: b.name, official: b.official, overrides: b.overrides },
  actions: b.actions,
});

const catalogEvent = [
  { namespace: "local", name: "too-hot", label: "Too hot", official: false, enabled: true },
  { namespace: "builtin", name: "lamp-hours", label: "Lamp hours", official: true, enabled: true },
  { namespace: "local", name: "fan-stalled", label: "Fan stalled", official: false, enabled: true },
];
const catalogCalc = [{ namespace: "local", name: "tcp-worst", label: "Slowest TCP", official: false, enabled: true }];

async function mount(opts: { me?: Me; actions?: string[]; rules?: unknown[]; calc?: unknown[]; fail?: boolean } = {}) {
  // What the caller may do here is the server's answer, sent with the read.
  const actions = opts.actions ?? ["bind"];
  const down = () => reply({ title: "Internal Server Error", status: 500, detail: "the database is away" }, 500);
  const server = serve({
    "/auth/me": opts.me ?? owner,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/views/components/{name}/event-rules": opts.fail ? down : { event_rules: opts.rules ?? [tooHot, lampHours], actions },
    "/views/components/{name}/calc-rules": opts.fail ? down : { calc_rules: opts.calc ?? [], actions },
    "/products": { products: [] },
    "/components": { components: [] },
    "/event-rules": { event_rules: catalogEvent },
    "/calc-rules": { calc_rules: catalogCalc },
    "/views/event-rules/{namespace}/{name}/bindings": (req: Req) => ({
      bindings: (req.params.name === "too-hot" ? bindings : twinBindings).map(wireBinding),
      bind_points: ["product", "component"],
    }),
    "PATCH /event-rules/{namespace}/{name}/bindings/{binding}": {},
    "POST /event-rules/{namespace}/{name}/bindings": {},
    "POST /calc-rules/{namespace}/{name}/bindings": {},
    "DELETE /event-rules/{namespace}/{name}/bindings/{binding}": () => reply(null, 204),
  });
  render(() => <EffectiveRules entity={{ kind: "component", id: COMP }} parent="Kestrel VRoom" />);
  await server.settle();
  return server;
}

const row = (name: string) => screen.getByTestId(`effective-rule-${name}`);
const open = (name: string) => fireEvent.click(within(row(name)).getByRole("button", { name: `Show how ${name} applies here` }));
const field = (name: string, key: string) => within(screen.getByTestId(`rule-fields-${name}`)).getAllByRole("listitem").find((li) => li.dataset.field === key)!;

afterEach(() => vi.restoreAllMocks());

describe("an entity's effective rules (#3257)", () => {
  it("lists each rule as it applies here: its label, how it reaches, its severity and state, and what is overridden here", async () => {
    await mount();
    const a = row("too-hot");
    expect(within(a).getByText("Too hot")).toBeInTheDocument();
    expect(within(a).getByTestId("rule-via")).toHaveTextContent("bound here and through its product");
    expect(within(a).getByText("High")).toBeInTheDocument();
    expect(within(a).queryByText("enabled")).toBeNull();
    // How each reaches differs, so each row says its own.
    expect(screen.queryByTestId("rule-via-shared")).toBeNull();
    expect(within(a).getByText("1 overridden here")).toBeInTheDocument();
    const b = row("lamp-hours");
    expect(within(b).getByTestId("rule-via")).toHaveTextContent("through its product");
    expect(within(b).getByText("informational")).toBeInTheDocument();
    expect(within(b).queryByText(/overridden here/)).toBeNull();
  });

  it("marks each field inherited or overridden, and names where an inherited one comes from", async () => {
    await mount();
    open("too-hot");
    expect(field("too-hot", "fire_sustain")).toHaveAttribute("data-origin", "overridden");
    expect(within(field("too-hot", "fire_sustain")).getByText("overridden here")).toBeInTheDocument();
    expect(field("too-hot", "severity")).toHaveAttribute("data-origin", "inherited");
    expect(within(field("too-hot", "severity")).getByText("inherited from its product")).toBeInTheDocument();
    // From the rule itself is the quiet state: it says nothing.
    expect(field("too-hot", "fire_criteria")).toHaveAttribute("data-origin", "inherited");
    expect(field("too-hot", "fire_criteria").textContent).not.toContain("inherited");
    expect(within(field("too-hot", "clear_criteria")).getByText("the opposite of fires when")).toBeInTheDocument();
  });

  it("offers no write the server says the caller may not make, whatever the caller's permissions read", async () => {
    await mount({ actions: [] });
    open("too-hot");
    expect(screen.queryByRole("button", { name: /^Override / })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Inherit / })).toBeNull();
    expect(screen.queryByRole("button", { name: /Bind a .* here/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Unbind too-hot here/ })).toBeNull();
  });

  it("overrides a field on this component's own binding", async () => {
    const server = await mount();
    open("too-hot");
    fireEvent.click(screen.getByRole("button", { name: "Override Severity for too-hot" }));
    const pick = (await screen.findByLabelText("Severity for too-hot")) as HTMLSelectElement;
    await waitFor(() => expect([...pick.options].some((o) => o.value === "warning")).toBe(true));
    fireEvent.change(pick, { target: { value: "warning" } });
    fireEvent.click(screen.getByRole("button", { name: "Save Severity for too-hot" }));
    await waitFor(() => expect(server.calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(server.calls.find((c) => c.method === "PATCH")).toMatchObject({ path: `/event-rules/local/too-hot/bindings/${CB}`, body: { severity: "warning" } });
  });

  // Two components share the name display-1, in two rooms: this one's
  // override never lands on the other's binding, which a name would match.
  it("binds the rule here, never on another room's same-named component's binding", async () => {
    const server = await mount();
    open("lamp-hours");
    fireEvent.click(screen.getByRole("button", { name: "Override Severity for lamp-hours" }));
    const pick = (await screen.findByLabelText("Severity for lamp-hours")) as HTMLSelectElement;
    await waitFor(() => expect([...pick.options].some((o) => o.value === "high")).toBe(true));
    fireEvent.change(pick, { target: { value: "high" } });
    fireEvent.click(screen.getByRole("button", { name: "Save Severity for lamp-hours" }));
    await waitFor(() => expect(server.calls.some((c) => c.method !== "GET")).toBe(true));
    expect(server.calls.some((c) => c.path.endsWith(`/bindings/${TB}`))).toBe(false);
    expect(server.calls.find((c) => c.method !== "GET")).toMatchObject({ method: "POST", path: "/event-rules/builtin/lamp-hours/bindings", body: { component: COMP, severity: "high" } });
  });

  it("binds the rule here with the override when it only reaches through the product", async () => {
    const server = await mount();
    open("lamp-hours");
    fireEvent.click(screen.getByRole("button", { name: "Override For at least for lamp-hours" }));
    fireEvent.input(screen.getByLabelText("For at least for lamp-hours"), { target: { value: "5m" } });
    fireEvent.click(screen.getByRole("button", { name: "Save For at least for lamp-hours" }));
    await waitFor(() => expect(server.calls.some((c) => c.method === "POST")).toBe(true));
    expect(server.calls.find((c) => c.method === "POST")).toMatchObject({ path: "/event-rules/builtin/lamp-hours/bindings", body: { component: COMP, fire_sustain: "5m" } });
  });

  it("refuses an override that is not a duration, before any write", async () => {
    const server = await mount();
    open("lamp-hours");
    fireEvent.click(screen.getByRole("button", { name: "Override For at least for lamp-hours" }));
    fireEvent.input(screen.getByLabelText("For at least for lamp-hours"), { target: { value: "five" } });
    fireEvent.click(screen.getByRole("button", { name: "Save For at least for lamp-hours" }));
    expect(await screen.findByText("A duration, e.g. 30s or 5m.")).toBeInTheDocument();
    expect(server.calls.some((c) => c.method !== "GET")).toBe(false);
  });

  it("hands an overridden field back to inheriting", async () => {
    const server = await mount();
    open("too-hot");
    fireEvent.click(screen.getByRole("button", { name: "Inherit For at least for too-hot" }));
    await waitFor(() => expect(server.calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(server.calls.find((c) => c.method === "PATCH")).toMatchObject({ path: `/event-rules/local/too-hot/bindings/${CB}`, body: { fire_sustain: null } });
  });

  it("disables a rule here alone", async () => {
    const server = await mount();
    open("lamp-hours");
    fireEvent.click(screen.getByRole("button", { name: "Disable lamp-hours here" }));
    await waitFor(() => expect(server.calls.some((c) => c.method === "POST")).toBe(true));
    expect(server.calls.find((c) => c.method === "POST")!.body).toEqual({ component: COMP, enabled: false });
  });

  it("unbinds a rule bound here once confirmed", async () => {
    answerConfirms(true);
    const server = await mount();
    open("too-hot");
    fireEvent.click(screen.getByRole("button", { name: "Unbind too-hot here" }));
    await waitFor(() => expect(server.calls.some((c) => c.method === "DELETE")).toBe(true));
    expect(server.calls.find((c) => c.method === "DELETE")!.path).toBe(`/event-rules/local/too-hot/bindings/${CB}`);
  });

  it("teaches an empty kind and offers to bind a catalog rule here", async () => {
    const server = await mount();
    const empty = screen.getByTestId("effective-component-calc-empty");
    expect(empty).toHaveTextContent("No calc rule applies here. Bind one to evaluate it on this component alone.");
    fireEvent.click(within(empty).getByRole("button", { name: "Bind a rule: calc rule here" }));
    await pickInPicker(screen.getByLabelText("calc rule to bind here"), "Slowest TCP");
    fireEvent.click(screen.getByRole("button", { name: "Bind here" }));
    await waitFor(() => expect(server.calls.some((c) => c.method === "POST")).toBe(true));
    expect(server.calls.find((c) => c.method === "POST")).toMatchObject({ path: "/calc-rules/local/tcp-worst/bindings", body: { component: COMP } });
  });

  // A voice control user says the words they see, so the spoken name starts
  // with them (#3937).
  it("names each Bind a rule button with its visible words first", async () => {
    await mount();
    const buttons = screen.getAllByText("Bind a rule").map((t) => t.closest("button")!);
    expect(buttons.length).toBeGreaterThan(1);
    for (const b of buttons) expect(b.getAttribute("aria-label")).toMatch(/^Bind a rule\b/);
  });

  it("offers only the catalog rules that do not already apply", async () => {
    await mount();
    fireEvent.click(screen.getAllByRole("button", { name: "Bind a rule: event rule here" })[0]);
    const input = screen.getByLabelText("event rule to bind here");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).getByText("Fan stalled")).toBeInTheDocument();
    expect(within(list).queryByText("Too hot")).toBeNull();
  });

  it("says when the rules did not load, and retries", async () => {
    const server = await mount({ fail: true });
    const alerts = await screen.findAllByRole("alert");
    expect(alerts[0]).toHaveTextContent("Could not load");
    const before = server.calls.length;
    fireEvent.click(within(alerts[0]).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(server.calls.length).toBeGreaterThan(before));
  });
});

// A product is a catalog row, addressed by namespace and uuid: a builtin
// product's effective rules are read from its own namespace, never "local"
// (#3446 kept the namespace in the read).
describe("an official product's effective rules", () => {
  it("reads them from the product's namespace", async () => {
    const PROD = uuidFor("product-official");
    const server = serve({
      "/auth/me": owner,
      "/severity-levels": { severity_levels: SEEDED_LEVELS },
      "/views/products/{namespace}/{id}/event-rules": { event_rules: [], actions: [] },
      "/views/products/{namespace}/{id}/calc-rules": { calc_rules: [], actions: [] },
      "/event-rules": { event_rules: catalogEvent },
      "/calc-rules": { calc_rules: catalogCalc },
    });
    render(() => <EffectiveRules entity={{ kind: "product", id: PROD, namespace: "builtin" }} />);
    await server.settle();
    const paths = server.calls.map((c) => c.path).filter((p) => p.includes("/views/products/"));
    expect(paths.length).toBeGreaterThan(0);
    for (const p of paths) expect(p).toContain(`/views/products/builtin/${PROD}/`);
  });
});

// A keyboard user keeps their place when they change a rule here (#3666): the
// control takes the focus when it opens, and the button that opened it takes it
// back when it closes.
describe("an override keeps the keyboard's place", () => {
  const press = (el: HTMLElement) => { el.focus(); fireEvent.click(el); };
  const pencil = () => within(row("too-hot")).getByRole("button", { name: "Override Severity for too-hot" });
  const control = () => within(row("too-hot")).getByLabelText("Severity for too-hot");

  it("puts focus in the control as it opens, whichever kind of control it is", async () => {
    await mount();
    open("too-hot");
    press(pencil());
    await waitFor(() => expect(control()).toHaveFocus());
    for (const label of ["Fires when for too-hot", "For at least for too-hot"]) {
      press(within(row("too-hot")).getByRole("button", { name: `Override ${label}` }));
      await waitFor(() => expect(within(row("too-hot")).getByLabelText(label)).toHaveFocus());
    }
  });

  it("puts it back on the button that opened it on cancel, and on Escape, which closes nothing around it", async () => {
    await mount();
    const outside = vi.fn();
    document.addEventListener("keydown", outside);
    open("too-hot");
    press(pencil());
    press(within(row("too-hot")).getByRole("button", { name: "Cancel Severity for too-hot" }));
    await waitFor(() => expect(pencil()).toHaveFocus());
    press(pencil());
    await waitFor(() => expect(control()).toHaveFocus());
    fireEvent.keyDown(control(), { key: "Escape" });
    await waitFor(() => expect(pencil()).toHaveFocus());
    expect(within(row("too-hot")).queryByLabelText("Severity for too-hot")).toBeNull();
    expect(outside).not.toHaveBeenCalled();
    document.removeEventListener("keydown", outside);
  });

  it("closes only the form on Escape from its Save or Cancel button too", async () => {
    await mount();
    const outside = vi.fn();
    document.addEventListener("keydown", outside);
    open("too-hot");
    for (const button of ["Save Severity for too-hot", "Cancel Severity for too-hot"]) {
      press(pencil());
      await waitFor(() => expect(control()).toHaveFocus());
      const b = within(row("too-hot")).getByRole("button", { name: button });
      b.focus();
      fireEvent.keyDown(b, { key: "Escape" });
      await waitFor(() => expect(pencil()).toHaveFocus());
      expect(within(row("too-hot")).queryByLabelText("Severity for too-hot")).toBeNull();
    }
    expect(outside).not.toHaveBeenCalled();
    document.removeEventListener("keydown", outside);
  });

  it("puts it back after a save and after handing the field back", async () => {
    const server = await mount();
    open("too-hot");
    press(pencil());
    fireEvent.change(control(), { target: { value: "warning" } });
    press(within(row("too-hot")).getByRole("button", { name: "Save Severity for too-hot" }));
    await waitFor(() => expect(pencil()).toHaveFocus());
    press(within(row("too-hot")).getByRole("button", { name: "Inherit For at least for too-hot" }));
    await waitFor(() => expect(within(row("too-hot")).getByRole("button", { name: "Override For at least for too-hot" })).toHaveFocus());
    await server.settle();
  });

  it("leaves a person who moved elsewhere while the save landed where they are", async () => {
    await mount();
    const elsewhere = document.body.appendChild(document.createElement("button"));
    open("too-hot");
    press(pencil());
    await waitFor(() => expect(control()).toHaveFocus());
    press(within(row("too-hot")).getByRole("button", { name: "Save Severity for too-hot" }));
    elsewhere.focus();
    await waitFor(() => expect(within(row("too-hot")).queryByLabelText("Severity for too-hot")).toBeNull());
    await new Promise((r) => setTimeout(r, 20));
    expect(elsewhere).toHaveFocus();
    elsewhere.remove();
  });
});

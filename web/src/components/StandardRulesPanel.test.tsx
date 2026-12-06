import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import StandardRulesPanel from "./StandardRulesPanel";
import { type StandardRule } from "../lib/standard_rules";
import { effectiveKey, normalizeEffective } from "../lib/rule_bindings";
import { Router, Route } from "@solidjs/router";
import { SYSTEMS_KEY } from "../lib/systems";
import { ME_KEY, type Me } from "../lib/auth";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { seedSeverityLevels } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pickInPicker } from "./ui/Picker.testkit";

// A standard's rules (#3211, #3253): the system event rules bound to it,
// listed on the standard's blade, previewed against a conforming system, and
// authored while the blade is in edit mode: adding one writes a catalog rule
// and binds it here, editing one edits the catalog rule, removing one unbinds
// it here. The cache is seeded; the writes and the preview are faked at fetch.
const STD = { namespace: "local", id: "meeting-room" };
// The standard's own bindings of each rule, which the read names by id.
const SB1 = uuidFor("binding-standard-no-picture");
const SB2 = uuidFor("binding-standard-routing");
const rule = (over: Partial<StandardRule>): StandardRule => ({
  name: "no-picture", rule: "no-picture", rule_namespace: "local", official: false, label: "No picture on the display", severity: "high", enabled: true,
  fire_criteria: { expr: 'slot.display["power"] == "on" && !slot.display["input-signal"]' }, fire_sustain: "30s", clear_sustain: "0s",
  fire_event_type: "rule-fired", explains: [], reads: [{ slot: "display", key: "power" }, { slot: "display", key: "input-signal" }],
  fields: {}, bound_via: ["standard"], here_binding_id: SB1,
  ...over,
});
const rules: StandardRule[] = [
  rule({}),
  rule({ name: "routing-mismatch", rule: "routing-mismatch", label: "Routing mismatch", severity: "warning", enabled: false, reads: [{ slot: "switcher", key: "route" }], criteria_error: { message: "slot switcher is not declared" }, fields: { enabled: { from: "standard", binding_id: SB2 } }, here_binding_id: SB2 }),
];
const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["*:read"], grants: [] };

type Call = { method: string; path: string; body: unknown };
let calls: Call[] = [];
function stub(preview: Record<string, unknown> = {}) {
  calls = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const req = input as Request;
    const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.clone().text();
    const path = decodeURIComponent(new URL(req.url).pathname);
    calls.push({ method: req.method, path, body: text ? JSON.parse(text) : undefined });
    const json = (v: unknown) => new Response(JSON.stringify(v), { status: 200, headers: { "Content-Type": "application/json" } });
    // The preview every rule kind takes (#3329): the rule by name in the body,
    // answered with one row per system.
    if (path.endsWith(":preview")) {
      const name = (JSON.parse(text) as { name: string }).name;
      return json({ owners_judged: 1, owners_total: 1, owner_cap: 200, truncated: false, owners: [{ owner: "hq.boardroom", owner_id: "s1", fills: [], ...(preview[name] as object ?? {}) }] });
    }
    if (req.method === "DELETE") return new Response(null, { status: 204 });
    // Each rule's binding to the standard.
    if (req.method === "GET" && path.endsWith("/bindings")) {
      const name = path.split("/").at(-2)!;
      return json({ bindings: [{ id: name === "no-picture" ? SB1 : SB2, rule: name, rule_namespace: "local", point: "standard", standard: "meeting-room", address: "standard:meeting-room", overrides: {}, created_at: "", updated_at: "" }] });
    }
    // The catalog rule as the catalog holds it: the standard's binding raises
    // no-picture's severity to high here, the rule itself is at warning.
    const one = path.match(/\/system-event-rules\/local\/([^/:]+)$/);
    if (req.method === "GET" && one) {
      const r = rules.find((x) => x.name === one[1])!;
      return json({ ...r, name: r.name, namespace: "local", severity: r.name === "no-picture" ? "warning" : r.severity, slots: [], reads: r.reads });
    }
    if (req.method === "GET") return json({ system_event_rules: rules });
    return json({ name: "no-sound", namespace: "local" });
  });
}

function mount(opts: { me?: Me; editing?: boolean; official?: boolean; actions?: string[] } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  // The read's actions are the server's answer to what the caller may do here.
  const actions = opts.actions ?? ["bind"];
  qc.setQueryData([...effectiveKey("system-event", "standard", uuidFor("std"))], { rules: rules.map((r) => normalizeEffective("system-event", r)), actions });
  qc.setQueryData([...effectiveKey("system-calc", "standard", uuidFor("std"))], { rules: [], actions });
  qc.setQueryData([...ME_KEY], opts.me ?? owner);
  seedSeverityLevels(qc);
  qc.setQueryData([...SYSTEMS_KEY], [
    { id: uuidFor("boardroom"), name: "boardroom", label: "Boardroom", standard: "meeting-room", standard_id: uuidFor("std"), path: "hq.boardroom" },
    { id: uuidFor("huddle"), name: "huddle", label: "Huddle", standard: "huddle-space", standard_id: uuidFor("other"), path: "hq.huddle" },
  ]);
  const edit = createEditSlot();
  if (opts.editing) edit.begin();
  render(() => (
    <QueryClientProvider client={qc}>
      <Router root={(props) => <>{props.children}</>}>
        <Route path="*" component={() => (
          <BladeEditContext.Provider value={edit}>
            <StandardRulesPanel namespace={STD.namespace} id={STD.id} standardId={uuidFor("std")} official={opts.official ?? false} />
          </BladeEditContext.Provider>
        )} />
      </Router>
    </QueryClientProvider>
  ));
}

const row = (name: string) => screen.getByTestId(`effective-rule-${name}`);
const open = (name: string) => fireEvent.click(within(row(name)).getByRole("button", { name: `Show how ${name} applies here` }));

afterEach(() => vi.restoreAllMocks());

describe("a standard's rules (#3211)", () => {
  it("lists each rule with its label, severity, state and the keys it reads, and warns of one that no longer compiles", () => {
    mount();
    const a = row("no-picture");
    expect(within(a).getByText("No picture on the display")).toBeInTheDocument();
    expect(within(a).getByText("High")).toBeInTheDocument();
    // Enabled is the quiet state: only a disabled rule says so.
    expect(within(a).queryByText("enabled")).toBeNull();
    // It reads each key, kept whole, wrapping between keys.
    expect(a).toHaveTextContent("reads");
    expect(within(a).getAllByTestId("rule-read").map((e) => e.textContent)).toEqual(["display.power,", "display.input-signal"]);
    // Bound here on every row is said once, under the list.
    expect(within(a).queryByTestId("rule-via")).toBeNull();
    expect(screen.getByTestId("rule-via-shared")).toHaveTextContent("Each bound here.");
    const b = row("routing-mismatch");
    expect(within(b).getByText("disabled")).toBeInTheDocument();
    expect(within(b).getByRole("alert")).toHaveTextContent("slot switcher is not declared");
  });

  it("offers no authoring outside edit mode, nor to a reader in it", () => {
    mount();
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.queryByLabelText("New rule name")).toBeNull();
  });

  it("offers no authoring to a reader even in edit mode", () => {
    mount({ me: reader, editing: true });
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.queryByLabelText("New rule name")).toBeNull();
  });

  // The overrides are the read's own answer: a reader's read says nothing
  // may be done, and the opened rule offers nothing; the same rule with the
  // read saying bind offers each (the control that the first is not vacuous).
  it("offers a reader's opened rule no override, inherit or unbind", async () => {
    mount({ me: reader, actions: [] });
    open("routing-mismatch");
    await screen.findByTestId("rule-fields-routing-mismatch");
    expect(screen.queryByRole("button", { name: /^Override / })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Inherit / })).toBeNull();
    expect(screen.queryByRole("button", { name: /Unbind routing-mismatch here/ })).toBeNull();
  });

  it("offers the same opened rule each write where the read says bind", async () => {
    mount({ me: reader, actions: ["bind"] });
    open("routing-mismatch");
    await screen.findByTestId("rule-fields-routing-mismatch");
    expect(screen.getAllByRole("button", { name: /^Override / }).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Inherit Enabled for routing-mismatch" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Unbind routing-mismatch here" })).toBeInTheDocument();
  });

  it("previews the rules against a chosen conforming system: the members, the values read, and what each would do", async () => {
    stub({
      "no-picture": { bound: true, fills: [
        { applies: true, would: "fire", slots: [{ slot: "display", component: "proj-1", values: { power: "on" }, instances: { "input-signal": { hdmi1: "false" } } }] },
        { applies: false, would: "hold", missing: "slot source has no member", slots: [{ slot: "source" }] },
      ] },
      "routing-mismatch": { bound: true, error: "slot switcher is not declared", fills: [] },
    });
    mount();
    await pickInPicker(screen.getByLabelText("Preview against system"), "Boardroom");
    await waitFor(() => expect(calls.some((c) => c.path.endsWith("/system-event-rules:preview"))).toBe(true));
    expect(calls.find((c) => c.path.endsWith(":preview"))!.body).toEqual({ name: "no-picture", system: "hq.boardroom" });
    const out = await screen.findByTestId("rule-preview");
    const bindings = await within(out).findAllByTestId("rule-fill");
    expect(bindings[0]).toHaveTextContent("display: proj-1");
    expect(bindings[0]).toHaveTextContent("power = on, input-signal[hdmi1] = false");
    expect(bindings[0]).toHaveTextContent("would fire");
    expect(bindings[1]).toHaveTextContent("not applicable: slot source has no member");
    expect(within(out).getByText(/slot switcher is not declared/)).toBeInTheDocument();
  });

  it("only offers the systems built to this standard", async () => {
    mount();
    const input = screen.getByLabelText("Preview against system");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).queryByText("Huddle")).toBeNull();
    expect(within(list).getByText("Boardroom")).toBeInTheDocument();
  });

  it("creates a rule from its name, criteria and severity, and binds it to the standard", async () => {
    stub();
    mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    fireEvent.change(screen.getByLabelText("Severity for the new rule"), { target: { value: "warning" } });
    fireEvent.input(screen.getByLabelText("Fire sustain for the new rule"), { target: { value: "1m30s" } });
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/system-event-rules"))).toBe(true));
    // One write: the rule and its binding to the standard together.
    expect(calls.filter((c) => c.method === "POST")).toHaveLength(1);
    expect(calls.find((c) => c.method === "POST")!.body).toMatchObject({
      // The one shape every rule kind takes (#3329): {expr} and a duration.
      name: "no-sound", standard: "meeting-room", fire_criteria: { expr: 'slot.speaker["muted"] == "true"' }, fire_sustain: "1m30s", severity: "warning", fire_event_type: "rule-fired",
    });
  });

  it("refuses to add a rule with no fire criteria, before any write", async () => {
    stub();
    mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.click(await screen.findByRole("button", { name: "Add rule" }));
    expect(await screen.findByText("A rule needs fire criteria.")).toBeInTheDocument();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
  });

  it("edits the catalog rule, sending only the fields changed from the rule as the catalog holds it", async () => {
    stub();
    mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    const label = await screen.findByLabelText("Label for no-picture");
    // The form starts from the catalog rule, not the standard's override.
    expect((screen.getByLabelText("Severity for no-picture") as HTMLSelectElement).value).toBe("warning");
    fireEvent.input(label, { target: { value: "No picture" } });
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    const patch = calls.find((c) => c.method === "PATCH")!;
    expect(patch.path).toBe("/api/v1/system-event-rules/local/no-picture");
    expect(patch.body).toEqual({ label: "No picture" });
  });

  it("saves a rule with no severity, one that writes its events alone", async () => {
    stub();
    mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "quiet" } });
    fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(calls.find((c) => c.method === "POST")!.body).toMatchObject({ name: "quiet", severity: "" });
  });

  it("hands a rule disabled on this standard back to the rule's own switch", async () => {
    stub();
    mount();
    open("routing-mismatch");
    fireEvent.click(await screen.findByRole("button", { name: "Inherit Enabled for routing-mismatch" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(calls.find((c) => c.method === "PATCH")).toMatchObject({
      path: `/api/v1/system-event-rules/local/routing-mismatch/bindings/${SB2}`, body: { enabled: null },
    });
  });

  it("switches an enabled rule off on this standard alone, through its binding", async () => {
    stub();
    mount();
    open("no-picture");
    fireEvent.click(screen.getByRole("button", { name: "Disable no-picture here" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(calls.find((c) => c.method === "PATCH")).toMatchObject({
      path: `/api/v1/system-event-rules/local/no-picture/bindings/${SB1}`, body: { enabled: false },
    });
  });

  it("unbinds a rule from the standard once confirmed", async () => {
    stub();
    answerConfirms(true);
    mount();
    open("no-picture");
    fireEvent.click(await screen.findByRole("button", { name: "Unbind no-picture here" }));
    await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.path === `/api/v1/system-event-rules/local/no-picture/bindings/${SB1}`)).toBe(true));
  });

  it("keeps an official standard's rules read-only", () => {
    mount({ editing: true, official: true });
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.getByText("official rules, read-only")).toBeInTheDocument();
  });
});

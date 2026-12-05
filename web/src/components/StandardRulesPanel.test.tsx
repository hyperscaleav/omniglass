import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import StandardRulesPanel from "./StandardRulesPanel";
import { standardRulesKey, type StandardRule } from "../lib/standard_rules";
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
const rule = (over: Partial<StandardRule>): StandardRule => ({
  name: "no-picture", rule: "no-picture", rule_namespace: "local", official: false, label: "No picture on the display", severity: "high", enabled: true,
  fire_criteria: 'slot.display["power"] == "on" && !slot.display["input-signal"]', fire_sustain_seconds: 30, clear_sustain_seconds: 0,
  fire_event_type: "rule-fired", explains: [], reads: [{ slot: "display", key: "power" }, { slot: "display", key: "input-signal" }],
  fields: {}, bound_via: ["standard"],
  ...over,
});
const rules: StandardRule[] = [
  rule({}),
  rule({ name: "routing-mismatch", rule: "routing-mismatch", label: "Routing mismatch", severity: "warning", enabled: false, reads: [{ slot: "switcher", key: "route" }], compile_error: "slot switcher is not declared" }),
];
const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };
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
    if (path.endsWith(":preview")) return json(preview[path.split("/").at(-1)!.replace(":preview", "")] ?? { fills: [] });
    if (req.method === "DELETE") return new Response(null, { status: 204 });
    if (req.method === "GET") return json({ system_event_rules: rules });
    return json({ name: "no-sound", namespace: "local" });
  });
}

function mount(opts: { me?: Me; editing?: boolean; official?: boolean } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...standardRulesKey(STD)], rules);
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
      <BladeEditContext.Provider value={edit}>
        <StandardRulesPanel namespace={STD.namespace} id={STD.id} standardId={uuidFor("std")} official={opts.official ?? false} />
      </BladeEditContext.Provider>
    </QueryClientProvider>
  ));
}

const row = (name: string) => screen.getByTestId(`standard-rule-${name}`);

afterEach(() => vi.restoreAllMocks());

describe("a standard's rules (#3211)", () => {
  it("lists each rule with its label, severity, state and the keys it reads, and warns of one that no longer compiles", () => {
    mount();
    const a = row("no-picture");
    expect(within(a).getByText("No picture on the display")).toBeInTheDocument();
    expect(within(a).getByText("High")).toBeInTheDocument();
    expect(within(a).getByText("enabled")).toBeInTheDocument();
    expect(within(a).getByTestId("rule-reads")).toHaveTextContent("display: power, input-signal");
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
    expect(screen.queryByRole("button", { name: /Remove no-picture/ })).toBeNull();
    expect(screen.queryByLabelText("New rule name")).toBeNull();
  });

  it("previews the rules against a chosen conforming system: the members, the values read, and what each would do", async () => {
    stub({
      "no-picture": { rule: "no-picture", system: "hq.boardroom", bound: true, fills: [
        { applies: true, would: "fire", slots: [{ slot: "display", component: "proj-1", values: { power: "on" }, instances: { "input-signal": { hdmi1: "false" } } }] },
        { applies: false, would: "hold", missing: "slot source has no member", slots: [{ slot: "source" }] },
      ] },
      "routing-mismatch": { rule: "routing-mismatch", system: "hq.boardroom", bound: true, error: "slot switcher is not declared", fills: [] },
    });
    mount();
    await pickInPicker(screen.getByLabelText("Preview against system"), "Boardroom");
    await waitFor(() => expect(calls.some((c) => c.path.endsWith("/system-event-rules/local/no-picture:preview"))).toBe(true));
    expect(calls.find((c) => c.path.endsWith(":preview"))!.body).toEqual({ system: "hq.boardroom" });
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
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/system-event-rules/local/no-sound/bindings"))).toBe(true));
    expect(calls.find((c) => c.method === "POST" && c.path.endsWith("/system-event-rules"))!.body).toMatchObject({
      name: "no-sound", fire_criteria: 'slot.speaker["muted"] == "true"', severity: "warning", fire_event_type: "rule-fired",
    });
    expect(calls.find((c) => c.path.endsWith("/bindings"))!.body).toEqual({ standard: "meeting-room" });
  });

  it("refuses to add a rule with no fire criteria, before any write", async () => {
    stub();
    mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.click(await screen.findByRole("button", { name: "Add rule" }));
    expect(await screen.findByText("A rule needs fire criteria.")).toBeInTheDocument();
    expect(calls.some((c) => c.method === "POST")).toBe(false);
  });

  it("edits the catalog rule's criteria in place", async () => {
    stub();
    mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    const fire = await screen.findByLabelText("Fire criteria for no-picture");
    fireEvent.input(fire, { target: { value: 'slot.display["power"] == "on"' } });
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    const patch = calls.find((c) => c.method === "PATCH")!;
    expect(patch.path).toBe("/api/v1/system-event-rules/local/no-picture");
    expect(patch.body).toMatchObject({ fire_criteria: 'slot.display["power"] == "on"' });
  });

  it("enables a disabled rule and disables an enabled one", async () => {
    stub();
    mount({ editing: true });
    fireEvent.click(within(row("routing-mismatch")).getByRole("button", { name: "Enable routing-mismatch" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(calls.find((c) => c.method === "PATCH")).toMatchObject({ path: "/api/v1/system-event-rules/local/routing-mismatch", body: { enabled: true } });
  });

  it("removes a rule from the standard once confirmed, unbinding it", async () => {
    stub();
    answerConfirms(true);
    mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Remove no-picture" }));
    await waitFor(() => expect(calls.some((c) => c.method === "DELETE" && c.path === "/api/v1/system-event-rules/local/no-picture/bindings/standard:meeting-room")).toBe(true));
  });

  it("keeps an official standard's rules read-only", () => {
    mount({ editing: true, official: true });
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.getByText("official rules, read-only")).toBeInTheDocument();
  });
});

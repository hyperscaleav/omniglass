import { ENDS, heldEnd } from "../testing/slow_save";
import { clearToasts } from "../lib/toast";
import { invalidateRuleReads } from "./RuleBindings";
import { revalidated } from "../lib/read";
import { catalogRuleQuery } from "../lib/standard_rules";
import { revalidate as refetch } from "@solidjs/router";
import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { render, fireEvent, flush, screen, waitFor, within } from "../testing/render";
import StandardRulesPanel from "./StandardRulesPanel";
import { type StandardRule } from "../lib/standard_rules";
import { type Me } from "../lib/auth";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { pickInPicker } from "./ui/Picker.testkit";
import { reply, serve, type Req } from "../testing/server";

// A standard's rules (#3211, #3253): the system event rules bound to it,
// listed on the standard's blade, previewed against a conforming system, and
// authored while the blade is in edit mode: adding one writes a catalog rule
// and binds it here, editing one edits the catalog rule, removing one unbinds
// it here. The fake server answers the reads, the writes and the preview.
const STD = { namespace: "local", id: "meeting-room" };
// The standard's own bindings of each rule, which the read names by id.
const SB1 = uuidFor("binding-standard-no-picture");
const SB2 = uuidFor("binding-standard-routing");
// The rules' own uuids, which the read names beside each.
const R1 = uuidFor("ser-no-picture");
const rule = (over: Partial<StandardRule>): StandardRule => ({
  name: "no-picture", rule: "no-picture", rule_id: uuidFor(`ser-${over.name ?? "no-picture"}`), rule_namespace: "local", official: false, label: "No picture on the display", severity: "high", enabled: true,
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

// The preview every rule kind takes (#3329): the rule by name in the body,
// answered with one row per system.
function previewOf(preview: Record<string, unknown>, name: string) {
  return { owners_judged: 1, owners_total: 1, owner_cap: 200, truncated: false, owners: [{ owner: "hq.boardroom", owner_id: "s1", fills: [], ...((preview[name] as object) ?? {}) }] };
}

let slot: ReturnType<typeof createEditSlot>;
async function mount(opts: { me?: Me; editing?: boolean; official?: boolean; actions?: string[]; rules?: StandardRule[]; preview?: Record<string, unknown>; standardId?: string; systems?: () => unknown } = {}) {
  // The read's actions are the server's answer to what the caller may do here.
  const actions = opts.actions ?? ["bind"];
  const server = serve({
    "/auth/me": opts.me ?? owner,
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    [`/views/standards/${STD.namespace}/{id}/system-event-rules`]: { system_event_rules: opts.rules ?? rules, actions },
    [`/views/standards/${STD.namespace}/{id}/system-calc-rules`]: { calc_rules: [], actions },
    "/system-event-rules": { system_event_rules: rules },
    "/system-calc-rules": { calc_rules: [] },
    "/standards": { standards: [] },
    "/systems": opts.systems ?? {
      systems: [
        { id: uuidFor("boardroom"), name: "boardroom", label: "Boardroom", standard: "meeting-room", standard_id: uuidFor("std"), path: "hq.boardroom" },
        { id: uuidFor("huddle"), name: "huddle", label: "Huddle", standard: "huddle-space", standard_id: uuidFor("other"), path: "hq.huddle" },
      ],
    },
    // The catalog rule as the catalog holds it: the standard's binding raises
    // no-picture's severity to high here, the rule itself is at warning.
    "/system-event-rules/{namespace}/{name}": (req: Req) => {
      const r = rules.find((x) => x.name === req.params.name || x.rule_id === req.params.name)!;
      return { ...r, name: r.name, namespace: "local", severity: r.name === "no-picture" ? "warning" : r.severity, slots: [], reads: r.reads };
    },
    // Each rule's binding to the standard.
    "/views/system-event-rules/{namespace}/{name}/bindings": (req: Req) => ({
      bindings: [{ binding: { id: ["no-picture", R1].includes(req.params.name) ? SB1 : SB2, rule: req.params.name, rule_namespace: "local", point: "standard", standard: "meeting-room", address: "standard:meeting-room", overrides: {} }, actions: ["update", "delete"] }],
      bind_points: [],
    }),
    "POST /system-event-rules:preview": (req: Req) => previewOf(opts.preview ?? {}, (req.body as { name: string }).name),
    "POST /system-event-rules": { name: "no-sound", namespace: "local" },
    "PATCH /system-event-rules/{namespace}/{name}": {},
    "PATCH /system-event-rules/{namespace}/{name}/bindings/{binding}": {},
    "DELETE /system-event-rules/{namespace}/{name}/bindings/{binding}": () => reply(null, 204),
  });
  const edit = (slot = createEditSlot());
  if (opts.editing) edit.begin();
  render(() => (
    <BladeEditContext value={edit}>
      <StandardRulesPanel namespace={STD.namespace} id={STD.id} standardId={opts.standardId ?? uuidFor("std")} official={opts.official ?? false} />
    </BladeEditContext>
  ));
  await server.settle();
  return server;
}

const row = (name: string) => screen.getByTestId(`effective-rule-${name}`);
const open = (name: string) => fireEvent.click(within(row(name)).getByRole("button", { name: `Show how ${name} applies here` }));

describe("the preview's empty picker", () => {
  const none = uuidFor("srp-none");
  it.each([
    ["a reader of every system", ["system:read"], true],
    ["a reader who may not read every system", [], false],
  ])("says no system is built to the standard only where it is known: %s", async (_who, fleet, says) => {
    await mount({ me: { ...reader, fleet_permissions: fleet }, standardId: none });
    const input = screen.getByLabelText("Preview against system");
    input.focus();
    fireEvent.input(input, { target: { value: "a" } });
    expect(await screen.findByText(says ? "No system is built to this standard." : "No matches")).toBeInTheDocument();
  });
});

describe("a standard's rules (#3211)", () => {
  it("lists each rule with its label, severity, state and the keys it reads, and warns of one that no longer compiles", async () => {
    await mount();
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
    expect(within(b).getByText("disabled here")).toBeInTheDocument();
    expect(within(b).getByRole("alert")).toHaveTextContent("slot switcher is not declared");
  });

  it("offers no authoring outside edit mode, nor to a reader in it", async () => {
    await mount();
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.queryByLabelText("New rule name")).toBeNull();
  });

  it("offers no authoring to a reader even in edit mode", async () => {
    await mount({ me: reader, editing: true });
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.queryByLabelText("New rule name")).toBeNull();
  });

  it.each([
    ["no right to create a rule", ["system:update"], false],
    ["no right to bind it everywhere", ["rule:create"], false],
    ["both", ["rule:create", "system:update"], true],
  ] as const)("offers a new rule to someone who edits rules, with %s: %s", async (_, more, offered) => {
    const held = ["*:read", "standard:update", "rule:update", ...more];
    await mount({ me: { ...reader, permissions: held, fleet_permissions: held }, editing: true });
    expect(await screen.findByRole("button", { name: /Edit no-picture/ })).toBeInTheDocument();
    expect(screen.queryByLabelText("New rule name") !== null).toBe(offered);
  });

  // The overrides are the read's own answer: a reader's read says nothing
  // may be done, and the opened rule offers nothing; the same rule with the
  // read saying bind offers each (the control that the first is not vacuous).
  it("offers a reader's opened rule no override, inherit or unbind", async () => {
    await mount({ me: reader, actions: [] });
    open("routing-mismatch");
    await screen.findByTestId("rule-fields-routing-mismatch");
    expect(screen.queryByRole("button", { name: /^Override / })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Inherit / })).toBeNull();
    expect(screen.queryByRole("button", { name: /Unbind routing-mismatch here/ })).toBeNull();
  });

  it("offers the same opened rule each write where the read says bind", async () => {
    await mount({ me: reader, actions: ["bind"] });
    open("routing-mismatch");
    await screen.findByTestId("rule-fields-routing-mismatch");
    expect(screen.getAllByRole("button", { name: /^Override / }).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Inherit Enabled for routing-mismatch" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Unbind routing-mismatch here" })).toBeInTheDocument();
  });

  it("previews the rules against a chosen conforming system: the members, the values read, and what each would do", async () => {
    const preview = {
      "no-picture": { bound: true, fills: [
        { applies: true, would: "fire", slots: [{ slot: "display", component: "proj-1", values: { power: "on" }, instances: { "input-signal": { hdmi1: "false" } } }] },
        { applies: false, would: "hold", missing: "slot source has no member", slots: [{ slot: "source" }] },
      ] },
      "routing-mismatch": { bound: true, error: "slot switcher is not declared", fills: [] },
    };
    const server = await mount({ preview });
    await pickInPicker(screen.getByLabelText("Preview against system"), "Boardroom");
    await waitFor(() => expect(server.callsTo("POST", "/system-event-rules:preview").length).toBeGreaterThan(0));
    expect(server.callsTo("POST", "/system-event-rules:preview").find((c) => (c.body as { name: string }).name === "no-picture")!.body).toEqual({ name: "no-picture", system: "hq.boardroom" });
    const out = await screen.findByTestId("rule-preview");
    const bindings = await within(out).findAllByTestId("rule-fill");
    expect(bindings[0]).toHaveTextContent("display: proj-1");
    expect(bindings[0]).toHaveTextContent("power = on, input-signal[hdmi1] = false");
    expect(bindings[0]).toHaveTextContent("would fire");
    expect(bindings[1]).toHaveTextContent("not applicable: slot source has no member");
    expect(within(out).getByText(/slot switcher is not declared/)).toBeInTheDocument();
  });

  it("answers when a rule changed on the server after the page read it", async () => {
    const server = await mount({ preview: {} });
    server.set("/system-event-rules", { system_event_rules: rules.map((r) => ({ ...r, version: 99 })) });
    await pickInPicker(screen.getByLabelText("Preview against system"), "Boardroom");
    expect(await screen.findByTestId("rule-preview")).toBeInTheDocument();
    await server.settle();
    expect(screen.getByTestId("rule-preview")).toBeInTheDocument();
  });

  it("names the child system a slot holds in the preview, as it names a component", async () => {
    const preview = { "no-picture": { bound: true, fills: [{ applies: true, would: "fire", slots: [{ slot: "halves", system: "half-a", system_id: uuidFor("half-a") }] }] } };
    await mount({ preview });
    await pickInPicker(screen.getByLabelText("Preview against system"), "Boardroom");
    const fill = (await within(await screen.findByTestId("rule-preview")).findAllByTestId("rule-fill"))[0];
    expect(fill).toHaveTextContent("halves: half-a");
    expect(fill).not.toHaveTextContent("no member in reach");
  });

  it("only offers the systems built to this standard", async () => {
    await mount();
    const input = screen.getByLabelText("Preview against system");
    input.focus();
    fireEvent.input(input, { target: { value: "" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    const list = await screen.findByRole("listbox");
    expect(within(list).queryByText("Huddle")).toBeNull();
    expect(within(list).getByText("Boardroom")).toBeInTheDocument();
  });

  it("creates a rule from its name, criteria and severity, and binds it to the standard", async () => {
    const server = await mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    // The levels the select offers are read when the form opens; wait for them.
    const severity = screen.getByLabelText("Severity for the new rule") as HTMLSelectElement;
    await waitFor(() => expect(severity.querySelector('option[value="warning"]')).not.toBeNull());
    fireEvent.change(severity, { target: { value: "warning" } });
    fireEvent.input(screen.getByLabelText("Fire sustain for the new rule"), { target: { value: "1m30s" } });
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    await waitFor(() => expect(server.callsTo("POST", "/system-event-rules")).toHaveLength(1));
    // One write: the rule and its binding to the standard together.
    expect(server.calls.filter((c) => c.method === "POST")).toHaveLength(1);
    expect(server.callsTo("POST", "/system-event-rules")[0].body).toMatchObject({
      // The one shape every rule kind takes (#3329): {expr} and a duration.
      name: "no-sound", standard: "meeting-room", fire_criteria: { expr: 'slot.speaker["muted"] == "true"' }, fire_sustain: "1m30s", severity: "warning", fire_event_type: "rule-fired",
    });
  });

  it("refuses to add a rule with no fire criteria, before any write", async () => {
    const server = await mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.click(await screen.findByRole("button", { name: "Add rule" }));
    expect(await screen.findByText("A rule needs fire criteria.")).toBeInTheDocument();
    expect(server.calls.some((c) => c.method === "POST")).toBe(false);
  });

  it("edits the catalog rule, sending only the fields changed from the rule as the catalog holds it", async () => {
    const server = await mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    const label = await screen.findByLabelText("Label for no-picture");
    // The form starts from the catalog rule, not the standard's override.
    await waitFor(() => expect((screen.getByLabelText("Severity for no-picture") as HTMLSelectElement).value).toBe("warning"));
    fireEvent.input(label, { target: { value: "No picture" } });
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await waitFor(() => expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)).toHaveLength(1));
    expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)[0].body).toEqual({ label: "No picture" });
  });


  it("saves a rule with no severity, one that writes its events alone", async () => {
    const server = await mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "quiet" } });
    fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    await waitFor(() => expect(server.callsTo("POST", "/system-event-rules")).toHaveLength(1));
    expect(server.callsTo("POST", "/system-event-rules")[0].body).toMatchObject({ name: "quiet", severity: "" });
  });

  it("hands a rule disabled on this standard back to the rule's own switch", async () => {
    const server = await mount();
    open("routing-mismatch");
    fireEvent.click(await screen.findByRole("button", { name: "Inherit Enabled for routing-mismatch" }));
    const path = `/system-event-rules/local/${uuidFor("ser-routing-mismatch")}/bindings/${SB2}`;
    await waitFor(() => expect(server.callsTo("PATCH", path)).toHaveLength(1));
    expect(server.callsTo("PATCH", path)[0]).toMatchObject({ body: { enabled: null } });
  });

  it("switches an enabled rule off on this standard alone, through its binding", async () => {
    const server = await mount();
    open("no-picture");
    fireEvent.click(screen.getByRole("button", { name: "Disable no-picture here" }));
    const path = `/system-event-rules/local/${R1}/bindings/${SB1}`;
    await waitFor(() => expect(server.callsTo("PATCH", path)).toHaveLength(1));
    expect(server.callsTo("PATCH", path)[0]).toMatchObject({ body: { enabled: false } });
  });

  // The list may be older than a rename, and the old name is then not found.
  it("writes an override by the rule's uuid, which a rename leaves alone (#4441)", async () => {
    const server = await mount();
    open("no-picture");
    fireEvent.click(await screen.findByRole("button", { name: "Override For at least for no-picture" }));
    fireEvent.input(screen.getByLabelText("For at least for no-picture"), { target: { value: "2m" } });
    fireEvent.click(screen.getByRole("button", { name: "Save For at least for no-picture" }));
    const path = `/system-event-rules/local/${R1}/bindings/${SB1}`;
    await waitFor(() => expect(server.callsTo("PATCH", path)).toHaveLength(1));
  });

  // The Bindings panel in the open row, too: read and written by uuid.
  it("reads and unbinds in the row's Bindings panel by the rule's uuid (#4441)", async () => {
    answerConfirms(true);
    const server = await mount();
    open("no-picture");
    fireEvent.click(await screen.findByRole("button", { name: /^Unbind from standard/ }));
    await waitFor(() => expect(server.callsTo("DELETE", `/system-event-rules/local/${R1}/bindings/${SB1}`)).toHaveLength(1));
    expect(server.callsTo("GET", `/views/system-event-rules/local/${R1}/bindings`).length).toBeGreaterThan(0);
    expect(server.callsTo("GET", "/views/system-event-rules/local/no-picture/bindings")).toHaveLength(0);
  });

  it("unbinds a rule from the standard once confirmed", async () => {
    answerConfirms(true);
    const server = await mount();
    open("no-picture");
    fireEvent.click(await screen.findByRole("button", { name: "Unbind no-picture here" }));
    await waitFor(() => expect(server.callsTo("DELETE", `/system-event-rules/local/${R1}/bindings/${SB1}`)).toHaveLength(1));
  });

  it("keeps an official standard's rules read-only", async () => {
    await mount({ editing: true, official: true });
    expect(screen.queryByRole("button", { name: /Edit no-picture/ })).toBeNull();
    expect(screen.getByText("official rules, read-only")).toBeInTheDocument();
  });
});

// The rules that decide the health of every system built to the standard
// (#3697): the shipped ones, bound to every system, and the standard's own.
// Changing one is the same override every rule takes.
describe("a standard's health rules (#3697)", () => {
  const shipped = (over: Partial<StandardRule>): StandardRule => rule({
    name: "component-outage", rule: "component-outage", rule_namespace: "builtin", official: true, label: "Component outage", severity: "high",
    description: "A component with a High or Disaster alarm leaves its slot with too few working components.",
    fire_criteria: { expr: "any(slots, .satisfying < .quorum && any(.members, .alarm_effect == \"outage\")) || any(unslotted, .alarm_effect == \"outage\")" }, reads: [], bound_via: ["platform"], here_binding_id: undefined, ...over,
  });
  const down = shipped({});
  const degraded = shipped({ name: "component-degraded", rule: "component-degraded", label: "Component degraded", severity: "average", description: "A component with an Average alarm leaves its slot with too few healthy components." });
  const incomplete = shipped({ name: "system-incomplete", rule: "system-incomplete", label: "System incomplete", severity: "warning", description: "A slot has fewer components than it needs." });
  const note = rule({ name: "source-changed", rule: "source-changed", label: "Source changed", severity: undefined, fields: {} });
  const health = () => screen.getByRole("list", { name: "Health rules" });

  it("lists the shipped rules and the standard's own together: name, severity, what it checks, where it is bound", async () => {
    await mount({ rules: [down, degraded, rules[0]] });
    expect(screen.getByText("Health rules (3)")).toBeInTheDocument();
    const a = within(health()).getByTestId("effective-rule-component-outage");
    expect(a).toHaveTextContent("Component outage");
    expect(a).toHaveTextContent("High");
    expect(a).toHaveTextContent("A component with a High or Disaster alarm leaves its slot with too few working components.");
    expect(within(a).getByTestId("rule-via")).toHaveTextContent("bound to every system");
    expect(within(within(health()).getByTestId("effective-rule-no-picture")).getByTestId("rule-via")).toHaveTextContent("bound here");
  });

  it("lists the Warning rule with the other rules, since a Warning moves no health, and still shows it is in force", async () => {
    await mount({ rules: [down, degraded, incomplete] });
    expect(screen.getByText("Health rules (2)")).toBeInTheDocument();
    expect(within(health()).queryByTestId("effective-rule-system-incomplete")).toBeNull();
    const other = screen.getByRole("list", { name: "Other event rules" });
    const w = within(other).getByTestId("effective-rule-system-incomplete");
    expect(w).toHaveTextContent("System incomplete");
    expect(screen.getByTestId("rule-via-shared")).toHaveTextContent("bound to every system");
  });

  it("keeps a rule whose severity moves no health out of the health list", async () => {
    await mount({ rules: [down, note, { ...note, name: "minor", rule: "minor", rule_id: "minor", severity: "info" }] });
    expect(screen.getByText("Health rules (1)")).toBeInTheDocument();
    expect(within(health()).queryByTestId("effective-rule-source-changed")).toBeNull();
    const other = screen.getByRole("list", { name: "Other event rules" });
    expect(within(other).getByTestId("effective-rule-source-changed")).toBeInTheDocument();
    expect(within(other).getByTestId("effective-rule-minor")).toBeInTheDocument();
  });

  it("draws no second list when every rule moves health", async () => {
    await mount({ rules: [down] });
    expect(screen.queryByText(/Other event rules/)).toBeNull();
  });

  it("says a rule this standard disabled, and one it overrides", async () => {
    const at = { from: "standard" as const, binding_id: SB1 };
    await mount({ rules: [
      shipped({ enabled: false, fields: { enabled: at }, bound_via: ["platform", "standard"], here_binding_id: SB1 }),
      { ...degraded, severity: "high", fields: { severity: at }, bound_via: ["platform", "standard"], here_binding_id: SB1 },
    ] });
    const off = screen.getByTestId("effective-rule-component-outage");
    expect(within(off).getByText("disabled here")).toBeInTheDocument();
    expect(within(off).queryByText(/overridden here/)).toBeNull();
    const over = screen.getByTestId("effective-rule-component-degraded");
    expect(within(over).getByText("1 overridden here")).toBeInTheDocument();
  });

  it("turns a shipped rule off for this standard by binding it here, the override every rule takes", async () => {
    const server = await mount({ rules: [down] });
    server.set("POST /system-event-rules/{namespace}/{name}/bindings", {});
    open("component-outage");
    fireEvent.click(await screen.findByRole("button", { name: "Disable component-outage here" }));
    const path = `/system-event-rules/builtin/${uuidFor("ser-component-outage")}/bindings`;
    await waitFor(() => expect(server.callsTo("POST", path)).toHaveLength(1));
    expect(server.callsTo("POST", path)[0].body).toEqual({ standard: uuidFor("std"), enabled: false });
  });
});

describe("saving a standard's rule (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    const server = await mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    await waitFor(() => expect((screen.getByLabelText("Severity for no-picture") as HTMLSelectElement).value).toBe("warning"));
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });
});

describe("saving a standard's rule someone else has since changed (#4182)", () => {
  it("sends only what this editor changed", async () => {
    const server = await mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    const label = await screen.findByLabelText("Label for no-picture");
    server.set("/system-event-rules/{namespace}/{name}", { ...rules.find((r) => r.name === "no-picture")!, namespace: "local", label: "Theirs", severity: "critical", slots: [] });
    // Only the catalog rule is read again (a window focus does this); the list
    // of rows is not, so the open form stays as it is.
    refetch(catalogRuleQuery.key);
    await server.settle();
    fireEvent.input(label, { target: { value: "Mine" } });
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await server.settle();
    expect(server.calls.filter((c) => c.method === "PATCH").map((c) => c.body)).toEqual([{ label: "Mine" }]);
  });
});


describe("a standard's rule being edited while the rules are read again (#4239)", () => {
  async function openEdit() {
    const server = await mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    const label = () => screen.getByLabelText("Label for no-picture") as HTMLInputElement;
    await waitFor(() => expect(label().value).toBe("No picture on the display"));
    const reread = async () => {
      await invalidateRuleReads();
      await revalidated(catalogRuleQuery.key);
      await server.settle();
    };
    return { server, label, reread };
  }
  const changed = [rule({ label: "Relabelled elsewhere", fire_sustain: "45s" }), rules[1]];

  it("keeps what was typed, and Save sends it alone", async () => {
    const { server, label, reread } = await openEdit();
    const input = label();
    fireEvent.input(input, { target: { value: "No picture" } });
    server.set(`/views/standards/${STD.namespace}/{id}/system-event-rules`, { system_event_rules: changed, actions: ["bind"] });
    await reread();
    expect(within(row("no-picture")).getByText("Relabelled elsewhere")).toBeInTheDocument();
    expect(label().value).toBe("No picture");
    expect(label()).toBe(input);
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await waitFor(() => expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)).toHaveLength(1));
    expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)[0].body).toEqual({ label: "No picture" });
  });

  it("shows new server data when nothing was typed", async () => {
    const { server, label, reread } = await openEdit();
    server.set("/system-event-rules/{namespace}/{name}", { ...rules[0], namespace: "local", slots: [], label: "Renamed elsewhere" });
    await reread();
    await waitFor(() => expect(label().value).toBe("Renamed elsewhere"));
  });

  it("shows what is stored after a space typed after the criteria", async () => {
    const { server, label, reread } = await openEdit();
    const criteria = () => screen.getByLabelText("Fire criteria for no-picture") as HTMLTextAreaElement;
    fireEvent.input(criteria(), { target: { value: `${criteria().value} ` } });
    server.set("/system-event-rules/{namespace}/{name}", { ...rules[0], namespace: "local", slots: [], fire_criteria: { expr: "theirs == 1" } });
    await reread();
    await waitFor(() => expect(criteria().value).toBe("theirs == 1"));
    fireEvent.input(label(), { target: { value: "No picture" } });
    fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
    await waitFor(() => expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)).toHaveLength(1));
    expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)[0].body).toEqual({ label: "No picture" });
  });

  it("stays open when the rule is renamed, and Save writes to the renamed rule (#4441)", async () => {
    const { server, label, reread } = await openEdit();
    const input = label();
    fireEvent.input(input, { target: { value: "No picture" } });
    const renamed = [rule({ name: "no-image", rule: "no-image", rule_id: R1 }), rules[1]];
    server.set(`/views/standards/${STD.namespace}/{id}/system-event-rules`, { system_event_rules: renamed, actions: ["bind"] });
    await reread();
    expect(screen.queryByTestId("effective-rule-no-picture")).toBeNull();
    expect(screen.getByLabelText("Label for no-image")).toBe(input);
    expect(input.value).toBe("No picture");
    fireEvent.click(screen.getByRole("button", { name: "Save no-image" }));
    await waitFor(() => expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)).toHaveLength(1));
    expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`)[0].body).toEqual({ label: "No picture" });
  });

  it.each([
    ["to the other rules", "high", "warning", "Health rules", "Other event rules"],
    ["to the health rules", "warning", "high", "Other event rules", "Health rules"],
  ])("stays open, row and all, when the rule moves %s (#4441)", async (_way, from, to, first, then) => {
    // A second rule in each list, so neither list is ever empty.
    const others = [rule({ name: "a", rule: "a", severity: "high" }), rule({ name: "b", rule: "b", severity: "warning" })];
    const listed = (severity: string) => ({ system_event_rules: [others[0], others[1], rule({ severity })], actions: ["bind"] });
    const server = await mount({ editing: true, rules: listed(from).system_event_rules });
    const within_ = (list: string) => within(screen.getByRole("list", { name: list })).queryByTestId("effective-rule-no-picture");
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    const input = (await screen.findByLabelText("Label for no-picture")) as HTMLInputElement;
    fireEvent.input(input, { target: { value: "No picture" } });
    open("no-picture");
    expect(within_(first)).not.toBeNull();
    // There, back, and there again: the row is moved each way.
    for (const [severity, list] of [[to, then], [from, first], [to, then]]) {
      server.set(`/views/standards/${STD.namespace}/{id}/system-event-rules`, listed(severity));
      await invalidateRuleReads();
      await server.settle();
      expect(within_(list)).not.toBeNull();
      expect(screen.getAllByTestId("effective-rule-no-picture")).toHaveLength(1);
      expect(screen.getByLabelText("Label for no-picture")).toBe(input);
      expect(input.value).toBe("No picture");
      expect(within(row("no-picture")).getByRole("button", { name: "Hide how no-picture applies here" })).toBeInTheDocument();
    }
  });

  it("keeps an override and a new rule half typed", async () => {
    const server = await mount({ editing: true });
    open("no-picture");
    fireEvent.click(await screen.findByRole("button", { name: "Override For at least for no-picture" }));
    const sustain = () => screen.getByLabelText("For at least for no-picture") as HTMLInputElement;
    fireEvent.input(sustain(), { target: { value: "2m" } });
    const name = () => screen.getByLabelText("New rule name") as HTMLInputElement;
    fireEvent.input(name(), { target: { value: "quiet" } });
    server.set(`/views/standards/${STD.namespace}/{id}/system-event-rules`, { system_event_rules: changed, actions: ["bind"] });
    await invalidateRuleReads();
    await server.settle();
    expect(sustain().value).toBe("2m");
    expect(name().value).toBe("quiet");
  });
});

describe("typing around a standard rule's save (#4404)", () => {
  afterEach(() => clearToasts());
  const label = () => screen.getByLabelText("Label for no-picture") as HTMLInputElement;
  const type = (value: string) => fireEvent.input(label(), { target: { value } });
  const save = () => fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
  const SAVED_REST = "Saved. What you typed after pressing Save is not saved yet.";

  async function openSaving() {
    const h = heldEnd(() => ({}));
    const server = await mount({ editing: true });
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    await screen.findByLabelText("Label for no-picture");
    server.set("PATCH /system-event-rules/{namespace}/{name}", h.route);
    type("Sent");
    save();
    await waitFor(() => expect(h.asked()).toBe(true));
    return { h, server };
  }

  for (const end of ENDS) {
    for (const when of ["before", "during"] as const) {
      it(`${when} the save, ${end}`, async () => {
        const { h, server } = await openSaving();
        if (when === "during") type("Sent and more");
        h.end(end);
        await server.settle();
        if (end === "accepted" && when === "before") {
          await waitFor(() => expect(screen.queryByLabelText("Label for no-picture")).toBeNull());
          return;
        }
        expect(label().value).toBe(when === "during" ? "Sent and more" : "Sent");
        expect(!!screen.queryByText(SAVED_REST)).toBe(end === "accepted");
      });
    }
  }

  for (const end of ["refused", "lost"] as const) {
    it(`after the save, ${end}: the text stays, and Save sends it`, async () => {
      const { h, server } = await openSaving();
      h.end(end);
      await server.settle();
      type("Sent and more");
      server.set("PATCH /system-event-rules/{namespace}/{name}", {});
      save();
      await waitFor(() => expect(screen.queryByLabelText("Label for no-picture")).toBeNull());
      expect(server.callsTo("PATCH", `/system-event-rules/local/${R1}`).at(-1)!.body).toEqual({ label: "Sent and more" });
    });
  }

  for (const end of ENDS) {
    it(`keeps a new rule's text typed while the add ran, ${end}`, async () => {
      const h = heldEnd(() => ({ name: "quiet", namespace: "local" }));
      const server = await mount({ editing: true });
      server.set("POST /system-event-rules", h.route);
      fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "quiet" } });
      const criteria = () => screen.getByLabelText("Fire criteria for the new rule") as HTMLTextAreaElement;
      fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: "a == 1" } });
      fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
      await waitFor(() => expect(h.asked()).toBe(true));
      fireEvent.input(criteria(), { target: { value: "a == 2" } });
      h.end(end);
      await server.settle();
      expect(criteria().value).toBe("a == 2");
      expect(!!screen.queryByText("quiet was added. What you typed after pressing Add was not saved.")).toBe(end === "accepted");
    });
  }

  it("says nothing was lost when Cancel emptied the add row while it saved", async () => {
    const h = heldEnd(() => ({ name: "quiet", namespace: "local" }));
    const server = await mount({ editing: true });
    server.set("POST /system-event-rules", h.route);
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "quiet" } });
    fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: "a == 1" } });
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    await waitFor(() => expect(h.asked()).toBe(true));
    fireEvent.click(screen.getByRole("button", { name: /cancel/i }));
    h.end("accepted");
    await server.settle();
    expect(screen.queryByText(/was added\. What you typed/)).toBeNull();
  });
});

// The panel's own Save closes its rows, so it asks the same question (#4404).
describe("the standard panel's Save over a rule row (#4404)", () => {
  const type = (value: string) => fireEvent.input(screen.getByLabelText("Label for no-picture"), { target: { value } });
  const openRow = async () => {
    fireEvent.click(within(row("no-picture")).getByRole("button", { name: "Edit no-picture" }));
    await screen.findByLabelText("Label for no-picture");
  };
  const ROWS = {
    "an edited row": async () => {
      await openRow();
      type("Typed");
      return () => (screen.getByLabelText("Label for no-picture") as HTMLInputElement).value === "Typed";
    },
    "a row typed into after its own save": async () => {
      await openRow();
      const h = heldEnd(() => ({}));
      current.set("PATCH /system-event-rules/{namespace}/{name}", h.route);
      type("Sent");
      fireEvent.click(screen.getByRole("button", { name: "Save no-picture" }));
      await waitFor(() => expect(h.asked()).toBe(true));
      type("Sent and more");
      h.end("accepted");
      await current.settle();
      return () => (screen.getByLabelText("Label for no-picture") as HTMLInputElement).value === "Sent and more";
    },
    "a new rule not added": async () => {
      fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
      return () => (screen.getByLabelText("New rule name") as HTMLInputElement).value === "no-sound";
    },
    "a new rule whose name was cleared (#4519)": async () => {
      const name = () => screen.getByLabelText("New rule name");
      fireEvent.input(name(), { target: { value: "no-sound" } });
      const message = (await screen.findByLabelText("Message for the new rule")) as HTMLInputElement;
      fireEvent.input(message, { target: { value: "No sound" } });
      fireEvent.input(name(), { target: { value: "" } });
      return () => message.isConnected && message.value === "No sound";
    },
  };
  let current: Awaited<ReturnType<typeof mount>>;
  for (const [what, make] of Object.entries(ROWS)) {
    it(`is refused over ${what}, which stays`, async () => {
      current = await mount({ editing: true });
      const stays = await make();
      flush();
      expect(slot.dirty()).toBe(true);
      await expect(slot.save()).rejects.toMatchObject({ detail: "A rule row here is not saved. Save or cancel it, then press Save again." });
      await current.settle();
      expect(slot.editing()).toBe(true);
      expect(stays()).toBe(true);
    });
  }

  it("says a new rule needs a name rather than doing nothing on Add (#4519)", async () => {
    const server = await mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.input(await screen.findByLabelText("Fire criteria for the new rule"), { target: { value: "x == 1" } });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: " " } });
    fireEvent.click(screen.getByRole("button", { name: "Add rule" }));
    expect(await screen.findByText("A rule needs a name.")).toBeInTheDocument();
    expect(server.calls.some((c) => c.method === "POST")).toBe(false);
  });

  it("goes through with a name typed and cleared, and nothing else", async () => {
    current = await mount({ editing: true });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "no-sound" } });
    fireEvent.input(screen.getByLabelText("New rule name"), { target: { value: "" } });
    flush();
    expect(screen.queryByLabelText("Fire criteria for the new rule")).toBeNull();
    await slot.save();
    expect(slot.editing()).toBe(false);
  });

  it("goes through with a row open and nothing changed in it", async () => {
    current = await mount({ editing: true });
    await openRow();
    await slot.save();
    expect(slot.editing()).toBe(false);
  });
});

// #4490: systems that did not load are not "no system is built to this".
describe("the preview's picker when the systems fail", () => {
  it.each([
  ["Could not load", "Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
  ["You may not see", "Not permitted", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
] as const)("%s", async (start, inList, lost) => {
    await mount({ systems: lost });
    expect(screen.queryAllByRole("alert").some((a) => a.textContent?.startsWith(`${start} systems`))).toBe(true);
    const picker = screen.getByRole("combobox", { name: "Preview against system" });
    picker.focus();
    fireEvent.keyDown(picker, { key: "ArrowDown" });
    // The open list says why it is empty, so the check below reads a drawn list.
    expect(await screen.findByText(inList, { exact: true })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("No system is built to this standard.");
  });
});

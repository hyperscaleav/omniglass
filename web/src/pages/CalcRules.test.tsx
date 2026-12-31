import { describe, it, expect, afterEach, beforeAll } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import CalcRules from "./CalcRules";
import { revalidated } from "../lib/read";
import { calcRulesQuery, type CalcRule, type CalcRuleState } from "../lib/calc_rules";
import { type PropertyRow } from "../lib/properties";
import { type MetricRow } from "../lib/metric_types";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { expressionText, typeExpression, warmExpressionEditor } from "../components/ExpressionField.testing";
import { pickInPicker, typeInPicker } from "../components/ui/Picker.testkit";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Server, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { freezeClock } from "../testing/clock";
import { held, PARTLY, shortSaveWait, toastTitles } from "../testing/slow_save";
import { madeBeforeTyping, SAVED_REST } from "../lib/late_typing";
import { clearToasts } from "../lib/toast";

// The Calc rules page (#999, #1018): a FlatList over /calc-rules, each row
// reading its owner kind, inputs, reduce (an expression, as code), output and
// live counts; a row opens a blade with the rule and its state per owner, in
// the server's order; New and Edit open the one CalcRuleForm in a Drawer: the
// inputs (a key and its alias), then the expression editor with starters,
// then the preview. A fake API server answers the reads and records the writes.

const mean: CalcRule = {
  id: uuidFor("calc-room-mean"), name: "room-mean", label: "Room mean", owner_kind: "system",
  inputs: [{ alias: "t", key: "room-temperature", key_id: uuidFor("mt-room-temperature"), lane: "metric" }],
  reduce: { expr: "avg(t)" },
  output_key: "avg-temp", output_lane: "metric", enabled: true, namespace: "local", official: false, version: 2, variables: [],
  created_at: "2026-10-21T00:00:00Z", updated_at: "2026-10-21T00:00:00Z",
  owners_computed: 2, owners_pending: 1, owners_unsupported: 1, owners_failed: 0,
};
const busy: CalcRule = {
  id: uuidFor("calc-busy"), name: "busy", label: "Busy", owner_kind: "component",
  inputs: [{ alias: "call", key: "in-call", key_id: uuidFor("pt-in-call"), lane: "property" }, { alias: "n", key: "occupancy-count", key_id: uuidFor("mt-occupancy-count"), lane: "metric" }],
  reduce: { expr: "any(call) || max(n) > 0" }, output_key: "busy-flag", output_lane: "property", enabled: false, namespace: "local", official: false, version: 1, variables: [],
  created_at: "2026-10-21T00:00:00Z", updated_at: "2026-10-21T00:00:00Z",
  owners_computed: 0, owners_pending: 0, owners_unsupported: 0, owners_failed: 0,
  calc_error: { field: "reduce.expr", line: 1, column: 6, message: "unknown name call" },
};
const sysA = uuidFor("sys-a");
const state: CalcRuleState = {
  pending_depth: 1,
  total: 14,
  owners: [
    { owner_kind: "system", owner: "sys-a", owner_id: sysA, value: 21.5, computed_at: new Date(Date.now() - 30_000).toISOString(),
      rule_version: 2, missing: [], skipped: [{ key: "room-temperature", component: "mic-1", component_id: uuidFor("mic-1") }], skipped_hidden: 2,
      stale: [], stale_hidden: 0, pending: true },
    { owner_kind: "system", owner: "sys-b", owner_id: uuidFor("sys-b"), rule_version: 2, missing: ["room-temperature"], skipped: [], skipped_hidden: 0,
      stale: [], stale_hidden: 0, pending: false, no_members_since: new Date(Date.now() - 3600_000).toISOString(), computed_at: new Date().toISOString() },
  ],
};

const properties: PropertyRow[] = [
  { name: "in-call", data_type: "bool", label: "In call", namespace: "local", official: false },
  { name: "busy-flag", data_type: "bool", label: "Busy", namespace: "local", official: false },
];
const metrics: MetricRow[] = [
  { name: "room-temperature", data_type: "float", label: "Room temperature", unit: "C", namespace: "builtin", official: true },
  { name: "occupancy-count", data_type: "int", label: "Occupancy", namespace: "builtin", official: true },
  { name: "avg-temp", data_type: "float", label: "Average temperature", namespace: "local", official: false },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };

const asides = () => document.querySelectorAll("aside[data-blade]");
let current: Server;
// What the create routes made, which the type lists then answer too, as the
// real server does: the page reads the lists again after a create.
let made: { metrics: unknown[]; properties: unknown[] } = { metrics: [], properties: [] };
const blade = async () => {
  const el = await waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return el;
};

// The state route answers the first owners, and every owner when the page asks
// for more (limit=1000).
const stateAnswer = (req: Req) =>
  req.query.get("limit") === "1000"
    ? { owners: [...state.owners, { ...state.owners[1], owner: "sys-n", owner_id: uuidFor("sys-n") }], total: 14, pending_depth: 1 }
    : state;

// What routes() set up for the next mount: the write, validate and preview
// routes, plus the lists.
let extra: Table = {};

async function mount(me: Me = admin, rules: CalcRule[] = [mean, busy], props: PropertyRow[] = properties) {
  // Each catalog lists its own tier: the route says the tier, the wire
  // names none (the console's rows carry it once read).
  made = { metrics: [], properties: [] };
  const wire = ({ owner_kind: _tier, ...r }: CalcRule) => r;
  const server = (current = serve({
    "/auth/me": me,
    "/calc-rules": { calc_rules: rules.filter((r) => r.owner_kind === "component").map(wire) },
    "/system-calc-rules": { calc_rules: rules.filter((r) => r.owner_kind === "system").map(wire) },
    "/system-calc-rules/{namespace}/{name}/state": stateAnswer,
    "/calc-rules/{namespace}/{name}/state": { owners: [], total: 0, pending_depth: 0 },
    "/property-types": () => ({ properties: [...props, ...made.properties] }),
    "/metric-types": () => ({ metric_types: [...metrics, ...made.metrics] }),
    "/component-types": { component_types: [] },
    "/components": { components: [] },
    "/system-types": { system_types: [{ id: uuidFor("st-av"), name: "av", label: "AV", namespace: "builtin", official: true }] },
    "/systems": { systems: [] },
    "/standards": { standards: [] },
    "/products": { products: [] },
    "/views/{kind}/{namespace}/{name}/bindings": { bindings: [], bind_points: ["standard", "system"] },
    ...extra,
  }));
  const r = render(() => <SignedIn><CalcRules /></SignedIn>);
  await server.settle();
  return r;
}

// Answers the write, validate and preview routes, recording every request.
// validate binds each input it is sent, and answers a name no input binds
// with its position and the name.
function routes(preview: unknown = { owners: [], owners_judged: 0, owners_total: 0, owner_cap: 200, truncated: false }) {
  const reqs: { method: string; url: string; body: unknown }[] = [];
  const rec = (fn: (req: Req) => unknown) => (req: Req) => {
    reqs.push({ method: req.method, url: `http://localhost/api/v1${req.path}${req.query.size ? `?${req.query}` : ""}`, body: req.body });
    return fn(req);
  };
  const madeMetrics: MetricRow[] = [];
  const madeProps: PropertyRow[] = [];
  extra = {
    "POST /expressions:validate": rec((req) => {
      const b = req.body as { source: string; inputs?: { alias: string }[] };
      const bound = new Set((b.inputs ?? []).map((i) => i.alias));
      const unbound = /\bfan\b/.test(b.source) && !bound.has("fan");
      return { ok: !unbound, site: "calc", value_type: "bool", result_type: "bool",
        diagnostics: unbound ? [{ line: 1, column: b.source.indexOf("fan") + 1, phase: "type", severity: "error", message: "fan is not an input of this rule", unbound: "fan" }] : [],
        bindings: (b.inputs ?? []).map((i) => ({ name: i.alias, type: "[]bool" })), builtins: ["any", "avg", "max"],
        budget: { iterations: 100000, memory: 50000, deadline: "25ms" } };
    }),
    "/system-calc-rules/{namespace}/{name}/state": rec(stateAnswer),
    // Like the real server, the lists answer with what was created.
    "POST /metric-types": rec((req) => { const r = createType(req); if (r.status === 201) madeMetrics.push({ namespace: "local", official: false, ...(req.body as object) } as MetricRow); return r; }),
    "POST /property-types": rec((req) => { const r = createType(req); if (r.status === 201) madeProps.push({ namespace: "local", official: false, ...(req.body as object) } as PropertyRow); return r; }),
    "/metric-types": () => ({ metric_types: [...metrics, ...madeMetrics] }),
    "/property-types": () => ({ properties: [...properties, ...madeProps] }),
    "POST /calc-rules:preview": rec(() => preview),
    "POST /system-calc-rules:preview": rec(() => preview),
    "POST /calc-rules": rec(write),
    "POST /system-calc-rules": rec(write),
    "PATCH /calc-rules/{namespace}/{name}": rec(write),
    "PATCH /system-calc-rules/{namespace}/{name}": rec(write),
    "POST /calc-rules/{namespace}/{name}:rename": rec(write),
    "POST /system-calc-rules/{namespace}/{name}:rename": rec(write),
    "DELETE /calc-rules/{namespace}/{name}": rec(() => reply({}, 204)),
    "DELETE /system-calc-rules/{namespace}/{name}": rec(() => reply({}, 204)),
  };
  return reqs;
}

function createType(req: Req) {
  const b = req.body as { name: string };
  if (b.name === "Bad Name") {
    return reply({ title: "Unprocessable Entity", status: 422, detail: "validation failed",
      errors: [{ location: "body.name", message: "expected string to match pattern", value: b.name }] }, 422);
  }
  const row = { namespace: "local", official: false, ...b };
  (req.path.includes("/metric-types") ? made.metrics : made.properties).push(row);
  return reply(row, 201);
}

const write = (req: Req) => ({ ...mean, ...(req.body as object) });

// The editor's lazy chunk is loaded once, before any test (see warmExpressionEditor).
beforeAll(warmExpressionEditor);

describe("Calc rules page", () => {
  freezeClock();
  afterEach(() => {
    extra = {};
  });

  // The state lists only owners the reader may read (#4100).
  it.each([
    ["a reader of everything", viewer, true],
    ["a reader of one location", { ...viewer, fleet_permissions: [] }, false],
  ])("numbers a calc rule's owners only for who sees them all: %s", async (_who, who, counted) => {
    window.history.pushState({}, "", `/calc-rules?open=system%3Alocal%2F${mean.name}`);
    try {
      await mount(who);
      const b = await blade();
      const region = within(b).getByRole("region", { name: "State" });
      await waitFor(() => expect(region.querySelector("li[data-owner]")).toBeTruthy());
      expect(region.textContent!.includes("14 owners")).toBe(counted);
      expect(region.textContent!.includes("and 12 more")).toBe(counted);
      expect(within(region).getByRole("button", { name: counted ? "and 12 more" : "Show more" })).toBeTruthy();
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("lists each rule with its owner kind, inputs, reduce as code, output and live counts", async () => {
    routes();
    await mount();
    expect(screen.getByText("Room mean")).toBeTruthy();
    const code = screen.getByText("avg(t)");
    expect(code.tagName).toBe("CODE");
    expect(screen.queryByText(/the average of/)).toBeNull();
    expect(screen.getByText("avg-temp")).toBeTruthy();
    const live = document.querySelector('[data-live="room-mean"]') as HTMLElement;
    expect(live.textContent).toContain("2 computed");
    expect(live.textContent).toContain("1 pending");
    expect(live.textContent).toContain("1 without inputs");
    expect((document.querySelector('[data-live="busy"]') as HTMLElement).textContent).toContain("disabled");
    expect(document.querySelector('[data-calc-error="busy"]')?.textContent).toContain("does not compile");
  });

  it("filters by tier with the All / Component / System control, in step with a typed tier chip", async () => {
    routes();
    await mount();
    const tier = (name: string) => within(screen.getByTestId("tier-filter")).getByRole("radio", { name }) as HTMLInputElement;
    expect(tier("All").checked).toBe(true);
    fireEvent.click(tier("Component"));
    await waitFor(() => expect(screen.queryByText("Room mean")).toBeNull());
    expect(screen.getByText("Busy")).toBeTruthy();
    fireEvent.click(tier("System"));
    await waitFor(() => expect(screen.queryByText("Busy")).toBeNull());
    expect(screen.getByText("Room mean")).toBeTruthy();
    fireEvent.click(tier("All"));
    await waitFor(() => expect(screen.getByText("Busy")).toBeTruthy());
    const filter = screen.getByPlaceholderText(/^filter by name, output/) as HTMLInputElement;
    fireEvent.input(filter, { target: { value: "tier:system" } });
    fireEvent.keyDown(filter, { key: "Enter" });
    await waitFor(() => expect(tier("System").checked).toBe(true));
  });

  it("shows a rule's state per owner in the server's order, naming what it may and counting what it may not", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    const b = await blade();
    const region = within(b).getByRole("region", { name: "State" });
    const a = within(region).getByText("sys-a").closest("a")!;
    expect(a.getAttribute("href")).toBe(`/systems/${sysA}`);
    expect(within(region).getByText("21.5")).toBeTruthy();
    expect(within(region).getByText(/mic-1/)).toBeTruthy();
    expect(within(region).getByText(/2 members you cannot read/)).toBeTruthy();
    expect(within(region).getByText("pending")).toBeTruthy();
    expect(within(region).getByText(/no members/i)).toBeTruthy();
    // The server's order stands: sys-a (pending) before sys-b, though only
    // sys-a holds a value.
    const owners = [...region.querySelectorAll("li[data-owner]")].map((li) => li.getAttribute("data-owner"));
    expect(owners).toEqual(["sys-a", "sys-b"]);
    expect(within(b).getByTestId("calc-expr").textContent).toBe("avg(t)");
    // The rest are a click away: the route is asked for more.
    const more = within(region).getByRole("button", { name: "and 12 more" });
    fireEvent.click(more);
    await waitFor(() => expect(reqs.some((r) => r.url.includes("/system-calc-rules/local/room-mean/state?limit=1000"))).toBe(true));
    await waitFor(() => expect(region.querySelector('li[data-owner="sys-n"]')).toBeTruthy());
  });

  it("alerts a rule whose stored reduce does not compile", async () => {
    routes();
    await mount();
    fireEvent.click(screen.getByText("Busy"));
    const b = await blade();
    const alert = within(b).getByTestId("calc-error");
    expect(alert.textContent).toContain("line 1, column 6");
    expect(alert.textContent).toContain("unknown name call");
    expect(within(b).getByTestId("calc-expr").textContent).toBe("any(call) || max(n) > 0");
    expect(within(b).getByText("call").closest("code")).toBeTruthy();
  });

  // A stored reduce's warning (#1021) is a note, never an alert: the rule
  // computes all the same.
  it("shows a stored reduce's warnings on the blade as notes, each code linked to its docs", async () => {
    routes();
    const warned: CalcRule = { ...mean, calc_warnings: [{ field: "reduce.expr", line: 0, column: 0, code: "unused-alias",
      message: "the input up is never named in the expression, so the rule reads it for nothing; use it, or remove the input" }] };
    await mount(admin, [warned, busy]);
    fireEvent.click(screen.getByText("Room mean"));
    const b = await blade();
    const note = within(b).getByTestId("calc-warnings");
    expect(note.getAttribute("role")).toBe("note");
    expect(note.textContent).toContain("the input up is never named");
    expect(within(note).getByRole("link", { name: "unused-alias" }).getAttribute("href")).toContain("#diagnostic-unused-alias");
    expect(within(b).queryByTestId("calc-error")).toBeNull();
  });

  it("offers New rule only on an all-scope grant", async () => {
    routes();
    await mount(viewer);
    expect(screen.queryByText("New rule")).toBeNull();
  });

  it("creates a rule: the key pre-fills its alias, a starter starts the expression", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    fireEvent.input(name, { target: { value: "temp-peak" } });
    await pickInPicker(screen.getByLabelText("Input 1 key"), "Room temperature");
    expect((screen.getByLabelText("Input 1 alias") as HTMLInputElement).value).toBe("room_temperature");
    expect(screen.queryByLabelText("Reducer")).toBeNull();
    await pickInPicker(screen.getByLabelText("Writes"), "Average temperature");
    const editor = await screen.findByRole("textbox", { name: "Reduce" });
    fireEvent.click(await screen.findByRole("button", { name: "max(▮)" }));
    await waitFor(() => expect(expressionText(editor)).toBe("max()"));
    typeExpression(editor, "max(room_temperature)");
    const typed = () => reqs.find((r) => r.url.endsWith("/expressions:validate") && (r.body as { source?: string }).source === "max(room_temperature)");
    await waitFor(() => expect(typed()).toBeTruthy(), { timeout: 2000 });
    expect(typed()!.body).toMatchObject({ site: "calc", key: "avg-temp", tier: "component", inputs: [{ alias: "room_temperature", key: "room-temperature" }] });
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(reqs.filter((r) => r.method === "POST" && r.url.endsWith("/calc-rules"))).toHaveLength(1));
    expect(reqs.find((r) => r.method === "POST" && r.url.endsWith("/calc-rules"))!.body).toEqual({
      name: "temp-peak",
      inputs: [{ alias: "room_temperature", key: "room-temperature" }], reduce: { expr: "max(room_temperature)" }, output_key: "avg-temp", enabled: true,
    });
  });

  // #3914: the key and the output are found by typing, with the picker the
  // event rule form's Reads uses, not scrolled for in a long select.
  it("finds a key and the output by typing, by label or name", async () => {
    routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const key = await waitFor(() => screen.getByLabelText("Input 1 key") as HTMLInputElement);
    expect(key.getAttribute("role")).toBe("combobox");
    expect(key.placeholder).toBe("Type to find a metric or property…");
    expect(await typeInPicker(key, "occup")).toEqual(["Occupancyoccupancy-count"]);
    expect(await typeInPicker(key, "in-call")).toEqual(["In callin-call"]);
    const out = screen.getByLabelText("Writes") as HTMLInputElement;
    expect(out.getAttribute("role")).toBe("combobox");
    await pickInPicker(out, "Average temperature");
    await waitFor(() => expect(out.value).toBe("Average temperature"));
    expect(screen.getByTestId("calc-binding").textContent).toContain("Writes avg-temp on each component");
  });

  it("shows a stored rule's keys in their pickers on edit", async () => {
    routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    await current.settle();
    await waitFor(() => expect((screen.getByLabelText("Input 1 key") as HTMLInputElement).value).toBe("Room temperature"));
    expect((screen.getByLabelText("Writes") as HTMLInputElement).value).toBe("Average temperature");
  });

  it("refuses an alias the server would, saying why", async () => {
    routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Input 1 key"), "In call");
    const alias = screen.getByLabelText("Input 1 alias") as HTMLInputElement;
    for (const [bad, says] of [["members", /reserved/], ["max", /reserved/], ["2call", /letter or underscore/]] as const) {
      fireEvent.input(alias, { target: { value: bad } });
      fireEvent.blur(alias);
      await waitFor(() => expect(screen.getByText(says)).toBeTruthy());
      expect(alias.getAttribute("aria-invalid")).toBe("true");
    }
    // An edited alias stays when the key changes.
    fireEvent.input(alias, { target: { value: "call" } });
    await pickInPicker(screen.getByLabelText("Input 1 key"), "Busy");
    expect(alias.value).toBe("call");
  });

  it("binds a name the expression uses to a new input, from the fault", async () => {
    routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Input 1 key"), "In call");
    await pickInPicker(screen.getByLabelText("Writes"), "Busy");
    typeExpression(await screen.findByRole("textbox", { name: "Reduce" }), "any(in_call) || any(fan)");
    const bind = await screen.findByRole("button", { name: "Bind fan to a key" }, { timeout: 2000 });
    fireEvent.click(bind);
    expect((screen.getByLabelText("Input 2 alias") as HTMLInputElement).value).toBe("fan");
    await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText("Input 2 key")));
  });

  it("checks the reduce against the calc site with the inputs, and previews the draft in the server's order", async () => {
    const reqs = routes({
      owners: [
        { owner_kind: "component", owner: "codec-2", owner_id: uuidFor("codec-2"), value: true, differs: true, missing: [], skipped: [], skipped_hidden: 0, stale: [], stale_hidden: 0, no_members: false },
        { owner_kind: "component", owner: "codec-1", owner_id: uuidFor("codec-1"), missing: ["in-call"], skipped: [], skipped_hidden: 0, stale: [], stale_hidden: 0, no_members: false },
      ],
      owners_judged: 2, owners_total: 3, owner_cap: 2, truncated: true,
    });
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    fireEvent.input(await waitFor(() => screen.getByLabelText("Name")), { target: { value: "in-use" } });
    await pickInPicker(screen.getByLabelText("Input 1 key"), "In call");
    fireEvent.input(screen.getByLabelText("Input 1 alias"), { target: { value: "call" } });
    await pickInPicker(screen.getByLabelText("Writes"), "Busy");
    typeExpression(await screen.findByRole("textbox", { name: "Reduce" }), "any(call)");
    const typed = () => reqs.find((r) => r.url.endsWith("/expressions:validate") && (r.body as { source?: string }).source === "any(call)");
    await waitFor(() => expect(typed()).toBeTruthy(), { timeout: 2000 });
    expect(typed()!.body).toMatchObject({ site: "calc", key: "busy-flag", tier: "component", inputs: [{ alias: "call", key: "in-call" }] });
    const run = screen.getByRole("button", { name: "Preview" });
    await waitFor(() => expect((run as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(run);
    // The one preview every rule kind renders (#3329): owner rows in the
    // server's order, what each would do, and the cap that bit.
    const result = await screen.findByTestId("preview-result");
    const rows = within(result).getAllByTestId("preview-owner").map((o) => o.querySelector("a")?.textContent);
    expect(rows).toEqual(["codec-2", "codec-1"]);
    expect(within(result).getByText("would write true")).toBeTruthy();
    expect(within(result).getByText("no value of in-call")).toBeTruthy();
    expect(within(result).getByTestId("preview-truncated").textContent).toContain("Evaluated 2 of 3 components");
    expect(reqs.some((r) => r.method === "POST" && r.url.endsWith("/calc-rules"))).toBe(false);
  });

  it("offers a new output only of a kind the person may create", async () => {
    routes();
    const held = ["*:read", "rule:create", "metric_type:create"];
    await mount({ ...viewer, permissions: held, fleet_permissions: held });
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await screen.findByRole("button", { name: "New metric" });
    expect(screen.queryByRole("button", { name: "New property" })).toBeNull();
  });

  // The output is registered from the rule's own drawer (#1019): New metric
  // opens the fields inline, the create route's refusals show at them, and the
  // created metric is selected as what the rule writes.
  it("registers the output inline and selects it", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    fireEvent.click(screen.getByRole("button", { name: "New metric" }));
    const name = screen.getByLabelText("New metric name") as HTMLInputElement;
    fireEvent.input(name, { target: { value: "Bad Name" } });
    fireEvent.click(screen.getByRole("button", { name: "Create metric" }));
    await waitFor(() => expect(screen.getByText(/expected string to match pattern/)).toBeTruthy());
    expect(name.getAttribute("aria-invalid")).toBe("true");
    fireEvent.input(name, { target: { value: "tcp-worst" } });
    fireEvent.input(screen.getByLabelText("New metric label"), { target: { value: "Slowest TCP connect" } });
    fireEvent.input(screen.getByLabelText("New metric unit"), { target: { value: "s" } });
    fireEvent.click(screen.getByRole("button", { name: "Create metric" }));
    await waitFor(() => expect((screen.getByLabelText("Writes") as HTMLInputElement).value).toBe("Slowest TCP connect"));
    expect(reqs.filter((r) => r.method === "POST" && r.url.endsWith("/metric-types")).at(-1)!.body).toEqual({
      name: "tcp-worst", data_type: "float", label: "Slowest TCP connect", unit: "s",
    });
    expect(screen.queryByLabelText("New metric name")).toBeNull();
    // The form says what the rule will write, and that it alone may.
    expect(screen.getByTestId("calc-binding").textContent).toContain("Writes tcp-worst on each component. No other rule or collector may write it.");
  });

  it("registers a property output inline with its data type", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    fireEvent.click(screen.getByRole("button", { name: "New property" }));
    fireEvent.input(screen.getByLabelText("New property name"), { target: { value: "is-busy" } });
    fireEvent.change(screen.getByLabelText("New property data type"), { target: { value: "bool" } });
    fireEvent.click(screen.getByRole("button", { name: "Create property" }));
    await waitFor(() => expect((screen.getByLabelText("Writes") as HTMLInputElement).value).toBe("is-busy"));
    expect(reqs.filter((r) => r.method === "POST" && r.url.endsWith("/property-types")).at(-1)!.body).toEqual({ name: "is-busy", data_type: "bool" });
  });

  it("states the binding on the blade", async () => {
    routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    const b = await blade();
    expect(within(b).getByTestId("calc-binding").textContent).toContain("Writes avg-temp on each system. No other rule or collector may write it.");
  });

  // An input held to an instance (#2905) reads as key[instance] on the
  // blade and in its own field on the form, and an edit that changes
  // something else leaves the inputs, instances and all, as they were.
  it("shows and keeps an input's instance", async () => {
    const outlet = uuidFor("pt-outlet-state");
    const pair: CalcRule = {
      ...busy, id: uuidFor("calc-pair"), name: "pair", label: "Pair", enabled: true, calc_error: undefined,
      inputs: [{ alias: "video", key: "outlet-state", key_id: outlet, lane: "property", instance: "1" }, { alias: "amp", key: "outlet-state", key_id: outlet, lane: "property", instance: "3" }],
      reduce: { expr: `video[0] + "/" + amp[0]` }, output_key: "pair-state",
    };
    const props: PropertyRow[] = [...properties, { name: "outlet-state", data_type: "string", label: "Outlet State", namespace: "builtin", official: true },
      { name: "pair-state", data_type: "string", label: "Pair", namespace: "local", official: false }];
    const reqs = routes();
    await mount(admin, [mean, pair], props);
    fireEvent.click(screen.getByText("Pair"));
    const b = await blade();
    expect(b.textContent).toContain("[3]");
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    await current.settle();
    const instance = await waitFor(() => screen.getByLabelText("Input 2 instance") as HTMLInputElement);
    expect(instance.value).toBe("3");
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Video and amp" } });
    const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(reqs.some((r) => r.method === "PATCH")).toBe(true));
    expect(reqs.find((r) => r.method === "PATCH")!.body).toEqual({ label: "Video and amp" });
  });

  it("edits a rule, renaming it with its own method after the patch", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    await current.settle();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    expect((screen.getByLabelText("Derives on") as HTMLSelectElement).disabled).toBe(true);
    expect((screen.getByLabelText("Input 1 alias") as HTMLInputElement).value).toBe("t");
    fireEvent.input(name, { target: { value: "room-avg" } });
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Room average" } });
    const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(reqs.some((r) => r.url.endsWith("/system-calc-rules/local/room-mean:rename"))).toBe(true));
    const writes = reqs.filter((r) => r.method !== "GET" && !r.url.endsWith("/expressions:validate"));
    expect(writes[0]).toMatchObject({ method: "PATCH", body: { label: "Room average" } });
    expect(writes[1]).toMatchObject({ method: "POST", body: { name: "room-avg" } });
  });
  // The expression check names the calc tier the way the routes do (#3333):
  // tier, never the deprecated owner_kind.
  it("checks a system rule's reduce at the system tier", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    fireEvent.change(screen.getByLabelText("Derives on"), { target: { value: "system" } });
    await pickInPicker(screen.getByLabelText("Input 1 key"), "Room temperature");
    await pickInPicker(screen.getByLabelText("Writes"), "Average temperature");
    typeExpression(await screen.findByRole("textbox", { name: "Reduce" }), "avg(room_temperature)");
    const typed = () => reqs.find((r) => r.url.endsWith("/expressions:validate") && (r.body as { source?: string }).source === "avg(room_temperature)");
    await waitFor(() => expect(typed()).toBeTruthy(), { timeout: 2000 });
    expect(typed()!.body).toMatchObject({ tier: "system" });
    expect(typed()!.body).not.toHaveProperty("owner_kind");
  });

  // A component calc rule and a system calc rule may share a name (two
  // catalogs, #3329): each row, blade and edit reaches its own tier (#3333).
  it("keeps a component rule and a system rule of one name apart", async () => {
    const compMean: CalcRule = { ...busy, id: uuidFor("calc-comp-room-mean"), name: "room-mean", label: "Room mean (component)", calc_error: undefined, enabled: true };
    const sysMean: CalcRule = { ...mean, label: "Room mean (system)" };
    const reqs = routes();
    await mount(admin, [compMean, sysMean]);
    for (const [label, tier, route] of [["Room mean (system)", "system", "/system-calc-rules/local/room-mean"], ["Room mean (component)", "component", "/calc-rules/local/room-mean"]] as const) {
      fireEvent.click(screen.getByText(label, { selector: "a, span, div" }));
      const b = await blade();
      await waitFor(() => expect(within(b).getByTestId("calc-binding").textContent).toContain(`on each ${tier}`));
      fireEvent.click(screen.getByRole("button", { name: "Edit" }));
      await current.settle();
      await waitFor(() => expect((screen.getByLabelText("Derives on") as HTMLSelectElement).value).toBe(tier));
      fireEvent.input(screen.getByLabelText("Label"), { target: { value: `${label} edited` } });
      const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
      await waitFor(() => expect(submit.disabled).toBe(false));
      const before = reqs.filter((r) => r.method === "PATCH").length;
      fireEvent.click(submit);
      await waitFor(() => expect(reqs.filter((r) => r.method === "PATCH").length).toBe(before + 1));
      expect(new URL(reqs.filter((r) => r.method === "PATCH").at(-1)!.url).pathname).toMatch(new RegExp(`${route.replace(/[/]/g, "\\/")}$`));
      // Saving lands back on the same rule's blade.
      const back = await blade();
      await waitFor(() => expect(within(back).getByTestId("calc-binding").textContent).toContain(`on each ${tier}`));
      fireEvent.keyDown(document.body, { key: "Escape" });
      await waitFor(() => expect(asides()).toHaveLength(0));
    }
  });

  // One blade action layout for every rule kind (#2463): Delete in the rail's
  // destructive slot, the Disable / Enable toggle under More actions.
  it("deletes from the destructive slot, the toggle under More actions", async () => {
    const reqs = routes();
    answerConfirms(true);
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    const b = await blade();
    const del = within(b).getByRole("button", { name: "Delete" });
    expect(del.closest(".dropdown-content")).toBeNull();
    expect(within(b).getByText(/^(Disable|Enable)$/).closest(".dropdown-content")).not.toBeNull();
    fireEvent.click(del);
    await waitFor(() => expect(reqs.some((r) => r.method === "DELETE")).toBe(true));
    expect(reqs.find((r) => r.method === "DELETE")!.url).toMatch(/\/system-calc-rules\/local\/room-mean$/);
  });
});

// #4490: the calc rule form's keys.
describe("the calc rule form when the metrics fail", () => {
  afterEach(() => {
    extra = {};
  });
  it.each([
    ["Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
    ["You may not see", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
  ] as const)("%s", async (start, lost) => {
    extra = { "/metric-types": lost };
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => expect(screen.queryAllByRole("alert", { hidden: true }).some((a) => a.textContent?.startsWith(`${start} metrics`))).toBe(true));
  });
});

describe("the calc rule blade's preview (#4459)", () => {
  it("holds the blade's Preview until the bindings have answered", async () => {
    routes();
    await mount();
    const server = current!;
    const h = held();
    server.set("/views/{kind}/{namespace}/{name}/bindings", h.route);
    fireEvent.click(screen.getByText("Room mean"));
    const section = within(await waitFor(() => document.querySelector("aside[data-blade]") as HTMLElement)).getByRole("region", { name: "Preview" });
    const button = () => within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement;
    expect(button().disabled).toBe(true);
    h.answer(new Response(JSON.stringify({ bind_points: [], bindings: [] }), { status: 200, headers: { "Content-Type": "application/json" } }));
    await waitFor(() => expect(button().disabled).toBe(false));
  });

});

describe("a calc rule's preview after the server's rule changed (#4459)", () => {
  const newer = () => ({ calc_rules: [{ ...mean, owner_kind: undefined, version: 99 }] });
  const nothing = { owners: [], owners_judged: 0, owners_total: 0, owner_cap: 200, truncated: false };
  for (const where of ["editor", "blade"] as const) {
    async function opened() {
      routes(nothing);
      await mount();
      const server = current!;
      fireEvent.click(screen.getByText("Room mean"));
      let box = await waitFor(() => {
        const el = document.querySelector("aside[data-blade]") as HTMLElement | null;
        if (!el) throw new Error("no blade yet");
        return el;
      });
      if (where === "editor") {
        fireEvent.click(within(box).getByText("Edit"));
        await waitFor(() => screen.getByText("Save rule"));
        box = screen.getByText("Save rule").closest("[role=dialog]") as HTMLElement;
      }
      await server.settle();
      const section = within(box).getByRole("region", { name: "Preview" });
      const button = () => within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement;
      await waitFor(() => expect(button().disabled).toBe(false));
      return { server, section, button };
    }

    it(`answers in the ${where} when the page has not read the change`, async () => {
      const { server, section, button } = await opened();
      server.set("/system-calc-rules", newer());
      fireEvent.click(button());
      await within(section).findByTestId("preview-result");
      await server.settle();
      expect(within(section).queryByTestId("preview-result")).toBeTruthy();
    });

    it(`says why in the ${where} when the page reads a changed rule while the preview is out`, async () => {
      const h = held();
      const { server, section, button } = await opened();
      server.set("POST /system-calc-rules:preview", h.route);
      fireEvent.click(button());
      await server.settle();
      server.set("/system-calc-rules", newer());
      await revalidated(calcRulesQuery.key);
      await server.settle();
      h.answer(new Response(JSON.stringify(nothing), { status: 200, headers: { "Content-Type": "application/json" } }));
      await server.settle();
      expect(within(section).queryByTestId("preview-result")).toBeNull();
      expect(within(section).getByText("The rule changed while the preview ran. Press Preview again.")).toBeTruthy();
    });
  }
});

describe("saving a calc rule (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    await current.settle();
    const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await current.settle();
    expect(reqs.filter((r) => r.method === "PATCH")).toEqual([]);
  });
});

describe("a calc rule save that lands in part (#4182)", () => {
  // The patch lands, the rename is refused: putting the label back is a change again.
  it("sends a label put back after a refused rename", async () => {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    await current.settle();
    current.set("POST /system-calc-rules/{namespace}/{name}:rename", () => reply({ detail: "taken" }, 409));
    const submit = () => screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    const save = async () => {
      await waitFor(() => expect(submit().disabled).toBe(false));
      fireEvent.click(submit());
      await current.settle();
    };
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "room-avg" } });
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "B" } });
    await save();
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Room mean" } });
    await save();
    expect(reqs.filter((r) => r.method === "PATCH").map((r) => r.body)).toEqual([{ label: "B" }, { label: "Room mean" }]);
  });
});

describe("a calc rule save that is refused part way (#4184)", () => {
  async function edit() {
    const reqs = routes();
    await mount();
    fireEvent.click(screen.getByText("Room mean"));
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    await current.settle();
    const submit = () => screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    const save = async () => {
      await waitFor(() => expect(submit().disabled).toBe(false));
      fireEvent.click(submit());
      await current.settle();
    };
    return { reqs, save };
  }

  it("says the rule was saved when the new name is refused", async () => {
    const { save } = await edit();
    current.set("POST /system-calc-rules/{namespace}/{name}:rename", () => reply({ detail: "name taken" }, 409));
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "room-avg" } });
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "B" } });
    await save();
    expect(screen.getByText("Saved the rule, but the server refused the new name: name taken")).toBeTruthy();
  });
});

// A save of two requests reports what landed, however late (#4180).
describe("a calc rule closed while its save is out", () => {
  shortSaveWait();
  afterEach(() => {
    extra = {};
  });
  const refused = () => reply({ title: "Conflict", status: 409, detail: "name taken" }, 409);

  for (const [slowOne, end, said] of [
    ["PATCH", "refused", PARTLY],
    ["rename", "refused", PARTLY],
    ["PATCH", "taken", "Your save went through."],
  ] as const) {
    it(`says what landed when the ${slowOne} is slow and the rename is ${end}`, async () => {
      const h = held();
      routes();
      extra[`${slowOne === "PATCH" ? "PATCH" : "POST"} /system-calc-rules/{namespace}/{name}${slowOne === "rename" ? ":rename" : ""}`] = h.route;
      if (slowOne === "PATCH" && end === "refused") extra["POST /system-calc-rules/{namespace}/{name}:rename"] = refused;
      await mount();
      fireEvent.click(screen.getByText("Room mean"));
      await blade();
      fireEvent.click(screen.getByRole("button", { name: "Edit" }));
      await current.settle();
      const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
      fireEvent.input(name, { target: { value: "room-avg" } });
      fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Room average" } });
      const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
      await waitFor(() => expect(submit.disabled).toBe(false));
      fireEvent.click(submit);
      await screen.findByText(/Still saving/);
      const drawer = submit.closest<HTMLElement>("[role=dialog]")!;
      fireEvent.click(within(drawer).getByRole("button", { name: "Close" }));
      h.answer(slowOne === "PATCH" ? reply({ ...mean, label: "Room average" }, 200) : refused());
      await waitFor(() => expect(toastTitles()).toEqual([said]));
    });
  }
});

// The edit drawer over a system rule whose list answers what is stored.
async function editing() {
  let stored: Record<string, unknown> = { ...mean, owner_kind: undefined };
  let down = false;
  const patch = held();
  const reqs = routes();
  const t = {
    reqs,
    hold: false,
    lose: false,
    offline: false,
    stored: () => stored,
    answer: () => patch.answer(reply(stored)),
  };
  const lost = () => {
    if (!t.lose) return;
    down = true;
    throw new TypeError("Failed to fetch");
  };
  extra["/system-calc-rules"] = () => {
    if (down) throw new TypeError("Failed to fetch");
    return { calc_rules: [stored] };
  };
  const write = (req: Req) => {
    reqs.push({ method: req.method, url: req.path, body: req.body });
    stored = { ...stored, ...(req.body as object) };
    lost();
    return t.hold ? patch.route() : stored;
  };
  extra["PATCH /system-calc-rules/{namespace}/{name}"] = write;
  extra["POST /system-calc-rules/{namespace}/{name}:rename"] = write;
  await mount();
  fireEvent.click(screen.getByText("Room mean"));
  await blade();
  fireEvent.click(screen.getByRole("button", { name: "Edit" }));
  await current.settle();
  const field = (name: string) => screen.getByLabelText(name) as HTMLInputElement;
  const type = (name: string, value: string) => fireEvent.input(field(name), { target: { value } });
  const submit = () => screen.queryByText("Save rule")?.closest("button") as HTMLButtonElement | undefined;
  const press = async () => {
    await waitFor(() => expect(submit()!.disabled).toBe(false));
    fireEvent.click(submit()!);
  };
  const save = async () => {
    await press();
    await current.settle();
  };
  const back = () => {
    down = false;
    t.lose = false;
  };
  const writes = () => reqs.filter((r) => r.method === "PATCH" || r.url.endsWith(":rename")).map((r) => r.body);
  return { t, type, field, submit, press, save, back, writes };
}

describe("putting a calc rule value back after a save with no answer (#4419)", () => {
  it.each([
    ["Label", "label", "Room mean"],
    ["Name", "name", "room-mean"],
  ])("stores the old %s", async (field, key, old) => {
    const e = await editing();
    e.t.lose = true;
    e.type(field, "other");
    await e.save();
    expect(e.t.stored()[key]).toBe("other");
    e.back();
    e.type(field, old);
    await e.save();
    expect(e.t.stored()[key]).toBe(old);
    await waitFor(() => expect(e.submit()).toBeUndefined());
  });

  it("stays open and says so when it cannot read what is stored", async () => {
    const e = await editing();
    e.t.lose = true;
    e.type("Label", "other");
    await e.save();
    e.type("Label", "Room mean");
    await e.save();
    expect(e.submit()).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toContain("The server could not be reached.");
    expect(e.writes()).toHaveLength(1);
    e.back();
    await e.save();
    expect(e.t.stored().label).toBe("Room mean");
  });
});

describe("typing while a calc rule save is out (#4483)", () => {
  it.each(["Label", "Name"])("keeps an edit open with the late %s, and says it is not saved", async (changed) => {
    const e = await editing();
    e.t.hold = changed === "Label";
    const h = held();
    if (changed === "Name") current.set("POST /system-calc-rules/{namespace}/{name}:rename", h.route);
    e.type(changed, "other");
    await e.press();
    await waitFor(() => expect(e.writes().length + (changed === "Name" ? 1 : 0)).toBe(1));
    e.type("Description", "typed late");
    e.t.hold = false;
    if (changed === "Name") h.answer(reply({ ...mean, name: "other" }));
    else e.t.answer();
    await current.settle();
    expect(await screen.findByText(SAVED_REST)).toBeTruthy();
    expect(e.field("Description").value).toBe("typed late");
    await e.save();
    expect(e.writes().at(-1)).toEqual({ description: "typed late" });
    await waitFor(() => expect(e.submit()).toBeUndefined());
  });

  it("closes a create and says what was typed late was not saved", async () => {
    clearToasts();
    const h = held();
    routes();
    extra["POST /calc-rules"] = h.route;
    await mount();
    fireEvent.click(screen.getByRole("button", { name: "New rule" }));
    await current.settle();
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "late-one" } });
    await pickInPicker(screen.getByLabelText("Input 1 key"), "Room temperature");
    await pickInPicker(screen.getByLabelText("Writes"), "Average temperature");
    typeExpression(await screen.findByRole("textbox", { name: "Reduce" }), "max(room_temperature)");
    const submit = () => screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit().disabled).toBe(false));
    fireEvent.click(submit());
    await current.settle();
    fireEvent.input(screen.getByLabelText("Description"), { target: { value: "typed late" } });
    h.answer(reply({ ...busy, id: uuidFor("calc-late"), name: "late-one", label: "" }, 201));
    await waitFor(() => expect(toastTitles()).toEqual([madeBeforeTyping("late-one", "was created", "Create")]));
  });
});

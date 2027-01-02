import { previewWait } from "../components/RulePreview";
import { invalidateRuleReads } from "../components/RuleBindings";
import { EVENT_RULES_KEY } from "../lib/event_rules";
import { revalidated } from "../lib/read";
import { describe, it, expect, afterEach, beforeAll } from "vitest";
import { readFileSync } from "node:fs";
import { render, fireEvent, screen, waitFor, within, flush } from "../testing/render";
import Rules from "./Rules";
import { type EventRule } from "../lib/event_rules";
import { type SeverityLevel } from "../lib/severity";
import { type PropertyRow } from "../lib/properties";
import { type MetricRow } from "../lib/metric_types";
import { type Component } from "../lib/components";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { type EventTypeRow } from "../lib/event_types";
import { pickInPicker, typeInPicker } from "../components/ui/Picker.testkit";
import { expressionText, typeExpression, warmExpressionEditor } from "../components/ExpressionField.testing";
import { answerConfirms } from "../lib/confirm.testkit";
import { tipOf } from "../test-tip";
import { ago, freezeClock } from "../testing/clock";
import { reply, serve, type Req, type Server, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { ENDS, held, heldEnd, PARTLY, shortSaveWait, toastTitles } from "../testing/slow_save";
import { clearToasts } from "../lib/toast";

// The Rules page (#921): a FlatList over /event-rules, each row reading its
// criteria in words and its live state (open alarms, pending streaks); a row
// opens a blade with the full rule, its live state and its actions; Edit and
// New open the one RuleForm in a Drawer. A fake API server answers the reads
// and catches the writes.

const reach: EventRule = {
  id: uuidFor("rule-reachability-lost"), name: "reachability-lost", label: "Reachability lost",
  sample_key: "endpoint-reachable", sample_lane: "property",
  fire_criteria: { expr: 'value == "down"' }, clear_criteria: { expr: 'value == "up"' },
  fire_sustain: "15s", clear_sustain: "0s", sample_window: "0s", severity: "high",
  fire_event_type: "rule-fired", clear_event_type: "rule-cleared", enabled: true, namespace: "builtin", official: true, version: 1,
  open_alarms: 1, pending_streaks: 1, firing: 1, variables: [], last_judged_at: ago(30_000),
};
const hot: EventRule = {
  id: uuidFor("rule-too-hot"), name: "too-hot", label: "Too hot",
  sample_key: "temperature-c", sample_lane: "metric",
  fire_criteria: { expr: "value > 40.0" }, clear_criteria: { expr: "value < 35.0" }, fire_sustain: "1m0s", clear_sustain: "30s", sample_window: "0s",
  severity: "average", fire_event_type: "rule-fired", enabled: false, namespace: "local", official: false, version: 2, open_alarms: 0, pending_streaks: 0, firing: 0, variables: [],
};
// Another operator rule, enabled.
const stale: EventRule = {
  ...hot, id: uuidFor("rule-stale"), name: "stale-watch", label: "Stale watch", enabled: true,
};

const levels: SeverityLevel[] = [
  { name: "info", label: "Info", color: "gray", rank: 10, outage: false, health_effect: "degraded" },
  { name: "average", label: "Average", color: "orange", rank: 30, outage: false, health_effect: "degraded" },
  { name: "high", label: "High", color: "red", rank: 40, outage: true, health_effect: "outage" },
] as SeverityLevel[];
const properties: PropertyRow[] = [{ name: "endpoint-reachable", data_type: "string", label: "Endpoint reachable", namespace: "builtin", official: true }];
const metrics: MetricRow[] = [{ name: "temperature-c", data_type: "float", label: "Temperature", unit: "°C", namespace: "builtin", official: true }];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };
const scoped: Me = { user: { id: "u-hq", kind: "person" }, person: { username: "viewer-hq" }, permissions: ["*:read"], fleet_permissions: [], grants: [{ role: "viewer", scope_kind: "location", scope_id: uuidFor("loc-hq") }] };
// Owns one location, views the fleet: rule:create is in its flattened set, but a
// fleet-wide rule needs it on an all-scope grant, so the server refuses it.
const locationOwner: Me = {
  user: { id: "u-po", kind: "person" }, person: { username: "owner-hq" }, permissions: [">"], fleet_permissions: ["*:read"],
  grants: [{ role: "owner", scope_kind: "location", scope_id: uuidFor("loc-hq") }, { role: "viewer", scope_kind: "all" }],
};

const display = uuidFor("comp-display-1");
const reachState = {
  firings: [{ component: "display-1", component_id: display, instance: "icmp", since: ago(60_000) }],
  open: [{ alarm_id: uuidFor("alarm-1"), component: "display-1", component_id: display, instance: "icmp", severity: "high", raised_at: ago(60_000) }],
  pending: [{ component: "codec-1", component_id: uuidFor("comp-codec-1"), instance: "http", pending: "fire" as const, since: ago(5_000) }],
  last_judged_at: ago(10_000),
};

const eventTypes: EventTypeRow[] = [
  { name: "rule-fired", label: "Rule Fired", namespace: "builtin", official: true },
  { name: "rule-cleared", label: "Rule Cleared", namespace: "builtin", official: true },
  { name: "call-started", label: "Call Started", namespace: "builtin", official: true },
];
// An informational rule: no severity, so it raises no alarm; it holds one
// firing.
const watch: EventRule = {
  id: uuidFor("rule-input-watch"), name: "input-watch", label: "Input watch",
  sample_key: "endpoint-reachable", sample_lane: "property",
  fire_criteria: { expr: 'value == "down"' }, fire_sustain: "0s", clear_sustain: "0s", sample_window: "0s",
  fire_event_type: "rule-fired", clear_event_type: "rule-cleared", enabled: true, namespace: "local", official: false, version: 1,
  open_alarms: 0, pending_streaks: 0, firing: 1, variables: [],
};
const watchState = {
  firings: [{ component: "display-1", component_id: display, instance: "tcp", since: ago(90_000) }],
  open: [], pending: [],
};

let current: Server;
const asides = () => document.querySelectorAll("aside[data-blade]");
const blade = async () => {
  const el = await waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return el;
};

// Until the editor mounts, "Fires when" labels a non-labellable host div; the
// chunk is loaded once, before any test, so a test's wait covers only the
// mount and not a cold load (see warmExpressionEditor).
beforeAll(warmExpressionEditor);

const firesWhen = () => screen.findByLabelText("Fires when");

// What the test's own routes add to the base answers: the writes, the
// expression checks and the preview.
let extra: Table = {};

type Write = { method: string; url: string; body: unknown };
const record = (writes: Write[], fn: (req: Req) => unknown) => (req: Req) => {
  writes.push({ method: req.method, url: `/api/v1${req.path}`, body: req.body });
  return fn(req);
};
const echo = (req: Req) => ({ ...hot, ...(req.body as object) });

type Opts = {
  components?: Component[];
  own?: Record<string, { metrics: unknown[]; properties: unknown[] }>;
  routes?: Table;
  settle?: boolean;
};

async function mount(me: Me = admin, rules: EventRule[] = [reach, hot], opts: Opts = {}) {
  const empty = { firings: [], open: [], pending: [] };
  const server = (current = serve({
    "/auth/me": me,
    "/correlation-rules": { correlation_rules: [] },
    "/event-rules": { event_rules: rules },
    "/system-event-rules": { system_event_rules: [] },
    "/event-rules/{namespace}/{name}/state": (req: Req) => (req.params.name === "reachability-lost" ? reachState : empty),
    "/severity-levels": { severity_levels: levels },
    "/property-types": { properties },
    "/metric-types": { metric_types: metrics },
    "/component-types": { component_types: [] },
    "/components": { components: opts.components ?? [] },
    "/components/{name}/metrics": (req: Req) => ({ metrics: opts.own?.[req.params.name]?.metrics ?? [] }),
    "/components/{name}/properties": (req: Req) => ({ properties: opts.own?.[req.params.name]?.properties ?? [] }),
    "/components/{name}/instances": { keys: [] },
    "/event-types": { event_types: eventTypes },
    "/products": { products: [] },
    "/views/event-rules/{namespace}/{name}/bindings": { bindings: [], bind_points: [] },
    "/views/components/{name}/event-rules": { event_rules: [], actions: [] },
    "/views/products/{namespace}/{id}/event-rules": { event_rules: [], actions: [] },
    ...extra,
    ...opts.routes,
  }));
  const r = render(() => (
    <SignedIn><Rules /></SignedIn>
  ));
  if (opts.settle !== false) await server.settle();
  return Object.assign(r, { server });
}

// Every write lands here; a GET answers from the fixtures.
function catchWrites() {
  const writes: Write[] = [];
  extra = {
    "POST /event-rules": record(writes, echo),
    "PATCH /event-rules/{namespace}/{name}": record(writes, echo),
    "POST /event-rules/{namespace}/{name}:rename": record(writes, echo),
    "DELETE /event-rules/{namespace}/{name}": record(writes, () => reply({}, 204)),
  };
  return writes;
}

// Answers the expression and preview routes, records every request.
function exprRoutes(preview: unknown = { owners: [], owners_judged: 0, owners_total: 0, owner_cap: 200, truncated: false }) {
  const reqs: Write[] = [];
  extra = {
    "POST /expressions:validate": record(reqs, (req) => {
      const src = (req.body as { source: string }).source;
      const bad = src.includes("humidity");
      return { ok: !bad, site: "criteria", value_type: "number", result_type: "bool",
        diagnostics: bad ? [{ line: 2, column: 3, phase: "type", severity: "error", message: "unknown name humidity" }] : [],
        bindings: [{ name: "value", type: "float64", doc: "The sample's value" }], builtins: ["abs"], budget: { iterations: 10000, memory: 10000, deadline: "5ms" } };
    }),
    "POST /event-rules:preview": record(reqs, () => preview),
    "POST /event-rules": record(reqs, echo),
    "PATCH /event-rules/{namespace}/{name}": record(reqs, echo),
  };
  return reqs;
}

// The clock stands still (#3482), so every age on the page is exact on a busy machine.
freezeClock();

describe("Rules page", () => {
  afterEach(() => {
    extra = {};
  });

  it("lists each rule with what it reads, its criteria in words, severity and live counts", async () => {
    // The counts ride on the list rows: no rule's /state is read for the list.
    const { server } = await mount();
    expect(screen.getByText("Reachability lost")).toBeTruthy();
    expect(screen.getByText("endpoint-reachable")).toBeTruthy();
    expect(screen.getByText("reads down for 15s")).toBeTruthy();
    expect(screen.getByText("clears on up")).toBeTruthy();
    expect(screen.getByText("reads above 40 °C for 1m")).toBeTruthy();
    expect(screen.getByText("clears on below 35 °C after 30s")).toBeTruthy();
    const live = document.querySelector('[data-live="reachability-lost"]') as HTMLElement;
    expect(live.textContent).toContain("1 open");
    expect(live.textContent).toContain("1 pending");
    // A disabled rule says so before anything else.
    expect((document.querySelector('[data-live="too-hot"]') as HTMLElement).textContent).toContain("disabled");
    expect(document.querySelector('[data-severity="high"]')?.textContent).toBe("High");
    expect(server.calls.filter((c) => c.path.endsWith("/state"))).toEqual([]);
  });

  // #1013: JetBrains Mono draws `==` as one bar and `!=` as a not-equals sign,
  // so a criterion would read as characters nobody can type. The stylesheet's
  // data-font rule turns ligatures off once, for every code rendering; loading
  // the real app.css lets jsdom resolve the cascade the browser does.
  it("renders a rule's criteria in the typed characters, not ligatures", async () => {
    const sheet = document.createElement("style");
    sheet.textContent = readFileSync("src/app.css", "utf8");
    document.head.append(sheet);
    try {
      await mount(admin, [reach]);
      fireEvent.click(screen.getByText("Reachability lost"));
      const b = await blade();
      fireEvent.click(within(b).getByRole("button", { name: /Show expression/ }));
      for (const id of ["rule-fire-expr", "rule-clear-expr"]) {
        expect(getComputedStyle(within(b).getByTestId(id)).fontVariantLigatures).toBe("none");
      }
    } finally {
      sheet.remove();
    }
  });

  it("says when a rule's criteria do not compile, on its row and its blade, with the message", async () => {
    const broken: EventRule = { ...hot, name: "broken", label: "Broken", enabled: true,
      criteria_error: { field: "fire_criteria", line: 1, column: 7, message: "invalid operation: > (mismatched types bool and float64)" } };
    await mount(admin, [reach, broken]);
    const row = document.querySelector('[data-criteria-error="broken"]') as HTMLElement;
    expect(row?.textContent).toContain("criteria do not compile");
    expect(await tipOf(row)).toContain("mismatched types");
    expect(document.querySelector('[data-criteria-error="reachability-lost"]')).toBeNull();
    fireEvent.click(screen.getByText("Broken"));
    const b = await blade();
    const alert = within(b).getByTestId("rule-criteria-error");
    expect(alert.textContent).toContain("criteria do not compile");
    expect(alert.textContent).toContain("fire criteria, line 1, column 7");
    expect(alert.textContent).toContain("mismatched types");
  });

  it("shows criteria that compile with a warning as a note on the blade, not a fault", async () => {
    const warned: EventRule = { ...hot, name: "exactly", label: "Exactly", enabled: true,
      criteria_warnings: [{ field: "fire_criteria", line: 1, column: 7, code: "float-equality",
        message: "a measured number seldom equals 21.5 exactly; compare a range instead, such as abs(value - 21.5) < 0.05" }] };
    await mount(admin, [reach, warned]);
    expect(document.querySelector('[data-criteria-error="exactly"]')).toBeNull();
    fireEvent.click(screen.getByText("Exactly"));
    const b = await blade();
    const note = within(b).getByTestId("rule-criteria-warnings");
    expect(note.getAttribute("role")).toBe("note");
    expect(note.textContent).toContain("fire criteria, line 1, column 7");
    expect(note.textContent).toContain("seldom equals 21.5");
    expect(within(note).getByRole("link", { name: "float-equality" }).getAttribute("href")).toContain("#diagnostic-float-equality");
    expect(within(b).queryByTestId("rule-criteria-error")).toBeNull();
  });

  // When it last evaluated a sample rides the Live cell's (i), a keyboard-reachable
  // tooltip like every hint (design system: a hover-only mark is not reachable),
  // and opening it does not open the row.
  it("says on the Live cell when a rule last evaluated a sample, or that it has not", async () => {
    await mount();
    const tip = screen.getByRole("button", { name: "More about when reachability-lost last evaluated a sample" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    tip.focus();
    expect(await screen.findByText("Last evaluated a sample 30s ago (to within 5s)")).toBeTruthy();
    fireEvent.click(tip);
    expect(asides()).toHaveLength(0);
    const never = screen.getByRole("button", { name: "More about when too-hot last evaluated a sample" });
    never.focus();
    expect(await screen.findByText("Has not evaluated a sample yet")).toBeTruthy();
  });

  it("shows a rule's open alarms, linked to their components by id, and its pending streaks", async () => {
    await mount();
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    const open = within(b).getByRole("region", { name: "Open alarms" });
    const link = within(open).getByText("display-1").closest("a")!;
    expect(link.getAttribute("href")).toBe(`/components/${display}`);
    expect(within(open).getByText("icmp")).toBeTruthy();
    const pending = within(b).getByRole("region", { name: "Pending streaks" });
    expect(within(pending).getByText("codec-1")).toBeTruthy();
    expect(within(pending).getByText("to fire")).toBeTruthy();
    expect(within(pending).getByText(/^held \d+s$/)).toBeTruthy();
    expect(within(b).getByTestId("rule-fire").textContent).toBe("reads down for 15s");
    // The state's own stamp (polled faster than the list) says when it last evaluated.
    expect(within(b).getByTestId("rule-judged").textContent).toBe("10s ago");
    // The level it raises at links to the severity catalog beside the rules.
    expect(within(b).getByRole("link", { name: "All levels" }).getAttribute("href")).toBe("/severity-levels");
  });

  it("opens an open alarm's timeline in place on the rule's blade", async () => {
    extra = {
      "/components/{name}/alarms/{alarm}:timeline": (req: Req) => {
        expect(req.path).toBe(`/components/${display}/alarms/${uuidFor("alarm-1")}:timeline`);
        return { component: display, alarm_id: uuidFor("alarm-1"), entries: [
          { at: reachState.open[0].raised_at, kind: "event", what: "rule-fired", rule: "reachability-lost", instance: "icmp" },
          { at: reachState.open[0].raised_at, kind: "audit", what: "raise", rule: "reachability-lost" },
        ] };
      },
    };
    await mount();
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    const open = within(b).getByRole("region", { name: "Open alarms" });
    fireEvent.click(within(open).getByRole("button", { name: "Timeline of Reachability lost" }));
    const list = await waitFor(() => within(open).getByRole("list", { name: "Timeline of Reachability lost" }));
    const items = within(list).getAllByRole("listitem").map((li) => li.textContent ?? "");
    expect(items).toHaveLength(2);
    expect(items[0]).toContain("rule-fired");
    expect(items[1]).toContain("raised");
  });

  it("says a rule that has evaluated nothing so on its blade", async () => {
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).getByTestId("rule-judged").textContent).toBe("never");
  });

  it.each([
    ["a reader of everything", viewer, "and 3 more"],
    ["a reader of one location", scoped, "and more"],
  ])("caps a long live list at eight rows, and counts the rest only for who sees them all: %s", async (_who, who, rest) => {
    const { server } = await mount(who);
    const open = Array.from({ length: 11 }, (_, i) => ({ ...reachState.open[0], alarm_id: uuidFor(`alarm-cap-${i}`) }));
    server.set("/event-rules/{namespace}/{name}/state", { firings: [], open, pending: [] });
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    const region = within(b).getByRole("region", { name: "Open alarms" });
    expect(within(region).getAllByRole("listitem")).toHaveLength(8);
    expect(within(region).getByText(rest)).toBeTruthy();
  });

  it("keeps an official rule read-only: the pair greys with the official reason, no toggle", async () => {
    await mount();
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    expect(within(b).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(b).queryByLabelText("Edit")).toBeNull();
    expect(within(b).queryByText("Delete")).toBeNull();
    expect(within(b).queryByText("Disable")).toBeNull();
  });

  it("enables a disabled custom rule with a PATCH of enabled alone", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    fireEvent.click(within(b).getByText("Enable"));
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].method).toBe("PATCH");
    expect(writes[0].url).toMatch(/\/event-rules\/local\/too-hot$/);
    expect(writes[0].body).toEqual({ enabled: true });
  });

  it("gates every affordance on rule permissions", async () => {
    await mount(viewer);
    expect(screen.queryByText("New rule")).toBeNull();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).queryByText("Enable")).toBeNull();
    expect(within(b).queryByLabelText("Edit")).toBeNull();
    expect(within(b).queryByText("Delete")).toBeNull();
  });

  it("offers no rule write to a caller whose rule permissions stop at one location", async () => {
    await mount(locationOwner);
    expect(screen.queryByText("New rule")).toBeNull();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).queryByText("Enable")).toBeNull();
    expect(within(b).queryByLabelText("Edit")).toBeNull();
    expect(within(b).queryByText("Delete")).toBeNull();
  });

  it("lists every rule to a caller scoped to one location, like a catalog, but offers it no write", async () => {
    await mount(scoped);
    expect(screen.getByText("Too hot")).toBeTruthy();
    expect(screen.queryByText(/fleet-wide config/)).toBeNull();
    expect(screen.queryByText("New rule")).toBeNull();
  });

  it("says only that there are no rules when the list is empty, whoever reads it", async () => {
    await mount(scoped, []);
    expect(screen.getByText("No event rules yet.")).toBeTruthy();
  });

  it("creates a property rule: eq/ne only, text value, the opposite as its clear", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    fireEvent.input(name, { target: { value: "reach-flap" } });
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    const op = screen.getByLabelText("Fire comparison") as HTMLSelectElement;
    expect([...op.options].map((o) => o.value)).toEqual(["eq", "ne"]);
    fireEvent.change(op, { target: { value: "ne" } });
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "up" } });
    fireEvent.input(screen.getByLabelText("For at least"), { target: { value: "45s" } });
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].method).toBe("POST");
    expect(writes[0].body).toEqual({
      name: "reach-flap", label: "Reach flap", sample_key: "endpoint-reachable",
      fire_criteria: { op: "ne", value: "up" }, fire_sustain: "45s", clear_sustain: "0s",
      // The default level: the worst that does not take its component out.
      severity: "average", fire_event_type: "rule-fired", clear_event_type: "rule-cleared", enabled: true,
    });
  });

  it("shows beneath the comparison the expression it is stored as", async () => {
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    expect(screen.getByTestId("fire-lowered").textContent).toBe('value == "down"');
  });

  it("writes fire criteria as an expression, checked as typed, and saves the expression", async () => {
    const reqs = exprRoutes();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    fireEvent.input(await waitFor(() => screen.getByLabelText("Name")), { target: { value: "too-hot" } });
    await pickInPicker(screen.getByLabelText("Reads"), "Temperature");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "40" } });
    fireEvent.click(screen.getByLabelText("Write the fire criteria as an expression"));
    const area = await firesWhen();
    // The builder's comparison (equals 40) is where the expression starts.
    expect(expressionText(area)).toBe("value == 40.0");
    typeExpression(area, "value > 40 &&\n  humidity > 2");
    const diag = await screen.findByTestId("expression-diagnostic", {}, { timeout: 2000 });
    expect(diag.textContent).toContain("Line 2, column 3");
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    fireEvent.click(submit);
    expect((await screen.findByTestId("form-problems")).textContent).toContain("Fires when");
    // The field's line points at the note with the line and column, which sits above it (#3917).
    const pointer = screen.getByText("The expression does not compile: see the note above.");
    expect(diag.compareDocumentPosition(pointer) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(reqs.some((r) => r.method === "POST" && r.url.endsWith("/event-rules"))).toBe(false);
    typeExpression(area, "value > 40");
    await screen.findByTestId("expression-ok", {}, { timeout: 2000 });
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(reqs.some((r) => r.method === "POST" && r.url.endsWith("/event-rules"))).toBe(true));
    const created = reqs.find((r) => r.method === "POST" && r.url.endsWith("/event-rules"))!;
    expect((created.body as { fire_criteria: unknown }).fire_criteria).toEqual({ expr: "value > 40" });
  });

  it("opens a rule whose criteria the builder cannot say as an expression to edit", async () => {
    exprRoutes();
    const rich: EventRule = { ...hot, name: "rich", label: "Rich", fire_criteria: { expr: 'value > 40 && instance != "aux"' } };
    await mount(admin, [reach, rich]);
    fireEvent.click(screen.getByText("Rich"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    const area = await firesWhen();
    expect(expressionText(area)).toBe('value > 40 && instance != "aux"');
    expect((screen.getByLabelText("Write the fire criteria as an expression") as HTMLInputElement).checked).toBe(true);
  });

  // Stored values the form has to hand back as they are (#4450).
  it.each([
    ["a very small number", { ...hot, fire_criteria: { expr: "value > 0.0000001" } }],
    ["empty text", { ...reach, official: false, namespace: "local", fire_criteria: { expr: 'value == ""' } }],
    ["text with an end space", { ...reach, official: false, namespace: "local", fire_criteria: { expr: 'value == "off "' } }],
  ] as [string, EventRule][])("saves a new label on a rule with %s, sending the label alone", async (_, r) => {
    const reqs = exprRoutes();
    await mount(admin, [{ ...r, label: "Odd" }]);
    fireEvent.click(screen.getByText("Odd"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    fireEvent.input(await waitFor(() => screen.getByLabelText("Label")), { target: { value: "Odder" } });
    const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    // A side kept as an expression is checked first.
    await waitFor(() => {
      fireEvent.click(submit);
      expect(reqs.some((q) => q.method === "PATCH")).toBe(true);
    }, { timeout: 2000 });
    expect(reqs.find((q) => q.method === "PATCH")!.body).toEqual({ label: "Odder" });
  });

  it("says which instance each side is about, and keeps the other side when the threshold changes", async () => {
    const reqs = exprRoutes();
    const outlets: EventRule = { ...hot, label: "Outlets", fire_criteria: { expr: 'instance == "3" && (value > 90.0)' }, clear_criteria: { expr: 'instance == "4" && (value < 60.0)' } };
    await mount(admin, [outlets]);
    fireEvent.click(screen.getByText("Outlets"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    const value = await waitFor(() => screen.getByLabelText("Fire value"));
    expect((await screen.findByTestId("fire-about")).textContent).toBe("About instance 3");
    expect(screen.getByTestId("clear-about").textContent).toBe("About instance 4");
    expect(expressionText(await screen.findByLabelText("Clears when"))).toBe('instance == "4" && (value < 60.0)');
    fireEvent.input(value, { target: { value: "95" } });
    const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => {
      fireEvent.click(submit);
      expect(reqs.some((q) => q.method === "PATCH")).toBe(true);
    }, { timeout: 2000 });
    const body = reqs.find((q) => q.method === "PATCH")!.body as { clear_criteria: unknown };
    expect(body.clear_criteria).toEqual({ expr: 'instance == "4" && (value < 60.0)' });
  });

  it("says what the comparison was while another kind is read, and brings it back with the key", async () => {
    exprRoutes();
    await mount(admin, [hot]);
    fireEvent.click(screen.getByText(hot.label!));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByLabelText("Fire value"));
    expect(screen.queryByTestId("fire-was")).toBeNull();
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    expect((await screen.findByTestId("fire-was")).textContent).toBe('Was "above", which this reading cannot compare.');
    await pickInPicker(screen.getByLabelText("Reads"), "Temperature");
    await waitFor(() => expect(screen.queryByTestId("fire-was")).toBeNull());
    expect((screen.getByTestId("fire-lowered").textContent)).toBe(hot.fire_criteria.expr);
  });

  it("opens a rule whose criteria do not compile on the broken side as an expression, and saves it repaired", async () => {
    const reqs = exprRoutes();
    const door: EventRule = { ...reach, id: uuidFor("rule-door-ajar"), official: false, name: "door-ajar", label: "Door ajar", sample_key: "door-state",
      fire_criteria: { expr: 'value == "open"' }, clear_criteria: undefined,
      criteria_error: { field: "fire_criteria", line: 1, column: 7, message: "invalid operation: == (mismatched types bool and string)" } };
    await mount(admin, [reach, door]);
    fireEvent.click(screen.getByText("Door ajar"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    const area = await firesWhen();
    expect(expressionText(area)).toBe('value == "open"');
    typeExpression(area, "value");
    const submit = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await screen.findByTestId("expression-ok", {}, { timeout: 2000 });
    fireEvent.click(submit);
    await waitFor(() => expect(reqs.some((r) => r.method === "PATCH")).toBe(true));
    expect((reqs.find((r) => r.method === "PATCH")!.body as { fire_criteria: unknown }).fire_criteria).toEqual({ expr: "value" });
  });

  it("drops a preview answer once the draft it answered changes", async () => {
    exprRoutes({ in_force_now: [], transitions: [], state_unknown: [], window: "24h0m0s", row_cap: 5000, series_judged: 1, series_total: 1, truncated: false, sustains_ignored: true });
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByTestId("preview-result");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "up" } });
    await waitFor(() => expect(screen.queryByTestId("preview-result")).toBeNull());
  });

  it("shows a rule's criteria as the expressions it judges by, on its blade", async () => {
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    fireEvent.click(within(b).getByRole("button", { name: /Show expression/ }));
    expect(within(b).getByTestId("rule-fire-expr").textContent).toBe("value > 40.0");
    expect(within(b).getByTestId("rule-clear-expr").textContent).toBe("value < 35.0");
  });

  it("previews the draft against recent samples: in force now, the transitions, sustains ignored", async () => {
    // One row per component, as every rule kind's preview answers (#3329).
    const reqs = exprRoutes({
      owners: [
        { owner: "display-1", owner_id: display, evaluated: true,
          in_force: [{ instance: "tcp", since: ago(3_600_000) }],
          transitions: [
            { instance: "tcp", at: ago(7_200_000), kind: "fire" },
            { instance: "tcp", at: ago(5_400_000), kind: "clear" },
          ],
          state_unknown: [] },
        { owner: "codec-1", owner_id: uuidFor("comp-codec-1"), evaluated: false, in_force: [], transitions: [], state_unknown: [{ instance: "tcp" }] },
      ],
      owners_judged: 1, owners_total: 3, owner_cap: 200, truncated: true,
    });
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    fireEvent.input(screen.getByLabelText("For at least"), { target: { value: "15s" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    const panel = await screen.findByRole("region", { name: "Preview" });
    // The one preview every rule kind renders (#3329): a row per component,
    // what it would have done, its series in force and its transitions.
    const rows = await within(panel).findAllByTestId("preview-owner");
    expect(rows.map((r) => r.querySelector("a")?.textContent)).toEqual(["display-1", "codec-1"]);
    expect(rows[0].querySelector("a")!.getAttribute("href")).toBe(`/components/${display}`);
    expect(within(rows[0]).getByTestId("preview-outcome").textContent).toBe("would have fired once, cleared once, in force now");
    expect(within(rows[0]).getAllByTestId("preview-line").map((e) => e.textContent)).toEqual([
      expect.stringContaining("in force"), expect.stringContaining("fire"), expect.stringContaining("clear"),
    ]);
    expect(within(panel).queryByText(/Sustains are ignored/)).toBeNull();
    // The 15s typed in the form is named, and why the preview cannot hold it.
    expect(within(panel).getByTestId("preview-note").textContent).toContain("at least 15s");
    expect(within(panel).getByTestId("preview-note").textContent).toContain("cannot apply");
    expect(within(panel).getByTestId("preview-truncated").textContent).toContain("Evaluated 1 of 3 components");
    expect(within(rows[1]).getByTestId("preview-line").textContent).toContain("started unknown: no sample in the week before the window");
    expect(within(rows[1]).getByText("The cap stopped the preview partway through it.")).toBeTruthy();
    const sent = reqs.find((r) => r.url.endsWith("/event-rules:preview"))!;
    // A new rule with no point picked previews on every component: no selector.
    expect(sent.body).toEqual({ sample_key: "endpoint-reachable", fire_criteria: { op: "eq", value: "down" } });
  });

  it("offers a metric all six comparisons and refuses a value that is no number", async () => {
    const { server } = await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    fireEvent.input(name, { target: { value: "too-hot" } });
    await pickInPicker(screen.getByLabelText("Reads"), "Temperature");
    const op = screen.getByLabelText("Fire comparison") as HTMLSelectElement;
    expect([...op.options].map((o) => o.value)).toEqual(["eq", "ne", "gt", "ge", "lt", "le"]);
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "warm" } });
    expect(screen.getByText(/compares numbers/)).toBeTruthy();
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    fireEvent.click(submit);
    expect((await screen.findByTestId("form-problems")).textContent).toContain("Fires when it reads");
    fireEvent.input(screen.getByLabelText("For at least"), { target: { value: "ninety" } });
    expect(screen.getByText(/A duration like 30s/)).toBeTruthy();
    // Nothing is checked or written.
    expect(server.calls.filter((c) => c.method !== "GET")).toEqual([]);
  });

  it("edits a custom rule in a Drawer, dropping its clear criterion with clear_negates beside what it is read with", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit"));
    const clears = await waitFor(() => screen.getByLabelText("Clears") as HTMLSelectElement);
    expect(clears.value).toBe("custom");
    // Opening the form closed the blade.
    expect(asides()).toHaveLength(0);
    fireEvent.change(clears, { target: { value: "opposite" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].method).toBe("PATCH");
    // What the rule reads and its criteria are saved together; nothing else rides.
    expect(writes[0].body).toEqual({ sample_key: "temperature-c", fire_criteria: { op: "gt", value: 40 }, clear_negates: true });
    // Saving lands back on the rule's blade.
    await blade();
  });

  it("renames a custom rule from its Edit drawer with the :rename method alone, landing on its blade under the new name", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit"));
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    expect(name.value).toBe("too-hot");
    // The field teaches what a rename moves and what it leaves.
    expect(screen.getByRole("button", { name: /More about name/i })).toBeTruthy();
    fireEvent.input(name, { target: { value: "Too Warm" } });
    expect(await screen.findByText(/Lowercase letters/)).toBeTruthy();
    fireEvent.input(name, { target: { value: "too-warm" } });
    const save = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(save.disabled).toBe(false));
    fireEvent.click(save);
    await waitFor(() => expect(writes).toHaveLength(1));
    // Nothing else changed, so no PATCH rides: the rename alone, on the old name.
    expect(writes[0].method).toBe("POST");
    expect(writes[0].url).toMatch(/\/event-rules\/local\/too-hot:rename$/);
    expect(writes[0].body).toEqual({ name: "too-warm" });
    await blade();
  });

  it("saves an edit to a rule whose stored name the server accepted, trailing hyphen and all", async () => {
    const writes = catchWrites();
    const trailing: EventRule = { ...hot, id: uuidFor("rule-trailing"), name: "too-hot-", label: "Trailing" };
    await mount(admin, [reach, hot, trailing]);
    fireEvent.click(screen.getByText("Trailing"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    fireEvent.input(await waitFor(() => screen.getByLabelText("Label")), { target: { value: "Still trailing" } });
    const save = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(save.disabled).toBe(false));
    fireEvent.click(save);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].method).toBe("PATCH");
    expect(writes[0].url).toMatch(/\/event-rules\/local\/too-hot-$/);
    expect(writes[0].body).toEqual({ label: "Still trailing" });
  });

  it("saves the other fields before the rename, so a refused rename leaves them saved and says why", async () => {
    const writes: Write[] = [];
    extra = {
      "PATCH /event-rules/{namespace}/{name}": record(writes, () => ({ ...hot, label: "Too warm" })),
      "POST /event-rules/{namespace}/{name}:rename": record(writes, () => reply({ title: "Conflict", status: 409, detail: "an event rule already has that name" }, 409)),
    };
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    fireEvent.input(await waitFor(() => screen.getByLabelText("Label")), { target: { value: "Too warm" } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "reachability-lost" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(2));
    expect(writes.map((w) => w.method)).toEqual(["PATCH", "POST"]);
    expect(writes[0].body).toEqual({ label: "Too warm" });
    expect(await screen.findByText(/already has that name/)).toBeTruthy();
    // The form stays open to retry.
    expect(screen.getByText("Save rule")).toBeTruthy();
  });

  async function editStale() {
    const writes = catchWrites();
    await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Stale watch"));
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    return writes;
  }

  it("saves a label edit, sending the label alone", async () => {
    const writes = await editStale();
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Still watching" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].body).toEqual({ label: "Still watching" });
  });

  it("keeps an informational rule informational on a label edit, sending the label alone", async () => {
    const writes = catchWrites();
    const quiet: EventRule = { ...hot, id: uuidFor("rule-quiet"), name: "quiet-watch", label: "Quiet watch", enabled: true, severity: undefined };
    await mount(admin, [reach, hot, quiet]);
    fireEvent.click(screen.getByText("Quiet watch"));
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Still quiet" } });
    const save = screen.getByText("Save rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(save.disabled).toBe(false));
    fireEvent.click(save);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].body).toEqual({ label: "Still quiet" });
  });

  // Disabling clears what the rule holds open (storage settleRuleWrite), and the
  // hint beside Status says so.
  it("lists where a rule is bound on its blade (#3257)", async () => {
    await mount(admin, [reach, hot], { routes: {
      "/views/event-rules/{namespace}/{name}/bindings": { bind_points: [], bindings: [
        { binding: { id: uuidFor("bind-hot"), address: "product:kestrel", point: "product", point_id: uuidFor("kestrel"), point_name: "kestrel", official: false, overrides: { severity: "high" } }, actions: [] },
      ] },
    } });
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    const section = await within(b).findByTestId("rule-bindings");
    expect(within(section).getByText("Bound to (1)")).toBeInTheDocument();
    expect(within(section).getByText("severity high")).toBeInTheDocument();
  });

  it("teaches beside Status that disabling clears the alarms a rule holds open", async () => {
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    const tip = within(b).getByRole("button", { name: "More about enabled" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    tip.focus();
    expect(await screen.findByText(/clears the alarms it holds open/)).toBeTruthy();
  });

  it("deletes a custom rule from the footer's destructive slot after a confirmation", async () => {
    const writes = catchWrites();
    const ask = answerConfirms(true);
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    // Delete is the rail's destructive slot (#2463), not a kebab item: the
    // kebab holds the Disable / Enable toggle instead.
    const del = within(b).getByRole("button", { name: "Delete" });
    expect(del.closest(".dropdown-content")).toBeNull();
    expect(within(b).getByText(/^(Disable|Enable)$/).closest(".dropdown-content")).not.toBeNull();
    fireEvent.click(del);
    await waitFor(() => expect(writes).toHaveLength(1));
    // The server clears what the rule holds open before it goes (storage
    // DeleteEventRule), so the confirmation says so rather than promising the
    // alarms stay open.
    expect(ask.mock.calls[0][0]).toMatch(/clears the alarms it holds open/);
    expect(writes[0].method).toBe("DELETE");
    expect(writes[0].url).toMatch(/\/event-rules\/local\/too-hot$/);
  });

  it("authors an informational rule: severity None, the event type pickers from the catalog, no clear event", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    fireEvent.input(name, { target: { value: "input-watch" } });
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    const sev = screen.getByLabelText("Severity") as HTMLSelectElement;
    expect([...sev.options].map((o) => o.textContent)).toContain("Informational (no alarm)");
    fireEvent.change(sev, { target: { value: "" } });
    const fireType = screen.getByLabelText("Fire event type") as HTMLSelectElement;
    expect(fireType.value).toBe("rule-fired");
    expect([...fireType.options].map((o) => o.value)).toEqual(["rule-fired", "rule-cleared", "call-started"]);
    const clearType = screen.getByLabelText("Clear event type") as HTMLSelectElement;
    expect(clearType.value).toBe("rule-cleared");
    expect([...clearType.options].map((o) => o.textContent)).toContain("No clear event");
    fireEvent.change(clearType, { target: { value: "" } });
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(writes).toHaveLength(1));
    const body = writes[0].body as Record<string, unknown>;
    expect(body.severity).toBeUndefined();
    expect(body.clear_event_type).toBeUndefined();
    expect(body.fire_event_type).toBe("rule-fired");
  });

  it("shows an informational rule as such, firing, on the list and the blade", async () => {
    await mount(admin, [reach, hot, watch], { routes: {
      "/event-rules/{namespace}/{name}/state": (req: Req) => (req.params.name === "input-watch" ? watchState : { firings: [], open: [], pending: [] }),
    } });
    const row = screen.getByText("Input watch").closest("tr") as HTMLElement;
    expect(within(row).getByText("informational")).toBeTruthy();
    expect(within(row).getByText("1 firing")).toBeTruthy();
    fireEvent.click(screen.getByText("Input watch"));
    const b = await blade();
    expect(within(b).getByText("informational")).toBeTruthy();
    const conds = within(b).getByRole("region", { name: "Firing" });
    expect(await within(conds).findByText("display-1")).toBeTruthy();
    expect(within(conds).getByText("tcp")).toBeTruthy();
  });

  // A rule's live numbers count only the components the reader may read (#4100).
  it.each([
    ["a reader of everything", viewer, true],
    ["a reader of one location", scoped, false],
  ])("numbers a rule's live state only for who sees it all: %s", async (_who, who, counted) => {
    window.history.pushState({}, "", "/event-rules?open=reachability-lost");
    try {
      await mount(who);
      const b = await blade();
      const conds = within(b).getByRole("region", { name: "Firing" });
      expect(await within(conds).findByText("display-1")).toBeTruthy();
      expect(/Firing \(\d+\)/.test(conds.textContent!)).toBe(counted);
      expect(/Open alarms \(\d+\)/.test(b.textContent!)).toBe(counted);
      expect(/Waiting out a sustain \(\d+\)/.test(b.textContent!)).toBe(counted);
      const live = document.querySelector("[data-live=reachability-lost]")!;
      expect(/\d (firing|open|pending)/.test(live.textContent!)).toBe(counted);
      expect(live.textContent).toContain("firing");
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  // An empty list says there are none only to a reader who sees it all (#4137).
  it.each([
    ["a reader of everything", viewer, ["Not firing anywhere.", "No open alarms.", "No streak pending."]],
    ["a reader of one location", scoped, ["Nothing you can see is firing.", "No open alarms you can see.", "No streak pending you can see."]],
  ])("says a rule's empty lists only as far as the reader sees: %s", async (_who, who, words) => {
    window.history.pushState({}, "", "/event-rules?open=stale-watch");
    try {
      await mount(who, [stale]);
      const b = await blade();
      for (const [i, name] of ["Firing", "Open alarms", "Pending streaks"].entries()) {
        const section = within(b).getByRole("region", { name });
        await waitFor(() => expect(section.textContent).toContain(words[i]));
      }
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  // "clear" says nothing is firing anywhere, which the same reader cannot know.
  it.each([
    ["a reader of everything", viewer, true],
    ["a reader of one location", scoped, false],
  ])("calls a rule clear only for who sees it all: %s", async (_who, who, said) => {
    await mount(who, [stale]);
    const live = await waitFor(() => {
      const el = document.querySelector("[data-live=stale-watch]");
      expect(el).toBeTruthy();
      return el!;
    });
    await waitFor(() => expect(live.textContent!.includes("clear")).toBe(said));
  });

  it("opens the rule a link names, so an event row can point at the rule that wrote it", async () => {
    window.history.pushState({}, "", "/event-rules?open=reachability-lost");
    try {
      await mount();
      const b = await blade();
      expect(within(b).getByText("reachability-lost")).toBeTruthy();
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("opens the rule a link names by uuid, so an event written before a rename still leads to its rule", async () => {
    window.history.pushState({}, "", `/event-rules?open=${reach.id}`);
    try {
      await mount();
      const b = await blade();
      expect(within(b).getByText("reachability-lost")).toBeTruthy();
      // Its live state reads by the rule's current name.
      const conds = within(b).getByRole("region", { name: "Firing" });
      expect(await within(conds).findByText("display-1")).toBeTruthy();
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("follows the rule a link names as it changes (back and forward), and lets go of it when the blade closes", async () => {
    window.history.pushState({}, "", "/event-rules?open=reachability-lost");
    try {
      await mount();
      let b = await blade();
      expect(within(b).getByText("reachability-lost")).toBeTruthy();
      window.history.pushState({}, "", "/event-rules?open=too-hot");
      window.dispatchEvent(new PopStateEvent("popstate"));
      await waitFor(() => expect(within(asides()[asides().length - 1] as HTMLElement).getByText("too-hot")).toBeTruthy());
      b = asides()[asides().length - 1] as HTMLElement;
      fireEvent.click(within(b).getByRole("button", { name: "Close" }));
      await waitFor(() => expect(window.location.search).toBe(""));
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("says a linked rule is not found only once the list has loaded, opens no blade, and reads no state for it", async () => {
    window.history.pushState({}, "", "/event-rules?open=no-such-rule");
    try {
      let release!: () => void;
      const gate = new Promise<void>((r) => { release = r; });
      const { server } = await mount(admin, [reach, hot], {
        settle: false,
        routes: { "/event-rules": async () => { await gate; return { event_rules: [reach, hot] }; } },
      });
      expect(screen.queryByTestId("drawer-miss")).toBeNull();
      release();
      expect(await screen.findByTestId("drawer-miss")).toHaveTextContent("no-such-rule");
      expect(asides()).toHaveLength(0);
      expect(server.calls.filter((c) => c.path.endsWith("/state"))).toEqual([]);
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("reads the rule list once per poll with a blade open, never a storm of refetches", async () => {
    // The title once read its row through a JSX getter that minted a new read
    // each time it ran, and each new read fetched the list at once, forever.
    const { server } = await mount(admin, [reach, hot]);
    const lists = () => server.callsTo("GET", "/event-rules").length;
    fireEvent.click(await screen.findByText("Reachability lost"));
    await blade();
    const settled = lists();
    await new Promise((r) => setTimeout(r, 400));
    expect(lists() - settled).toBeLessThanOrEqual(1);
    expect(lists()).toBeLessThan(10);
  });
});


// The form a first-time operator gets right (#2432): the key found by typing,
// the component told apart by its place, what is missing named, the preview in
// the operator's words, the rule leading to its alarms.
describe("the rule form, found and explained (#2432)", () => {
  afterEach(() => {
    extra = {};
    window.history.pushState({}, "", "/");
  });

  const comp = (id: string, name: string, label: string, location: string, system?: string): Component =>
    ({ id: uuidFor(id), name, label, location, system, system_count: system ? 1 : 0 }) as Component;
  const fleet = [
    comp("d1a", "display-1", "Display 1", "Room A", "Teaching A"),
    comp("d1b", "display-1", "Display 1", "Room B"),
  ];
  const own = {
    [uuidFor("d1a")]: {
      metrics: [{ metric_type_name: "temperature-c", label: "Temperature", data_type: "float", is_sampled: true, from_contract: true, required: false, instance: "", instance_count: 1, metric_type_id: "m" }],
      properties: [{ property_type_name: "endpoint-reachable", label: "Endpoint reachable", data_type: "string", from_contract: true, is_set: false, required: false, property_type_id: "p" }],
    },
  };
  const opts = { components: fleet, own };

  it("finds the key by typing: grouped by kind, each option showing label, name and unit", async () => {
    await mount(admin, [reach, hot]);
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const reads = await waitFor(() => screen.getByLabelText("Reads"));
    expect(reads.getAttribute("role")).toBe("combobox");
    const all = await typeInPicker(reads, "");
    expect(all).toEqual(["Temperaturetemperature-c · °C", "Endpoint reachableendpoint-reachable"]);
    const list = screen.getByRole("listbox");
    expect(within(list).getAllByRole("presentation").map((h) => h.textContent)).toEqual(["Metrics", "Properties"]);
    expect(await typeInPicker(reads, "°C")).toEqual(["Temperaturetemperature-c · °C"]);
    expect(await typeInPicker(reads, "reachable")).toEqual(["Endpoint reachableendpoint-reachable"]);
  });

  it("tells same-named components apart by their place", async () => {
    await mount(admin, [reach, hot], opts);
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const at = await waitFor(() => screen.getByLabelText("Preview at"));
    expect(await typeInPicker(at, "display")).toEqual(["Display 1Room A · Teaching A", "Display 1Room B"]);
    expect(await typeInPicker(at, "room b")).toEqual(["Display 1Room B"]);
  });

  it("lists a watched component's own metrics and properties first", async () => {
    await mount(admin, [reach, hot], { ...opts, own: { [uuidFor("d1a")]: { metrics: own[uuidFor("d1a")].metrics, properties: [] } } });
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const watches = await waitFor(() => screen.getByLabelText("Preview at"));
    await pickInPicker(watches, "Display 1");
    const reads = screen.getByLabelText("Reads");
    await typeInPicker(reads, "");
    await waitFor(() => expect(within(screen.getByRole("listbox")).getAllByRole("presentation").map((h) => h.textContent)[0]).toBe("On Display 1"));
  });

  it("names each missing field on an empty submit and puts the focus on the first", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    // Not greyed with no reason: it answers.
    expect(submit.disabled).toBe(false);
    fireEvent.click(submit);
    const problems = await screen.findByTestId("form-problems");
    expect(problems.textContent).toBe("To create the rule, fill in Name, Reads and Fires when it reads.");
    expect(within(problems).getAllByRole("button").map((b) => b.textContent)).toEqual(["Name", "Reads", "Fires when it reads"]);
    expect(document.activeElement).toBe(screen.getByLabelText("Name"));
    // Each field says it is required beside itself, and each name in the list goes to its field.
    expect(screen.getByText("A name is required.")).toBeTruthy();
    expect(screen.getByText("Reads is required: choose a property or metric.")).toBeTruthy();
    expect(screen.getByText("A value is required: the one to compare against.")).toBeTruthy();
    fireEvent.click(within(problems).getByRole("button", { name: "Reads" }));
    expect(document.activeElement).toBe(screen.getByLabelText("Reads"));
    expect(writes).toHaveLength(0);
  });

  it("fills in the label from the name until the operator writes one", async () => {
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    const label = screen.getByLabelText("Label") as HTMLInputElement;
    fireEvent.input(name, { target: { value: "catalog-cpu-hot" } });
    expect(label.value).toBe("Catalog cpu hot");
    fireEvent.input(label, { target: { value: "CPU hot" } });
    fireEvent.input(name, { target: { value: "catalog-cpu-hotter" } });
    expect(label.value).toBe("CPU hot");
  });

  it("previews in words that match what was entered, naming the series and the sustain", async () => {
    exprRoutes({
      owners: [{ owner: "display-1", owner_id: uuidFor("d1a"), evaluated: true,
        in_force: [{ since: ago(3_600_000) }],
        transitions: [{ at: ago(7_200_000), kind: "fire" }], state_unknown: [] }],
      owners_judged: 2, owners_total: 2, owner_cap: 200, truncated: false,
    });
    await mount(admin, [reach, hot], opts);
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Temperature");
    fireEvent.change(screen.getByLabelText("Fire comparison"), { target: { value: "gt" } });
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "40" } });
    fireEvent.input(screen.getByLabelText("For at least"), { target: { value: "30s" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    const panel = await screen.findByRole("region", { name: "Preview" });
    const row = await within(panel).findByTestId("preview-owner");
    expect(within(panel).getByTestId("preview-summary").textContent).toBe("Evaluated 2 components over the last 24h: it would have fired or be in force on 1.");
    expect(within(row).getByTestId("preview-outcome").textContent).toBe("would have fired once, in force now");
    expect(within(panel).getByTestId("preview-note").textContent).toContain("hold for at least 30s before firing");
    expect(within(panel).queryByText(/Sustains are ignored/)).toBeNull();
    expect(within(row).getAllByTestId("preview-line").map((e) => e.textContent)).toEqual([
      expect.stringContaining("Temperature"), expect.stringContaining("Temperature"),
    ]);
  });

  // A rule on one component may name one instance of what it reads (#2889):
  // the instances that component has of the key are offered, and the rule's
  // criteria name the one picked.
  it("offers the watched component's instances of the key and saves the criteria on the one picked", async () => {
    const writes = catchWrites();
    await mount(admin, [reach, hot], { ...opts, routes: { "/components/{name}/instances": { keys: [{
      key: "endpoint-reachable", lane: "property", data_type: "string", table: true, static: false, tables: [], polls: [],
      instances: [
        { instance: "1", value: "up", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" },
        { instance: "2", value: "down", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing" },
      ],
    }] } } });
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    fireEvent.input(await waitFor(() => screen.getByLabelText("Name")), { target: { value: "port-2-down" } });
    // No instance to name until the rule watches one component.
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    expect(screen.queryByLabelText("Instance")).toBeNull();
    await pickInPicker(screen.getByLabelText("Preview at"), "Display 1");
    const instance = (await waitFor(() => screen.getByLabelText("Instance"))) as HTMLSelectElement;
    expect([...instance.options].map((o) => o.textContent)).toEqual(["Every instance", "1", "2 (missing)"]);
    fireEvent.change(instance, { target: { value: "2" } });
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    fireEvent.click(submit);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect((writes[0].body as { fire_criteria: unknown }).fire_criteria).toEqual({ expr: 'instance == "2" && (value == "down")' });
  });

  // The field takes the read's row noun (the architect's ruling of
  // 2026-11-29 on #2910): a rule on the PDU's outlet state names an Outlet.
  it("labels the instance field by the read's row noun", async () => {
    await mount(admin, [reach, hot], { ...opts, routes: { "/components/{name}/instances": { keys: [{
      key: "endpoint-reachable", lane: "property", data_type: "string", table: true, static: false, tables: [], polls: [{ endpoint: "snmp", poll: "outlets", row: "outlet" }],
      instances: [
        { instance: "1", value: "up", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" },
        { instance: "2", value: "down", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing" },
      ],
    }] } } });
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await pickInPicker(await waitFor(() => screen.getByLabelText("Reads")), "Endpoint reachable");
    await pickInPicker(screen.getByLabelText("Preview at"), "Display 1");
    const outlet = (await waitFor(() => screen.getByLabelText("Outlet"))) as HTMLSelectElement;
    expect([...outlet.options].map((o) => o.textContent)).toEqual(["Every outlet", "1", "2 (missing)"]);
    expect(screen.queryByLabelText("Instance")).toBeNull();
  });

  // Two components may share a name (#2909): the editor reads the chosen one
  // by its id, and no request names it by the ambiguous name.
  it("reads the chosen component's metrics and properties by its id, not a name two share", async () => {
    const { server } = await mount(admin, [reach, hot], { components: fleet, own, routes: {
      "/components/display-1/metrics": () => reply({ title: "ambiguous", status: 409 }, 409),
      "/components/display-1/properties": () => reply({ title: "ambiguous", status: 409 }, 409),
    } });
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await pickInPicker(await waitFor(() => screen.getByLabelText("Preview at")), "Display 1");
    const reads = await waitFor(() => screen.getByLabelText("Reads"));
    await waitFor(async () => expect((await typeInPicker(reads, "")).some((o) => o.startsWith("Temperature"))).toBe(true));
    const gets = server.calls.map((c) => c.path);
    const own_ = gets.filter((p) => /\/components\/[^/]+\/(metrics|properties)$/.test(p));
    expect(own_.length).toBe(2);
    expect(own_.every((p) => p.includes(uuidFor("d1a")))).toBe(true);
    expect(gets.some((p) => p.includes("/components/display-1/"))).toBe(false);
  });

  it("opens from a component's metric with the key and the component filled in", async () => {
    window.history.pushState({}, "", `/event-rules?new=1&reads=temperature-c&component=${uuidFor("d1a")}`);
    await mount(admin, [reach, hot], opts);
    const reads = (await waitFor(() => screen.getByLabelText("Reads"))) as HTMLInputElement;
    await waitFor(() => expect(reads.value).toBe("Temperature"));
    // The preview starts at the component the operator came from.
    expect(((await waitFor(() => screen.getByLabelText("Preview at"))) as HTMLInputElement).value).toBe("Display 1");
    // The metric's own unit leads the comparison words once chosen.
    expect((screen.getByLabelText("Fire value") as HTMLInputElement).placeholder).toBe("40");
  });

  // "Alarm on this" (#3257): a rule started from a component is bound where
  // the operator started, the component or every component of its product,
  // in the same write (#3333): the create names the point, so a bind the
  // server refuses leaves no rule behind.
  describe("binds a rule started from a component where it started", () => {
    // Built from the builtin kestrel; a local product shares its name, and the
    // form finds the product by the component's product uuid, never the name.
    const withProduct = fleet.map((c) => ({ ...c, product: "kestrel", product_id: uuidFor("kestrel") }) as Component);
    // caps is what the server's reads say the caller may bind at: the
    // component and its product.
    async function start(writes: Write[], caps: { component: string[]; product: string[] } = { component: ["bind"], product: ["bind"] }) {
      window.history.pushState({}, "", `/event-rules?new=1&reads=temperature-c&component=${uuidFor("d1a")}`);
      await mount(admin, [reach, hot], { components: withProduct, own, routes: {
        "POST /event-rules": record(writes, echo),
        "/views/components/{name}/event-rules": { event_rules: [], actions: caps.component },
        "/views/products/{namespace}/{id}/event-rules": { event_rules: [], actions: caps.product },
        "/products": { products: [
          { id: uuidFor("kestrel-local"), namespace: "local", name: "kestrel", label: "Our Kestrel", official: false },
          { id: uuidFor("kestrel"), namespace: "builtin", name: "kestrel", label: "Kestrel VRoom", official: true },
        ] },
      } });
    }
    async function fillAndSave() {
      fireEvent.input(await waitFor(() => screen.getByLabelText("Name")), { target: { value: "panel-hot" } });
      fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "40" } });
      fireEvent.click(screen.getByText("Create rule").closest("button")!);
    }

    it("on the component by default", async () => {
      const writes: Write[] = [];
      await start(writes);
      await waitFor(() => expect(screen.getByRole("radio", { name: "Every Kestrel VRoom" })).toBeInTheDocument());
      expect(screen.getByRole("radio", { name: "This component" })).toBeChecked();
      await fillAndSave();
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0]).toMatchObject({ method: "POST", url: "/api/v1/event-rules", body: { name: "panel-hot", component: uuidFor("d1a") } });
      await new Promise((r) => setTimeout(r, 50));
      expect(writes).toHaveLength(1);
    });

    it("on every component of its product, when chosen", async () => {
      const writes: Write[] = [];
      await start(writes);
      fireEvent.click(await waitFor(() => screen.getByRole("radio", { name: "Every Kestrel VRoom" })));
      await fillAndSave();
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0]).toMatchObject({ url: "/api/v1/event-rules", body: { name: "panel-hot", product: uuidFor("kestrel") } });
      expect(writes[0].body).not.toHaveProperty("component");
    });

    it("offers only the points the server says the caller may bind at", async () => {
      const writes: Write[] = [];
      await start(writes, { component: [], product: ["bind"] });
      await waitFor(() => expect(screen.getByRole("radio", { name: "Every Kestrel VRoom" })).toBeInTheDocument());
      expect(screen.queryByRole("radio", { name: "This component" })).toBeNull();
    });

    it("nowhere, when the operator binds it later", async () => {
      const writes: Write[] = [];
      await start(writes);
      fireEvent.click(await waitFor(() => screen.getByRole("radio", { name: "Bind later" })));
      await fillAndSave();
      await waitFor(() => expect(writes).toHaveLength(1));
      await new Promise((r) => setTimeout(r, 50));
      expect(writes).toHaveLength(1);
      expect(writes[0].body).not.toHaveProperty("component");
      expect(writes[0].body).not.toHaveProperty("product");
    });
  });

  it("states a rule in prose first, the expressions behind Show expression", async () => {
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).getByTestId("rule-fire").textContent).toBe("reads above 40 °C for 1m");
    expect(within(b).queryByTestId("rule-fire-expr")).toBeNull();
    fireEvent.click(within(b).getByRole("button", { name: /Show expression/ }));
    expect(within(b).getByTestId("rule-fire-expr").textContent).toBe("value > 40.0");
  });

  it("links a rule to the alarms it raised", async () => {
    await mount();
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    const link = await waitFor(() => within(b).getByRole("link", { name: /alarms/i }));
    expect(link.getAttribute("href")).toBe("/alarms?state=active&rule=reachability-lost");
  });
});

describe("saving an event rule (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    const writes = catchWrites();
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByLabelText("Clears"));
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await blade();
    expect(writes).toEqual([]);
  });
});

// A save of two requests reports what landed, however late (#4180).
describe("an event rule closed while its save is out", () => {
  shortSaveWait();
  afterEach(() => {
    extra = {};
  });
  const refused = () => reply({ title: "Conflict", status: 409, detail: "an event rule already has that name" }, 409);

  for (const slowOne of ["PATCH", "rename"] as const) {
    it(`says part was saved when the ${slowOne} is the slow one`, async () => {
      const h = held();
      const writes: Write[] = [];
      extra = {
        "PATCH /event-rules/{namespace}/{name}": slowOne === "PATCH" ? h.route : record(writes, () => ({ ...hot, label: "Too warm" })),
        "POST /event-rules/{namespace}/{name}:rename": slowOne === "rename" ? h.route : record(writes, refused),
      };
      await mount();
      fireEvent.click(screen.getByText("Too hot"));
      fireEvent.click(within(await blade()).getByText("Edit"));
      fireEvent.input(await waitFor(() => screen.getByLabelText("Label")), { target: { value: "Too warm" } });
      fireEvent.input(screen.getByLabelText("Name"), { target: { value: "reachability-lost" } });
      fireEvent.click(screen.getByText("Save rule").closest("button")!);
      await screen.findByText(/Still saving/);
      const drawer = screen.getByText("Save rule").closest<HTMLElement>("[role=dialog]")!;
      fireEvent.click(within(drawer).getByRole("button", { name: "Close" }));
      expect(toastTitles()).toEqual([]);
      h.answer(slowOne === "PATCH" ? reply({ ...hot, label: "Too warm" }, 200) : refused());
      await waitFor(() => expect(toastTitles()).toEqual([PARTLY]));
    });
  }
});

// What a person types in the edit drawer stays while the page reads the rules
// again (#4239): each read hands back new rows, and the form must not be built
// again from them.
describe("an event rule's edit drawer while the rules are read again (#4239)", () => {
  afterEach(() => {
    extra = {};
  });

  async function openEdit() {
    const writes = catchWrites();
    const { server } = await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Stale watch"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const reread = async (next: EventRule) => {
      server.set("/event-rules", { event_rules: [reach, hot, next] });
      await revalidated(EVENT_RULES_KEY);
      await server.settle();
    };
    return { writes, server, reread };
  }
  const label = () => screen.getByLabelText("Label") as HTMLInputElement;

  it("keeps what was typed, and Save sends it alone", async () => {
    const { writes, reread } = await openEdit();
    const input = label();
    fireEvent.input(input, { target: { value: "Still watching" } });
    await reread({ ...stale, open_alarms: 3, description: "changed elsewhere" });
    expect(label().value).toBe("Still watching");
    expect(label()).toBe(input);
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].body).toEqual({ label: "Still watching" });
  });

  it("shows new server data when nothing was typed", async () => {
    const { writes, reread } = await openEdit();
    await reread({ ...stale, label: "Renamed elsewhere" });
    await waitFor(() => expect(label().value).toBe("Renamed elsewhere"));
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await blade();
    expect(writes).toEqual([]);
  });

  it("keeps what was typed while the save ran, when the rename is then refused", async () => {
    const h = held();
    extra = {
      "PATCH /event-rules/{namespace}/{name}": () => ({ ...stale, label: "Still watching" }),
      "POST /event-rules/{namespace}/{name}:rename": h.route,
    };
    await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Stale watch"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    fireEvent.input(label(), { target: { value: "Still watching" } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "reachability-lost" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    const message = () => screen.getByLabelText("Message") as HTMLInputElement;
    fireEvent.input(message(), { target: { value: "typed while saving" } });
    await waitFor(() => expect(h.answer).toBeDefined());
    await new Promise((r) => setTimeout(r, 20));
    h.answer(reply({ title: "Conflict", status: 409, detail: "an event rule already has that name" }, 409));
    expect(await screen.findByText(/already has that name/)).toBeTruthy();
    expect(message().value).toBe("typed while saving");
    expect(label().value).toBe("Still watching");
  });

  it("does not send a field put back after a half save, over another person's value", async () => {
    const writes: Write[] = [];
    const h = held();
    extra = {
      "PATCH /event-rules/{namespace}/{name}": record(writes, () => ({ ...stale, label: "Still watching", message: "theirs" })),
      "POST /event-rules/{namespace}/{name}:rename": h.route,
    };
    await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Stale watch"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const message = () => screen.getByLabelText("Message") as HTMLInputElement;
    const was = message().value;
    fireEvent.input(label(), { target: { value: "Still watching" } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "reachability-lost" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    fireEvent.input(message(), { target: { value: "mine" } });
    await waitFor(() => expect(h.answer).toBeDefined());
    h.answer(reply({ title: "Conflict", status: 409, detail: "an event rule already has that name" }, 409));
    expect(await screen.findByText(/already has that name/)).toBeTruthy();
    await current.settle();
    fireEvent.input(message(), { target: { value: was } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "stale-watch" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(screen.queryByText("Save rule")).toBeNull());
    expect(writes.filter((w) => w.method === "PATCH")).toHaveLength(1);
  });

  it("keeps a typed threshold when someone else turns the criterion into an expression", async () => {
    const writes: Write[] = [];
    extra = { "PATCH /event-rules/{namespace}/{name}": record(writes, () => hot) };
    const { server } = await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const value = () => screen.getByDisplayValue("45") as HTMLInputElement;
    fireEvent.input(screen.getByDisplayValue("40"), { target: { value: "45" } });
    server.set("/event-rules", { event_rules: [reach, { ...hot, fire_criteria: { expr: "value > 99 || value < 0" } }, stale] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    expect(value()).toBeTruthy();
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].body).toEqual({ sample_key: "temperature-c", fire_criteria: { op: "gt", value: 45 }, clear_criteria: { op: "lt", value: 35 } });
  });

  it("saves what the rule reads and every criterion together, as the screen shows them", async () => {
    const writes: Write[] = [];
    extra = { "PATCH /event-rules/{namespace}/{name}": record(writes, () => hot) };
    const { server } = await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    fireEvent.input(screen.getByDisplayValue("35"), { target: { value: "85" } });
    server.set("/event-rules", { event_rules: [reach, { ...hot, fire_criteria: { expr: "value > 50.0" } }, stale] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].body).toEqual({ sample_key: "temperature-c", fire_criteria: { op: "gt", value: 40 }, clear_criteria: { op: "lt", value: 85 } });
  });

  for (const which of ["edit", "new"]) {
    it(`keeps the ${which} form's severity when the levels are read again`, async () => {
      const { server } = await mount(admin, [reach, hot, stale]);
      if (which === "edit") {
        fireEvent.click(screen.getByText("Too hot"));
        fireEvent.click(within(await blade()).getByText("Edit"));
        await waitFor(() => screen.getByText("Save rule"));
      } else {
        fireEvent.click(screen.getByText("New rule"));
        await waitFor(() => screen.getByText("Create rule"));
        await server.settle();
      }
      const box = () => screen.getByLabelText("Severity") as HTMLSelectElement;
      if (which === "new") fireEvent.change(box(), { target: { value: "average" } });
      expect(box().value).toBe("average");
      server.set("/severity-levels", { severity_levels: levels.map((l) => ({ ...l, label: `${l.label} level` })) });
      await revalidated("severity-levels");
      await server.settle();
      expect(box().value).toBe("average");
    });
  }

  const custom = () => screen.getByLabelText("Clears") as HTMLSelectElement;
  const fire = () => screen.getByLabelText("Write the fire criteria as an expression");
  // What a person can type and take back, leaving a box unlike what it was
  // while a save would send nothing for it.
  const putBack: [string, () => unknown][] = [
    ["a clear of my own chosen, typed and left", () => {
      fireEvent.change(custom(), { target: { value: "custom" } });
      fireEvent.input(screen.getByLabelText("Clear value"), { target: { value: "85" } });
      fireEvent.change(custom(), { target: { value: "opposite" } });
    }],
    ["90.00 typed over 90", () => fireEvent.input(screen.getByDisplayValue("90"), { target: { value: "90.00" } })],
    ["the expression switched on, a space typed, and off", async () => {
      fireEvent.click(fire());
      const area = await firesWhen();
      const was = expressionText(area);
      typeExpression(area, `${was} `);
      fireEvent.click(fire());
    }],
    ["a space typed after the label", () => fireEvent.input(screen.getByLabelText("Message"), { target: { value: " " } })],
  ];
  for (const [name, type] of putBack) {
    it(`shows what is stored after ${name}`, async () => {
      const ninety: EventRule = { ...hot, fire_criteria: { expr: "value > 90.0" }, clear_criteria: undefined };
      const writes: Write[] = [];
      extra = { "PATCH /event-rules/{namespace}/{name}": record(writes, () => ninety) };
      const { server } = await mount(admin, [reach, ninety, stale]);
      fireEvent.click(screen.getByText("Too hot"));
      fireEvent.click(within(await blade()).getByText("Edit"));
      await waitFor(() => screen.getByText("Save rule"));
      await type();
      server.set("/event-rules", { event_rules: [reach, { ...ninety, fire_criteria: { expr: "value > 50.0" }, message: "theirs" }, stale] });
      await revalidated(EVENT_RULES_KEY);
      await server.settle();
      expect(screen.getByDisplayValue("50")).toBeTruthy();
      expect((screen.getByLabelText("Message") as HTMLInputElement).value).toBe("theirs");
      fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Mine" } });
      fireEvent.click(screen.getByText("Save rule").closest("button")!);
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0].body).toEqual({ label: "Mine" });
    });
  }

  // Save is refused while an expression is still being checked.
  const saveRule = async () => {
    const areas = screen.queryAllByLabelText(/^(Fires|Clears) when$/).length;
    await waitFor(() => expect(screen.queryAllByTestId("expression-ok")).toHaveLength(areas), { timeout: 2000 });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
  };
  // Looking at a criterion as an expression is not an edit: the server stores a
  // comparison and its expression as one text.
  const clearAsText = () => screen.getByLabelText("Write the clear criteria as an expression");
  const retype = async () => {
    fireEvent.click(fire());
    const area = await firesWhen();
    const was = expressionText(area);
    typeExpression(area, `${was}1`);
    typeExpression(area, was);
  };
  const ninety: EventRule = { ...hot, fire_criteria: { expr: "value > 90.0" }, clear_criteria: undefined };
  const banded: EventRule = { ...ninety, clear_criteria: { expr: "value < 35.0" } };
  const looks: [string, EventRule, Partial<EventRule>, () => unknown][] = [
    ["the threshold changed", ninety, { fire_criteria: { expr: "value > 50.0" } }, () => fireEvent.click(fire())],
    ["a clear was added", ninety, { clear_criteria: { expr: "value < 10.0" } }, () => fireEvent.click(fire())],
    ["the clear changed", banded, { clear_criteria: { expr: "value < 10.0" } }, () => fireEvent.click(clearAsText())],
    ["the threshold changed after a character typed and deleted", ninety, { fire_criteria: { expr: "value > 50.0" } }, retype],
    ["nothing else changed", banded, {}, async () => {
      fireEvent.click(fire());
      await firesWhen();
      fireEvent.click(clearAsText());
    }],
  ];
  for (const [name, rule, theirs, look] of looks) {
    it(`sends no criteria for an expression view only looked at when ${name}`, async () => {
      const writes: Write[] = [];
      exprRoutes();
      extra = { ...extra, "PATCH /event-rules/{namespace}/{name}": record(writes, () => rule) };
      const { server } = await mount(admin, [reach, rule, stale]);
      fireEvent.click(screen.getByText("Too hot"));
      fireEvent.click(within(await blade()).getByText("Edit"));
      await waitFor(() => screen.getByText("Save rule"));
      await look();
      server.set("/event-rules", { event_rules: [reach, { ...rule, ...theirs }, stale] });
      await revalidated(EVENT_RULES_KEY);
      await server.settle();
      fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Mine" } });
      await saveRule();
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0].body).toEqual({ label: "Mine" });
    });
  }

  it("sends what the rule reads and both criteria for an expression really changed", async () => {
    const writes: Write[] = [];
    exprRoutes();
    extra = { ...extra, "PATCH /event-rules/{namespace}/{name}": record(writes, () => banded) };
    await mount(admin, [reach, banded, stale]);
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    fireEvent.click(fire());
    typeExpression(await firesWhen(), "value > 60.0");
    await saveRule();
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].body).toEqual({ sample_key: "temperature-c", fire_criteria: { expr: "value > 60.0" }, clear_criteria: { op: "lt", value: 35 } });
  });

  // A save sends what the rule reads and both criteria together, so a preview
  // asks about them as that save would leave them, with no read in between.
  const bands: EventRule = { ...banded, clear_criteria: { expr: "value < 60.0" } };
  async function previewAfter(type: () => void, theirs: Partial<EventRule> | "refused" | "deleted") {
    const reqs = exprRoutes();
    const { server } = await mount(admin, [reach, bands, stale]);
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    type();
    if (theirs === "refused") server.set("/event-rules", () => reply({ title: "Unavailable", status: 503, detail: "the rules are away" }, 503));
    else server.set("/event-rules", { event_rules: theirs === "deleted" ? [reach, stale] : [reach, { ...bands, ...theirs }, stale] });
    const form = screen.getByText("Save rule").closest("form") ?? (screen.getByLabelText("Fire value").closest("form") as HTMLFormElement);
    const section = within(form as HTMLElement).getByRole("region", { name: "Preview" });
    fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
    await current.settle();
    const sent = reqs.filter((r) => r.url.endsWith(":preview")).map((r) => r.body as Record<string, unknown>);
    return { sent, section, server };
  }
  const typeFire = () => fireEvent.input(screen.getByDisplayValue("90"), { target: { value: "70" } });
  const typeClear = () => fireEvent.input(screen.getByLabelText("Clear value"), { target: { value: "55" } });
  const both = (fire: number, clear: number) => ({ fire_criteria: { op: "gt", value: fire }, clear_criteria: { op: "lt", value: clear } });

  it("previews the clear a save would store when someone else changed it", async () => {
    const { sent } = await previewAfter(typeFire, { clear_criteria: { expr: "value < 40.0" } });
    expect(sent).toEqual([{ name: "too-hot", sample_key: "temperature-c", ...both(70, 60) }]);
  });

  it("previews the threshold a save would store when someone else changed it", async () => {
    const { sent } = await previewAfter(typeClear, { fire_criteria: { expr: "value > 50.0" } });
    expect(sent).toEqual([{ name: "too-hot", sample_key: "temperature-c", ...both(90, 55) }]);
  });

  it("previews only the changed side when nobody else changed the rule, so an owner's override is used", async () => {
    const { sent } = await previewAfter(typeFire, {});
    expect(sent).toEqual([{ name: "too-hot", sample_key: "temperature-c", fire_criteria: { op: "gt", value: 70 } }]);
  });

  it("previews no criteria when nothing was typed, whatever someone else changed", async () => {
    const { sent } = await previewAfter(() => {}, { clear_criteria: { expr: "value < 40.0" } });
    expect(sent).toEqual([{ name: "too-hot", sample_key: "temperature-c" }]);
  });

  it("says the rule could not be read, and shows no preview", async () => {
    const { sent, section } = await previewAfter(typeFire, "refused");
    expect(sent).toEqual([]);
    expect(within(section).getByRole("alert").textContent).toContain("the rules are away");
  });

  it("says the rule was deleted when a preview finds it gone", async () => {
    const { sent, section } = await previewAfter(typeFire, "deleted");
    expect(sent).toEqual([]);
    expect(within(section).getByRole("alert").textContent).toBe("This rule was deleted.");
  });

  it("keeps a preview's answer while the rules are read again", async () => {
    const { server, section } = await previewAfter(typeFire, {});
    await within(section).findByTestId("preview-result");
    server.set("/event-rules", { event_rules: [reach, { ...bands, firing: 3 }, stale] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    expect(within(section).queryByTestId("preview-result")).toBeTruthy();
  });

  it("keeps a preview's answer through a read when nothing was typed first", async () => {
    const { server, section } = await previewAfter(() => {}, {});
    await within(section).findByTestId("preview-result");
    server.set("/event-rules", { event_rules: [reach, { ...bands, firing: 3 }, stale] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    expect(within(section).queryByTestId("preview-result")).toBeTruthy();
  });

  it("drops a preview's answer when someone else changes the rule", async () => {
    const { server, section } = await previewAfter(() => {}, {});
    await within(section).findByTestId("preview-result");
    server.set("/event-rules", { event_rules: [reach, { ...bands, version: (bands.version ?? 0) + 1, fire_criteria: { expr: "value > 50.0" } }, stale] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    expect(within(section).queryByTestId("preview-result")).toBeNull();
  });

  it("says the rule was deleted when someone else deletes it while it is edited", async () => {
    const { server } = await openEdit();
    fireEvent.input(label(), { target: { value: "Still watching" } });
    server.set("/event-rules", { event_rules: [reach, hot] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    await waitFor(() => expect(toastTitles()).toEqual(["Stale watch was deleted. Your changes were not saved."]));
  });

  it("keeps the drawer and the typing when someone else renames the rule", async () => {
    const { reread } = await openEdit();
    fireEvent.input(label(), { target: { value: "Still watching" } });
    await reread({ ...stale, name: "stale-watch-2" });
    expect(label().value).toBe("Still watching");
  });

  it("saves to the new name after someone else renames the rule, and does not rename it back", async () => {
    const { writes, reread } = await openEdit();
    fireEvent.input(label(), { target: { value: "Still watching" } });
    await reread({ ...stale, name: "stale-watch-2" });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].url).toMatch(/\/event-rules\/local\/stale-watch-2$/);
    expect(writes[0].body).toEqual({ label: "Still watching" });
  });

  it("does not undo another person's change when a refused rename is tried again", async () => {
    const writes: Write[] = [];
    extra = {
      "PATCH /event-rules/{namespace}/{name}": record(writes, () => ({ ...stale, label: "Still watching", description: "changed elsewhere" })),
      "POST /event-rules/{namespace}/{name}:rename": record(writes, () => reply({ title: "Conflict", status: 409, detail: "an event rule already has that name" }, 409)),
    };
    const { server } = await mount(admin, [reach, hot, stale]);
    fireEvent.click(screen.getByText("Stale watch"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    fireEvent.input(label(), { target: { value: "Still watching" } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "reachability-lost" } });
    // Someone else edits the description, which this person never touched.
    server.set("/event-rules", { event_rules: [reach, hot, { ...stale, description: "changed elsewhere" }] });
    await revalidated(EVENT_RULES_KEY);
    await server.settle();
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    expect(await screen.findByText(/already has that name/)).toBeTruthy();
    await server.settle();
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(writes.filter((w) => w.method === "POST")).toHaveLength(2));
    expect(writes.filter((w) => w.method === "PATCH")).toHaveLength(1);
  });
});

// A save must not close its form over text it never sent (#4404): each moment of
// typing against each way the save can end.
describe("typing around a rule's save (#4404)", () => {
  afterEach(() => {
    extra = {};
    clearToasts();
  });
  const label = () => screen.getByLabelText("Label") as HTMLInputElement;
  const save = () => fireEvent.click(screen.getByText("Save rule").closest("button")!);
  const type = (value: string) => fireEvent.input(label(), { target: { value } });
  const SAVED_REST = "Saved. What you typed after pressing Save is not saved yet.";

  async function openSaving() {
    const writes: Write[] = [];
    const h = heldEnd(() => ({ ...hot, label: "Sent" }));
    extra = { "PATCH /event-rules/{namespace}/{name}": record(writes, () => h.route()) };
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    type("Sent");
    save();
    await waitFor(() => expect(h.asked()).toBe(true));
    return { writes, h };
  }

  for (const end of ENDS) {
    for (const when of ["before", "during"] as const) {
      it(`${when} the save, ${end}`, async () => {
        const { writes, h } = await openSaving();
        if (when === "during") type("Sent and more");
        h.end(end);
        await current.settle();
        expect(writes[0].body).toEqual({ label: "Sent" });
        if (end === "accepted" && when === "before") {
          await waitFor(() => expect(screen.queryByText("Save rule")).toBeNull());
          return;
        }
        expect(label().value).toBe(when === "during" ? "Sent and more" : "Sent");
        expect(!!screen.queryByText(SAVED_REST)).toBe(end === "accepted");
      });
    }
  }

  for (const end of ["refused", "lost"] as const) {
    it(`after the save, ${end}: the text stays, and Save sends it`, async () => {
      const { writes, h } = await openSaving();
      h.end(end);
      await current.settle();
      type("Sent and more");
      current.set("PATCH /event-rules/{namespace}/{name}", record(writes, echo));
      save();
      await waitFor(() => expect(screen.queryByText("Save rule")).toBeNull());
      expect(writes.map((w) => w.body)).toEqual([{ label: "Sent" }, { label: "Sent and more" }]);
    });
  }

  it("pressing Save again sends what was typed during the save, then closes", async () => {
    const { writes, h } = await openSaving();
    type("Sent and more");
    extra = {};
    current.set("PATCH /event-rules/{namespace}/{name}", record(writes, echo));
    h.end("accepted");
    await current.settle();
    save();
    await waitFor(() => expect(screen.queryByText("Save rule")).toBeNull());
    expect(writes.map((w) => w.body)).toEqual([{ label: "Sent" }, { label: "Sent and more" }]);
  });

  // What a drawer closing now would lose, asked about by the same rule.
  // Nothing typed, or typing put back to what the form opened on: the DOM
  // reads both as untouched, and the drawer must still ask.
  const flip = () => fireEvent.click(screen.getByText("Save rule").closest("[role=dialog]")!.querySelector<HTMLInputElement>("input.toggle-sm")!);
  const LATE = {
    "a field typed back to what it opened on": { before: () => { fireEvent.focusIn(label()); type("Sent"); }, during: () => type("Too hot") },
    "a switch put back, with nothing typed": { before: () => flip(), during: () => flip() },
  };

  for (const [what, x] of Object.entries(LATE)) {
    it(`asks before closing over ${what} after the notice`, async () => {
      const writes: Write[] = [];
      const h = heldEnd(() => ({ ...hot }));
      extra = { "PATCH /event-rules/{namespace}/{name}": record(writes, () => h.route()) };
      await mount();
      fireEvent.click(screen.getByText("Too hot"));
      fireEvent.click(within(await blade()).getByText("Edit"));
      await waitFor(() => screen.getByText("Save rule"));
      x.before();
      fireEvent.click(screen.getByText("Save rule").closest("button")!);
      await waitFor(() => expect(h.asked()).toBe(true));
      x.during();
      h.end("accepted");
      await screen.findByText(SAVED_REST);
      fireEvent.click(within(screen.getByText("Save rule").closest("[role=dialog]") as HTMLElement).getByRole("button", { name: "Close" }));
      expect(await screen.findByRole("alertdialog", { name: "Discard what you typed?" })).toBeTruthy();
    });
  }

  it("drops the notice once nothing is left unsaved", async () => {
    const { h } = await openSaving();
    type("Sent and more");
    h.end("accepted");
    await screen.findByText(SAVED_REST);
    type("Sent");
    await waitFor(() => expect(screen.queryByText(SAVED_REST)).toBeNull());
  });

  it("closes when what was typed during the save was taken back", async () => {
    const { h } = await openSaving();
    type("Sent and more");
    type("Sent");
    h.end("accepted");
    await waitFor(() => expect(screen.queryByText("Save rule")).toBeNull());
  });

  it("says what was typed during a create was not saved", async () => {
    const h = heldEnd(() => ({ ...hot, name: "new-one" }));
    extra = { "POST /event-rules": h.route };
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => screen.getByLabelText("Name"));
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "new-one" } });
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    fireEvent.click(screen.getByText("Create rule").closest("button")!);
    await waitFor(() => expect(h.asked()).toBe(true));
    type("Typed late");
    h.end("accepted");
    await waitFor(() => expect(toastTitles()).toContain("new-one was created. What you typed after pressing Create was not saved."));
  });
});

// A preview's answer is only for what it was asked about (#4459).
describe("a rule's preview and what was typed (#4459)", () => {
  afterEach(() => {
    extra = {};
  });
  const answered = () => ({ owners: [], owners_judged: 0, owners_total: 0, owner_cap: 200, truncated: false });

  async function asking() {
    const h = heldEnd(answered);
    exprRoutes();
    extra["POST /event-rules:preview"] = h.route;
    await mount();
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const section = within(screen.getByText("Save rule").closest("[role=dialog]") as HTMLElement).getByRole("region", { name: "Preview" });
    const button = () => within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement;
    fireEvent.click(button());
    await waitFor(() => expect(h.asked()).toBe(true));
    return { h, section, button };
  }

  const changes = {
    "the fire value": () => fireEvent.input(screen.getByDisplayValue("40"), { target: { value: "41" } }),
    "the fire sustain": () => fireEvent.input(screen.getByPlaceholderText("15s"), { target: { value: "45s" } }),
  };

  for (const [what, change] of Object.entries(changes)) {
    for (const end of ENDS) {
      it(`shows nothing when ${what} changed before the answer, ${end}`, async () => {
        const { h, section, button } = await asking();
        change();
        flush();
        expect(button().disabled).toBe(false);
        h.end(end);
        await current.settle();
        expect(within(section).queryByTestId("preview-result")).toBeNull();
        expect(within(section).queryByRole("alert")).toBeNull();
        expect(button().disabled).toBe(false);
      });
    }
    it(`drops the answer on screen when ${what} changes`, async () => {
      const { h, section } = await asking();
      h.end("accepted");
      await within(section).findByTestId("preview-result");
      change();
      await waitFor(() => expect(within(section).queryByTestId("preview-result")).toBeNull());
    });
  }

  const newer = () => ({ event_rules: [reach, { ...hot, version: (hot.version ?? 0) + 1, fire_criteria: { expr: "value > 1000.0" } }] });
  const relabelled = () => ({ event_rules: [reach, { ...hot, version: (hot.version ?? 0) + 1, label: "Hotter" }] });
  for (const where of ["editor", "blade"] as const) {
    async function opened() {
      const h = held();
      exprRoutes();
      extra["POST /event-rules:preview"] = h.route;
      const { server } = await mount();
      fireEvent.click(screen.getByText("Too hot"));
      let box: HTMLElement = await blade();
      if (where === "editor") {
        fireEvent.click(within(box).getByText("Edit"));
        await waitFor(() => screen.getByText("Save rule"));
        box = screen.getByText("Save rule").closest("[role=dialog]") as HTMLElement;
      }
      await server.settle();
      const section = within(box).getByRole("region", { name: "Preview" });
      const press = () => fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
      const answer = () => h.answer(reply(answered()));
      return { server, section, press, answer };
    }

    it(`shows no answer in the ${where} about a rule the page is not showing`, async () => {
      const { server, section, press, answer } = await opened();
      server.set("/event-rules", newer());
      press();
      answer();
      await within(section).findByText("The rule changed while the preview ran. Press Preview again.");
      expect(within(section).queryByTestId("preview-result")).toBeNull();
    });

    it(`keeps the ${where}'s answer when only the rule's label changed`, async () => {
      const { server, section, press, answer } = await opened();
      server.set("/event-rules", relabelled());
      press();
      answer();
      await within(section).findByTestId("preview-result");
      await revalidated(EVENT_RULES_KEY);
      await server.settle();
      expect(within(section).queryByTestId("preview-result")).toBeTruthy();
    });

    it(`gives up in the ${where} on an answer that never comes`, async () => {
      previewWait.ms = 40;
      try {
        const { section, press } = await opened();
        press();
        await within(section).findByText("The preview got no answer. Press Preview again.");
        expect((within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement).disabled).toBe(false);
      } finally {
        previewWait.ms = 30_000;
      }
    });

    it(`says why in the ${where} when the page reads a changed rule while the preview is out`, async () => {
      const { server, section, press, answer } = await opened();
      press();
      await server.settle();
      server.set("/event-rules", newer());
      await revalidated(EVENT_RULES_KEY);
      await server.settle();
      answer();
      await server.settle();
      expect(within(section).queryByTestId("preview-result")).toBeNull();
      expect(within(section).getByText("The rule changed while the preview ran. Press Preview again.")).toBeTruthy();
      server.set("POST /event-rules:preview", answered());
      press();
      await within(section).findByTestId("preview-result");
      expect(within(section).queryByText("The rule changed while the preview ran. Press Preview again.")).toBeNull();
    });
  }

  it("shows nothing for text typed while the rule was being read again for a preview", async () => {
    const read = held();
    exprRoutes();
    extra["POST /event-rules:preview"] = () => answered();
    const { server } = await mount();
    fireEvent.click(screen.getByText("Too hot"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const section = within(screen.getByText("Save rule").closest("[role=dialog]") as HTMLElement).getByRole("region", { name: "Preview" });
    await server.settle();
    server.set("/event-rules", read.route);
    fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
    fireEvent.input(screen.getByDisplayValue("40"), { target: { value: "41" } });
    flush();
    read.answer(reply({ event_rules: [reach, hot] }));
    await server.settle();
    expect(within(section).queryByTestId("preview-result")).toBeNull();
    expect(within(section).queryByText("The rule changed while the preview ran. Press Preview again.")).toBeNull();
  });

  it("keeps the blade's answer while the rules are read again, and drops it when the rule changes", async () => {
    exprRoutes();
    const { server } = await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const section = within(await blade()).getByRole("region", { name: "Preview" });
    fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
    await within(section).findByTestId("preview-result");
    const reread = async (next: EventRule) => {
      server.set("/event-rules", { event_rules: [reach, next] });
      await revalidated(EVENT_RULES_KEY);
      await server.settle();
    };
    await reread({ ...hot, firing: 3 });
    expect(within(section).queryByTestId("preview-result")).toBeTruthy();
    await reread({ ...hot, version: (hot.version ?? 0) + 1, fire_criteria: { expr: "value > 1000.0" } });
    expect(within(section).queryByTestId("preview-result")).toBeNull();
  });

  it("holds the blade's Preview until the bindings have answered, so their first answer drops nothing", async () => {
    exprRoutes();
    const { server } = await mount();
    const h = held();
    server.set("/views/event-rules/{namespace}/{name}/bindings", h.route);
    fireEvent.click(screen.getByText("Too hot"));
    const section = within(await blade()).getByRole("region", { name: "Preview" });
    const button = () => within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement;
    expect(button().disabled).toBe(true);
    h.answer(reply({ bind_points: [], bindings: [] }));
    await waitFor(() => expect(button().disabled).toBe(false));
    fireEvent.click(button());
    await within(section).findByTestId("preview-result");
  });

  it("drops the blade's answer when what the rule is bound to changes", async () => {
    exprRoutes();
    const { server } = await mount();
    fireEvent.click(screen.getByText("Too hot"));
    const section = within(await blade()).getByRole("region", { name: "Preview" });
    await server.settle();
    fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
    await within(section).findByTestId("preview-result");
    server.set("/views/event-rules/{namespace}/{name}/bindings", { bind_points: [], bindings: [{ binding: { id: uuidFor("bind-hot"), address: "product:kestrel", point: "product", point_id: uuidFor("kestrel"), point_name: "kestrel", official: false, overrides: {} }, actions: [] }] });
    await invalidateRuleReads();
    await server.settle();
    expect(within(section).queryByTestId("preview-result")).toBeNull();
  });
});

// #4490: the rule form's choices.
describe.each([
  ["/metric-types", "metrics"],
  ["/property-types", "properties"],
  ["/event-types", "event types"],
] as const)("the rule form when %s fails", (path, what) => {
  it.each([
    ["Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
    ["You may not see", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
  ] as const)("%s", async (start, lost) => {
    await mount(admin, [reach, hot], { routes: { [path]: lost } });
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    await waitFor(() => expect(screen.queryAllByRole("alert", { hidden: true }).some((a) => a.textContent?.startsWith(`${start} ${what}`))).toBe(true));
  });
});

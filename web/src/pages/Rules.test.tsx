import { describe, it, expect, afterEach, beforeAll, vi } from "vitest";
import { readFileSync } from "node:fs";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Rules from "./Rules";
import { EVENT_RULES_KEY, ruleStateKey, type EventRule } from "../lib/event_rules";
import { SYSTEM_EVENT_RULES_KEY } from "../lib/system_event_rules";
import { severityLevelsKey, type SeverityLevel } from "../lib/severity";
import { PROPERTIES_KEY, type PropertyRow } from "../lib/properties";
import { METRICS_KEY, type MetricRow } from "../lib/metric_types";
import { COMPONENT_TYPES_KEY } from "../lib/component_types";
import { COMPONENTS_KEY, type Component } from "../lib/components";
import { effectiveMetricsKey } from "../lib/component_metrics";
import { ownerPropertiesKey } from "../lib/owner_properties";
import { ME_KEY, type Me } from "../lib/auth";
import { componentInstancesKey } from "../lib/component_instances";
import { uuidFor } from "../lib/testids";
import { EVENT_TYPES_KEY, type EventTypeRow } from "../lib/event_types";
import { bindingsKey } from "../lib/rule_bindings";
import { pickInPicker, typeInPicker } from "../components/ui/Picker.testkit";
import { expressionText, typeExpression, warmExpressionEditor } from "../components/ExpressionField.testing";
import { answerConfirms } from "../lib/confirm.testkit";
import { tipOf } from "../test-tip";

// The Rules page (#921): a FlatList over /event-rules, each row reading its
// criteria in words and its live state (open alarms, pending streaks); a row
// opens a blade with the full rule, its live state and its actions; Edit and
// New open the one RuleForm in a Drawer. Data is seeded into the query cache;
// writes are caught at fetch.

const reach: EventRule = {
  id: uuidFor("rule-reachability-lost"), name: "reachability-lost", label: "Reachability lost",
  sample_key: "endpoint-reachable", sample_lane: "property",
  fire_criteria: { expr: 'value == "down"' }, clear_criteria: { expr: 'value == "up"' },
  fire_sustain: "15s", clear_sustain: "0s", sample_window: "0s", severity: "high",
  fire_event_type: "rule-fired", clear_event_type: "rule-cleared", enabled: true, namespace: "builtin", official: true, version: 1,
  open_alarms: 1, pending_streaks: 1, firing: 1, variables: [], last_judged_at: new Date(Date.now() - 30_000).toISOString(),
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
  firings: [{ component: "display-1", component_id: display, instance: "icmp", since: new Date(Date.now() - 60_000).toISOString() }],
  open: [{ alarm_id: uuidFor("alarm-1"), component: "display-1", component_id: display, instance: "icmp", severity: "high", raised_at: new Date(Date.now() - 60_000).toISOString() }],
  pending: [{ component: "codec-1", component_id: uuidFor("comp-codec-1"), instance: "http", pending: "fire" as const, since: new Date(Date.now() - 5_000).toISOString() }],
  last_judged_at: new Date(Date.now() - 10_000).toISOString(),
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
  firings: [{ component: "display-1", component_id: display, instance: "tcp", since: new Date(Date.now() - 90_000).toISOString() }],
  open: [], pending: [],
};

const asides = () => document.querySelectorAll("aside[data-blade]");
const blade = () =>
  waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });

// Until the editor mounts, "Fires when" labels a non-labellable host div; the
// chunk is loaded once, before any test, so a test's wait covers only the
// mount and not a cold load (see warmExpressionEditor).
beforeAll(warmExpressionEditor);

const firesWhen = () => screen.findByLabelText("Fires when");

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function mount(me: Me = admin, rules: EventRule[] = [reach, hot], opts: { state?: boolean; components?: Component[]; own?: Record<string, { metrics: unknown[]; properties: unknown[] }> } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...EVENT_RULES_KEY], rules);
  qc.setQueryData([...SYSTEM_EVENT_RULES_KEY], []);
  if (opts.state !== false) {
    qc.setQueryData([...ruleStateKey({ namespace: "builtin", name: "reachability-lost" })], reachState);
    for (const r of rules.filter((x) => x.name !== "reachability-lost")) qc.setQueryData([...ruleStateKey(r)], { firings: [], open: [], pending: [] });
  }
  qc.setQueryData([...severityLevelsKey], levels);
  qc.setQueryData([...PROPERTIES_KEY], properties);
  qc.setQueryData([...METRICS_KEY], metrics);
  qc.setQueryData([...COMPONENT_TYPES_KEY], []);
  qc.setQueryData([...COMPONENTS_KEY], opts.components ?? []);
  for (const [key, own] of Object.entries(opts.own ?? {})) {
    qc.setQueryData([...effectiveMetricsKey(key)], own.metrics);
    qc.setQueryData([...ownerPropertiesKey("component", key)], own.properties);
  }
  qc.setQueryData([...EVENT_TYPES_KEY], eventTypes);
  qc.setQueryData([...ME_KEY], me);
  return Object.assign(
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={Rules} /></Router>
      </QueryClientProvider>
    )),
    { qc },
  );
}

// Every write lands here; a GET answers from the fixtures.
function catchWrites() {
  const writes: { method: string; url: string; body: unknown }[] = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const req = input as Request;
    if (req.method !== "GET") {
      const body = req.method === "DELETE" ? undefined : await req.clone().json();
      writes.push({ method: req.method, url: req.url, body });
      return req.method === "DELETE" ? new Response(null, { status: 204 }) : json({ ...hot, ...(body as object) });
    }
    if (req.url.endsWith("/state")) return json({ firings: [], open: [], pending: [] });
    return json({ event_rules: [reach, hot] });
  });
  return writes;
}

describe("Rules page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists each rule with what it reads, its criteria in words, severity and live counts", () => {
    // The counts ride on the list rows: no rule's /state is read for the list.
    const gets: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      gets.push((input as Request).url);
      return json({ event_rules: [reach, hot] });
    });
    mount(admin, [reach, hot], { state: false });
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
    expect(gets.filter((u) => u.endsWith("/state"))).toEqual([]);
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
      mount(admin, [reach], { state: false });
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
    mount(admin, [reach, broken]);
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
    mount(admin, [reach, warned]);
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
    mount();
    const tip = screen.getByRole("button", { name: "More about when reachability-lost last evaluated a sample" });
    fireEvent.keyDown(document.body, { key: "Tab" });
    tip.focus();
    expect(await screen.findByText(/^Last evaluated a sample 3\ds ago \(to within 5s\)$/)).toBeTruthy();
    fireEvent.click(tip);
    expect(asides()).toHaveLength(0);
    const never = screen.getByRole("button", { name: "More about when too-hot last evaluated a sample" });
    never.focus();
    expect(await screen.findByText("Has not evaluated a sample yet")).toBeTruthy();
  });

  it("shows a rule's open alarms, linked to their components by id, and its pending streaks", async () => {
    mount();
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
    // (fixtures are stamped at load, so the age is matched, not pinned)
    expect(within(b).getByTestId("rule-judged").textContent).toMatch(/^1\ds ago$/);
    // The level it raises at links to the severity catalog beside the rules.
    expect(within(b).getByRole("link", { name: "All levels" }).getAttribute("href")).toBe("/severity-levels");
  });

  it("opens an open alarm's timeline in place on the rule's blade", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.url.includes(":timeline")) {
        expect(req.url).toContain(`/components/${display}/alarms/${uuidFor("alarm-1")}:timeline`);
        return json({ component: display, alarm_id: uuidFor("alarm-1"), entries: [
          { at: reachState.open[0].raised_at, kind: "event", what: "rule-fired", rule: "reachability-lost", instance: "icmp" },
          { at: reachState.open[0].raised_at, kind: "audit", what: "raise", rule: "reachability-lost" },
        ] });
      }
      return json({ firings: [], open: [], pending: [] });
    });
    mount();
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
    mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).getByTestId("rule-judged").textContent).toBe("never");
  });

  it("caps a long live list at eight rows and counts the rest", async () => {
    const { qc } = mount();
    const open = Array.from({ length: 11 }, (_, i) => ({ ...reachState.open[0], alarm_id: uuidFor(`alarm-cap-${i}`) }));
    qc.setQueryData([...ruleStateKey({ namespace: "builtin", name: "reachability-lost" })], { firings: [], open, pending: [] });
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    const region = within(b).getByRole("region", { name: "Open alarms" });
    expect(within(region).getAllByRole("listitem")).toHaveLength(8);
    expect(within(region).getByText("and 3 more")).toBeTruthy();
  });

  it("keeps an official rule read-only: the pair greys with the official reason, no toggle", async () => {
    mount();
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    expect(within(b).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(b).queryByLabelText("Edit")).toBeNull();
    expect(within(b).queryByText("Delete")).toBeNull();
    expect(within(b).queryByText("Disable")).toBeNull();
  });

  it("enables a disabled custom rule with a PATCH of enabled alone", async () => {
    const writes = catchWrites();
    mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    fireEvent.click(within(b).getByText("Enable"));
    await waitFor(() => expect(writes).toHaveLength(1));
    expect(writes[0].method).toBe("PATCH");
    expect(writes[0].url).toMatch(/\/event-rules\/local\/too-hot$/);
    expect(writes[0].body).toEqual({ enabled: true });
  });

  it("gates every affordance on rule permissions", async () => {
    mount(viewer);
    expect(screen.queryByText("New rule")).toBeNull();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).queryByText("Enable")).toBeNull();
    const editBtn = within(b).getByLabelText("Edit") as HTMLButtonElement;
    expect(editBtn.disabled).toBe(true);
    expect(editBtn.closest(".tooltip")?.getAttribute("data-tip")).toBe("Requires rule:update");
  });

  it("offers no rule write to a caller whose rule permissions stop at one location", async () => {
    mount(locationOwner);
    expect(screen.queryByText("New rule")).toBeNull();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).queryByText("Enable")).toBeNull();
    expect(within(b).queryByText("Delete")?.closest("button")?.disabled ?? true).toBe(true);
    const editBtn = within(b).getByLabelText("Edit") as HTMLButtonElement;
    expect(editBtn.disabled).toBe(true);
  });

  it("lists every rule to a caller scoped to one location, like a catalog, but offers it no write", () => {
    mount(scoped);
    expect(screen.getByText("Too hot")).toBeTruthy();
    expect(screen.queryByText(/fleet-wide config/)).toBeNull();
    expect(screen.queryByText("New rule")).toBeNull();
  });

  it("says only that there are no rules when the list is empty, whoever reads it", () => {
    mount(scoped, []);
    expect(screen.getByText("No event rules yet.")).toBeTruthy();
  });

  it("creates a property rule: eq/ne only, text value, the opposite as its clear", async () => {
    const writes = catchWrites();
    mount();
    fireEvent.click(screen.getByText("New rule"));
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

  // Answers the expression and preview routes, records every request.
  function exprRoutes(preview: unknown = { owners: [], owners_judged: 0, owners_total: 0, owner_cap: 200, truncated: false }) {
    const reqs: { method: string; url: string; body: unknown }[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      const body = req.method === "GET" || req.method === "DELETE" ? undefined : await req.clone().json();
      reqs.push({ method: req.method, url: req.url, body });
      if (req.url.endsWith("/expressions:validate")) {
        const src = (body as { source: string }).source;
        const bad = src.includes("humidity");
        return json({ ok: !bad, site: "criteria", value_type: "number", result_type: "bool",
          diagnostics: bad ? [{ line: 2, column: 3, phase: "type", severity: "error", message: "unknown name humidity" }] : [],
          bindings: [{ name: "value", type: "float64", doc: "The sample's value" }], builtins: ["abs"], budget: { iterations: 10000, memory: 10000, deadline: "5ms" } });
      }
      if (req.url.endsWith("/event-rules:preview")) return json(preview);
      if (req.method === "POST") return json({ ...hot, ...(body as object) });
      if (req.url.endsWith("/state")) return json({ firings: [], open: [], pending: [] });
      return json({ event_rules: [reach, hot] });
    });
    return reqs;
  }

  it("shows beneath the comparison the expression it is stored as", async () => {
    mount();
    fireEvent.click(screen.getByText("New rule"));
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    expect(screen.getByTestId("fire-lowered").textContent).toBe('value == "down"');
  });

  it("writes fire criteria as an expression, checked as typed, and saves the expression", async () => {
    const reqs = exprRoutes();
    mount();
    fireEvent.click(screen.getByText("New rule"));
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
    mount(admin, [reach, rich]);
    fireEvent.click(screen.getByText("Rich"));
    fireEvent.click(within(await blade()).getByText("Edit"));
    const area = await firesWhen();
    expect(expressionText(area)).toBe('value > 40 && instance != "aux"');
    expect((screen.getByLabelText("Write the fire criteria as an expression") as HTMLInputElement).checked).toBe(true);
  });

  it("opens a rule whose criteria do not compile on the broken side as an expression, and saves it repaired", async () => {
    const reqs = exprRoutes();
    const door: EventRule = { ...reach, official: false, name: "door-ajar", label: "Door ajar", sample_key: "door-state",
      fire_criteria: { expr: 'value == "open"' }, clear_criteria: undefined,
      criteria_error: { field: "fire_criteria", line: 1, column: 7, message: "invalid operation: == (mismatched types bool and string)" } };
    mount(admin, [reach, door]);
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
    exprRoutes({ in_force_now: [], edges: [], state_unknown: [], window: "24h0m0s", row_cap: 5000, series_judged: 1, series_total: 1, truncated: false, sustains_ignored: true });
    mount();
    fireEvent.click(screen.getByText("New rule"));
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    await screen.findByTestId("preview-result");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "up" } });
    await waitFor(() => expect(screen.queryByTestId("preview-result")).toBeNull());
  });

  it("shows a rule's criteria as the expressions it judges by, on its blade", async () => {
    mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    fireEvent.click(within(b).getByRole("button", { name: /Show expression/ }));
    expect(within(b).getByTestId("rule-fire-expr").textContent).toBe("value > 40.0");
    expect(within(b).getByTestId("rule-clear-expr").textContent).toBe("value < 35.0");
  });

  it("previews the draft against recent samples: in force now, the edges, sustains ignored", async () => {
    // One row per component, as every rule kind's preview answers (#3329).
    const reqs = exprRoutes({
      owners: [
        { owner: "display-1", owner_id: display, evaluated: true,
          in_force: [{ instance: "tcp", since: new Date(Date.now() - 3_600_000).toISOString() }],
          edges: [
            { instance: "tcp", at: new Date(Date.now() - 7_200_000).toISOString(), kind: "fire" },
            { instance: "tcp", at: new Date(Date.now() - 5_400_000).toISOString(), kind: "clear" },
          ],
          state_unknown: [] },
        { owner: "codec-1", owner_id: uuidFor("comp-codec-1"), evaluated: false, in_force: [], edges: [], state_unknown: [{ instance: "tcp" }] },
      ],
      owners_judged: 1, owners_total: 3, owner_cap: 200, truncated: true,
    });
    mount();
    fireEvent.click(screen.getByText("New rule"));
    await waitFor(() => screen.getByLabelText("Name"));
    await pickInPicker(screen.getByLabelText("Reads"), "Endpoint reachable");
    fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "down" } });
    fireEvent.input(screen.getByLabelText("For at least"), { target: { value: "15s" } });
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    const panel = await screen.findByRole("region", { name: "Preview" });
    // The one preview every rule kind renders (#3329): a row per component,
    // what it would have done, its series in force and its edges.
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
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    mount();
    fireEvent.click(screen.getByText("New rule"));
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
    // Nothing is checked or written; the one read is the products the
    // preview's point picker lists (#3329).
    const urls = fetchSpy.mock.calls.map((c) => new URL((c[0] as Request).url).pathname);
    expect(urls.filter((u) => !u.endsWith("/products"))).toEqual([]);
  });

  it("edits a custom rule in a Drawer, dropping its clear criterion with clear_negates alone", async () => {
    const writes = catchWrites();
    mount();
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
    // Only what changed rides: an unchanged field restated would be judged afresh.
    expect(writes[0].body).toEqual({ clear_negates: true });
    // Saving lands back on the rule's blade.
    await blade();
  });

  it("renames a custom rule from its Edit drawer with the :rename method alone, landing on its blade under the new name", async () => {
    const writes = catchWrites();
    mount();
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
    mount(admin, [reach, hot, trailing]);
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
    const writes: { method: string; url: string; body: unknown }[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "GET") return req.url.endsWith("/state") ? json({ firings: [], open: [], pending: [] }) : json({ event_rules: [reach, hot] });
      writes.push({ method: req.method, url: req.url, body: await req.clone().json() });
      if (req.url.includes(":rename")) return json({ title: "Conflict", status: 409, detail: "an event rule already has that name" }, 409);
      return json({ ...hot, label: "Too warm" });
    });
    mount();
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
    mount(admin, [reach, hot, stale]);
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
    mount(admin, [reach, hot, quiet]);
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
    const { qc } = mount();
    qc.setQueryData([...bindingsKey("component-event", { namespace: hot.namespace, name: hot.name })], { bindPoints: [], bindings: [
      { id: uuidFor("bind-hot"), address: "product:kestrel", point: "product", pointId: uuidFor("kestrel"), name: "kestrel", official: false, overrides: { severity: "high" }, actions: [] },
    ] });
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    const section = await within(b).findByTestId("rule-bindings");
    expect(within(section).getByText("Bound to (1)")).toBeInTheDocument();
    expect(within(section).getByText("severity high")).toBeInTheDocument();
  });

  it("teaches beside Status that disabling clears the alarms a rule holds open", async () => {
    mount();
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
    mount();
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
    mount();
    fireEvent.click(screen.getByText("New rule"));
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
    mount(admin, [reach, hot, watch], { state: false });
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.url.endsWith("/event-rules/local/input-watch/state")) return json(watchState);
      return json({ firings: [], open: [], pending: [] });
    });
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

  it("opens the rule a link names, so an event row can point at the rule that wrote it", async () => {
    window.history.pushState({}, "", "/event-rules?open=reachability-lost");
    try {
      mount();
      const b = await blade();
      expect(within(b).getByText("reachability-lost")).toBeTruthy();
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("opens the rule a link names by uuid, so an event written before a rename still leads to its rule", async () => {
    window.history.pushState({}, "", `/event-rules?open=${reach.id}`);
    try {
      mount();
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
      mount();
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
      const states: string[] = [];
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const req = input as Request;
        if (req.url.endsWith("/state")) states.push(req.url);
        if (req.url.endsWith("/event-rules")) {
          await gate;
          return json({ event_rules: [reach, hot] });
        }
        return json({ firings: [], open: [], pending: [] });
      });
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
      qc.setQueryData([...severityLevelsKey], levels);
      qc.setQueryData([...ME_KEY], admin);
      render(() => (
        <QueryClientProvider client={qc}>
          <Router><Route path="*" component={Rules} /></Router>
        </QueryClientProvider>
      ));
      expect(screen.queryByTestId("drawer-miss")).toBeNull();
      release();
      expect(await screen.findByTestId("drawer-miss")).toHaveTextContent("no-such-rule");
      expect(asides()).toHaveLength(0);
      expect(states).toEqual([]);
    } finally {
      window.history.pushState({}, "", "/");
    }
  });

  it("reads the rule list once per poll with a blade open, never a storm of refetches", async () => {
    // The title once read its row through a JSX getter that minted a query
    // observer on every read: with live (non-Infinity) staleness each new
    // observer refetched the list at once, forever.
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData([...severityLevelsKey], levels);
    qc.setQueryData([...ME_KEY], admin);
    let lists = 0;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.url.endsWith("/event-rules")) {
        lists++;
        return json({ event_rules: [reach, hot] });
      }
      if (req.url.endsWith("/state")) return json(reachState);
      return json({});
    });
    render(() => (
      <QueryClientProvider client={qc}>
        <Router><Route path="*" component={Rules} /></Router>
      </QueryClientProvider>
    ));
    fireEvent.click(await screen.findByText("Reachability lost"));
    await blade();
    const settled = lists;
    await new Promise((r) => setTimeout(r, 400));
    expect(lists - settled).toBeLessThanOrEqual(1);
    expect(lists).toBeLessThan(10);
  });
});


// The form a first-time operator gets right (#2432): the key found by typing,
// the component told apart by its place, what is missing named, the preview in
// the operator's words, the rule leading to its alarms.
describe("the rule form, found and explained (#2432)", () => {
  afterEach(() => {
    vi.restoreAllMocks();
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
    mount(admin, [reach, hot]);
    fireEvent.click(screen.getByText("New rule"));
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
    mount(admin, [reach, hot], opts);
    fireEvent.click(screen.getByText("New rule"));
    const at = await waitFor(() => screen.getByLabelText("Preview at"));
    expect(await typeInPicker(at, "display")).toEqual(["Display 1Room A · Teaching A", "Display 1Room B"]);
    expect(await typeInPicker(at, "room b")).toEqual(["Display 1Room B"]);
  });

  it("lists a watched component's own metrics and properties first", async () => {
    mount(admin, [reach, hot], { ...opts, own: { [uuidFor("d1a")]: { metrics: own[uuidFor("d1a")].metrics, properties: [] } } });
    fireEvent.click(screen.getByText("New rule"));
    const watches = await waitFor(() => screen.getByLabelText("Preview at"));
    await pickInPicker(watches, "Display 1");
    const reads = screen.getByLabelText("Reads");
    await typeInPicker(reads, "");
    await waitFor(() => expect(within(screen.getByRole("listbox")).getAllByRole("presentation").map((h) => h.textContent)[0]).toBe("On Display 1"));
  });

  it("names each missing field on an empty submit and puts the focus on the first", async () => {
    const writes = catchWrites();
    mount();
    fireEvent.click(screen.getByText("New rule"));
    await waitFor(() => screen.getByLabelText("Name"));
    const submit = screen.getByText("Create rule").closest("button") as HTMLButtonElement;
    // Not greyed with no reason: it answers.
    expect(submit.disabled).toBe(false);
    fireEvent.click(submit);
    const problems = await screen.findByTestId("form-problems");
    expect(problems.textContent).toBe("To create the rule, fill in Name, Reads and Fires when it reads.");
    expect(within(problems).getAllByRole("button").map((b) => b.textContent)).toEqual(["Name", "Reads", "Fires when it reads"]);
    expect(document.activeElement).toBe(screen.getByLabelText("Name"));
    // Each field says what it wants beside itself, and each name in the list goes to its field.
    expect(screen.getByText("A name for the rule.")).toBeTruthy();
    fireEvent.click(within(problems).getByRole("button", { name: "Reads" }));
    expect(document.activeElement).toBe(screen.getByLabelText("Reads"));
    expect(writes).toHaveLength(0);
  });

  it("fills in the label from the name until the operator writes one", async () => {
    mount();
    fireEvent.click(screen.getByText("New rule"));
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    const label = screen.getByLabelText("Label") as HTMLInputElement;
    fireEvent.input(name, { target: { value: "catalog-cpu-hot" } });
    expect(label.value).toBe("Catalog cpu hot");
    fireEvent.input(label, { target: { value: "CPU hot" } });
    fireEvent.input(name, { target: { value: "catalog-cpu-hotter" } });
    expect(label.value).toBe("CPU hot");
  });

  it("previews in words that match what was entered, naming the series and the sustain", async () => {
    exprRoutesFor({
      owners: [{ owner: "display-1", owner_id: uuidFor("d1a"), evaluated: true,
        in_force: [{ since: new Date(Date.now() - 3_600_000).toISOString() }],
        edges: [{ at: new Date(Date.now() - 7_200_000).toISOString(), kind: "fire" }], state_unknown: [] }],
      owners_judged: 2, owners_total: 2, owner_cap: 200, truncated: false,
    });
    mount(admin, [reach, hot], opts);
    fireEvent.click(screen.getByText("New rule"));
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
    const m = mount(admin, [reach, hot], opts);
    m.qc.setQueryData([...componentInstancesKey(uuidFor("d1a"), "endpoint-reachable")], [{
      key: "endpoint-reachable", lane: "property", data_type: "string", table: true, static: false, tables: [], polls: [],
      instances: [
        { instance: "1", value: "up", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" },
        { instance: "2", value: "down", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing" },
      ],
    }]);
    fireEvent.click(screen.getByText("New rule"));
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
    const m = mount(admin, [reach, hot], opts);
    m.qc.setQueryData([...componentInstancesKey(uuidFor("d1a"), "endpoint-reachable")], [{
      key: "endpoint-reachable", lane: "property", data_type: "string", table: true, static: false, tables: [], polls: [{ endpoint: "snmp", poll: "outlets", row: "outlet" }],
      instances: [
        { instance: "1", value: "up", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" },
        { instance: "2", value: "down", ts: "2026-11-29T14:00:00Z", source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing" },
      ],
    }]);
    fireEvent.click(screen.getByText("New rule"));
    await pickInPicker(await waitFor(() => screen.getByLabelText("Reads")), "Endpoint reachable");
    await pickInPicker(screen.getByLabelText("Preview at"), "Display 1");
    const outlet = (await waitFor(() => screen.getByLabelText("Outlet"))) as HTMLSelectElement;
    expect([...outlet.options].map((o) => o.textContent)).toEqual(["Every outlet", "1", "2 (missing)"]);
    expect(screen.queryByLabelText("Instance")).toBeNull();
  });

  // Two components may share a name (#2909): the editor reads the chosen one
  // by its id, and no request names it by the ambiguous name.
  it("reads the chosen component's metrics and properties by its id, not a name two share", async () => {
    const gets: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      gets.push(new URL(req.url).pathname);
      if (req.url.includes("/components/display-1/")) return json({ title: "ambiguous", status: 409 }, 409);
      if (req.url.endsWith("/metrics")) return json({ metrics: own[uuidFor("d1a")].metrics });
      if (req.url.endsWith("/properties")) return json({ properties: own[uuidFor("d1a")].properties });
      return json({ event_rules: [reach, hot] });
    });
    mount(admin, [reach, hot], { components: fleet });
    fireEvent.click(screen.getByText("New rule"));
    await pickInPicker(await waitFor(() => screen.getByLabelText("Preview at")), "Display 1");
    const reads = await waitFor(() => screen.getByLabelText("Reads"));
    await waitFor(async () => expect((await typeInPicker(reads, "")).some((o) => o.startsWith("Temperature"))).toBe(true));
    const own_ = gets.filter((p) => /\/components\/[^/]+\/(metrics|properties)$/.test(p));
    expect(own_.length).toBe(2);
    expect(own_.every((p) => p.includes(uuidFor("d1a")))).toBe(true);
    expect(gets.some((p) => p.includes("/components/display-1/"))).toBe(false);
  });

  it("opens from a component's metric with the key and the component filled in", async () => {
    window.history.pushState({}, "", `/event-rules?new=1&reads=temperature-c&component=${uuidFor("d1a")}`);
    mount(admin, [reach, hot], opts);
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
    function start(writes: { method: string; url: string; body: unknown }[], caps: { component: string[]; product: string[] } = { component: ["bind"], product: ["bind"] }) {
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const req = input as Request;
        if (req.method !== "GET") {
          const body = await req.clone().json();
          writes.push({ method: req.method, url: new URL(req.url).pathname, body });
          return json({ ...hot, ...(body as object) });
        }
        if (req.url.includes("/components/") && req.url.endsWith("/event-rules")) return json({ event_rules: [], actions: caps.component });
        if (req.url.includes("/products/") && req.url.endsWith("/event-rules")) return json({ event_rules: [], actions: caps.product });
        if (req.url.endsWith("/products")) return json({ products: [
          { id: uuidFor("kestrel-local"), namespace: "local", name: "kestrel", label: "Our Kestrel", official: false },
          { id: uuidFor("kestrel"), namespace: "builtin", name: "kestrel", label: "Kestrel VRoom", official: true },
        ] });
        if (req.url.endsWith("/metrics")) return json({ metrics: own[uuidFor("d1a")].metrics });
        if (req.url.endsWith("/properties")) return json({ properties: own[uuidFor("d1a")].properties });
        if (req.url.endsWith("/state")) return json({ firings: [], open: [], pending: [] });
        return json({ event_rules: [reach, hot] });
      });
      window.history.pushState({}, "", `/event-rules?new=1&reads=temperature-c&component=${uuidFor("d1a")}`);
      mount(admin, [reach, hot], { components: withProduct, own });
    }
    async function fillAndSave() {
      fireEvent.input(await waitFor(() => screen.getByLabelText("Name")), { target: { value: "panel-hot" } });
      fireEvent.input(screen.getByLabelText("Fire value"), { target: { value: "40" } });
      fireEvent.click(screen.getByText("Create rule").closest("button")!);
    }

    it("on the component by default", async () => {
      const writes: { method: string; url: string; body: unknown }[] = [];
      start(writes);
      await waitFor(() => expect(screen.getByRole("radio", { name: "Every Kestrel VRoom" })).toBeInTheDocument());
      expect(screen.getByRole("radio", { name: "This component" })).toBeChecked();
      await fillAndSave();
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0]).toMatchObject({ method: "POST", url: "/api/v1/event-rules", body: { name: "panel-hot", component: uuidFor("d1a") } });
      await new Promise((r) => setTimeout(r, 50));
      expect(writes).toHaveLength(1);
    });

    it("on every component of its product, when chosen", async () => {
      const writes: { method: string; url: string; body: unknown }[] = [];
      start(writes);
      fireEvent.click(await waitFor(() => screen.getByRole("radio", { name: "Every Kestrel VRoom" })));
      await fillAndSave();
      await waitFor(() => expect(writes).toHaveLength(1));
      expect(writes[0]).toMatchObject({ url: "/api/v1/event-rules", body: { name: "panel-hot", product: uuidFor("kestrel") } });
      expect(writes[0].body).not.toHaveProperty("component");
    });

    it("offers only the points the server says the caller may bind at", async () => {
      const writes: { method: string; url: string; body: unknown }[] = [];
      start(writes, { component: [], product: ["bind"] });
      await waitFor(() => expect(screen.getByRole("radio", { name: "Every Kestrel VRoom" })).toBeInTheDocument());
      expect(screen.queryByRole("radio", { name: "This component" })).toBeNull();
    });

    it("nowhere, when the operator binds it later", async () => {
      const writes: { method: string; url: string; body: unknown }[] = [];
      start(writes);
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
    mount();
    fireEvent.click(screen.getByText("Too hot"));
    const b = await blade();
    expect(within(b).getByTestId("rule-fire").textContent).toBe("reads above 40 °C for 1m");
    expect(within(b).queryByTestId("rule-fire-expr")).toBeNull();
    fireEvent.click(within(b).getByRole("button", { name: /Show expression/ }));
    expect(within(b).getByTestId("rule-fire-expr").textContent).toBe("value > 40.0");
  });

  it("links a rule to the alarms it raised", async () => {
    mount();
    fireEvent.click(screen.getByText("Reachability lost"));
    const b = await blade();
    const link = await waitFor(() => within(b).getByRole("link", { name: /alarms/i }));
    expect(link.getAttribute("href")).toBe("/alarms?state=active&rule=reachability-lost");
  });
});

// exprRoutes lives inside the first describe; the preview here needs the same
// answers, so the form's routes are stated once more at module scope.
function exprRoutesFor(preview: unknown) {
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const req = input as Request;
    const body = req.method === "GET" || req.method === "DELETE" ? undefined : await req.clone().json();
    if (req.url.endsWith("/event-rules:preview")) return json(preview);
    if (req.url.endsWith("/expressions:validate")) return json({ ok: true, site: "criteria", value_type: "number", result_type: "bool", diagnostics: [], bindings: [], builtins: [], budget: { iterations: 1, memory: 1, deadline: "5ms" } });
    if (req.method === "POST") return json({ ...hot, ...(body as object) });
    if (req.url.endsWith("/state")) return json({ firings: [], open: [], pending: [] });
    return json({ event_rules: [reach, hot] });
  });
}

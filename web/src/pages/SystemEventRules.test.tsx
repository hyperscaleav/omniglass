import { describe, it, expect, afterEach, vi } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import SystemEventRules from "./SystemEventRules";
import { SYSTEM_EVENT_RULES_KEY, type SystemEventRule } from "../lib/system_event_rules";
import { STANDARDS_KEY } from "../lib/standards";
import { SYSTEMS_KEY } from "../lib/systems";
import { ME_KEY, type Me } from "../lib/auth";
import { seedSeverityLevels } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { drawerHref } from "../lib/drawer_address";
import { pickInPicker } from "../components/ui/Picker.testkit";

// The System event rules page (#3329): the catalog of evaluations over a
// standard's slots, a page of its own as the other rule kinds have. The list
// reads the catalog; a rule's blade states its criteria, its bindings and a
// preview at a point or at its bindings; a new rule is written in the shape
// every rule kind takes. The cache is seeded; writes are caught at fetch.

const rule = (over: Partial<SystemEventRule>): SystemEventRule => ({
  id: uuidFor("ser-no-picture"), name: "no-picture", namespace: "local", official: false, label: "No picture on the display",
  fire_criteria: { expr: 'slot.display["power-state"] == "on" && slot.display["signal-state"] == "absent"' },
  fire_sustain: "15s", clear_sustain: "0s", severity: "high", fire_event_type: "rule-fired", clear_event_type: "rule-cleared",
  enabled: true, explains: [], slots: ["display"], reads: [{ slot: "display", key: "power-state" }, { slot: "display", key: "signal-state" }],
  variables: [], created_at: "", updated_at: "",
  ...over,
});
const rules: SystemEventRule[] = [
  rule({}),
  rule({ id: uuidFor("ser-quiet"), name: "quiet-room", label: "Quiet room", severity: undefined, enabled: false, slots: ["mic"], reads: [{ slot: "mic", key: "muted" }],
    fire_criteria: { expr: 'slot.mic["muted"] == "true"' }, criteria_error: { field: "fire_criteria", line: 1, column: 5, message: "slot mic is not declared" } }),
];
const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

type Call = { method: string; path: string; body: unknown };
let calls: Call[] = [];
function routes() {
  calls = [];
  vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const req = input as Request;
    const text = req.method === "GET" || req.method === "DELETE" ? "" : await req.clone().text();
    const path = decodeURIComponent(new URL(req.url).pathname);
    calls.push({ method: req.method, path, body: text ? JSON.parse(text) : undefined });
    if (path.endsWith("/system-event-rules:preview")) {
      return json({ rule: "no-picture", owners_judged: 1, owners_total: 1, owner_cap: 200, truncated: false, owners: [{ owner: "boardroom", owner_id: uuidFor("sys-boardroom"), bound: true, fills: [
        { applies: true, would: "fire", slots: [{ slot: "display", component: "proj-1", values: { "power-state": "on", "signal-state": "absent" } }] },
      ] }] });
    }
    if (path.endsWith("/bindings")) return json({ bindings: [], bind_points: ["standard", "system"] });
    if (req.method === "POST") return json({ ...rule({}), ...(JSON.parse(text) as object), id: uuidFor("ser-new") }, 201);
    return json({ system_event_rules: rules });
  });
}

function mount(me: Me = admin, url = "/system-event-rules") {
  window.history.pushState({}, "", url);
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...SYSTEM_EVENT_RULES_KEY], rules);
  qc.setQueryData([...STANDARDS_KEY], [{ id: uuidFor("std-mr"), namespace: "local", name: "meeting-room", label: "Meeting Room" }]);
  qc.setQueryData([...SYSTEMS_KEY], [{ id: uuidFor("sys-boardroom"), name: "boardroom", label: "Boardroom", path: "hq.boardroom", standard: "meeting-room", standard_id: uuidFor("std-mr") }]);
  qc.setQueryData([...ME_KEY], me);
  seedSeverityLevels(qc);
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router><Route path="*" component={SystemEventRules} /></Router>
    </QueryClientProvider>
  ));
}

const blade = () =>
  waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });

describe("System event rules page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("is the drawer page a system event rule opens on", () => {
    expect(drawerHref("system_event_rule", "local/no-picture")).toBe("/system-event-rules?open=local%2Fno-picture");
  });

  it("lists each rule with the slots it reads, its severity, status and origin", () => {
    routes();
    mount();
    expect(screen.getByText("No picture on the display")).toBeTruthy();
    expect(screen.getByText("display: power-state, signal-state")).toBeTruthy();
    expect(screen.getByText("events only")).toBeTruthy();
    expect(screen.getAllByText("disabled").length).toBeGreaterThan(0);
  });

  it("opens a rule's blade from its address: its criteria, sustains and bindings", async () => {
    routes();
    mount(admin, "/system-event-rules?open=local%2Fno-picture");
    const b = await blade();
    expect(within(b).getByTestId("system-rule-fire").textContent).toContain('slot.display["signal-state"] == "absent"');
    expect(within(b).getByText("15s")).toBeTruthy();
    expect(within(b).getByText("the opposite of fires when")).toBeTruthy();
    await waitFor(() => expect(calls.some((c) => c.method === "GET" && c.path.endsWith("/views/system-event-rules/local/no-picture/bindings"))).toBe(true));
  });

  it("says why a rule's criteria do not compile, with where", async () => {
    routes();
    mount(admin, "/system-event-rules?open=local%2Fquiet-room");
    const b = await blade();
    expect(within(b).getByTestId("system-rule-criteria-error").textContent).toContain("fire criteria, line 1, column 5");
  });

  it("previews the rule where it is bound, or at a system picked: one row per system", async () => {
    routes();
    mount(admin, "/system-event-rules?open=local%2Fno-picture");
    const b = await blade();
    const region = within(b).getByRole("region", { name: "Preview" });
    fireEvent.click(within(region).getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(calls.some((c) => c.path.endsWith("/system-event-rules:preview"))).toBe(true));
    expect(calls.find((c) => c.path.endsWith(":preview"))!.body).toEqual({ name: "no-picture" });
    const out = await within(region).findByTestId("system-rule-preview");
    expect(within(out).getByText("boardroom")).toBeTruthy();
    expect(within(out).getByTestId("rule-fill")).toHaveTextContent("would fire");
    calls = [];
    await pickInPicker(within(region).getByLabelText("Preview at"), "Boardroom");
    fireEvent.click(within(region).getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(calls.some((c) => c.path.endsWith(":preview"))).toBe(true));
    expect(calls.find((c) => c.path.endsWith(":preview"))!.body).toEqual({ name: "no-picture", system: "hq.boardroom" });
  });

  it("writes a new rule in the shape every rule kind takes, bound nowhere", async () => {
    routes();
    mount();
    fireEvent.click(screen.getByText("New rule"));
    fireEvent.input(await screen.findByLabelText("Name"), { target: { value: "no-sound" } });
    fireEvent.input(screen.getByLabelText("Fire criteria for the new rule"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    fireEvent.input(screen.getByLabelText("Fire sustain for the new rule"), { target: { value: "1m" } });
    fireEvent.click(screen.getByText("Create rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/system-event-rules"))).toBe(true));
    const sent = calls.find((c) => c.method === "POST")!.body as Record<string, unknown>;
    expect(sent).toMatchObject({ name: "no-sound", fire_criteria: { expr: 'slot.speaker["muted"] == "true"' }, fire_sustain: "1m", fire_event_type: "rule-fired" });
    expect(sent).not.toHaveProperty("standard");
  });

  it("offers no new rule to a reader", () => {
    routes();
    mount(viewer);
    expect(screen.queryByText("New rule")).toBeNull();
  });
});

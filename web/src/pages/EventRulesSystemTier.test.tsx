import { describe, it, expect, afterEach, vi } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Rules from "./Rules";
import { EVENT_RULES_KEY, type EventRule } from "../lib/event_rules";
import { SYSTEM_EVENT_RULES_KEY, type SystemEventRule } from "../lib/system_event_rules";
import { STANDARDS_KEY } from "../lib/standards";
import { SYSTEMS_KEY } from "../lib/systems";
import { ME_KEY, type Me } from "../lib/auth";
import { seedSeverityLevels } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { drawerHref } from "../lib/drawer_address";
import { pickInPicker } from "../components/ui/Picker.testkit";
import { EVENT_TYPES_KEY } from "../lib/event_types";
import { answerConfirms } from "../lib/confirm.testkit";

// The Event rules page serves both tiers (#3329, architect ruling), as Calc
// rules does: a system event rule, an evaluation over a standard's slots, is a
// row beside the component rules with its tier, its slots where a component
// rule shows its key, a blade of its own fields sharing the bindings and the
// preview, and the create drawer's tier choice. The cache is seeded; writes
// are caught at fetch.

const rule = (over: Partial<SystemEventRule>): SystemEventRule => ({
  id: uuidFor("ser-no-picture"), name: "no-picture", namespace: "local", official: false, label: "No picture on the display",
  fire_criteria: { expr: 'slot.display["power-state"] == "on" && slot.display["signal-state"] == "absent"' },
  fire_sustain: "15s", clear_sustain: "0s", severity: "high", fire_event_type: "rule-fired", clear_event_type: "rule-cleared",
  enabled: true, explains: [], slots: ["display"], reads: [{ slot: "display", key: "power-state" }, { slot: "display", key: "signal-state" }],
  variables: [], version: 1, firing: 2, open_alarms: 1, pending_streaks: 0, created_at: "", updated_at: "",
  ...over,
});
const rules: SystemEventRule[] = [
  rule({}),
  rule({ id: uuidFor("ser-idle"), name: "idle-room", label: "Idle room", firing: 0, open_alarms: 0 }),
  rule({ id: uuidFor("ser-quiet"), name: "quiet-room", label: "Quiet room", severity: undefined, enabled: false, firing: 0, open_alarms: 0, slots: ["mic"], reads: [{ slot: "mic", key: "muted" }],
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
    if (path.endsWith("/state")) return json(state);
    if (path.endsWith(":rename")) return json({ ...rule({}), ...(JSON.parse(text) as object) });
    if (req.method === "PATCH") return json({ ...rule({}), ...(JSON.parse(text) as object) });
    if (req.method === "DELETE") return new Response(null, { status: 204 });
    if (req.method === "POST") return json({ ...rule({}), ...(JSON.parse(text) as object), id: uuidFor("ser-new") }, 201);
    return json({ system_event_rules: rules });
  });
}

// A rule's live state on the systems it reaches: each entry a system and
// the members filling the slots it reads, a member the caller may not read
// counted, not named.
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const state = {
  firings: [{ system: "boardroom", system_id: uuidFor("sys-boardroom"), members: [{ slot: "display", component: "proj-1", component_id: uuidFor("proj-1") }, { slot: "mic" }], members_hidden: 1, since: ago(300) }],
  open: [{ system: "boardroom", system_id: uuidFor("sys-boardroom"), members: [{ slot: "display", component: "proj-1", component_id: uuidFor("proj-1") }], members_hidden: 0, alarm_id: uuidFor("alarm-1"), severity: "high", raised_at: ago(280) }],
  pending: [{ system: "huddle", system_id: uuidFor("sys-huddle"), members: [{ slot: "display", component: "tv-2", component_id: uuidFor("tv-2") }], members_hidden: 0, pending: "fire", since: ago(5) }],
};
const eventTypes = [
  { name: "rule-fired", label: "Rule Fired", namespace: "builtin", official: true },
  { name: "rule-cleared", label: "Rule Cleared", namespace: "builtin", official: true },
  { name: "no-picture", label: "No Picture", namespace: "local", official: false },
];

const comp = { id: uuidFor("er-hot"), name: "too-hot", namespace: "local", official: false, label: "Too hot", sample_key: "temperature", sample_lane: "metric",
  fire_criteria: { expr: "value > 40" }, fire_sustain: "0s", clear_sustain: "0s", severity: "high", fire_event_type: "rule-fired", enabled: true,
  firing: 0, alarms_open: 0, streaks_pending: 0, variables: [], created_at: "", updated_at: "" } as unknown as EventRule;

function mount(me: Me = admin, url = "/event-rules", list: SystemEventRule[] = rules) {
  window.history.pushState({}, "", url);
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...SYSTEM_EVENT_RULES_KEY], list);
  qc.setQueryData([...EVENT_RULES_KEY], [comp]);
  qc.setQueryData([...STANDARDS_KEY], [{ id: uuidFor("std-mr"), namespace: "local", name: "meeting-room", label: "Meeting Room" }]);
  qc.setQueryData([...SYSTEMS_KEY], [{ id: uuidFor("sys-boardroom"), name: "boardroom", label: "Boardroom", path: "hq.boardroom", standard: "meeting-room", standard_id: uuidFor("std-mr") }]);
  qc.setQueryData([...EVENT_TYPES_KEY], eventTypes);
  qc.setQueryData([...ME_KEY], me);
  seedSeverityLevels(qc);
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router><Route path="*" component={Rules} /></Router>
    </QueryClientProvider>
  ));
}

const blade = () =>
  waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });

describe("Event rules page, system tier", () => {
  afterEach(() => vi.restoreAllMocks());

  it("opens a system event rule on the Event rules page, its address naming the tier", () => {
    expect(drawerHref("system_event_rule", "local/no-picture")).toBe("/event-rules?open=system%3Alocal%2Fno-picture");
  });

  it("lists both tiers in one list: a tier column, a component rule's key, a system rule's slots", () => {
    routes();
    mount();
    expect(screen.getByText("No picture on the display")).toBeTruthy();
    expect(screen.getByText("Too hot")).toBeTruthy();
    const sys = screen.getByText("No picture on the display").closest("tr")!;
    expect(within(sys).getByText("system")).toBeTruthy();
    expect(within(sys).getAllByText("display").length).toBeGreaterThan(0);
    const c = screen.getByText("Too hot").closest("tr")!;
    expect(within(c).getByText("component")).toBeTruthy();
    expect(screen.getAllByText("disabled").length).toBeGreaterThan(0);
  });

  it("shows a system rule's live state as a component rule's: its firings and open alarms, clear when it holds nothing", () => {
    routes();
    mount();
    const live = (label: string) => screen.getByText(label).closest("tr")!.querySelector("[data-live]") as HTMLElement;
    expect(live("No picture on the display").textContent).toContain("2 firing");
    expect(live("No picture on the display").textContent).toContain("1 open");
    expect(live("Idle room").textContent).toContain("clear");
    expect(live("Quiet room").textContent).toContain("disabled");
    for (const l of ["No picture on the display", "Idle room", "Quiet room", "Too hot"]) expect(live(l).textContent).not.toContain("enabled");
    expect(live("Too hot").textContent).toContain("clear");
    // One severity rendering for both tiers: a rule with none is informational.
    const sev = (label: string) => screen.getByText(label).closest("tr")!.querySelectorAll("td")[3] as HTMLElement;
    expect(sev("Quiet room").textContent).toBe("informational");
    expect(sev("No picture on the display").querySelector("[data-severity]")!.className).toContain("badge-sm");
  });

  it("filters by tier with the All / Component / System control, in step with a typed tier chip", async () => {
    routes();
    mount();
    const tier = (name: string) => within(screen.getByTestId("tier-filter")).getByRole("radio", { name }) as HTMLInputElement;
    expect(tier("All").checked).toBe(true);
    fireEvent.click(tier("System"));
    await waitFor(() => expect(screen.queryByText("Too hot")).toBeNull());
    expect(screen.getByText("No picture on the display")).toBeTruthy();
    expect(screen.getByTestId("filter-row").textContent).toContain("system");
    fireEvent.click(tier("All"));
    await waitFor(() => expect(screen.getByText("Too hot")).toBeTruthy());
    expect(screen.getByText("No picture on the display")).toBeTruthy();
    // A typed chip moves the control.
    const filter = screen.getByPlaceholderText(/^filter by name, key, slot/) as HTMLInputElement;
    fireEvent.input(filter, { target: { value: "tier:component" } });
    fireEvent.keyDown(filter, { key: "Enter" });
    await waitFor(() => expect(tier("Component").checked).toBe(true));
    expect(screen.queryByText("No picture on the display")).toBeNull();
  });

  it("filters the list by tier", async () => {
    routes();
    mount();
    const filter = screen.getByPlaceholderText(/^filter by name, key, slot/) as HTMLInputElement;
    fireEvent.input(filter, { target: { value: "tier:system" } });
    fireEvent.keyDown(filter, { key: "Enter" });
    await waitFor(() => expect(screen.queryByText("Too hot")).toBeNull());
    expect(screen.getByText("No picture on the display")).toBeTruthy();
  });

  it("opens a rule's blade from its address: its criteria, sustains and bindings", async () => {
    routes();
    mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    expect(within(b).getByTestId("system-rule-fire").textContent).toContain('slot.display["signal-state"] == "absent"');
    expect(within(b).getByText("15s")).toBeTruthy();
    expect(within(b).getByText("the opposite of fires when")).toBeTruthy();
    await waitFor(() => expect(calls.some((c) => c.method === "GET" && c.path.endsWith("/views/system-event-rules/local/no-picture/bindings"))).toBe(true));
  });

  it("says why a rule's criteria do not compile, with where", async () => {
    routes();
    mount(admin, "/event-rules?open=system%3Alocal%2Fquiet-room");
    const b = await blade();
    expect(within(b).getByTestId("system-rule-criteria-error").textContent).toContain("fire criteria, line 1, column 5");
  });

  it("previews the rule where it is bound, or at a system picked: one row per system", async () => {
    routes();
    mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    const region = within(b).getByRole("region", { name: "Preview" });
    fireEvent.click(within(region).getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(calls.some((c) => c.path.endsWith("/system-event-rules:preview"))).toBe(true));
    expect(calls.find((c) => c.path.endsWith(":preview"))!.body).toEqual({ name: "no-picture" });
    // The one preview every rule kind renders: a row per system, its verdict.
    const out = await within(region).findByTestId("preview-result");
    expect(within(out).getByTestId("preview-summary")).toHaveTextContent("Evaluated 1 system as they read now.");
    const row = within(out).getByTestId("preview-owner");
    expect(within(row).getByText("boardroom")).toBeTruthy();
    expect(within(row).getByText("bound here")).toBeTruthy();
    expect(within(row).getByTestId("preview-outcome")).toHaveTextContent("would fire");
    expect(within(row).getByTestId("preview-line")).toHaveTextContent("display: proj-1");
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
    fireEvent.click(await screen.findByRole("radio", { name: "On systems" }));
    fireEvent.input(await screen.findByLabelText("Name"), { target: { value: "no-sound" } });
    fireEvent.input(screen.getByLabelText("Fires when"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    // One set of field labels and one severity choice on both tiers (#3329).
    fireEvent.input(screen.getByLabelText("For at least"), { target: { value: "1m" } });
    expect(screen.getByLabelText("Clears after at least")).toBeTruthy();
    const sev = screen.getByLabelText("Severity") as HTMLSelectElement;
    expect([...sev.options].map((o) => o.textContent).at(-1)).toBe("Informational (no alarm)");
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
  // A system rule's blade carries the sections a component rule's does
  // (#3333), from its /state: where it is firing, its open alarms and what
  // waits out a sustain, each by system and the members it evaluated.
  it("shows where a system rule fires, its open alarms and its waiting streaks, by system and member", async () => {
    routes();
    mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    await waitFor(() => expect(calls.some((c) => c.method === "GET" && c.path.endsWith("/system-event-rules/local/no-picture/state"))).toBe(true));
    const firing = within(b).getByRole("region", { name: "Firing" });
    await waitFor(() => expect(within(firing).getByText("boardroom")).toBeTruthy());
    expect(within(firing).getByText("Firing (1)")).toBeTruthy();
    expect(within(firing).getByText("boardroom").closest("a")!.getAttribute("href")).toBe(`/systems/${uuidFor("sys-boardroom")}`);
    expect(within(firing).getByText("proj-1").closest("a")!.getAttribute("href")).toBe(`/components/${uuidFor("proj-1")}`);
    expect(within(firing).getByText(/1 member you cannot read/)).toBeTruthy();
    const open = within(b).getByRole("region", { name: "Open alarms" });
    expect(within(open).getByText("Open alarms (1)")).toBeTruthy();
    expect(within(open).getByText("boardroom")).toBeTruthy();
    expect(within(open).getByRole("link", { name: "See them on the alarms page" }).getAttribute("href")).toContain("rule=no-picture");
    const pending = within(b).getByRole("region", { name: "Pending streaks" });
    expect(within(pending).getByText("huddle")).toBeTruthy();
    expect(within(pending).getByText("to fire")).toBeTruthy();
  });

  it("shows a system rule's version and the criteria's warnings, as a component rule's blade does", async () => {
    routes();
    const warned = rule({ version: 4, criteria_warnings: [{ field: "fire_criteria", line: 1, column: 3, code: "unused-alias", message: "a note about the criteria" }] });
    mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture", [warned, ...rules.slice(1)]);
    const b = await blade();
    expect(within(b).getByTestId("system-rule-version").textContent).toBe("4");
    const note = within(b).getByTestId("system-rule-criteria-warnings");
    expect(note.getAttribute("role")).toBe("note");
    expect(note.textContent).toContain("a note about the criteria");
    expect(within(b).queryByTestId("system-rule-criteria-error")).toBeNull();
  });

  // One blade action layout for every rule kind (#2463).
  it("deletes a system rule from the destructive slot, the toggle under More actions", async () => {
    routes();
    answerConfirms(true);
    mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    const del = within(b).getByRole("button", { name: "Delete" });
    expect(del.closest(".dropdown-content")).toBeNull();
    expect(within(b).getByText(/^(Disable|Enable)$/).closest(".dropdown-content")).not.toBeNull();
    fireEvent.click(del);
    await waitFor(() => expect(calls.some((c) => c.method === "DELETE")).toBe(true));
    expect(calls.find((c) => c.method === "DELETE")!.path).toMatch(/\/system-event-rules\/local\/no-picture$/);
  });

  // The form a component rule's has (#3333): the fire and clear event types
  // from the catalog, the rules it explains, and a rename on edit, the patch
  // first and the rename last.
  it("edits a system rule's event types and what it explains, and renames it after the patch", async () => {
    routes();
    mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    const fire = (await screen.findByLabelText("Fire event type")) as HTMLSelectElement;
    expect(fire.value).toBe("rule-fired");
    expect([...fire.options].map((o) => o.value)).toEqual(["rule-fired", "rule-cleared", "no-picture"]);
    fireEvent.change(fire, { target: { value: "no-picture" } });
    const clear = screen.getByLabelText("Clear event type") as HTMLSelectElement;
    expect(clear.value).toBe("rule-cleared");
    fireEvent.change(clear, { target: { value: "" } });
    fireEvent.click(screen.getByRole("checkbox", { name: "Idle room" }));
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "no-picture-main" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.path.endsWith("/system-event-rules/local/no-picture:rename"))).toBe(true));
    const writes = calls.filter((c) => c.method !== "GET");
    expect(writes[0]).toMatchObject({ method: "PATCH", path: "/api/v1/system-event-rules/local/no-picture", body: { fire_event_type: "no-picture", clear_event_type: "", explains: ["idle-room"] } });
    expect(writes[1]).toMatchObject({ method: "POST", body: { name: "no-picture-main" } });
  });

  it("writes a new system rule with the event types picked", async () => {
    routes();
    mount();
    fireEvent.click(screen.getByText("New rule"));
    fireEvent.click(await screen.findByRole("radio", { name: "On systems" }));
    fireEvent.input(await screen.findByLabelText("Name"), { target: { value: "no-sound" } });
    fireEvent.input(screen.getByLabelText("Fires when"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    fireEvent.change(screen.getByLabelText("Fire event type"), { target: { value: "no-picture" } });
    fireEvent.click(screen.getByText("Create rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/system-event-rules"))).toBe(true));
    expect(calls.find((c) => c.method === "POST")!.body).toMatchObject({ fire_event_type: "no-picture", clear_event_type: "rule-cleared" });
  });
});

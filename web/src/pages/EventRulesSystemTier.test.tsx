import { ENDS, heldEnd, toastTitles } from "../testing/slow_save";
import { clearToasts } from "../lib/toast";
import { SYSTEM_EVENT_RULES_KEY } from "../lib/system_event_rules";
import { revalidated } from "../lib/read";
import { describe, it, expect, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within, flush } from "../testing/render";
import Rules from "./Rules";
import { type EventRule } from "../lib/event_rules";
import { type SystemEventRule } from "../lib/system_event_rules";
import { type Me } from "../lib/auth";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";
import { drawerHref } from "../lib/drawer_address";
import { pickInPicker } from "../components/ui/Picker.testkit";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Server } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { held } from "../testing/slow_save";

// The Event rules page serves both tiers (#3329, architect ruling), as Calc
// rules does: a system event rule, an evaluation over a standard's slots, is a
// row beside the component rules with its tier, its slots where a component
// rule shows its key, a blade of its own fields sharing the bindings and the
// preview, and the create drawer's tier choice. A fake API server answers the reads and
// records the writes.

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

type Call = { method: string; path: string; body: unknown };
let calls: Call[] = [];
const rec = (fn: (req: Req) => unknown) => (req: Req) => {
  calls.push({ method: req.method, path: `/api/v1${req.path}`, body: req.body });
  return fn(req);
};

// A rule's live state on the systems it reaches: each entry a system and
// the members filling the slots it reads, a member the caller may not read
// counted, not named.
const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const state = {
  firings: [{ system: "boardroom", system_id: uuidFor("sys-boardroom"), members: [{ slot: "display", component: "proj-1", component_id: uuidFor("proj-1") }, { slot: "codecs", system: "codec-a", system_id: uuidFor("sys-codec-a") }, { slot: "mic" }], members_hidden: 1, since: ago(300) }],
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

let current: Server;
async function mount(me: Me = admin, url = "/event-rules", list: SystemEventRule[] = rules, live: unknown = state) {
  window.history.pushState({}, "", url);
  calls = [];
  const written = (status: number) => rec((req) => reply({ ...rule({}), ...(req.body as object), ...(status === 201 ? { id: uuidFor("ser-new") } : {}) }, status));
  current = serve({
    "/auth/me": me,
    "/system-event-rules": rec(() => ({ system_event_rules: list })),
    "/event-rules": { event_rules: [comp] },
    "/standards": { standards: [{ id: uuidFor("std-mr"), namespace: "local", name: "meeting-room", label: "Meeting Room" }] },
    "/systems": { systems: [{ id: uuidFor("sys-boardroom"), name: "boardroom", label: "Boardroom", path: "hq.boardroom", standard: "meeting-room", standard_id: uuidFor("std-mr") }] },
    "/event-types": { event_types: eventTypes },
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/metric-types": { metric_types: [] },
    "/property-types": { properties: [] },
    "/components": { components: [] },
    "/products": { products: [] },
    "POST /system-event-rules:preview": rec(() => ({ rule: "no-picture", owners_judged: 1, owners_total: 1, owner_cap: 200, truncated: false, owners: [{ owner: "boardroom", owner_id: uuidFor("sys-boardroom"), bound: true, fills: [
      { applies: true, would: "fire", slots: [{ slot: "display", component: "proj-1", values: { "power-state": "on", "signal-state": "absent" } }, { slot: "codecs", system: "codec-a" }] },
    ] }] })),
    "/views/{kind}/{namespace}/{name}/bindings": rec(() => ({ bindings: [], bind_points: ["standard", "system"] })),
    "/system-event-rules/{namespace}/{name}/state": rec(() => live),
    "/event-rules/{namespace}/{name}/state": { firings: [], open: [], pending: [] },
    "POST /system-event-rules/{namespace}/{name}:rename": written(200),
    "PATCH /system-event-rules/{namespace}/{name}": written(200),
    "DELETE /system-event-rules/{namespace}/{name}": rec(() => reply({}, 204)),
    "POST /system-event-rules": written(201),
  });
  const r = render(() => <SignedIn><Rules /></SignedIn>);
  await current.settle();
  return r;
}

const blade = async () => {
  const el = await waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return el;
};

describe("Event rules page, system tier", () => {
  it("opens a system event rule on the Event rules page, its address naming the tier", () => {
    expect(drawerHref("system_event_rule", "local/no-picture")).toBe("/event-rules?open=system%3Alocal%2Fno-picture");
  });

  it("lists both tiers in one list: a tier column, a component rule's key, a system rule's slots", async () => {
    await mount();
    expect(screen.getByText("No picture on the display")).toBeTruthy();
    expect(screen.getByText("Too hot")).toBeTruthy();
    const sys = screen.getByText("No picture on the display").closest("tr")!;
    expect(within(sys).getByText("system")).toBeTruthy();
    expect(within(sys).getAllByText("display").length).toBeGreaterThan(0);
    const c = screen.getByText("Too hot").closest("tr")!;
    expect(within(c).getByText("component")).toBeTruthy();
    expect(screen.getAllByText("disabled").length).toBeGreaterThan(0);
  });

  it("shows a system rule's live state as a component rule's: its firings and open alarms, clear when it holds nothing", async () => {
    await mount();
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
    await mount();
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
    await mount();
    const filter = screen.getByPlaceholderText(/^filter by name, key, slot/) as HTMLInputElement;
    fireEvent.input(filter, { target: { value: "tier:system" } });
    fireEvent.keyDown(filter, { key: "Enter" });
    await waitFor(() => expect(screen.queryByText("Too hot")).toBeNull());
    expect(screen.getByText("No picture on the display")).toBeTruthy();
  });

  it("opens a rule's blade from its address: its criteria, sustains and bindings", async () => {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    expect(within(b).getByTestId("system-rule-fire").textContent).toContain('slot.display["signal-state"] == "absent"');
    expect(within(b).getByText("15s")).toBeTruthy();
    expect(within(b).getByText("the opposite of fires when")).toBeTruthy();
    await waitFor(() => expect(calls.some((c) => c.method === "GET" && c.path.endsWith("/views/system-event-rules/local/no-picture/bindings"))).toBe(true));
  });

  it("says why a rule's criteria do not compile, with where", async () => {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fquiet-room");
    const b = await blade();
    expect(within(b).getByTestId("system-rule-criteria-error").textContent).toContain("fire criteria, line 1, column 5");
  });

  it("holds the blade's Preview until the bindings have answered", async () => {
    await mount();
    const server = current;
    const h = held();
    server.set("/views/{kind}/{namespace}/{name}/bindings", h.route);
    fireEvent.click(screen.getByText("No picture on the display"));
    const section = within(await blade()).getByRole("region", { name: "Preview" });
    const button = () => within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement;
    expect(button().disabled).toBe(true);
    h.answer(reply({ bind_points: [], bindings: [] }));
    await waitFor(() => expect(button().disabled).toBe(false));
  });

  it("previews the rule where it is bound, or at a system picked: one row per system", async () => {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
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
    expect(within(row).getByTestId("preview-line")).toHaveTextContent("display: proj-1; codecs: codec-a");
    calls = [];
    await pickInPicker(within(region).getByLabelText("Preview at"), "Boardroom");
    fireEvent.click(within(region).getByRole("button", { name: "Preview" }));
    await waitFor(() => expect(calls.some((c) => c.path.endsWith(":preview"))).toBe(true));
    expect(calls.find((c) => c.path.endsWith(":preview"))!.body).toEqual({ name: "no-picture", system: "hq.boardroom" });
  });

  it("writes a new rule in the shape every rule kind takes, bound nowhere", async () => {
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    fireEvent.click(await screen.findByRole("radio", { name: "On systems" }));
    await current.settle();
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

  it("offers no new rule to a reader", async () => {
    await mount(viewer);
    expect(screen.queryByText("New rule")).toBeNull();
  });
  // A system rule's blade carries the sections a component rule's does
  // (#3333), from its /state: where it is firing, its open alarms and what
  // waits out a sustain, each by system and the members it evaluated.
  // A system rule's lists hold only what the reader may read (#4100).
  it("numbers nothing on a system rule for a reader of one location", async () => {
    await mount({ ...viewer, fleet_permissions: [] }, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    const firing = within(b).getByRole("region", { name: "Firing" });
    await waitFor(() => expect(within(firing).getByText("boardroom")).toBeTruthy());
    expect(b.textContent).not.toMatch(/(Firing|Open alarms|Waiting out a sustain) \(\d+\)/);
  });

  it.each([
    ["a reader of everything", viewer, ["Not firing anywhere.", "No open alarms.", "No streak pending."]],
    ["a reader of one location", { ...viewer, fleet_permissions: [] }, ["Nothing you can see is firing.", "No open alarms you can see.", "No streak pending you can see."]],
  ])("says a system rule's empty lists only as far as the reader sees: %s (#4137)", async (_who, who, words) => {
    await mount(who, "/event-rules?open=system%3Alocal%2Fno-picture", rules, { firings: [], open: [], pending: [] });
    const b = await blade();
    for (const [i, name] of ["Firing", "Open alarms", "Pending streaks"].entries()) {
      const section = within(b).getByRole("region", { name });
      await waitFor(() => expect(section.textContent).toContain(words[i]));
    }
  });

  it("shows where a system rule fires, its open alarms and its waiting streaks, by system and member", async () => {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    const b = await blade();
    await waitFor(() => expect(calls.some((c) => c.method === "GET" && c.path.endsWith("/system-event-rules/local/no-picture/state"))).toBe(true));
    const firing = within(b).getByRole("region", { name: "Firing" });
    await waitFor(() => expect(within(firing).getByText("boardroom")).toBeTruthy());
    expect(within(firing).getByText("Firing (1)")).toBeTruthy();
    expect(within(firing).getByText("boardroom").closest("a")!.getAttribute("href")).toBe(`/systems/${uuidFor("sys-boardroom")}`);
    expect(within(firing).getByText("proj-1").closest("a")!.getAttribute("href")).toBe(`/components/${uuidFor("proj-1")}`);
    // A child system in a slot links to its own page (#3657).
    expect(within(firing).getByText("codec-a").closest("a")!.getAttribute("href")).toBe(`/systems/${uuidFor("sys-codec-a")}`);
    expect(within(firing).getByText(/1 member you cannot read/)).toBeTruthy();
    const open = within(b).getByRole("region", { name: "Open alarms" });
    expect(within(open).getByText("Open alarms (1)")).toBeTruthy();
    expect(within(open).getByText("boardroom")).toBeTruthy();
    expect(within(open).getByRole("link", { name: "See them on the alarms page" }).getAttribute("href")).toContain("rule=no-picture");
    const pending = within(b).getByRole("region", { name: "Pending streaks" });
    expect(within(pending).getByText("huddle")).toBeTruthy();
    expect(within(pending).getByText("to fire")).toBeTruthy();
  });

  // A rule that reads only lists (members, unslotted, slots) names no slot of
  // its own, so its Slots fact reads as the whole system (#3697).
  it("shows the slots of a rule that reads only lists as the whole system", async () => {
    const whole = rule({ id: uuidFor("ser-whole"), name: "component-outage", label: "Component outage", slots: [], reads: [] });
    await mount(admin, "/event-rules?open=system%3Alocal%2Fcomponent-outage", [whole]);
    const b = await blade();
    expect(b.querySelector('[data-testid="system-rule-slots"]')?.textContent).toBe("the whole system");
    expect(screen.getByText("Component outage", { selector: "tr *" }).closest("tr")!.textContent).toContain("whole system");
  });

  it("shows a system rule's version and the criteria's warnings, as a component rule's blade does", async () => {
    const warned = rule({ version: 4, criteria_warnings: [{ field: "fire_criteria", line: 1, column: 3, code: "unused-alias", message: "a note about the criteria" }] });
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture", [warned, ...rules.slice(1)]);
    const b = await blade();
    expect(within(b).getByTestId("system-rule-version").textContent).toBe("4");
    const note = within(b).getByTestId("system-rule-criteria-warnings");
    expect(note.getAttribute("role")).toBe("note");
    expect(note.textContent).toContain("a note about the criteria");
    expect(within(b).queryByTestId("system-rule-criteria-error")).toBeNull();
  });

  // One blade action layout for every rule kind (#2463).
  it("deletes a system rule from the destructive slot, the toggle under More actions", async () => {
    answerConfirms(true);
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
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
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    await blade();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    const fire = (await screen.findByLabelText("Fire event type")) as HTMLSelectElement;
    await current.settle();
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
    await mount();
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    fireEvent.click(await screen.findByRole("radio", { name: "On systems" }));
    await current.settle();
    fireEvent.input(await screen.findByLabelText("Name"), { target: { value: "no-sound" } });
    fireEvent.input(screen.getByLabelText("Fires when"), { target: { value: 'slot.speaker["muted"] == "true"' } });
    fireEvent.change(screen.getByLabelText("Fire event type"), { target: { value: "no-picture" } });
    fireEvent.click(screen.getByText("Create rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "POST" && c.path.endsWith("/system-event-rules"))).toBe(true));
    expect(calls.find((c) => c.method === "POST")!.body).toMatchObject({ fire_event_type: "no-picture", clear_event_type: "rule-cleared" });
  });
});

describe("saving a system event rule (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    fireEvent.click(within(await blade()).getByText("Edit"));
    const save = await waitFor(() => screen.getByText("Save rule").closest("button") as HTMLButtonElement);
    await current.settle();
    await waitFor(() => expect(save.disabled).toBe(false));
    fireEvent.click(save);
    await blade();
    expect(current.calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });
});


describe("a system event rule's edit drawer while the rules are read again (#4239)", () => {
  async function openEdit() {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
  }
  const label = () => screen.getByPlaceholderText("No picture on the display") as HTMLInputElement;
  const reread = async (next: SystemEventRule) => {
    current.set("/system-event-rules", { system_event_rules: [next, ...rules.slice(1)] });
    await revalidated(SYSTEM_EVENT_RULES_KEY);
    await current.settle();
  };

  it("keeps what was typed, and Save sends it alone", async () => {
    await openEdit();
    const input = label();
    fireEvent.input(input, { target: { value: "Blank screen" } });
    await reread(rule({ firing: 7, description: "changed elsewhere" }));
    expect(label().value).toBe("Blank screen");
    expect(label()).toBe(input);
    calls = [];
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(calls.find((c) => c.method === "PATCH")!.body).toEqual({ label: "Blank screen" });
  });

  it("does not undo another person's addition when a rule is unticked and ticked again", async () => {
    const other = (name: string, label: string) => rule({ id: uuidFor(`ser-${name}`), name, label, explains: [] });
    const list = [rule({ explains: ["idle-room", "dark-room"] }), other("dark-room", "Dark room"), other("idle-room", "Idle room"), other("loud-room", "Loud room")];
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture", list);
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const box = () => screen.getByRole("checkbox", { name: /Idle room/ }) as HTMLInputElement;
    fireEvent.click(box());
    fireEvent.click(box());
    current.set("/system-event-rules", { system_event_rules: [rule({ explains: ["dark-room", "idle-room", "loud-room"] }), ...list.slice(1)] });
    await revalidated(SYSTEM_EVENT_RULES_KEY);
    await current.settle();
    fireEvent.input(label(), { target: { value: "Blank screen" } });
    calls = [];
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(calls.find((c) => c.method === "PATCH")!.body).toEqual({ label: "Blank screen" });
  });

  it("keeps what was typed while the save ran, when the rename is then refused", async () => {
    await openEdit();
    const h = held();
    current.set("PATCH /system-event-rules/{namespace}/{name}", () => rule({ label: "Blank screen" }));
    current.set("POST /system-event-rules/{namespace}/{name}:rename", h.route);
    fireEvent.input(label(), { target: { value: "Blank screen" } });
    fireEvent.input(screen.getByPlaceholderText("no-picture-main-display"), { target: { value: "taken" } });
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    const criteria = () => screen.getByPlaceholderText('slot.display["power-state"] == "on"') as HTMLTextAreaElement;
    fireEvent.input(criteria(), { target: { value: "typed while saving" } });
    await waitFor(() => expect(h.answer).toBeDefined());
    h.answer(reply({ title: "Conflict", status: 409, detail: "a rule already has that name" }, 409));
    expect(await screen.findByText(/already has that name/)).toBeTruthy();
    expect(criteria().value).toBe("typed while saving");
  });

  it("shows what is stored after a space typed after the criteria", async () => {
    await openEdit();
    const criteria = () => screen.getByPlaceholderText('slot.display["power-state"] == "on"') as HTMLTextAreaElement;
    fireEvent.input(criteria(), { target: { value: `${criteria().value}\n ` } });
    await reread(rule({ fire_criteria: { expr: "theirs == 1" } }));
    expect(criteria().value).toBe("theirs == 1");
    fireEvent.input(label(), { target: { value: "Blank screen" } });
    calls = [];
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(calls.find((c) => c.method === "PATCH")!.body).toEqual({ label: "Blank screen" });
  });

  // A save sends both criteria together, so a preview asks about them as that
  // save would leave them, with no read in between.
  const banded = (over: Partial<SystemEventRule> = {}) => rule({ fire_criteria: { expr: "was == 1" }, clear_criteria: { expr: "was == 2" }, ...over });
  async function previewAfter(box: string, typed: string, theirs: Partial<SystemEventRule> | "refused" | "deleted") {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture", [banded(), ...rules.slice(1)]);
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const form = screen.getByText("Save rule").closest("form") ?? (screen.getByDisplayValue(box).closest("form") as HTMLFormElement);
    fireEvent.input(screen.getByDisplayValue(box), { target: { value: typed } });
    if (theirs === "refused") current.set("/system-event-rules", () => reply({ title: "Unavailable", status: 503, detail: "the rules are away" }, 503));
    else current.set("/system-event-rules", { system_event_rules: theirs === "deleted" ? rules.slice(1) : [banded(theirs), ...rules.slice(1)] });
    calls = [];
    const section = within(form as HTMLElement).getByRole("region", { name: "Preview" });
    fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
    await current.settle();
    return { sent: calls.filter((c) => c.path.endsWith(":preview")).map((c) => c.body), section };
  }
  const both = (fire: string, clear: string) => ({ name: "no-picture", fire_criteria: { expr: fire }, clear_criteria: { expr: clear } });

  it("previews the clear a save would store when someone else changed it", async () => {
    const { sent } = await previewAfter("was == 1", "mine == 1", { clear_criteria: { expr: "theirs == 3" } });
    expect(sent).toEqual([both("mine == 1", "was == 2")]);
  });

  it("previews the fire criteria a save would store when someone else changed them", async () => {
    const { sent } = await previewAfter("was == 2", "mine == 2", { fire_criteria: { expr: "theirs == 3" } });
    expect(sent).toEqual([both("was == 1", "mine == 2")]);
  });

  it("previews only the changed side when nobody else changed the rule, so a system's override is used", async () => {
    const { sent } = await previewAfter("was == 1", "mine == 1", {});
    expect(sent).toEqual([{ name: "no-picture", fire_criteria: { expr: "mine == 1" } }]);
  });

  it("says the rule could not be read, and shows no preview", async () => {
    const { sent, section } = await previewAfter("was == 1", "mine == 1", "refused");
    expect(sent).toEqual([]);
    expect(within(section).getByRole("alert").textContent).toContain("the rules are away");
  });

  it("says the rule was deleted when a preview finds it gone", async () => {
    const { sent, section } = await previewAfter("was == 1", "mine == 1", "deleted");
    expect(sent).toEqual([]);
    expect(within(section).getByRole("alert").textContent).toBe("This rule was deleted.");
  });

  it("sends no PATCH for a rename alone", async () => {
    await openEdit();
    fireEvent.input(screen.getByPlaceholderText("no-picture-main-display"), { target: { value: "no-picture-2" } });
    calls = [];
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "POST")).toBe(true));
    expect(calls.filter((c) => c.method === "PATCH")).toEqual([]);
  });

  it("saves to the new name after someone else renames the rule", async () => {
    await openEdit();
    fireEvent.input(label(), { target: { value: "Blank screen" } });
    await reread(rule({ name: "no-picture-2" }));
    calls = [];
    fireEvent.click(screen.getByText("Save rule").closest("button")!);
    await waitFor(() => expect(calls.some((c) => c.method === "PATCH")).toBe(true));
    expect(JSON.stringify(calls.find((c) => c.method === "PATCH"))).toContain("/system-event-rules/local/no-picture-2");
    expect(calls.some((c) => c.method === "POST" && JSON.stringify(c).includes(":rename"))).toBe(false);
  });

  it("shows new server data when nothing was typed", async () => {
    await openEdit();
    await reread(rule({ label: "Renamed elsewhere" }));
    await waitFor(() => expect(label().value).toBe("Renamed elsewhere"));
  });
});

describe("typing around a system rule's save (#4404)", () => {
  afterEach(() => clearToasts());
  const label = () => screen.getByPlaceholderText("No picture on the display") as HTMLInputElement;
  const save = () => fireEvent.click(screen.getByText("Save rule").closest("button")!);
  const type = (value: string) => fireEvent.input(label(), { target: { value } });
  const SAVED_REST = "Saved. What you typed after pressing Save is not saved yet.";

  async function openSaving() {
    const h = heldEnd(() => rule({ label: "Sent" }));
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    current.set("PATCH /system-event-rules/{namespace}/{name}", h.route);
    type("Sent");
    save();
    await waitFor(() => expect(h.asked()).toBe(true));
    return h;
  }

  for (const end of ENDS) {
    for (const when of ["before", "during"] as const) {
      it(`${when} the save, ${end}`, async () => {
        const h = await openSaving();
        if (when === "during") type("Sent and more");
        h.end(end);
        await current.settle();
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
      const h = await openSaving();
      h.end(end);
      await current.settle();
      type("Sent and more");
      current.set("PATCH /system-event-rules/{namespace}/{name}", () => rule({ label: "Sent and more" }));
      save();
      await waitFor(() => expect(screen.queryByText("Save rule")).toBeNull());
      expect(current.calls.filter((c) => c.method === "PATCH").map((c) => c.body)).toEqual([{ label: "Sent" }, { label: "Sent and more" }]);
    });
  }

  // Nothing typed, or typing put back to what the form opened on: the DOM
  // reads both as untouched, and the drawer must still ask.
  const severity = () => [...screen.getByText("Save rule").closest("[role=dialog]")!.querySelectorAll("select")].find((x) => [...x.options].some((o) => o.value === "disaster"))!;
  let opened = "";
  const flip = () => {
    const s = severity();
    if (s.value !== "disaster") opened = s.value;
    const next = s.value === "disaster" ? opened : "disaster";
    fireEvent.focusIn(s);
    fireEvent.pointerDown(s);
    fireEvent.change(s, { target: { value: next } });
  };
  const LATE = {
    "a field typed back to what it opened on": { before: () => { fireEvent.focusIn(label()); type("Sent"); }, during: () => type("No picture on the display") },
    "a menu choice put back, with nothing typed": { before: () => flip(), during: () => flip() },
  };

  for (const [what, x] of Object.entries(LATE)) {
    it(`asks before closing over ${what} after the notice`, async () => {
      const h = heldEnd(() => rule({}));
      await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
      fireEvent.click(within(await blade()).getByText("Edit"));
      await waitFor(() => screen.getByText("Save rule"));
      current.set("PATCH /system-event-rules/{namespace}/{name}", h.route);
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

  it("says what was typed during a create was not saved", async () => {
    const h = heldEnd(() => rule({ name: "new-one" }));
    await mount();
    current.set("POST /system-event-rules", h.route);
    fireEvent.click(screen.getByText("New rule"));
    await current.settle();
    fireEvent.click(screen.getByRole("radio", { name: "On systems" }));
    await current.settle();
    fireEvent.input(screen.getByPlaceholderText("no-picture-main-display"), { target: { value: "new-one" } });
    fireEvent.input(screen.getByPlaceholderText('slot.display["power-state"] == "on"'), { target: { value: "a == 1" } });
    fireEvent.click(screen.getByText("Create rule").closest("button")!);
    await waitFor(() => expect(h.asked()).toBe(true));
    type("Typed late");
    h.end("accepted");
    await waitFor(() => expect(toastTitles()).toContain("new-one was created. What you typed after pressing Create was not saved."));
  });
});

describe("a system rule's preview and what was typed (#4459)", () => {
  const answered = () => ({ rule: "no-picture", owners_judged: 0, owners_total: 0, owner_cap: 200, truncated: false, owners: [] });

  async function inEditor() {
    await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByText("Save rule"));
    const section = within(screen.getByText("Save rule").closest("[role=dialog]") as HTMLElement).getByRole("region", { name: "Preview" });
    const button = () => within(section).getByRole("button", { name: "Preview" }) as HTMLButtonElement;
    const change = () => fireEvent.input(screen.getByPlaceholderText('slot.display["power-state"] == "on"'), { target: { value: "typed == 1" } });
    return { section, button, change };
  }

  for (const end of ENDS) {
    it(`shows nothing when the criteria changed before the answer, ${end}`, async () => {
      const h = heldEnd(answered);
      const { section, button, change } = await inEditor();
      current.set("POST /system-event-rules:preview", h.route);
      fireEvent.click(button());
      await waitFor(() => expect(h.asked()).toBe(true));
      change();
      flush();
      expect(button().disabled).toBe(false);
      h.end(end);
      await current.settle();
      expect(within(section).queryByTestId("preview-result")).toBeNull();
      expect(within(section).queryByRole("alert")).toBeNull();
    });
  }

  const newer = () => ({ system_event_rules: [rule({ version: 99, fire_criteria: { expr: "a == 2" } }), ...rules.slice(1)] });
  for (const where of ["editor", "blade"] as const) {
    async function opened() {
      let section: HTMLElement;
      if (where === "editor") section = (await inEditor()).section;
      else {
        await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
        section = within(await blade()).getByRole("region", { name: "Preview" });
      }
      await current.settle();
      const press = () => fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
      return { section, press };
    }

    it(`shows no answer in the ${where} about a rule the page is not showing`, async () => {
      const { section, press } = await opened();
      current.set("/system-event-rules", newer());
      press();
      await within(section).findByText("The rule changed while the preview ran. Press Preview again.");
      expect(within(section).queryByTestId("preview-result")).toBeNull();
    });

    it(`keeps the ${where}'s answer when only the rule's label changed`, async () => {
      const { section, press } = await opened();
      current.set("/system-event-rules", { system_event_rules: [rule({ version: 99, label: "Hotter" }), ...rules.slice(1)] });
      press();
      await within(section).findByTestId("preview-result");
      await revalidated(SYSTEM_EVENT_RULES_KEY);
      await current.settle();
      expect(within(section).queryByTestId("preview-result")).toBeTruthy();
    });

    it(`says why in the ${where} when the page reads a changed rule while the preview is out`, async () => {
      const h = heldEnd(answered);
      const { section, press } = await opened();
      current.set("POST /system-event-rules:preview", h.route);
      press();
      await waitFor(() => expect(h.asked()).toBe(true));
      current.set("/system-event-rules", newer());
      await revalidated(SYSTEM_EVENT_RULES_KEY);
      await current.settle();
      h.end("accepted");
      await current.settle();
      expect(within(section).queryByTestId("preview-result")).toBeNull();
      expect(within(section).getByText("The rule changed while the preview ran. Press Preview again.")).toBeTruthy();
    });
  }

  for (const where of ["editor", "blade"] as const) {
    it(`keeps the ${where}'s answer while the rules are read again`, async () => {
      let section: HTMLElement;
      if (where === "editor") section = (await inEditor()).section;
      else {
        await mount(admin, "/event-rules?open=system%3Alocal%2Fno-picture");
        section = within(await blade()).getByRole("region", { name: "Preview" });
      }
      fireEvent.click(within(section).getByRole("button", { name: "Preview" }));
      await within(section).findByTestId("preview-result");
      current.set("/system-event-rules", { system_event_rules: [rule({ firing: 9 }), ...rules.slice(1)] });
      await revalidated(SYSTEM_EVENT_RULES_KEY);
      await current.settle();
      expect(within(section).queryByTestId("preview-result")).toBeTruthy();
    });
  }
});

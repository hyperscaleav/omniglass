import { describe, it, expect, afterEach } from "vitest";
import { flush, screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import CorrelationRules from "./CorrelationRules";
import { uuidFor } from "../lib/testids";
import { type Me } from "../lib/auth";
import { copyDraft, createCorrelationBody, eventChoices, previewNewBody, updateCorrelationBody, correlationDraftFrom, type CorrelationPreview, type CorrelationRule } from "../lib/correlation_rules";
import { type EventRule } from "../lib/event_rules";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// Correlation rules (#3759): the list, its switches, the preview every change is
// made from, Copy, and what a read-only person is offered.
const at = "2026-12-30T00:00:00Z";
const admin: Me = { user: { id: uuidFor("u-root"), kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: uuidFor("u-view"), kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };

const shipped: CorrelationRule = {
  id: uuidFor("c-1"), name: "upstream-power-lost", label: "Upstream power lost", namespace: "builtin", official: true, enabled: true,
  event: [{ sample_key: "power-state" }], related_event: [{ sample_key: "ups-state", alarm_effect: "outage" }],
  relationship: { side: "upstream", protocols: ["ac_power"] }, time_limit: "10m0s", type: "caused_by", created_at: at, updated_at: at,
};
const own: CorrelationRule = {
  ...shipped, id: uuidFor("c-2"), name: "my-power", label: "My power rule", namespace: "local", official: false, enabled: false, copy_of: "upstream-power-lost",
};
const linked: CorrelationRule = {
  ...shipped, id: uuidFor("c-3"), name: "firmware", label: "Firmware beside power", namespace: "local", official: false, enabled: false,
  event: [{ sample_key: "power-state" }], related_event: [{ event_type: "firmware-changed" }], relationship: { side: "same_system" }, type: "related_to",
};
const eventRule = (sample_key: string, label: string): EventRule =>
  ({ id: uuidFor(label), name: label.toLowerCase().replaceAll(" ", "-"), label, namespace: "builtin", official: true, sample_key, severity: "high" }) as EventRule;

const outcome = (over: Partial<CorrelationPreview["open_alarms"]> = {}) => ({ evaluated: 3, not_saved: 0, grouped: 0, apart: 0, moved: 0, relinked: 0, alarms: [], ...over });
const answer = (over: Partial<CorrelationPreview> = {}): CorrelationPreview => ({
  enabled_now: false, enabled: true, tells_people: false,
  open_alarms: outcome(),
  closed_alarms: { ...outcome(), from: at, truncated: false, host_links_partial: false },
  ...over,
});

let current!: ReturnType<typeof serve>;

async function mount(me: Me = admin, over: Table = {}) {
  const server = serve({
    "/auth/me": me,
    "/severity-levels": { severity_levels: [] },
    "/metric-types": { metric_types: [] },
    "/property-types": { property_types: [] },
    "/event-types": { event_types: [] },
    "/correlation-rules": { correlation_rules: [shipped, own] },
    "/event-rules": { event_rules: [eventRule("power-state", "Power off"), eventRule("ups-state", "UPS on battery")] },
    ...over,
  });
  current = server;
  window.history.pushState({}, "", "/correlation-rules");
  renderRoutes([{ path: "/correlation-rules", component: () => <SignedIn><CorrelationRules /></SignedIn> }]);
  await server.settle();
  return server;
}

const dialog = () => screen.findByRole("alertdialog");

async function openBlade(label: string): Promise<HTMLElement> {
  fireEvent.click(screen.getAllByText(label)[0]!);
  const blade = await waitFor(() => {
    const el = document.querySelector("aside[data-blade]");
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await current.settle();
  return blade;
}

describe("CorrelationRules", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  it("names each event by its event rule, with the value small under it", async () => {
    await mount();
    expect(screen.getByText("Upstream power lost")).toBeTruthy();
    expect(screen.getAllByText("Power off").length).toBe(2);
    expect(screen.getAllByText("UPS on battery").length).toBe(2);
    expect(screen.getAllByText("power-state").length).toBe(2);
    expect(screen.getAllByText("AC power").length).toBe(2);
    expect(screen.getByText("If this happens")).toBeTruthy();
    expect(screen.queryByText("Upstream")).toBeNull();
  });

  it("previews before switching a rule, and changes nothing until confirmed", async () => {
    const server = await mount(admin, {
      "POST /correlation-rules:preview": answer({ enabled_now: true, enabled: false, open_alarms: outcome({ apart: 4, not_saved: 2 }), preview: "mark-1" }),
      "PATCH /correlation-rules/{namespace}/{name}": { ...shipped, enabled: false },
    });
    fireEvent.click(screen.getByRole("switch", { name: "Upstream power lost on" }));
    const box = await dialog();
    await server.settle();
    expect(within(box).getByTestId("count-apart").textContent).toContain("4 would come apart");
    expect(within(box).getByTestId("not-saved").textContent).toContain("2 not checked");
    expect(server.callsTo("PATCH", "/correlation-rules/builtin/upstream-power-lost").length).toBe(0);
    fireEvent.click(within(box).getByRole("button", { name: "Turn off" }));
    await server.settle();
    // The open alarms are left alone unless ticked.
    expect(server.callsTo("PATCH", "/correlation-rules/builtin/upstream-power-lost")[0]!.body).toEqual({ enabled: false });
  });

  it("includes the open alarms only when ticked, and sends the preview's mark", async () => {
    const server = await mount(admin, {
      "POST /correlation-rules:preview": answer({ enabled_now: true, enabled: false, open_alarms: outcome({ apart: 1 }), preview: "mark-2" }),
      "PATCH /correlation-rules/{namespace}/{name}": { ...shipped, enabled: false },
    });
    fireEvent.click(screen.getByRole("switch", { name: "Upstream power lost on" }));
    const box = await dialog();
    await server.settle();
    // The move list is empty here; the count alone offers the choice.
    fireEvent.click(within(box).getByRole("checkbox", { name: "Include the open alarms" }));
    fireEvent.click(within(box).getByRole("button", { name: "Turn off" }));
    await server.settle();
    expect(server.callsTo("PATCH", "/correlation-rules/builtin/upstream-power-lost")[0]!.body).toEqual({ enabled: false, include_open_alarms: true, preview: "mark-2" });
  });

  it("turns off the shipped original with its copy, ticked to begin with", async () => {
    const server = await mount(admin, {
      "POST /correlation-rules:preview": answer(),
      "PATCH /correlation-rules/{namespace}/{name}": { ...own, enabled: true },
    });
    fireEvent.click(screen.getByRole("switch", { name: "My power rule on" }));
    const box = await dialog();
    await server.settle();
    const tick = within(box).getByRole("checkbox", { name: /Turn off Upstream power lost too/ }) as HTMLInputElement;
    expect(tick.checked).toBe(true);
    expect(server.callsTo("POST", "/correlation-rules:preview")[0]!.body).toMatchObject({ enabled: true, turn_off_original: true });
    fireEvent.click(within(box).getByRole("button", { name: "Turn on" }));
    await server.settle();
    expect(server.callsTo("PATCH", "/correlation-rules/local/my-power")[0]!.body).toEqual({ enabled: true, turn_off_original: true });
  });

  it("keeps the dialog open and says why when the write is refused", async () => {
    const server = await mount(admin, {
      "POST /correlation-rules:preview": answer(),
      "PATCH /correlation-rules/{namespace}/{name}": () => reply({ status: 422, title: "Unprocessable Entity", detail: "the server said no" }, 422),
    });
    fireEvent.click(screen.getByRole("switch", { name: "My power rule on" }));
    const box = await dialog();
    await server.settle();
    fireEvent.click(within(box).getByRole("button", { name: "Turn on" }));
    await server.settle();
    expect(within(box).getByText(/the server said no/)).toBeTruthy();
  });

  it("names a value no event rule reads once", async () => {
    await mount(admin, { "/event-rules": { event_rules: [] } });
    // Two rules, each naming the value once for its event and once for its cause.
    expect(screen.getAllByText("power-state").length).toBe(2);
    expect(screen.getAllByText("ups-state").length).toBe(2);
  });

  it("names a component once when its cause stays under it", async () => {
    const end = { alarm_id: uuidFor("a-0"), component: "ups-1", component_id: uuidFor("cmp-ups") };
    const move = { alarm_id: uuidFor("a-1"), component: "display-1", component_id: uuidFor("cmp-d"), severity: "high", message: "Power off", change: "relinked" as const, from: end, to: end, already_told: false, raised_at: at };
    const server = await mount(admin, {
      "POST /correlation-rules:preview": answer({ enabled_now: true, enabled: false, open_alarms: outcome({ relinked: 1, alarms: [move] }) }),
    });
    fireEvent.click(screen.getByRole("switch", { name: "Upstream power lost on" }));
    const box = await dialog();
    await server.settle();
    expect(within(box).getAllByText("ups-1").length).toBe(1);
    expect(within(box).getByText("would get a new cause")).toBeTruthy();
  });

  it("lists every alarm a change moves, and says who is notified only where one comes apart", async () => {
    const end = { alarm_id: uuidFor("a-0"), component: "ups-1", component_id: uuidFor("cmp-ups") };
    const told = [{ personal: true, recipient: "ada", channel: "inbox" }];
    const move = (n: number, change: "grouped" | "apart", instance: string) => ({
      alarm_id: uuidFor(`m-${n}`), component: "display-1", component_id: uuidFor("cmp-d"), severity: "high", message: "Reachability lost", instance,
      change, ...(change === "grouped" ? { to: end } : { from: end }), told, already_told: true, raised_at: at,
    });
    const alarms = [move(1, "apart", "wss"), move(2, "grouped", "https"), ...[3, 4, 5, 6].map((n) => move(n, "grouped", `port-${n}`))];
    const server = await mount(admin, { "POST /correlation-rules:preview": answer({ enabled_now: true, enabled: false, open_alarms: outcome({ apart: 1, grouped: 7, alarms }) }) });
    fireEvent.click(screen.getByRole("switch", { name: "Upstream power lost on" }));
    const box = await dialog();
    await server.settle();
    expect(within(box).getAllByRole("listitem").length).toBe(3);
    const more = within(box).getByRole("button", { name: "Show 3 more" });
    expect(more.textContent).toBe("Show 3 more");
    fireEvent.click(more);
    flush();
    const rows = within(box).getAllByRole("listitem");
    expect(rows.length).toBe(6);
    expect(rows[0]!.textContent).toMatch(/Now: under ups-1.*After: on its own/);
    expect(rows[1]!.textContent).toMatch(/Now: on its own.*After: under ups-1/);
    expect(within(box).getByText("and 2 more")).toBeTruthy();
    expect(rows[0]!.textContent).toContain("Reachability lost on wss");
    expect(rows[0]!.textContent).toContain("Notifies ada");
    expect(rows[1]!.textContent).toContain("Reachability lost on https");
    expect(rows[1]!.textContent).not.toContain("Notifies");
    expect(rows[1]!.textContent).not.toContain("already told");
  });

  it("lists a Related to rule by its type, its events and where they sit", async () => {
    await mount(admin, { "/correlation-rules": { correlation_rules: [linked] } });
    expect(screen.getByText("Related to")).toBeTruthy();
    expect(screen.getByText("firmware-changed")).toBeTruthy();
    expect(screen.getByText("event type")).toBeTruthy();
    expect(screen.getByText("Same system")).toBeTruthy();
  });

  it("switches a Related to rule without claiming to know what it would link", async () => {
    const server = await mount(admin, {
      "/correlation-rules": { correlation_rules: [linked] },
      "PATCH /correlation-rules/{namespace}/{name}": { ...linked, enabled: true },
    });
    fireEvent.click(screen.getByRole("switch", { name: "Firmware beside power on" }));
    const box = await dialog();
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules:preview").length).toBe(0);
    expect(within(box).getByTestId("links-only").textContent).toContain("not previewed");
    expect(within(box).queryByText("No change")).toBeNull();
    fireEvent.click(within(box).getByRole("button", { name: "Turn on" }));
    await server.settle();
    expect(server.callsTo("PATCH", "/correlation-rules/local/firmware")[0]!.body).toEqual({ enabled: true });
  });

  it("offers a shipped rule Copy and no Edit or Delete", async () => {
    await mount();
    const blade = await openBlade("Upstream power lost");
    expect(within(blade).getByRole("button", { name: "Copy" })).toBeTruthy();
    expect(within(blade).queryByRole("button", { name: /Delete/ })).toBeNull();
    expect(within(blade).queryByRole("button", { name: /^Edit/ })).toBeNull();
  });

  it("deletes a rule of one's own only from the confirm", async () => {
    const server = await mount(admin, {
      "POST /correlation-rules:preview": answer({ enabled: false }),
      "DELETE /correlation-rules/{namespace}/{name}": () => reply({}, 200),
    });
    const blade = await openBlade("My power rule");
    fireEvent.click(within(blade).getByRole("button", { name: /Delete/ }));
    const box = await dialog();
    await server.settle();
    expect(server.callsTo("DELETE", "/correlation-rules/local/my-power").length).toBe(0);
    fireEvent.click(within(box).getByRole("button", { name: "Delete rule" }));
    await server.settle();
    expect(server.callsTo("DELETE", "/correlation-rules/local/my-power").length).toBe(1);
  });

  it("gives a read-only person the rules and no controls", async () => {
    await mount(viewer);
    expect(screen.getAllByText("Upstream power lost").length).toBeGreaterThan(0);
    expect(screen.queryAllByRole("switch").length).toBe(0);
    expect(screen.queryByText("New correlation rule")).toBeNull();
    const blade = await openBlade("My power rule");
    expect(within(blade).queryByRole("button", { name: /^(Delete|Edit|Copy)$/ })).toBeNull();
  });
});

// The form, told from the event that sets things off, driven as a person would.
describe("the new rule form", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  const levels = { severity_levels: [{ name: "high", health_effect: "outage" }] };
  const raised = (component: string, rule: string) => ({ id: uuidFor(`al-${component}`), component, component_id: uuidFor(component), raised_by_rule_id: uuidFor(rule), message: rule, active: true });
  const valid = { ok: true, result_type: "bool", diagnostics: [], bindings: [], builtins: [] };
  const move = (n: string) => ({ alarm_id: uuidFor(`al-${n}`), component: n, component_id: uuidFor(n), severity: "high", message: "Power off", change: "grouped" as const, to: { alarm_id: uuidFor("al-ups-1"), component: "ups-1", component_id: uuidFor("ups-1") }, already_told: false, raised_at: at });
  const rolls = answer({ open_alarms: outcome({ grouped: 2, alarms: [move("display-1"), move("codec-1")] }), preview: "mark-9" });
  const fleet: Table = {
    "/severity-levels": levels,
    "/components": { components: [] },
    "/products": { products: [] },
    "/component-types": { component_types: [] },
    "/event-types": { event_types: [{ name: "firmware-changed", label: "Firmware changed" }] },
    "/alarms": { alarms: [raised("ups-1", "UPS on battery"), raised("display-1", "Power off"), raised("codec-1", "Power off")] },
    "POST /expressions:validate": valid,
    "POST /correlation-rules:preview": rolls,
  };
  const made = { ...own, name: "made", enabled: false };

  const open = async (over: Table = {}, type: "Causes" | "Related to" | null = "Causes", me: Me = admin) => {
    const server = await mount(me, { ...fleet, ...over });
    fireEvent.click(screen.getByRole("button", { name: "New correlation rule" }));
    await server.settle();
    const form = screen.getByRole("dialog");
    if (type) fireEvent.click(within(form).getByRole("radio", { name: type }));
    await server.settle();
    const pick = async (name: string, option: string) => {
      const field = within(form).getByRole("combobox", { name });
      fireEvent.input(field, { target: { value: option } });
      fireEvent.click(await screen.findByRole("option", { name: new RegExp(`^${option}`) }));
      await server.settle();
    };
    const trigger = (event: string) => pick("Add an event that sets it off", event);
    const follow = (event: string) => pick("Add an event that follows", event);
    const relate = (word: string) => pick("Add a relationship", word);
    const fill = async () => {
      await trigger("UPS on battery");
      await relate("Power");
      await follow("Power off");
    };
    const said = () => within(form).getByTestId("correlation-picture").textContent!;
    const previewed = () => waitFor(() => expect(within(form).getByTestId("correlation-preview")).toBeTruthy(), { timeout: 3000 });
    return { server, form, trigger, follow, relate, fill, said, previewed };
  };

  it("asks for the type first, and shows the rest once it is picked", async () => {
    const { server, form } = await open({}, null);
    for (const name of ["Causes", "Related to"]) expect(within(form).getByRole("radio", { name })).not.toHaveProperty("checked", true);
    expect(within(form).queryByTestId("correlation-picture")).toBeNull();
    fireEvent.click(within(form).getByRole("button", { name: "Create and turn on" }));
    await server.settle();
    expect(form.textContent).toContain("Pick a type.");
    fireEvent.click(within(form).getByRole("radio", { name: "Causes" }));
    const picture = within(form).getByTestId("correlation-picture");
    // Top to bottom: type, trigger, conditions, what follows, the preview with the picture.
    const order = [within(form).getByRole("radio", { name: "Causes" }), ...["If this happens", "Under these conditions", "Then any of these roll up under it", "Preview"].map((name) => within(form).getByRole("region", { name }))];
    expect(order.at(-1)!.contains(picture)).toBe(true);
    for (let i = 1; i < order.length; i++) expect(order[i - 1]!.compareDocumentPosition(order[i]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(form.textContent).not.toMatch(/upstream|downstream/i);
  });

  it("says where each side is once the relationship is picked, and draws it from the preview", async () => {
    const { form, fill, said, previewed } = await open();
    expect(within(form).getByRole("region", { name: "If this happens" }).textContent).toContain("Pick the relationship first");
    await fill();
    await previewed();
    expect(within(form).getByRole("region", { name: "If this happens" }).textContent).toContain("on any power source");
    expect(within(form).getByRole("region", { name: "Then any of these roll up under it" }).textContent).toContain("on any device it powers");
    // One preview: the picture sits in it, above the count, and is not called an example.
    const section = within(form).getByRole("region", { name: "Preview" });
    const picture = within(section).getByTestId("correlation-picture");
    expect(picture.compareDocumentPosition(within(section).getByTestId("correlation-preview")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(section.textContent).not.toContain("Example");
    expect(said()).toContain("such as ups-1");
    expect(said()).toContain("Power within 10 minutes");
    expect(said()).toContain("ComponentPower off");
    expect(said()).not.toContain("display-1");
    expect(said()).toContain("Power off on any device it powers");
    expect(within(form).getByTestId("correlation-name").textContent).toBe("UPS on battery on a power source");
    // The API lists no connections fleet-wide, so nothing is said of which exist.
    expect(form.textContent).not.toMatch(/joined|Nothing in your fleet/);
    // Same system is for Related to.
    fireEvent.click(within(form).getByRole("button", { name: "Remove Power" }));
    fireEvent.input(within(form).getByRole("combobox", { name: "Add a relationship" }), { target: { value: "Same" } });
    expect(screen.queryByRole("option", { name: /^Same system/ })).toBeNull();
  });

  it("previews by itself, after a pause, and says what would roll up", async () => {
    const { server, form, trigger, relate, follow, previewed } = await open();
    await trigger("UPS on battery");
    await relate("Power");
    expect(within(form).queryByTestId("correlation-live-preview")).toBeNull();
    await follow("Power off");
    await previewed();
    expect(server.callsTo("POST", "/correlation-rules:preview").length).toBe(1);
    const preview = within(form).getByTestId("correlation-preview");
    expect(preview.textContent).toContain("2 would roll up");
    expect(preview.textContent).toContain("Under ups-1");
    expect((within(form).getByRole("checkbox", { name: "Include these 2 open alarms" }) as HTMLInputElement).checked).toBe(false);
  });

  it("asks for no preview without alarm:read, and says why", async () => {
    const perms = ["rule:read", "rule:create", "component:read", "event_rule:read", "event_type:read"];
    const { server, form, fill } = await open({}, "Causes", { ...viewer, permissions: perms, fleet_permissions: perms });
    await fill();
    await new Promise((r) => setTimeout(r, 900));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules:preview").length).toBe(0);
    expect(within(form).getByRole("region", { name: "Preview" }).textContent).toContain("You need to read alarms to preview this.");
  });

  it("says which other rule moves an alarm, and keeps it out of the picture", async () => {
    const through = { rule: "connected-component-down", rule_label: "Connected component down", cause: { alarm_id: uuidFor("al-display-1"), component: "display-1", component_id: uuidFor("display-1") } };
    const moves = [move("display-1"), { ...move("switch-1"), through }];
    const { form, fill, previewed } = await open({ "POST /correlation-rules:preview": answer({ open_alarms: outcome({ grouped: 2, alarms: moves }) }) });
    await fill();
    await previewed();
    expect(within(form).getByTestId("correlation-preview").textContent).toContain("caused by display-1 (Connected component down)");
    // The top box and one under it: the other rule's alarm is not drawn.
    expect(within(within(form).getByTestId("correlation-picture")).getAllByRole("img", { name: "in alarm" }).length).toBe(2);
  });

  it("draws labels, each device's own event, and which endpoint each row is", async () => {
    const moves = [
      { ...move("bar-1"), instance: "https", message: "Reachability lost" },
      { ...move("bar-1"), alarm_id: uuidFor("al-bar-1-wss"), instance: "wss", message: "Reachability lost" },
    ];
    const { form, fill, previewed, said } = await open({ "/components": { components: [{ id: uuidFor("bar-1"), name: "bar-1", label: "Video Bar" }] }, "POST /correlation-rules:preview": answer({ open_alarms: outcome({ grouped: 2, alarms: moves }) }) });
    await fill();
    await previewed();
    const rows = within(form).getByTestId("correlation-preview").textContent!;
    expect(rows).toContain("Video Bar Reachability lost, https");
    expect(rows).toContain("Video Bar Reachability lost, wss");
    // The boxes underneath say what kind of thing; the names stay in the list.
    expect(said()).toContain("ComponentReachability lost");
    expect(said()).not.toContain("Video Bar");
    expect(within(within(form).getByTestId("correlation-picture")).getAllByRole("img", { name: "in alarm" }).length).toBe(2);
  });

  it("says why nothing matches", async () => {
    const { form, fill, previewed } = await open({ "/alarms": { alarms: [] }, "POST /correlation-rules:preview": answer() });
    await fill();
    await previewed();
    expect(within(form).getByTestId("correlation-why").textContent).toBe("No open alarm matches yet.No open UPS on battery alarm.");
  });

  it("creates the rule and turns it on, leaving the open alarms alone", async () => {
    const { server, form, fill, previewed } = await open({
      "POST /correlation-rules": () => reply(made, 201),
      "PATCH /correlation-rules/{namespace}/{name}": { ...made, enabled: true },
    });
    await fill();
    await previewed();
    fireEvent.click(within(form).getByRole("button", { name: "Create and turn on" }));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules")[0]!.body).toEqual({
      name: "ups-on-battery-on-a-power-source", label: "UPS on battery on a power source", type: "caused_by", time_limit: "10m",
      related_event: [{ sample_key: "ups-state" }], event: [{ sample_key: "power-state" }],
      relationship: { side: "upstream", protocols: ["ac_power", "poe"] },
    });
    expect(server.callsTo("PATCH", "/correlation-rules/local/made")[0]!.body).toEqual({ enabled: true });
  });

  it("includes the open alarms only when ticked, with the preview's mark", async () => {
    const { server, form, fill, previewed } = await open({
      "POST /correlation-rules": () => reply(made, 201),
      "PATCH /correlation-rules/{namespace}/{name}": { ...made, enabled: true },
    });
    await fill();
    await previewed();
    fireEvent.click(within(form).getByRole("checkbox", { name: "Include these 2 open alarms" }));
    fireEvent.click(within(form).getByRole("button", { name: "Create and turn on" }));
    await server.settle();
    expect(server.callsTo("PATCH", "/correlation-rules/local/made")[0]!.body).toEqual({ enabled: true, include_open_alarms: true, preview: "mark-9" });
  });

  it("can create the rule and keep it off", async () => {
    const { server, form, fill } = await open({ "POST /correlation-rules": () => reply(made, 201) });
    await fill();
    fireEvent.click(within(form).getByRole("button", { name: "Create, keep off" }));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules").length).toBe(1);
    expect(server.callsTo("PATCH", "/correlation-rules/local/made").length).toBe(0);
  });

  it("asks for what is missing and writes nothing", async () => {
    const { server, form } = await open();
    fireEvent.click(within(form).getByRole("button", { name: "Create and turn on" }));
    await server.settle();
    expect(within(form).getAllByText("Pick at least one event.").length).toBe(2);
    expect(form.textContent).toContain("Pick a relationship.");
    expect(server.callsTo("POST", "/correlation-rules").length).toBe(0);
  });

  it("names the switch port one from the device down, and saves it that way round", async () => {
    const { server, form, trigger, follow } = await open({
      "/event-rules": { event_rules: [eventRule("link-state", "Port link down"), eventRule("ups-state", "UPS on battery")] },
      "POST /correlation-rules": () => reply(made, 201),
    });
    await trigger("UPS on battery");
    const field = within(form).getByRole("combobox", { name: "Add a relationship" });
    fireEvent.input(field, { target: { value: "Network" } });
    fireEvent.click((await screen.findAllByRole("option")).find((o) => o.textContent!.includes("the switch port it is plugged into"))!);
    await server.settle();
    await follow("Port link down");
    expect(within(form).getByRole("region", { name: "Then any of these roll up under it" }).textContent).toContain("on the switch port it is plugged into");
    expect(within(form).getByRole("region", { name: "If this happens" }).textContent).toContain("UPS on battery");
    fireEvent.click(within(form).getByRole("button", { name: "Create, keep off" }));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules")[0]!.body).toMatchObject({
      related_event: [{ sample_key: "ups-state", caused: true }],
      event: [{ sample_key: "link-state", same_port: true }],
      relationship: { side: "downstream", protocols: ["network"] },
    });
  });

  it("offers a Causes rule only events that open an alarm", async () => {
    const { form } = await open();
    fireEvent.input(within(form).getByRole("combobox", { name: "Add an event that sets it off" }), { target: { value: "Firmware" } });
    expect(screen.queryByRole("option", { name: /^Firmware changed/ })).toBeNull();
  });

  it("shows nothing of Causes on a Related to rule", async () => {
    const { form, fill, said } = await open({}, "Related to");
    await fill();
    expect(said() + within(form).getByRole("region", { name: "Then any of these are related" }).textContent).not.toMatch(/root alarm|caus|roll|Outage only/i);
    expect(form.textContent).toContain("No alarm rolls up or is held back. Links show once the rule is on.");
    expect(within(form).queryByTestId("correlation-live-preview")).toBeNull();
  });

  it("names the expression's words on each block while it is used, and asks again with and without it", async () => {
    const { server, form, fill, previewed } = await open({
      "POST /correlation-rules:preview": (req: { body: unknown }) =>
        (req.body as { when?: string }).when ? answer({ open_alarms: outcome({ grouped: 1, alarms: [move("display-1")] }) }) : rolls,
    });
    await fill();
    expect(form.textContent).not.toContain("In the expression:");
    expect(form.textContent).toContain("Example: only when its battery is nearly empty.");
    fireEvent.focusIn(await waitFor(() => within(form).getByRole("textbox", { name: /^Expression/ }), { timeout: 3000 }));
    expect(within(form).getByRole("region", { name: "If this happens" }).textContent).toContain("In the expression: related_event");
    expect(within(form).getByRole("region", { name: "Then any of these roll up under it" }).textContent).toContain("In the expression: event");
    await previewed();
    expect(server.callsTo("POST", "/correlation-rules:preview").length).toBe(1);
  });

  it("lists by name what the expression leaves out", async () => {
    const { form, previewed } = await (async () => {
      await mount(admin, {
        ...fleet,
        "/correlation-rules": { correlation_rules: [{ ...shipped, when: "event.product == related_event.product" }] },
        "POST /correlation-rules:preview": (req: { body: unknown }) =>
          (req.body as { when?: string }).when ? answer({ open_alarms: outcome({ grouped: 1, alarms: [move("display-1")] }) }) : rolls,
      });
      const blade = await openBlade("Upstream power lost");
      fireEvent.click(within(blade).getByRole("button", { name: "Copy" }));
      await current.settle();
      const form = screen.getByRole("dialog");
      return { form, previewed: () => waitFor(() => expect(within(form).getByTestId("correlation-preview")).toBeTruthy(), { timeout: 3000 }) };
    })();
    await previewed();
    expect(within(form).getByTestId("correlation-preview").textContent).toContain("1 left out");
    expect(within(form).getByTestId("correlation-left-out").textContent).toContain("codec-1");
    expect((within(form).getByRole("checkbox", { name: /Turn off Upstream power lost too/ }) as HTMLInputElement).checked).toBe(true);
  });

  it("says a shipped rule already does this", async () => {
    const { form, fill } = await open({
      "/correlation-rules": { correlation_rules: [{ ...shipped, related_event: [{ sample_key: "ups-state" }], relationship: { side: "upstream", protocols: ["ac_power", "poe"] } }] },
    });
    await fill();
    expect(within(form).getByTestId("correlation-twin").textContent).toContain("Upstream power lost already does this. It is on.");
  });

  it("does not call a rule for the outlet alone the same as one for all power", async () => {
    const { form, fill } = await open({
      "/correlation-rules": { correlation_rules: [{ ...shipped, related_event: [{ sample_key: "ups-state" }] }] },
    });
    await fill();
    expect(within(form).queryByTestId("correlation-twin")).toBeNull();
  });

  it("names an event no rule raises by its property's label in the list", async () => {
    await mount(admin, {
      "/property-types": { properties: [{ name: "signal-state", label: "Signal State", data_type: "string", official: true }] },
      "/correlation-rules": { correlation_rules: [{ ...shipped, event: [{ sample_key: "signal-state" }] }] },
    });
    expect(screen.getByText("Signal State")).toBeTruthy();
    expect(screen.getByText("signal-state")).toBeTruthy();
  });

  it("offers someone who cannot turn rules on only the keep-off create", async () => {
    const writer: Me = { ...admin, permissions: ["rule:read,create", "component:read"], fleet_permissions: ["rule:read,create", "component:read"] };
    const { form } = await open({}, "Causes", writer);
    expect(within(form).queryByRole("button", { name: "Create and turn on" })).toBeNull();
    expect(within(form).getByRole("button", { name: "Create, keep off" })).toBeTruthy();
  });

  it("shows a saved rule read-only, drawn as the form draws it", async () => {
    await mount(admin, { "/correlation-rules": { correlation_rules: [{ ...shipped, when: "event.product == related_event.product" }] } });
    const blade = await openBlade("Upstream power lost");
    expect(within(blade).getByRole("region", { name: "If this happens" }).textContent).toContain("UPS on battery");
    expect(within(blade).getByRole("region", { name: "Then any of these roll up under it" }).textContent).toContain("Power off");
    expect(within(blade).getByTestId("correlation-when").textContent).toBe("event.product == related_event.product");
    expect(within(blade).queryByRole("combobox")).toBeNull();
    expect(within(blade).queryByRole("button", { name: /^Remove/ })).toBeNull();
  });
});

describe("correlation rule drafts", () => {
  it("names a value by every event rule that raises an alarm on it", () => {
    const quiet = { ...eventRule("ups-state", "No severity"), severity: undefined } as unknown as EventRule;
    expect(eventChoices([eventRule("ups-state", "UPS on battery"), quiet])).toEqual([{ key: "ups-state", name: "UPS on battery" }]);
  });

  it("copies under a free name and keeps what it was copied from", () => {
    const d = copyDraft(shipped, ["upstream-power-lost", "upstream-power-lost-copy"]);
    expect(d.name).toBe("upstream-power-lost-copy-2");
    expect(createCorrelationBody(d)).toMatchObject({ copy_of: "upstream-power-lost", time_limit: "10m" });
    expect(previewNewBody(d)).not.toHaveProperty("name");
  });

  it("sends a change only for what changed", () => {
    const d = correlationDraftFrom(own);
    expect(updateCorrelationBody(d, own)).toEqual({});
    expect(updateCorrelationBody({ ...d, timeLimit: "1h" }, own)).toEqual({ time_limit: "1h" });
  });

  it("writes a Related to rule with an event type and no connection", () => {
    const body = createCorrelationBody(correlationDraftFrom(linked));
    expect(body).toMatchObject({ type: "related_to", relationship: { side: "same_system" } });
    expect(body.related_event).toEqual([{ event_type: "firmware-changed" }]);
    expect(body.relationship).toEqual({ side: "same_system" });
  });

  it("sends every part when the type changes", () => {
    const d = correlationDraftFrom(own);
    const change = updateCorrelationBody({ ...d, type: "related_to" }, own);
    expect(change).toMatchObject({ type: "related_to" });
    expect(change).toHaveProperty("event");
    expect(change).toHaveProperty("related_event");
    expect(change).toHaveProperty("relationship");
  });

  it("says caused and same port for a downstream rule", () => {
    const body = createCorrelationBody({ ...correlationDraftFrom(own), root: "lower" });
    expect(body.related_event).toMatchObject([{ caused: true }]);
    expect(body.event).toMatchObject([{ same_port: true }]);
  });
});

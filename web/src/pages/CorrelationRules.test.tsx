import { describe, it, expect, afterEach } from "vitest";
import { PICTURE_HINTS } from "../components/CorrelationPicture";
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
  relationship: { side: "upstream", protocols: ["power"] }, time_limit: "10m0s", type: "caused_by", created_at: at, updated_at: at,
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
    expect(screen.getAllByText("Upstream").length).toBe(2);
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

// The two-box form, driven as a person would.
describe("the new rule form", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  const levels = { severity_levels: [{ name: "high", health_effect: "outage" }] };
  const open = async (over: Table = {}, type: "Caused by" | "Related to" | null = "Caused by") => {
    const server = await mount(admin, {
      "/severity-levels": levels,
      "/event-types": { event_types: [{ name: "firmware-changed", label: "Firmware changed" }] },
      "POST /expressions:validate": { ok: true, result_type: "bool", diagnostics: [], bindings: [], builtins: [] },
      ...over,
    });
    fireEvent.click(screen.getByRole("button", { name: "New correlation rule" }));
    await server.settle();
    const form = screen.getByRole("dialog");
    if (type) fireEvent.click(within(form).getByRole("radio", { name: type }));
    await server.settle();
    const add = async (box: "upstream" | "downstream", event: string) => {
      const field = within(form).getByRole("combobox", { name: `Add an event to the ${box} box` });
      fireEvent.input(field, { target: { value: event } });
      fireEvent.click(await screen.findByRole("option", { name: new RegExp(`^${event}`) }));
      await server.settle();
    };
    return { server, form, add };
  };

  it("asks for the type first, and shows the rest once it is picked", async () => {
    const { server, form } = await open({}, null);
    for (const name of ["Caused by", "Related to"]) expect(within(form).getByRole("radio", { name })).not.toHaveProperty("checked", true);
    expect(within(form).queryByTestId("correlation-picture")).toBeNull();
    fireEvent.click(within(form).getByRole("button", { name: "Create rule" }));
    await server.settle();
    expect(form.textContent).toContain("Pick the type first.");
    fireEvent.click(within(form).getByRole("radio", { name: "Caused by" }));
    expect(within(form).getByRole("link", { name: "Help for Expression" }).getAttribute("href")).toContain("/concepts/rules/expressions/");
    const picture = within(form).getByTestId("correlation-picture");
    // The type stands above the picture.
    expect(within(form).getByRole("radio", { name: "Caused by" }).compareDocumentPosition(picture) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("calls what joins the boxes the relationship, and says a connection is one kind", async () => {
    const { form } = await open();
    const group = within(form).getByRole("group", { name: /^Relationship/ });
    expect(within(group).getByRole("checkbox", { name: "Host" })).toBeTruthy();
    expect(within(group).queryByRole("checkbox", { name: "Same system" })).toBeNull();
    expect(PICTURE_HINTS.relationship).toContain("A connection is one kind of relationship.");
  });

  it("gives an example a person can read, and says what it checks while the field is empty", async () => {
    const { form } = await open();
    await waitFor(() => expect(form.querySelector(".cm-placeholder")?.textContent).toBe('event.value["battery-charge"] < 0.1'));
    expect(form.textContent).toContain("The example checks that the battery was nearly empty.");
  });

  it("shows nothing of Caused by on a Related to rule", async () => {
    const { form, add } = await open({}, "Related to");
    await add("upstream", "Power off");
    await add("downstream", "UPS on battery");
    fireEvent.click(within(form).getByRole("checkbox", { name: "AC power" }));
    const picture = within(form).getByTestId("correlation-picture");
    const said = picture.textContent + within(form).getByTestId("correlation-sentence").textContent!;
    expect(said).not.toMatch(/root alarm|caused|causes|grouped|Outage only/i);
    expect(within(form).queryByRole("radiogroup", { name: "Root alarm" })).toBeNull();
  });

  it("empties the picker after a pick, keeps the focus on it, and draws each line's remove button", async () => {
    const { form, add } = await open();
    await add("upstream", "Power off");
    const field = within(form).getByRole("combobox", { name: "Add an event to the upstream box" });
    expect((field as HTMLInputElement).value).toBe("");
    await waitFor(() => expect(document.activeElement).toBe(within(form).getByRole("combobox", { name: "Add an event to the upstream box" })));
    expect(within(form).getByRole("button", { name: "Remove Power off" }).querySelector("svg")).not.toBeNull();
  });

  it("writes two events a side, says it back, and saves the lists", async () => {
    const { server, form, add } = await open({ "POST /correlation-rules": () => reply(own, 201) });
    await add("upstream", "UPS on battery");
    await add("upstream", "Power off");
    await add("downstream", "Power off");
    await add("downstream", "UPS on battery");
    fireEvent.click(within(form).getByRole("checkbox", { name: "AC power" }));
    expect(within(form).getByTestId("correlation-sentence").textContent).toBe(
      "UPS on battery or Power off on a power source is the root alarm. Power off or UPS on battery on a device it powers is grouped under it, when they are within 10 minutes.",
    );
    fireEvent.input(within(form).getByLabelText("Name", { exact: true }), { target: { value: "feed" } });
    fireEvent.click(within(form).getByRole("button", { name: "Create rule" }));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules")[0]!.body).toEqual({
      name: "feed", type: "caused_by", time_limit: "10m",
      related_event: [{ sample_key: "ups-state" }, { sample_key: "power-state" }],
      event: [{ sample_key: "power-state" }, { sample_key: "ups-state" }],
      relationship: { side: "upstream", protocols: ["ac_power"] },
    });
  });

  it("names the two the other way round when the root alarm is downstream", async () => {
    const { form, add } = await open();
    await add("upstream", "UPS on battery");
    await add("downstream", "Power off");
    fireEvent.click(within(form).getByRole("checkbox", { name: "AC power" }));
    expect(within(form).getByTestId("correlation-names").textContent).toBe("related_event is the upstream box, event the downstream box.");
    fireEvent.click(within(form).getByRole("radio", { name: "Downstream" }));
    expect(within(form).getByTestId("correlation-names").textContent).toBe("related_event is the downstream box, event the upstream box.");
    // Neither is about a port, so with the root downstream it could never match,
    // and the form does not say what such a rule would do.
    expect(within(form).getByTestId("correlation-problem").textContent).toContain("never match");
    expect(within(form).getByTestId("correlation-sentence").textContent).toBe("This rule would never match.");
  });

  it("calls out an event type in a Caused by rule, and offers Related to", async () => {
    const { form, add } = await open();
    await add("upstream", "Firmware changed");
    const problem = within(form).getByTestId("correlation-problem");
    expect(problem.textContent).toContain("raises no alarm");
    fireEvent.click(within(problem).getByRole("button", { name: "Use Related to" }));
    expect((within(form).getByRole("radio", { name: "Related to" }) as HTMLInputElement).checked).toBe(true);
    expect(within(form).queryByTestId("correlation-problem")).toBeNull();
  });

  it("previews with and without the expression, and shows what it leaves out", async () => {
    const server = await mount(admin, {
      "/correlation-rules": { correlation_rules: [{ ...shipped, when: "event.product == related_event.product" }] },
      "POST /expressions:validate": { ok: true, result_type: "bool", diagnostics: [], bindings: [], builtins: [] },
      "POST /correlation-rules:preview": (req: { body: unknown }) => answer({ open_alarms: outcome({ grouped: (req.body as { when?: string }).when ? 1 : 3 }) }),
    });
    const blade = await openBlade("Upstream power lost");
    fireEvent.click(within(blade).getByRole("button", { name: "Copy" }));
    await server.settle();
    const form = screen.getByRole("dialog");
    await waitFor(() => expect(within(form).getByTestId("expression-ok")).toBeTruthy());
    fireEvent.click(within(form).getByRole("button", { name: "Preview on your alarms" }));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules:preview").length).toBe(2);
    expect(within(form).getByTestId("correlation-preview").textContent).toContain("1 would group");
    expect(within(form).getByTestId("correlation-without").textContent).toContain("3 would group");
  });

  it("says in one line that an expression changes nothing", async () => {
    const server = await mount(admin, {
      "/correlation-rules": { correlation_rules: [{ ...shipped, when: "event.product == related_event.product" }] },
      "POST /expressions:validate": { ok: true, result_type: "bool", diagnostics: [], bindings: [], builtins: [] },
      "POST /correlation-rules:preview": answer({ open_alarms: outcome({ grouped: 2 }) }),
    });
    const blade = await openBlade("Upstream power lost");
    fireEvent.click(within(blade).getByRole("button", { name: "Copy" }));
    await server.settle();
    const form = screen.getByRole("dialog");
    await waitFor(() => expect(within(form).getByTestId("expression-ok")).toBeTruthy());
    fireEvent.click(within(form).getByRole("button", { name: "Preview on your alarms" }));
    await server.settle();
    expect(within(form).getByTestId("correlation-without").textContent).toBe("The expression changes nothing here.");
  });

  it("names an event no rule raises by its property's label in the list", async () => {
    await mount(admin, {
      "/property-types": { properties: [{ name: "signal-state", label: "Signal State", data_type: "string", official: true }] },
      "/correlation-rules": { correlation_rules: [{ ...shipped, event: [{ sample_key: "signal-state" }] }] },
    });
    expect(screen.getByText("Signal State")).toBeTruthy();
    expect(screen.getByText("signal-state")).toBeTruthy();
  });

  it("previews a rule with no name yet, and does not ask for one", async () => {
    const { server, form, add } = await open({ "POST /correlation-rules:preview": () => answer({}) });
    await add("upstream", "Power off");
    await add("downstream", "UPS on battery");
    fireEvent.click(within(form).getByRole("checkbox", { name: "AC power" }));
    fireEvent.click(within(form).getByRole("button", { name: "Preview on your alarms" }));
    await server.settle();
    expect(server.callsTo("POST", "/correlation-rules:preview").length).toBe(1);
    expect(form.textContent).not.toContain("Name it");
  });

  it("says which other rule moves an alarm the rule previewed doesn't name", async () => {
    const move = {
      alarm_id: "a-port", component: "sw-1", component_id: "c-sw", severity: "high", message: "Port link down", raised_at: at, change: "grouped",
      to: { alarm_id: "a-pdu", component: "pdu-1", component_id: "c-pdu" }, already_told: false,
      through: { rule: "connected-component-down", rule_label: "Connected component down", cause: { alarm_id: "a-bar", component: "video-bar-1", component_id: "c-bar" } },
    };
    const { server, form, add } = await open({ "POST /correlation-rules:preview": () => answer({ open_alarms: outcome({ grouped: 1, alarms: [move] as never }) }) });
    await add("upstream", "Power off");
    await add("downstream", "UPS on battery");
    fireEvent.click(within(form).getByRole("checkbox", { name: "AC power" }));
    fireEvent.click(within(form).getByRole("button", { name: "Preview on your alarms" }));
    await server.settle();
    expect(within(form).getByTestId("correlation-through").closest("li")!.textContent).toContain("Now: on its ownAfter: under pdu-1, caused by video-bar-1 (Connected component down)");
  });

  it("draws a shipped rule as the same two boxes, with nothing to press", async () => {
    await mount();
    const blade = await openBlade("Upstream power lost");
    const picture = within(blade).getByTestId("correlation-picture");
    expect(within(picture).getByRole("region", { name: "Upstream box" }).textContent).toContain("UPS on battery");
    expect(within(picture).getByRole("region", { name: "Downstream box" }).textContent).toContain("Power off");
    expect(within(picture).queryByRole("combobox")).toBeNull();
    expect(within(picture).queryByRole("checkbox")).toBeNull();
    expect(within(picture).queryByRole("button", { name: /^Remove/ })).toBeNull();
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

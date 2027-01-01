import { describe, it, expect, afterEach } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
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
  event: { sample_key: "power-state" }, related_event: { sample_key: "ups-state", alarm_effect: "outage" },
  relationship: { side: "upstream", protocols: ["power"] }, time_limit: "10m0s", type: "caused_by", created_at: at, updated_at: at,
};
const own: CorrelationRule = {
  ...shipped, id: uuidFor("c-2"), name: "my-power", label: "My power rule", namespace: "local", official: false, enabled: false, copy_of: "upstream-power-lost",
};
const linked: CorrelationRule = {
  ...shipped, id: uuidFor("c-3"), name: "firmware", label: "Firmware beside power", namespace: "local", official: false, enabled: false,
  event: { sample_key: "power-state" }, related_event: { event_type: "firmware-changed" }, relationship: { side: "same_system" }, type: "related_to",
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
    const rows = within(box).getAllByRole("listitem");
    expect(rows.length).toBe(6);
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
    expect(body).toMatchObject({ type: "related_to", related_event: { event_type: "firmware-changed" }, relationship: { side: "same_system" } });
    expect(body.related_event).toEqual({ event_type: "firmware-changed" });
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
    const body = createCorrelationBody({ ...correlationDraftFrom(own), side: "downstream" });
    expect(body.related_event).toMatchObject({ caused: true });
    expect(body.relationship).toMatchObject({ same_port: true });
  });
});

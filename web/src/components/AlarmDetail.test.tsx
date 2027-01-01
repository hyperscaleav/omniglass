import { afterEach, describe, expect, it } from "vitest";
import AlarmDetail, { alarmTitle } from "./AlarmDetail";
import type { Alarm } from "../lib/alarms";
import { cleanup, fireEvent, render, screen, waitFor } from "../testing/render";
import { serve, type Req } from "../testing/server";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { uuidFor } from "../lib/testids";

afterEach(cleanup);

const CID = "11111111-1111-4111-8111-111111111111";
const SID = "22222222-2222-4222-8222-222222222222";
const base = { severity: "high", message: "No route to host", raised_at: "2026-08-15T14:00:00Z", active: true, acknowledged: false };
const onComponent = { ...base, id: "al-1", owner_kind: "component", component: "bar-1", component_id: CID } as Alarm;
const onSystem = { ...base, id: "al-s", owner_kind: "system", component: "", component_id: "", system: "boardroom", system_id: SID, message: "No picture", severity: "warning" } as Alarm;

// The panel over a server that holds the records, with the page's stream in the
// test's hands.
async function mount(alarm: Alarm, records: { component?: object[]; system?: object[] } = {}, where?: string) {
  let stream: ReadableStreamDefaultController<Uint8Array> | undefined;
  const held = { component: records.component ?? [], system: records.system ?? [] };
  const server = serve({
    "/auth/me": { user: { id: "u-1", kind: "person" }, person: { username: "alice" }, permissions: [">"], grants: [] },
    "/severity-levels": { severity_levels: SEEDED_LEVELS },
    "/components/{name}/alarms": () => ({ alarms: held.component }),
    "/systems/{name}/alarms": () => ({ alarms: held.system }),
    "/components/{name}/alarms/{id}:timeline": { entries: [] },
    "/drivers": { drivers: [] },
    "/endpoints": { endpoints: [] },
    "POST /components/{name}/alarms/{id}:acknowledge": () => {
      held.component = held.component.map((a) => ({ ...a, acknowledged: true, acknowledged_by: "alice", acknowledged_at: "2026-08-15T15:00:00Z" }));
      return held.component[0];
    },
    "/views:watch": (_: Req) => new Response(new ReadableStream<Uint8Array>({ start: (c) => (stream = c) }), { status: 200, headers: { "content-type": "text/event-stream" } }),
  });
  render(() => <><h2>{alarmTitle(alarm)}</h2><AlarmDetail alarm={alarm} where={where} surface="t" /></>);
  await server.settle();
  const changed = async (topic: string) => {
    await waitFor(() => expect(stream).toBeDefined());
    stream!.enqueue(new TextEncoder().encode(`id: b.2\nevent: changed\ndata: ${JSON.stringify({ topic, kind: topic.split(":")[0], id: "x", op: "update", v: 1 })}\n\n`));
  };
  return { server, held, changed };
}

// value is what stands under a label.
const value = (label: string) => screen.getByText(label).parentElement!.textContent!.slice(label.length);

describe("an alarm in the side panel", () => {
  it("opens on what the row knew, and fills in the rule from the alarm's own record", async () => {
    await mount(onComponent, { component: [{ ...onComponent, raised_by_rule: "icmp-unreachable", raised_by_rule_kind: "event_rule" }] }, "Main Display");
    expect(screen.getByTestId("alarm-full-message").textContent).toBe("No route to host");
    expect(value("Component")).toBe("bar-1");
    expect(value("Slot")).toBe("Main Display");
    expect((await screen.findByRole("link", { name: "icmp-unreachable" })).getAttribute("href")).toContain("/event-rules?open=");
    expect(screen.queryByText("Cleared")).toBeNull();
  });

  it("names the components its rule read through, by the relationship each came through, linked when the reader may view them (#3739)", async () => {
    const PID = "33333333-3333-4333-8333-333333333333";
    const BID = "44444444-4444-4444-8444-444444444444";
    await mount({
      ...onComponent,
      managed_by: [{ name: "ucc-platform", label: "UCC Platform", id: PID }, { name: "hidden-platform", label: "Hidden Platform" }],
      scheduled_by: [{ name: "booking-calendar", label: "Booking Calendar", id: BID }],
    } as Alarm);
    const box = screen.getByTestId("alarm-managed-by");
    expect(screen.getByText("Managed by")).toBeTruthy();
    expect(box.querySelectorAll("a")).toHaveLength(1);
    expect(box.querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/components/${PID}$`));
    expect(box.textContent).toContain("Hidden Platform");
    expect(box.textContent).toContain("UCC Platform");
    expect(box.textContent).not.toContain("ucc-platform");
    expect(screen.getByText("Scheduled by")).toBeTruthy();
    expect(screen.getByTestId("alarm-scheduled-by").querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/components/${BID}$`));
  });

  it("underlines a location the reader may open, as every link here is, and leaves the others plain", async () => {
    await mount({ ...onComponent, above: [{ name: "hq", label: "HQ" }, { name: "floor-2", label: "Floor 2", id: uuidFor("floor-2") }] } as Alarm);
    const place = screen.getByTestId("alarm-location");
    const links = [...place.querySelectorAll("a")];
    expect(links.map((l) => l.textContent)).toEqual(["Floor 2"]);
    expect(links[0].classList.contains("link")).toBe(true);
  });

  it("keeps what the row knew when the record cannot be read", async () => {
    const { server } = await mount({ ...onComponent, above: [{ name: "hq", label: "HQ" }, { name: "floor-2", label: "Floor 2" }] } as Alarm);
    server.set("/components/{name}/alarms", () => new Response("{}", { status: 502 }));
    expect(value("Location")).toBe("HQ / Floor 2");
    expect(screen.getByTestId("alarm-full-message").textContent).toBe("No route to host");
  });

  it("says who acknowledged it once the reader does, without closing", async () => {
    await mount(onComponent, { component: [onComponent] });
    fireEvent.click(await screen.findByRole("button", { name: /^Acknowledge/ }));
    expect(await screen.findByText(/^by alice, /)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
  });

  it("drops a snooze and a cause the row knew once the alarm no longer has them, and keeps its place", async () => {
    const row = { ...onComponent, snoozed_until: "2099-01-01T00:00:00Z", snoozed_by: "bob", caused: true, above: [{ name: "hq", label: "HQ" }, { name: "floor-2", label: "Floor 2" }], systems: ["boardroom"] } as Alarm;
    await mount(row, { component: [onComponent] });
    expect(await screen.findByRole("button", { name: "Snooze No route to host" })).toBeTruthy();
    expect(screen.queryByText("Snoozed")).toBeNull();
    expect(screen.queryByTestId("alarm-root")).toBeNull();
    expect(value("Location")).toBe("HQ / Floor 2");
    expect(value("System")).toBe("boardroom");
  });

  it("says it cleared when it clears while it is open, and has nothing left to acknowledge", async () => {
    const { held, changed } = await mount(onComponent, { component: [onComponent] });
    expect(screen.getByRole("button", { name: /^Acknowledge/ })).toBeTruthy();
    held.component = [{ ...onComponent, active: false, cleared_at: "2026-08-15T14:05:00Z" }];
    await changed(`component:${CID}`);
    expect(await screen.findByText("Cleared")).toBeTruthy();
    expect(value("Lasted")).toBe("5m");
    expect(screen.queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
  });

  it("reads a system's alarm from its system: its slots, its cause, and no timeline", async () => {
    const cause = { id: "al-1", component: "bar-1", component_id: CID, message: "No route to host", raised_at: base.raised_at };
    const { server } = await mount(onSystem, { system: [{ ...onSystem, raised_by_rule: "no-picture", raised_by_rule_kind: "system_event_rule", slots: [{ slot: "display", component: "bar-1", component_id: CID }], caused: true, root_alarm: cause }] });
    expect(await screen.findByText("Raised by system rule")).toBeTruthy();
    expect(value("System")).toBe("boardroom");
    expect(value("Slots")).toContain("display");
    expect(screen.getByTestId("alarm-root").textContent).toMatch(/^No route to host on bar-1$/);
    expect(screen.getAllByRole("link", { name: "bar-1" }).map((l) => l.getAttribute("href"))).toEqual([`/components/${CID}`, `/components/${CID}`]);
    expect(screen.getByTestId("alarm-no-effect")).toBeTruthy();
    expect(server.calls.some((c) => c.path.includes("/components/"))).toBe(false);
  });

  it("names what fills each slot by its label, linked only when the reader may open it", async () => {
    const slots = [{ slot: "meetings", component: "ucc-1", component_label: "UCC Platform" }, { slot: "display", component: "bar-1", component_label: "Main Bar", component_id: CID }, { slot: "zone", system: "zone-a", system_id: SID }, { slot: "spare" }];
    await mount({ ...onSystem, slots } as Alarm);
    expect(value("Slots")).toBe("meetings (UCC Platform)display (Main Bar)zone (zone-a)spare");
    expect(screen.queryByRole("link", { name: "UCC Platform" })).toBeNull();
    expect(screen.getByRole("link", { name: "Main Bar" }).getAttribute("href")).toBe(`/components/${CID}`);
    expect(screen.getByRole("link", { name: "zone-a" }).getAttribute("href")).toBe(`/systems/${SID}`);
  });

  it("names a cause the reader may not open as plain text, with no link", async () => {
    await mount({ ...onComponent, caused: true, root_alarm: { component: "pdu-1", component_label: "Main PDU" } } as Alarm);
    expect(screen.getByTestId("alarm-root").textContent).toBe("an alarm on Main PDU");
    expect(screen.queryByRole("link", { name: /pdu-1/ })).toBeNull();
  });

  it("names the rule that grouped the alarm and the pair of events it matched", async () => {
    const pair = { event: { sample_key: "endpoint-reachable" }, related_event: { sample_key: "link-state" } };
    await mount({ ...onComponent, caused: true, cause: { component: "sw-1", rule: "switch-port-down", rule_label: "Switch port down", pair } } as Alarm);
    expect(value("Grouped by")).toBe("Switch port down: endpoint-reachable under link-state");
  });

  it("names the rule alone where no pair was kept, and nothing where no rule is left", async () => {
    await mount({ ...onComponent, caused: true, cause: { component: "sw-1", rule: "mine" } } as Alarm);
    expect(value("Grouped by")).toBe("mine");
    cleanup();
    await mount({ ...onComponent, caused: true, cause: { component: "sw-1" } } as Alarm);
    expect(screen.queryByText("Grouped by")).toBeNull();
  });

  it("says an alarm was caused by an upstream outage when no cause is named", async () => {
    await mount({ ...onComponent, caused: true } as Alarm);
    expect(screen.getByTestId("alarm-root").textContent).toBe("an upstream outage");
  });

  it("lists what a Related to rule linked it to, apart from its cause", async () => {
    const OID = "55555555-5555-4555-8555-555555555555";
    const related = [
      { rule: "firmware", rule_id: uuidFor("c-3"), rule_label: "Firmware beside power", event_id: "7", event_type: "firmware-changed", message: "firmware 2.1 installed", received_at: base.raised_at, component: "codec-1", component_label: "Codec", component_id: OID },
      { rule: "same-room", rule_id: uuidFor("c-4"), event_id: "9", event_type: "reachability-lost", message: "Display gone", received_at: base.raised_at, alarm_id: uuidFor("a-9"), severity: "high", system: "boardroom", system_id: SID },
    ];
    await mount(onComponent, { component: [{ ...onComponent, related }] });
    const box = await screen.findByTestId("related");
    expect(box.textContent).toContain("firmware 2.1 installed");
    expect(box.textContent).toContain("firmware-changed");
    expect(screen.getByRole("link", { name: "Codec" }).getAttribute("href")).toBe(`/components/${OID}`);
    expect(screen.getByRole("link", { name: "boardroom" }).getAttribute("href")).toBe(`/systems/${SID}`);
    expect(screen.getByRole("link", { name: "Display gone" }).getAttribute("href")).toContain(`open=${uuidFor("a-9")}`);
    expect(screen.queryByText("Caused by")).toBeNull();
    // Each rule by its label, linked; one since deleted by the name it had, unlinked.
    expect(screen.getByRole("link", { name: "Firmware beside power" }).getAttribute("href")).toContain(`correlation-rules?open=${uuidFor("c-3")}`);
    expect(box.textContent).toContain("through same-room");
    expect(screen.queryByRole("link", { name: "same-room" })).toBeNull();
  });

  // An end the reader may not open is its component's or system's name, and no more.
  it("names a related end the reader can't open as plain text", async () => {
    const related = [
      { hidden: true, component: "codec-9", component_label: "Boardroom codec" },
      { hidden: true, component: "pdu-9" },
      { hidden: true, system: "annex", system_label: "Annex" },
    ];
    await mount(onComponent, { component: [{ ...onComponent, related }] });
    const box = await screen.findByTestId("related");
    expect([...box.querySelectorAll("li")].map((li) => li.textContent)).toEqual(["an event on Boardroom codec", "an event on pdu-9", "an event on Annex"]);
    expect(box.querySelectorAll("a")).toHaveLength(0);
  });
});

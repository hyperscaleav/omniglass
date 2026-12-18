import { describe, it, expect, vi, afterEach } from "vitest";
import { createSignal } from "solid-js";
import { cleanup, fireEvent, render, screen, within } from "../testing/render";
import CommandItem from "./CommandItem";
import type { Command } from "../lib/commands";
import { type CommandTypeRow } from "../lib/command_types";
import { type ComponentKeyInstances } from "../lib/component_instances";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";
import { ago as agoMs, freezeClock } from "../testing/clock";

// A command as an item of an event list (#2929): one quiet line (when, what was
// asked, its outcome) that opens in place to its lifecycle and its detail,
// grouped as what was asked, how it settled and where it ran.

const comp = uuidFor("item-bar");
// The clock stands still (#3499), so every age and window below is exact.
freezeClock();
const at = (secondsAgo: number) => agoMs(secondsAgo * 1000);
const later = (seconds: number) => agoMs(-seconds * 1000);

function command(over: Partial<Command>): Command {
  return {
    id: 1,
    component: "videobar-1",
    component_id: comp,
    command_type: "set-volume",
    intended: 42 as unknown as Command["intended"],
    target_kind: "metric",
    target: "volume",
    status: "issued",
    phase: "queued",
    settle_mode: "reply",
    settle_window_seconds: 15,
    deadline: later(12),
    issued_at: at(3),
    endpoint: "wss",
    endpoint_id: uuidFor("item-ep"),
    outpost: "edge-hq",
    driver: "kestrel-ws",
    issuer: "dev",
    issuer_id: uuidFor("item-dev"),
    ...over,
  } as Command;
}

const settledReply = command({
  id: 3,
  status: "settled",
  phase: "settled",
  settled_by: "reply",
  reason: "the reply carried 40, the intended value",
  reply: '{"id":"a1","type":"result","value":40}',
  intended: 40 as unknown as Command["intended"],
  delivered_at: at(60),
  executed_at: at(59),
  settled_at: at(59),
  issued_at: at(61),
});

const catalog: CommandTypeRow[] = [
  { name: "set-volume", label: "Set Volume", settle_window_seconds: 15, target_metric_type: "volume", namespace: "builtin", official: true },
  {
    name: "set-outlet",
    label: "Set Outlet",
    settle_window_seconds: 90,
    target_property_type: "outlet-state",
    value_param: "state",
    instance_param: "outlet",
    value_map: { reboot: { intended: "on", through: "off", settle_after_seconds: 10 } },
    namespace: "builtin", official: true,
  },
];

async function mount(c: Command | (() => Command), opts: { instances?: ComponentKeyInstances[]; open?: boolean } = {}) {
  const server = serve({
    "/command-types": { command_types: catalog },
    "/components/{name}/instances": { keys: opts.instances ?? [] },
  });
  const [open, setOpen] = createSignal(opts.open ?? false);
  const get = typeof c === "function" ? c : () => c;
  render(() => <ol><CommandItem c={get()} now={Date.now()} open={open()} onToggle={() => setOpen(!open())} /></ol>);
  await server.settle();
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("CommandItem", () => {
  it("reads as one quiet line: when, what was asked, its outcome and why", async () => {
    await mount(settledReply);
    const row = screen.getByTestId("command-3");
    expect(within(row).queryByTestId("command-detail")).toBeNull();
    expect(row.textContent).toContain("set-volume");
    expect(row.textContent).toContain("to40");
    expect(within(row).getByTestId("command-phase").textContent).toBe("settled");
    expect(row.textContent).toContain("the reply carried 40, the intended value");
    // The line never wraps: nothing in it breaks onto a second line.
    expect(within(row).getByTestId("command-line").className).toContain("flex-nowrap");
    expect(within(row).getByTestId("command-line").className).not.toContain("flex-wrap");
  });

  it("reads a value-in-a-param command as what was asked, by its table's row noun", async () => {
    const sockets = {
      key: "outlet-state", lane: "property", data_type: "string", table: true, static: false,
      tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 604800, read_at: at(5) }],
      polls: [{ endpoint: "snmp", poll: "outlets", row: "socket" }],
      instances: [],
    } as unknown as ComponentKeyInstances;
    await mount(
      command({
        id: 7, command_type: "set-outlet", target_kind: "property", target: "outlet-state", instance: "1",
        params: { outlet: 1, state: "reboot" }, intended: "on" as unknown as Command["intended"],
        status: "settled", phase: "settled", settle_mode: "observation", settled_by: "observation",
        reason: "observed on, the intended value", settled_at: at(1),
      }),
      { instances: [sockets] },
    );
    const row = screen.getByTestId("command-7");
    expect(row.textContent).toContain("set-outletreboot, socket 1");
    expect(within(row).queryByText("to", { exact: true })).toBeNull();
    expect(row.textContent).toContain("observed on, the intended value");
  });

  it("counts a command in flight down in place of a reason", async () => {
    await mount(command({ id: 4, phase: "awaiting-reply", delivered_at: at(2) }));
    const row = screen.getByTestId("command-4");
    expect(within(row).getByTestId("command-phase").textContent).toBe("awaiting reply");
    expect(row.textContent).toMatch(/window closes in 12s/);
  });

  it("opens in place to the lifecycle, then the detail grouped as asked, settled and ran", async () => {
    await mount(settledReply);
    const row = screen.getByTestId("command-3");
    const toggle = within(row).getByRole("button", { name: "Details of set-volume command 3" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    const detail = within(row).getByTestId("command-detail");
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(toggle.getAttribute("aria-controls")).toBe(detail.id);

    const steps = within(detail).getByRole("list", { name: "The command's transitions" });
    const items = within(steps).getAllByRole("listitem");
    expect(items.map((li) => li.dataset.step)).toEqual(["issued", "delivered", "executed", "terminal"]);
    expect(items[1].textContent).toContain("Delivered to edge-hq");

    const groups = within(detail).getAllByRole("group").map((g) => g.getAttribute("aria-label"));
    expect(groups).toEqual(["What was asked", "How it settled", "Where it ran"]);
    const asked = within(detail).getByRole("group", { name: "What was asked" });
    expect(asked.textContent).toContain("Issued by");
    expect(asked.textContent).toContain("dev");
    const settled = within(detail).getByRole("group", { name: "How it settled" });
    expect(settled.textContent).toContain("Settles from");
    expect(within(settled).getByTestId("command-reply").textContent).toBe('{"id":"a1","type":"result","value":40}');
    const ran = within(detail).getByRole("group", { name: "Where it ran" });
    expect(ran.textContent).toContain("kestrel-ws");
    expect(ran.textContent).toContain("edge-hq");
    expect(ran.textContent).toContain("wss");
  });

  it("names the component a command was sent via, as a link to it", async () => {
    const id = uuidFor("item-platform");
    await mount(command({ id: 8, via: { relationship_type: "management", relationship_id: uuidFor("item-rel"), component: "hq-meeting-1", component_id: id } }), { open: true });
    const ran = within(screen.getByTestId("command-detail")).getByRole("group", { name: "Where it ran" });
    expect(ran.textContent).toContain("Sent via");
    expect(within(ran).getByRole("link", { name: "hq-meeting-1" }).getAttribute("href")).toContain(`/components/${id}`);
  });

  it("names the component a command was sent via by its label", async () => {
    const id = uuidFor("item-platform-l");
    await mount(command({ id: 10, via: { relationship_type: "power", relationship_id: uuidFor("item-rel-l"), component: "hq-power-1", label: "Power Conditioner", component_id: id } }), { open: true });
    const ran = within(screen.getByTestId("command-detail")).getByRole("group", { name: "Where it ran" });
    expect(within(ran).getByRole("link", { name: "Power Conditioner" }).getAttribute("href")).toContain(`/components/${id}`);
  });

  it("says a command was sent via a component the reader cannot see, and names none", async () => {
    await mount(command({ id: 9, endpoint: undefined, endpoint_id: undefined, outpost: undefined, driver: undefined, via: { relationship_type: "management", hidden: true } }), { open: true });
    const ran = within(screen.getByTestId("command-detail")).getByRole("group", { name: "Where it ran" });
    expect(ran.textContent).toContain("a component you cannot see");
    expect(within(ran).queryByRole("link")).toBeNull();
  });

  it("says nothing of via for a command the component took itself", async () => {
    await mount(settledReply, { open: true });
    expect(screen.getByTestId("command-detail").textContent).not.toContain("Sent via");
  });

  it("opens by the keyboard", async () => {
    await mount(settledReply);
    const toggle = screen.getByRole("button", { name: "Details of set-volume command 3" });
    toggle.focus();
    expect(document.activeElement).toBe(toggle);
    fireEvent.click(toggle);
    expect(screen.getByTestId("command-detail")).toBeTruthy();
  });

  it("words a value_map command's wait in its own terms on its phase tooltip", async () => {
    await mount(
      command({
        id: 9, command_type: "set-outlet", target_kind: "property", target: "outlet-state", instance: "1",
        params: { outlet: 1, state: "reboot" }, intended: "on" as unknown as Command["intended"],
        phase: "awaiting-observation", settle_mode: "observation", delivered_at: at(2),
      }),
    );
    fireEvent.keyDown(document.body, { key: "Tab" });
    within(screen.getByTestId("command-9")).getByRole("button", { name: /set-outlet: awaiting observation/ }).focus();
    expect(await screen.findByText("Waiting to see outlet 1 off, then on after 10 s before its settle window closes.")).toBeTruthy();
  });

  it("words a fire-and-forget command by its outpost's report and its delivery window", async () => {
    const issued = at(30);
    await mount(
      command({
        id: 12, command_type: "reboot", target_kind: undefined, target: undefined, intended: undefined,
        phase: "delivered", settle_mode: "none", settle_window_seconds: 0,
        issued_at: issued, deadline: new Date(new Date(issued).getTime() + 600_000).toISOString(), delivered_at: at(25),
      }),
      { open: true },
    );
    const detail = screen.getByTestId("command-detail");
    expect(detail.textContent).toContain("its outpost's report");
    expect(detail.textContent).not.toContain("nothing (it sets no value)");
    expect(detail.textContent).toContain("Delivery window10m");
    expect(detail.textContent).not.toMatch(/Window0s/);
  });

  it("tells a redelivered command's last delivery and how many times an outpost took it", async () => {
    const issued = Date.now() - 70_000;
    const iso = (ms: number) => new Date(issued + ms).toISOString();
    await mount(command({ id: 5, phase: "awaiting-reply", issued_at: iso(0), first_delivered_at: iso(2000), delivered_at: iso(62_000), delivery_count: 3 }), { open: true });
    const detail = screen.getByTestId("command-detail");
    const delivered = within(detail).getAllByRole("listitem").find((li) => li.dataset.step === "delivered")!;
    expect(delivered.textContent).toContain("+2.0s");
    expect(within(delivered).getByTestId("command-delivery-note").textContent).toBe("delivered 3 times, last +1m 2s");
  });

  it("shows an observation-settled command's sample, with no wire it never rode", async () => {
    await mount(
      command({
        id: 2, command_type: "set-input", target_kind: "property", target: "video-input", intended: "hdmi3" as unknown as Command["intended"],
        status: "settled", phase: "settled", settle_mode: "observation", settled_by: "observation", reason: "observed hdmi3, the intended value",
        observed: { value: "hdmi3" as unknown as Command["intended"], at: at(100) },
        endpoint: undefined, outpost: undefined, driver: undefined, issued_at: at(110), settled_at: at(100),
      }),
      { open: true },
    );
    const detail = screen.getByTestId("command-detail");
    expect(detail.textContent).toContain("Observed");
    expect(detail.textContent).toContain("hdmi3");
    expect(detail.textContent).not.toContain("Delivered");
    expect(within(detail).queryByTestId("command-reply")).toBeNull();
    // Nothing carried it, so there is no "Where it ran" group to read.
    expect(within(detail).queryByRole("group", { name: "Where it ran" })).toBeNull();
  });
});

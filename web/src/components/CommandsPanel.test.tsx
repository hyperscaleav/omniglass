import { describe, it, expect, vi, afterEach } from "vitest";
import { createEffect } from "solid-js";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route, useLocation } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import CommandsPanel from "./CommandsPanel";
import { Toaster } from "./ui/Toast";
import { componentCommandsKey, type Command } from "../lib/commands";
import { ENDPOINTS_KEY, type Endpoint } from "../lib/endpoints";
import { DRIVERS_KEY, type Driver } from "../lib/drivers";
import { COMMAND_TYPES_KEY, type CommandTypeRow } from "../lib/command_types";
import { PROPERTIES_KEY, type PropertyRow } from "../lib/properties";
import { METRICS_KEY, type MetricRow } from "../lib/metric_types";
import { ME_KEY, type Me } from "../lib/auth";
import { clearToasts } from "../lib/toast";
import { uuidFor } from "../lib/testids";
import { componentInstancesKey, type ComponentKeyInstances } from "../lib/component_instances";

// The commands panel (#1155): a component's commands, each where it stands
// (queued, delivered, awaiting its reply or observation, then settled, failed
// or timed out with why), a row opening in place to its arc and evidence, and
// the issue that raises a toast following the new command live. Rows are
// seeded into the query cache; the issue and the toast's read are faked.

const comp = uuidFor("cmd-bar");
const at = (secondsAgo: number) => new Date(Date.now() - secondsAgo * 1000).toISOString();
const later = (seconds: number) => new Date(Date.now() + seconds * 1000).toISOString();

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
    endpoint_id: uuidFor("cmd-ep"),
    outpost: "edge-hq",
    driver: "kestrel-ws",
    issuer: "dev",
    issuer_id: uuidFor("cmd-dev"),
    ...over,
  } as Command;
}

const rows: Command[] = [
  command({ id: 4, phase: "awaiting-reply", delivered_at: at(2) }),
  command({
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
  }),
  command({
    id: 2,
    command_type: "set-input",
    target_kind: "property",
    target: "video-input",
    intended: "hdmi3" as unknown as Command["intended"],
    status: "settled",
    phase: "settled",
    settle_mode: "observation",
    settled_by: "observation",
    reason: "observed hdmi3, the intended value",
    observed: { value: "hdmi3" as unknown as Command["intended"], at: at(100) },
    endpoint: undefined,
    outpost: undefined,
    driver: undefined,
    issued_at: at(110),
    settled_at: at(100),
  }),
  command({ id: 1, status: "timed-out", phase: "timed-out", settled_by: "window", reason: "queued for outpost edge-dark, which did not take it within its 15s settle window", issued_at: at(300), settled_at: at(285) }),
];

const operator: Me = { user: { id: "op", kind: "person" }, permissions: ["*:read", "command:issue"], grants: [] };
const viewer: Me = { user: { id: "vw", kind: "person" }, permissions: ["*:read"], grants: [] };

const endpoints = [{ id: uuidFor("cmd-ep"), name: "wss", transport: "wss", component_id: comp, driver: "kestrel-ws" }] as Endpoint[];
const drivers = [
  { id: uuidFor("cmd-drv"), name: "kestrel-ws", label: "Kestrel Control Socket", official: true, spec: { version: 1, transport: "wss", commands: [{ command_type: "set-volume", request: {} }] } },
] as Driver[];
const catalog: CommandTypeRow[] = [
  { name: "set-volume", label: "Set Volume", settle_window_seconds: 15, target_metric_type: "volume", namespace: "builtin", official: true },
  { name: "set-power", label: "Set Power", settle_window_seconds: 15, target_property_type: "power-state", namespace: "builtin", official: true },
  {
    name: "set-outlet",
    label: "Set Outlet",
    settle_window_seconds: 90,
    target_property_type: "outlet-state",
    value_param: "state",
    instance_param: "outlet",
    value_map: { reboot: { intended: "on", through: "off", settle_after_seconds: 10 } },
    namespace: "builtin", official: true,
    params_schema: { type: "object", required: ["outlet", "state"], properties: { outlet: { type: "integer", minimum: 1 }, state: { type: "string", enum: ["on", "off"] } } },
  },
];
const propertyTypes = [{ name: "power-state", data_type: "string", validation: { enum: ["on", "off", "standby"] }, namespace: "builtin", official: true }] as PropertyRow[];
const metricTypes = [{ name: "volume", data_type: "float", unit: "ratio", namespace: "builtin", official: true }] as MetricRow[];

function json(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

let where = "";
function Where() {
  const loc = useLocation();
  createEffect(() => {
    where = `${loc.pathname}${loc.search}`;
  });
  return null;
}

function mount(opts: { instances?: ComponentKeyInstances[]; me?: Me; rows?: Command[]; open?: number; endpoints?: Endpoint[]; drivers?: Driver[]; productDriver?: string; onAddEndpoint?: () => void } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], opts.me ?? operator);
  if (opts.rows !== undefined || !("rows" in opts)) qc.setQueryData([...componentCommandsKey(comp)], opts.rows ?? rows);
  qc.setQueryData([...ENDPOINTS_KEY], opts.endpoints ?? endpoints);
  qc.setQueryData([...DRIVERS_KEY], opts.drivers ?? drivers);
  qc.setQueryData([...COMMAND_TYPES_KEY], catalog);
  qc.setQueryData([...PROPERTIES_KEY], propertyTypes);
  qc.setQueryData([...METRICS_KEY], metricTypes);
  if (opts.instances) qc.setQueryData([...componentInstancesKey(comp, "outlet-state")], opts.instances);
  if (opts.instances) qc.setQueryData([...componentInstancesKey(comp)], opts.instances);
  window.history.pushState({}, "", `/web/components/${comp}?tab=activity`);
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web" root={(p) => <>{p.children}<Where /><Toaster /></>}>
        <Route path="/components/:id" component={() => <CommandsPanel component={comp} name="videobar-1" componentId={comp} open={opts.open} productDriver={opts.productDriver} onAddEndpoint={opts.onAddEndpoint} />} />
      </Router>
    </QueryClientProvider>
  ));
}

afterEach(() => {
  cleanup();
  clearToasts();
  vi.restoreAllMocks();
});

describe("CommandsPanel", () => {
  // The architect's ruling of 2026-11-30 on #2915: a reboot is read as what was
  // asked, "set-outlet reboot, outlet 1" by the table's row noun, never by its
  // intended value ("to on"), its settle reason unchanged; a plain command
  // still reads "to" its intended value.
  // The same ruling: a reboot waiting on its observation says, on its phase
  // pill's tooltip, the cycle it waits to see; a plain command keeps "reads".
  it("words a value_map command's wait in its own terms on its phase tooltip", async () => {
    mount({
      rows: [
        command({
          id: 9, command_type: "set-outlet", target_kind: "property", target: "outlet-state", instance: "1",
          params: { outlet: 1, state: "reboot" }, intended: "on" as unknown as Command["intended"],
          phase: "awaiting-observation", settle_mode: "observation", delivered_at: at(2),
        }),
        command({ id: 8, phase: "awaiting-observation", settle_mode: "observation", delivered_at: at(2) }),
      ],
    });
    fireEvent.keyDown(document.body, { key: "Tab" });
    within(screen.getByTestId("command-9")).getByRole("button", { name: /set-outlet: awaiting observation/ }).focus();
    expect(await screen.findByText("Waiting to see outlet 1 off, then on after 10 s before its settle window closes.")).toBeTruthy();
    within(screen.getByTestId("command-8")).getByRole("button", { name: /set-volume: awaiting observation/ }).focus();
    expect(await screen.findByText(/Waiting for an observation of volume that reads 42/)).toBeTruthy();
  });

  // #2975: a fire-and-forget command (settle_mode "none") sets no value and
  // has no settle window; its outpost's report settles it within a delivery
  // window that runs from its issue to its deadline.
  it("words a fire-and-forget command's card by its outpost's report and its delivery window", () => {
    const issued = at(30);
    mount({
      rows: [
        command({
          id: 12, command_type: "reboot", target_kind: undefined, target: undefined, intended: undefined,
          phase: "delivered", settle_mode: "none", settle_window_seconds: 0,
          issued_at: issued, deadline: new Date(new Date(issued).getTime() + 600_000).toISOString(), delivered_at: at(25),
        }),
      ],
    });
    fireEvent.click(screen.getByRole("button", { name: "Details of reboot command 12" }));
    const detail = within(screen.getByTestId("command-12")).getByTestId("command-detail");
    expect(detail.textContent).toContain("Settles from");
    expect(detail.textContent).toContain("its outpost's report");
    expect(detail.textContent).not.toContain("nothing (it sets no value)");
    expect(detail.textContent).toContain("Delivery window");
    expect(detail.textContent).toContain("Delivery window10m");
    expect(detail.textContent).not.toMatch(/Window0s/);
  });

  it("reads a command whose type carries its value in a param as what was asked", () => {
    const sockets: ComponentKeyInstances = {
      key: "outlet-state", lane: "property", data_type: "string", table: true, static: false,
      tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 604800, read_at: at(5) }],
      polls: [{ endpoint: "snmp", poll: "outlets", row: "socket" }],
      instances: [],
    } as unknown as ComponentKeyInstances;
    mount({
      instances: [sockets],
      rows: [
        command({
          id: 7, command_type: "set-outlet", target_kind: "property", target: "outlet-state", instance: "1",
          params: { outlet: 1, state: "reboot" }, intended: "on" as unknown as Command["intended"],
          status: "settled", phase: "settled", settle_mode: "observation", settled_by: "observation",
          reason: "observed on, the intended value", settled_at: at(1),
        }),
        command({ id: 6, status: "settled", phase: "settled", settled_by: "reply", reason: "the reply carried 42, the intended value", settled_at: at(10) }),
      ],
    });
    const reboot = screen.getByTestId("command-7");
    expect(reboot.textContent).toContain("set-outletreboot, socket 1");
    // Structural, not textContent: Solid joins sibling spans with no space, so
    // "to on" never appears in text even when both are drawn.
    expect(within(reboot).queryByText("to", { exact: true })).toBeNull();
    expect(within(reboot).queryByText("on", { exact: true })).toBeNull();
    expect(reboot.textContent).toContain("observed on, the intended value");
    fireEvent.click(within(reboot).getByRole("button", { name: "Details of set-outlet command 7" }));
    expect(within(reboot).getByTestId("command-asked").textContent).toContain("reboot, socket 1");
    expect(screen.getByTestId("command-6").textContent).toContain("set-volumeto42");
  });

  it("lists the history newest first, each command where it stands", () => {
    mount();
    const list = screen.getByRole("list", { name: "Commands issued to videobar-1" });
    const items = within(list).getAllByRole("listitem").filter((li) => li.dataset.testid?.startsWith("command-"));
    expect(items.map((li) => li.dataset.testid)).toEqual(["command-4", "command-3", "command-2", "command-1"]);
    expect(within(items[0]).getByTestId("command-phase").textContent).toBe("awaiting reply");
    expect(items[0].textContent).toMatch(/window closes in 1\ds/);
    expect(within(items[1]).getByTestId("command-phase").textContent).toBe("settled");
    expect(items[1].textContent).toContain("the reply carried 40, the intended value");
    expect(within(items[3]).getByTestId("command-phase").textContent).toBe("timed out");
    expect(items[3].textContent).toContain("edge-dark");
    expect(screen.getByTestId("commands-in-flight").textContent).toBe("1 in flight");
  });

  it("opens a command in place to its arc, its reply and what carried it", async () => {
    mount();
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
    expect(items[2].textContent).toContain("Answered");
    expect(items[3].textContent).toContain("Settled");
    expect(within(detail).getByTestId("command-reply").textContent).toBe('{"id":"a1","type":"result","value":40}');
    expect(detail.textContent).toContain("kestrel-ws");
    expect(detail.textContent).toContain("Issued by");
    expect(detail.textContent).toContain("dev");
  });

  it("tells a redelivered command's last delivery and how many times an outpost took it", () => {
    const issued = Date.now() - 70_000;
    const iso = (ms: number) => new Date(issued + ms).toISOString();
    mount({
      rows: [command({ id: 5, phase: "awaiting-reply", issued_at: iso(0), first_delivered_at: iso(2000), delivered_at: iso(62_000), delivery_count: 3 })],
    });
    fireEvent.click(within(screen.getByTestId("command-5")).getByRole("button", { name: /Details of set-volume command 5/ }));
    const detail = within(screen.getByTestId("command-5")).getByTestId("command-detail");
    const delivered = within(detail).getAllByRole("listitem").find((li) => li.dataset.step === "delivered")!;
    expect(delivered.textContent).toContain("+2.0s");
    expect(within(delivered).getByTestId("command-delivery-note").textContent).toBe("delivered 3 times, last +1m 2s");
  });

  it("shows an observation-settled command's sample, with no wire it never rode", () => {
    mount();
    fireEvent.click(within(screen.getByTestId("command-2")).getByRole("button", { name: /Details of set-input/ }));
    const detail = within(screen.getByTestId("command-2")).getByTestId("command-detail");
    expect(detail.textContent).toContain("Observed");
    expect(detail.textContent).toContain("hdmi3");
    expect(detail.textContent).not.toContain("Delivered");
    expect(within(detail).queryByTestId("command-reply")).toBeNull();
  });

  it("opens the command it is asked for", async () => {
    mount({ open: 1 });
    await waitFor(() => expect(within(screen.getByTestId("command-1")).getByTestId("command-detail")).toBeTruthy());
  });

  it("teaches an empty history, and why nothing can be issued where no driver binds a command", () => {
    mount({ rows: [] });
    expect(screen.getByTestId("commands-empty").textContent).toBe("No commands issued to this component yet.");
    cleanup();
    mount({ rows: [], endpoints: [] });
    expect(screen.getByTestId("commands-empty").textContent).toMatch(/none can reach it: no driver is attached to its endpoints/);
    expect(screen.queryByRole("button", { name: "Issue a command" })).toBeNull();
  });

  it("names the driver that binds nothing, the drivers that would, and offers the endpoint to add", () => {
    const added = vi.fn();
    const snmp = { id: uuidFor("snmp"), name: "snmp-v2c", label: "SNMP", official: true, spec: { version: 1, transport: "udp" } } as Driver;
    const lumen = { id: uuidFor("lumen"), name: "lumen-http", label: "Lumen", official: true, spec: { version: 1, transport: "https", commands: [{ command_type: "set-power", request: {} }] } } as Driver;
    mount({
      rows: [],
      endpoints: [{ id: uuidFor("e2"), name: "snmp", component_id: comp, driver: "snmp-v2c" } as Endpoint],
      drivers: [snmp, lumen, ...drivers],
      productDriver: "lumen-http",
      onAddEndpoint: added,
    });
    const empty = screen.getByTestId("commands-empty");
    expect(empty.textContent).toContain("its only driver (snmp-v2c) binds no command");
    expect(empty.textContent).toContain("Its product names lumen-http, which offers set-power");
    expect(empty.textContent).toContain("kestrel-ws (set-volume)");
    fireEvent.click(within(empty).getByRole("button", { name: "Add an endpoint" }));
    expect(added).toHaveBeenCalledTimes(1);
  });

  it("offers set-power's values as a select and an outlet, before any read of its table, as a number from 1", async () => {
    mount({ drivers: [{ ...drivers[0], spec: { version: 1, transport: "wss", commands: [{ command_type: "set-power", request: {} }, { command_type: "set-outlet", request: {} }] } } as Driver] });
    fireEvent.click(screen.getByRole("button", { name: "Issue a command" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Command"), { target: { value: "set-power" } });
    const value = (await within(dialog).findByLabelText("Value")) as HTMLSelectElement;
    expect(value.tagName).toBe("SELECT");
    expect([...value.options].map((o) => o.value).filter(Boolean)).toEqual(["on", "off", "standby"]);
    fireEvent.change(within(dialog).getByLabelText("Command"), { target: { value: "set-outlet" } });
    const outlet = await within(dialog).findByLabelText("Outlet");
    expect(within(dialog).queryByLabelText("Value")).toBeNull();
    fireEvent.change(within(dialog).getByLabelText("State"), { target: { value: "off" } });
    expect(outlet.tagName).toBe("INPUT");
    fireEvent.input(outlet, { target: { value: "0" } });
    expect(dialog.textContent).toContain("outside 1 or more");
    expect((within(dialog).getByRole("button", { name: "Issue" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.input(outlet, { target: { value: "9" } });
    expect((within(dialog).getByRole("button", { name: "Issue" }) as HTMLButtonElement).disabled).toBe(false);
  });

  // The architect's ruling of 2026-11-30 on #2910: an outlet is one of the
  // rows the PDU's outlet table holds, live then missing (marked), the field
  // named by the row noun, never a number in a fixed range.
  it("offers an outlet as the rows its table holds, a missing one marked", async () => {
    const outlets: ComponentKeyInstances = {
      key: "outlet-state", lane: "property", data_type: "string", table: true, static: false,
      tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 604800, read_at: at(5) }],
      polls: [{ endpoint: "snmp", poll: "outlets", row: "outlet" }],
      instances: [
        ...["1", "2", "5", "8"].map((i) => ({ instance: i, value: "on", ts: at(5), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" as "live" | "missing", table_endpoint: "snmp", table_poll: "outlets" })),
        { instance: "3", value: "off", ts: at(5), source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing", table_endpoint: "snmp", table_poll: "outlets" },
      ],
    };
    mount({ drivers: [{ ...drivers[0], spec: { version: 1, transport: "wss", commands: [{ command_type: "set-outlet", request: {} }] } } as Driver], instances: [outlets] });
    fireEvent.click(screen.getByRole("button", { name: "Issue a command" }));
    const dialog = await screen.findByRole("dialog");
    const outlet = (await within(dialog).findByLabelText("Outlet")) as HTMLSelectElement;
    await waitFor(() => expect(outlet.tagName).toBe("SELECT"));
    const select = within(dialog).getByLabelText("Outlet") as HTMLSelectElement;
    expect([...select.options].filter((o) => o.value).map((o) => o.textContent)).toEqual(["1", "2", "5", "8", "3 (missing)"]);
  });

  it("alerts a failed read and retries it", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async () => json({ title: "Internal Server Error", status: 500, detail: "read commands" }, 500));
    mount({ rows: undefined });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("read commands");
    const calls = fetchSpy.mock.calls.length;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(fetchSpy.mock.calls.length).toBeGreaterThan(calls));
  });

  it("offers the issue only to a caller who may issue, on a component a driver can reach", () => {
    mount({ me: viewer });
    expect(screen.queryByRole("button", { name: "Issue a command" })).toBeNull();
    cleanup();
    mount();
    expect(screen.getByRole("button", { name: "Issue a command" })).toBeTruthy();
  });

  it("issues a command, and its toast follows it live and opens its row", async () => {
    const issued = command({ id: 9, phase: "queued" });
    const settled = command({ id: 9, status: "settled", phase: "settled", settled_by: "reply", reason: "the reply carried 42, the intended value", settled_at: at(0) });
    const posted: unknown[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST" && req.url.endsWith(`/components/${comp}/commands:issue`)) {
        posted.push(await req.json());
        return json(issued);
      }
      if (req.url.includes(`/components/${comp}/commands/9`)) return json(settled);
      if (req.url.includes(`/components/${comp}/commands`)) return json({ component: "videobar-1", commands: [issued, ...rows] });
      throw new Error(`unexpected ${req.method} ${req.url}`);
    });
    mount();
    fireEvent.click(screen.getByRole("button", { name: "Issue a command" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("heading", { name: "Issue a command to videobar-1" })).toBeTruthy();
    const submit = within(dialog).getByRole("button", { name: "Issue" });
    expect((submit as HTMLButtonElement).disabled).toBe(true);
    fireEvent.input(within(dialog).getByLabelText("Value"), { target: { value: "loud" } });
    expect((submit as HTMLButtonElement).disabled).toBe(true);
    fireEvent.input(within(dialog).getByLabelText("Value"), { target: { value: "1.5" } });
    expect((submit as HTMLButtonElement).disabled).toBe(true);
    expect(dialog.textContent).toContain("outside 0 to 1 ratio");
    fireEvent.input(within(dialog).getByLabelText("Value"), { target: { value: "0.42" } });
    expect((submit as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(submit);
    await waitFor(() => expect(posted).toEqual([{ command_type: "set-volume", value: 0.42 }]));
    const toast = await screen.findByTestId("toast");
    expect(toast.textContent).toContain("set-volume issued to videobar-1");
    await waitFor(() => expect(within(toast).getByTestId("command-toast").textContent).toContain("settled"));
    expect(within(toast).getByTestId("command-toast").textContent).toContain("the reply carried 42");
    fireEvent.click(within(toast).getByRole("button", { name: "Open" }));
    await waitFor(() => expect(where).toBe(`/web/components/${comp}?tab=activity&command=9`));
    expect(screen.queryByTestId("toast")).toBeNull();
  });
});

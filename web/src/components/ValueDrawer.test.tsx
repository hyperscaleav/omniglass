import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "../testing/render";
import ValueDrawer, { type ValueDrawerProps } from "./ValueDrawer";
import { type Me } from "../lib/auth";
import { DEFAULT_RANGE } from "../lib/time_range";
import { keyRows, type TelemetryItem } from "../lib/telemetry";
import { forgetValueDrawer, type DrawerData, type Pt } from "../lib/value_drawer";
import type { ValueSpan } from "../lib/timeline_lanes";
import { axeViolations } from "../test-axe";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { idleWatch } from "../testing/idle_watch";
import { freezeClock, FROZEN_NOW } from "../testing/clock";

// The value drawer (#3095): its header, its chart on one shared cursor, its
// instances, and its history, newest first, fifty a page.

afterEach(cleanup);

const CID = "c-pdu";
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const NOW = FROZEN_NOW;
const FROM = NOW - 24 * 3600_000;
const MIN = 60_000;
const root: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const group = { id: "g", noun: "outlet", keys: [], rows: [], reads: [] };
const portGroup = { id: "p", noun: "port", keys: [], rows: [], reads: [] };

const item = (key: string, label: string, lane: "metric" | "property", instance: string, value: unknown, extra: Partial<TelemetryItem> = {}): TelemetryItem => ({
  id: `${key}@${instance}`, key, label, lane, instance, value, presence: "live", isDefault: false,
  observed: { at: new Date(NOW - 5000).toISOString(), exact: true }, ...extra,
});

const cpu = item("cpu-utilization", "CPU Utilization", "metric", "", 0.2, { unit: "ratio", origin: { kind: "polled", label: "polled", summary: "Read by the system poll of snmp." } });
const outlets = [item("outlet-state", "Outlet State", "property", "1", "on", { group }), item("outlet-state", "Outlet State", "property", "4", "on", { group })];
const errors = [item("port-errors", "Port Errors", "metric", "ge1", 2, { group: portGroup }), item("port-errors", "Port Errors", "metric", "ge3", 9, { group: portGroup })];

function data(points: Record<string, Pt[]>, spans: Record<string, ValueSpan[]> = {}): DrawerData {
  return { from: FROM, to: NOW, points: new Map(Object.entries(points)), spans: new Map(Object.entries(spans)) };
}

const iso = (t: number) => new Date(t).toISOString();

// The reads the drawer makes, answering what the drawer's data says: a metric's
// samples newest first, or a property's value carried in and its changes.
function reads(d: DrawerData) {
  const samples = [...d.points].flatMap(([instance, pts]) => pts.map((p) => ({ ts: iso(p.t), value: p.v, instance: instance || undefined, provenance: "polled" })));
  samples.sort((a, b) => Date.parse(b.ts) - Date.parse(a.ts));
  const property = [...d.spans].map(([instance, spans]) => ({
    instance: instance || undefined,
    carried_in: spans[0] && spans[0].from <= d.from ? spans[0].value : null,
    points: spans.filter((s) => s.from > d.from).map((s) => ({ ts: iso(s.from), value: s.value, provenance: "polled" })),
  }));
  return {
    "/auth/me": root,
    "/views:watch": idleWatch,
    "/components/{name}/metrics/{metric}/samples": { samples },
    "POST /views:run": { results: [{ property }] },
  };
}

async function mount(items: TelemetryItem[], focusInstance: string | undefined, d: DrawerData, over: Partial<ValueDrawerProps> = {}) {
  const server = serve(reads(d));
  const row = keyRows(items)[0];
  const focus = focusInstance === undefined ? (row.instances.length ? undefined : row.own) : row.instances.find((x) => x.instance === focusInstance);
  const props: ValueDrawerProps = {
    target: { row, focus }, owner: "components", id: CID, componentId: "uuid-pdu", range: DEFAULT_RANGE, now: NOW,
    colorOf: (_k, v) => ["off", "on"].indexOf(v), canAlarm: true, canViews: true, open: true, onClose: () => {}, onFocus: () => {}, onTimeline: () => {}, ...over,
  };
  // The lib holds a metric's samples between reads of one key, past an unmount;
  // each test starts with none held.
  forgetValueDrawer(props.owner, props.id, row.key, row.lane, props.range);
  // The lib holds the samples a metric read walked, by its key, between reads:
  // a test starts from a drawer that has read nothing.
  forgetValueDrawer(props.owner, props.id, row.key, row.lane, props.range);
  window.history.pushState({}, "", "/web/components/c-pdu");
  render(() => <SignedIn><ValueDrawer {...props} /></SignedIn>, { base: "/web" });
  await server.settle();
  return props;
}

const samples = (n: number, every = MIN) => Array.from({ length: n }, (_, i) => ({ t: FROM + (i + 1) * every, v: (i % 10) / 100 }));

describe("the header", () => {
  it("titles the drawer once with its kind and unit, and reads the value now, when it was observed and where it came from", async () => {
    await mount([cpu], undefined, data({ "": samples(3) }));
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("CPU Utilization");
    expect(within(dlg).getAllByText("CPU Utilization")).toHaveLength(1);
    expect(within(dlg).getByTestId("value-drawer-unit").textContent).toBe("%");
    expect(within(dlg).getByTestId("drawer-value").textContent).toContain("20%");
    expect(within(dlg).getByText(/Last observed/)).toBeInTheDocument();
    expect(within(dlg).getByTestId("drawer-source").textContent).toBe("Read by the system poll of snmp.");
    expect(within(dlg).getByRole("button", { name: "Alarm on this" })).toBeInTheDocument();
    expect(within(dlg).getByRole("button", { name: "Show on Timeline" })).toBeInTheDocument();
  });

  it("links the managing component a value came through in the sentence of where it came from (#3739)", async () => {
    const id = "00000000-0000-4000-8000-0000000000aa";
    const relayed = item("platform-state", "Platform State", "property", "", "online", { origin: { kind: "polled", label: "x", summary: "Read by ucc-rooms' devices poll. Managed by hq-meeting-1, which reports on this as one of its records.", managed_by: { name: "hq-meeting-1", id } } });
    await mount([relayed], undefined, data({ "": samples(3) }));
    const dlg = await screen.findByRole("dialog");
    const a = within(dlg).getByTestId("value-origin-upstream");
    expect(a.textContent).toBe("hq-meeting-1");
    expect(a.getAttribute("href")).toMatch(new RegExp(`/components/${id}$`));
  });

  it("marks a contract default with its tag and a stale value with its warning age", async () => {
    const stale = item("uptime", "Uptime", "metric", "", 3600, { unit: "s", intervalMs: 30_000, observed: { at: new Date(NOW - 600_000).toISOString(), exact: true } });
    await mount([stale], undefined, data({ "": samples(2) }));
    expect(await screen.findByTestId("stale-marker")).toBeInTheDocument();
    cleanup();
    await mount([item("model", "Model", "property", "", "SW-8", { isDefault: true })], undefined, data({}, { "": [{ value: "SW-8", from: FROM, to: NOW }] }));
    expect(await screen.findByTestId("default-tag")).toBeInTheDocument();
  });

  it("leaves Alarm on this out where the viewer may not create a rule", async () => {
    await mount([cpu], undefined, data({ "": samples(3) }), { canAlarm: false });
    await screen.findByRole("dialog");
    expect(screen.queryByRole("button", { name: "Alarm on this" })).toBeNull();
  });

  it("hands Show on Timeline to the page", async () => {
    const onTimeline = vi.fn();
    await mount([cpu], undefined, data({ "": samples(3) }), { onTimeline });
    fireEvent.click(await screen.findByRole("button", { name: "Show on Timeline" }));
    expect(onTimeline).toHaveBeenCalled();
  });
});

describe("a metric", () => {
  it("draws its samples on a nice-step axis with min, average and max", async () => {
    await mount([cpu], undefined, data({ "": samples(3) }));
    await screen.findByTestId("plot-lines");
    expect(screen.getAllByTestId("plot-y-tick").map((t) => t.textContent)).toEqual(["0%", "0.5%", "1%", "1.5%", "2%"]);
    expect(screen.getByTestId("drawer-stats").textContent).toMatch(/^min 0% · avg 1% · max 2% · 3 samples$/);
  });

  it("lists its history newest first with each change, fifty a page", async () => {
    await mount([cpu], undefined, data({ "": samples(120) }));
    const table = await screen.findByTestId("drawer-history");
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Time", "Value", "Change"]);
    let rows = within(table).getAllByTestId("history-row");
    expect(rows).toHaveLength(50);
    // Sample 120 (value 9%) then 119 (8%): newest first, change +1%.
    expect(within(rows[0]).getAllByRole("cell").map((c) => c.textContent).slice(1)).toEqual(["9%", "+1%"]);
    expect(within(rows[1]).getAllByRole("cell").map((c) => c.textContent).slice(1)).toEqual(["8%", "+1%"]);
    fireEvent.click(screen.getByRole("button", { name: "Show 50 more of 120" }));
    rows = within(table).getAllByTestId("history-row");
    expect(rows).toHaveLength(100);
    fireEvent.click(screen.getByRole("button", { name: "Show 20 more of 120" }));
    expect(within(table).getAllByTestId("history-row")).toHaveLength(120);
    expect(screen.queryByRole("button", { name: /more of/ })).toBeNull();
  });

  it("says a range with no samples has none", async () => {
    await mount([cpu], undefined, data({}));
    expect((await screen.findByTestId("drawer-empty")).textContent).toBe("No samples in this range.");
  });
});

describe("a metric with instances", () => {
  const d = () => data({ ge1: samples(3), ge3: samples(3, 2 * MIN) });

  it("draws the range across its instances, or each one's line, by a two-state control", async () => {
    await mount(errors, undefined, d());
    await screen.findByTestId("plot-lines");
    expect(screen.getByTestId("plot-band")).toBeInTheDocument();
    const each = within(screen.getByTestId("drawer-each")).getByRole("radio", { name: "Each" });
    expect(within(screen.getByTestId("drawer-each")).getByRole("radio", { name: "Range" })).toBeChecked();
    fireEvent.click(each);
    expect(await screen.findByTestId("plot-line-ge1")).toBeInTheDocument();
    expect(screen.getByTestId("plot-line-ge3")).toBeInTheDocument();
    expect(screen.queryByTestId("plot-band")).toBeNull();
  });

  it("leads with an instance table, then the history across every instance", async () => {
    await mount(errors, undefined, d());
    const inst = await screen.findByTestId("drawer-instances");
    const history = screen.getByTestId("drawer-history");
    expect(inst.compareDocumentPosition(history) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(inst).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Port", "Value", "Last observed", "Trend"]);
    expect(within(history).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Time", "Port", "Value", "Change"]);
  });

  it("highlights an instance in the chart when its table row is pointed at, and in the table when its line is", async () => {
    await mount(errors, undefined, d());
    fireEvent.click(within(await screen.findByTestId("drawer-each")).getByRole("radio", { name: "Each" }));
    fireEvent.mouseEnter(screen.getByTestId("drawer-instance-ge3"));
    expect((await screen.findByTestId("plot-line-ge1")).dataset.dim).toBe("true");
    expect(screen.getByTestId("plot-line-ge3").dataset.dim).toBe("false");
    fireEvent.mouseLeave(screen.getByTestId("drawer-instance-ge3"));
    fireEvent.pointerEnter(screen.getByTestId("plot-line-ge1"));
    expect(screen.getByTestId("drawer-instance-ge3").dataset.dim).toBe("true");
    expect(screen.getByTestId("drawer-instance-ge1").dataset.dim).toBe("false");
  });

  it("focuses the drawer on an instance chosen in its table", async () => {
    const onFocus = vi.fn();
    await mount(errors, undefined, d(), { onFocus });
    fireEvent.click(await screen.findByRole("button", { name: "Open Port ge3" }));
    expect(onFocus).toHaveBeenCalledWith("ge3");
  });
});

describe("a property with instances", () => {
  const d = () =>
    data({}, {
      "1": [{ value: "on", from: FROM, to: NOW }],
      "4": [{ value: "off", from: FROM, to: NOW - 3 * MIN }, { value: "on", from: NOW - 3 * MIN, to: NOW }],
    });

  it("draws an All row and one swimlane per instance, and a legend of the time each value held", async () => {
    await mount(outlets, undefined, d());
    await screen.findByTestId("plot-lanes");
    expect(screen.getAllByTestId("plot-lane-label").map((l) => l.textContent)).toEqual(["Outlet 1", "Outlet 4"]);
    const legend = screen.getByTestId("drawer-legend");
    expect(legend.textContent).toMatch(/off.*in all/);
    expect(legend.textContent).toMatch(/on.*in all/);
  });

  it("clears the cursor on Escape and keeps the drawer open; the next Escape closes it", async () => {
    const onClose = vi.fn();
    await mount(outlets, undefined, d(), { onClose });
    const plot = await screen.findByTestId("plot-lanes");
    plot.focus();
    fireEvent.keyDown(plot, { key: "ArrowRight" });
    // The key comes back up, as it does on a keyboard: Kobalte 2's Escape
    // shortcut reads Escape pressed while another key is held as another chord.
    fireEvent.keyUp(plot, { key: "ArrowRight" });
    expect(screen.getByTestId("plot-cursor")).toBeInTheDocument();
    fireEvent.keyDown(plot, { key: "Escape" });
    expect(screen.queryByTestId("plot-cursor")).toBeNull();
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.keyDown(plot, { key: "Escape" });
    expect(onClose).toHaveBeenCalled();
  });

  it("snaps the cursor to a transition and names it", async () => {
    await mount(outlets, undefined, d());
    fireEvent.keyDown(await screen.findByTestId("plot-lanes"), { key: "ArrowRight" });
    expect(screen.getByTestId("plot-cursor-label").textContent).toMatch(/ · Outlet 4: off → on$/);
  });

  it("lists every transition newest first: time, outlet, from, to and held for", async () => {
    await mount(outlets, undefined, d());
    const table = await screen.findByTestId("drawer-history");
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Time", "Outlet", "From", "To", "Held for"]);
    const first = within(table).getAllByTestId("history-row")[0];
    expect(within(first).getAllByRole("cell").map((c) => c.textContent).slice(1)).toEqual(["4", "off", "on", "3 min"]);
    // Each outlet's first stretch was carried in from before the range: no change then.
    const rows = within(table).getAllByTestId("history-row");
    expect(within(rows[0]).getAllByRole("cell")[0].textContent).not.toBe("range start");
    expect(within(rows[1]).getAllByRole("cell")[0].textContent).toBe("range start");
  });

  it("says a viewer without view:read cannot read a property's changes, rather than failing a read", async () => {
    await mount(outlets, undefined, d(), { canViews: false });
    expect((await screen.findByTestId("drawer-no-views")).textContent).toContain("view:read");
    expect(screen.queryByTestId("plot-lanes")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByTestId("drawer-history")).toBeNull();
  });

  it("goes back to every outlet from one", async () => {
    const onFocus = vi.fn();
    await mount(outlets, "4", d(), { onFocus });
    expect((await screen.findByTestId("value-drawer-title")).textContent).toBe("Outlet State, Outlet 4");
    expect(screen.getByTestId("plot-strip")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "All outlets" }));
    expect(onFocus).toHaveBeenCalledWith(undefined);
  });
});

it("is clean under axe", async () => {
  await mount(errors, undefined, data({ ge1: samples(3), ge3: samples(3) }));
  const dlg = await screen.findByRole("dialog");
  expect(await axeViolations(dlg)).toEqual([]);
});

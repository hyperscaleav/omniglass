import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, renderRoutes, screen, waitFor, within } from "../testing/render";
import { useLocation } from "@solidjs/router";
import TelemetryTab from "./TelemetryTab";
import { type Me } from "../lib/auth";
import { type ComponentInstance, type ComponentKeyInstances } from "../lib/component_instances";
import type { ProbeRow } from "../lib/component_leaf";
import type { DetailHost } from "../lib/tabstate";
import { answerConfirms, resetAnswers } from "../lib/confirm.testkit";
import { axeViolations } from "../test-axe";
import { uuidFor } from "../lib/testids";
import { DEFAULT_RANGE } from "../lib/time_range";
import { seriesId } from "../lib/telemetry_trends";
import { STEADY_TONE, stateTone } from "../lib/state_palette";
import type { ChartBucket } from "../lib/chart";
import type { ValueSpan } from "../lib/timeline_lanes";
import { serve, type Req, type Server, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { idleWatch } from "../testing/idle_watch";
import { revalidated } from "../lib/read";
import { ago, freezeClock, FROZEN_NOW } from "../testing/clock";

// The console is served under /web, and its links carry it (withBase reads BASE_URL once, when it loads).
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

// The Telemetry tab (#3093): every value of a component in one list,
// grouped by key, instance, kind or not at all, its ⋯ menu offering only
// what the viewer may do. These replace the retired Vitals, instance table
// and Overview metrics grid tests: each behavior those pinned (a probe's
// state, a contract default, a ratio as a percent, a table's noun, a missing
// row and its remove, Alarm on this) is pinned here on the list.

const CID = "c-switch";
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const iso = (secondsAgo: number) => ago(secondsAgo * 1000);
const root: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const noViews: Me = { user: { id: "u-nv", kind: "person" }, person: { username: "nv" }, permissions: ["component:read", "driver:read", "property:read", "rule:create"], fleet_permissions: ["rule:create"], grants: [] };
const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "viewer" }, permissions: ["component:read", "driver:read"], grants: [] };

const cell = (instance: string, value: unknown, extra: Partial<ComponentInstance> = {}): ComponentInstance => ({
  instance, value, ts: iso(5), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(5), ...extra,
});
const tkey = (key: string, label: string, lane: "metric" | "property", poll: string, row: string, instances: ComponentInstance[], unit?: string): ComponentKeyInstances => ({
  key, label, lane, unit, data_type: lane === "metric" ? "float" : "string", table: true, static: false, tables: [], polls: [{ endpoint: "snmp", poll, row }], instances,
});
const probe: ProbeRow = { key: "snmp:icmp-reachable", check: "icmp-reachable", label: "Ping Answers", word: "answers", up: true, ts: iso(30), endpoint: "snmp" };

const properties = () => [
  { property_type_name: "firmware", label: "Firmware", value: "2.4.1", is_set: false, from_contract: true, observed_at: iso(20), value_origin: { kind: "polled", label: "polled", summary: "Read by the system poll of snmp." } },
  { property_type_name: "model-number", label: "Model Number", value: "SW-8", is_set: false, from_contract: true, value_origin: { kind: "default", label: "default", summary: "The contract's default." } },
];
const metrics = () => [
  { metric_type_name: "cpu-utilization", label: "CPU Utilization", data_type: "float", unit: "ratio", value: 0.04, is_sampled: true, from_contract: true, required: false, instance: "snmp", instance_count: 1, missing_count: 0, metric_type_id: "m1", source: "snmp", observed_at: iso(10), instances: [{ instance: "snmp", ts: iso(10), value: 0.04, source: "snmp", endpoint: true, presence: "live" }] },
  // Last sampled ten minutes ago on a 30 s poll: stale.
  { metric_type_name: "uptime", label: "Uptime", data_type: "float", unit: "s", value: 3600, is_sampled: true, from_contract: true, required: false, instance: "snmp", instance_count: 1, missing_count: 0, metric_type_id: "m2", source: "snmp", observed_at: iso(600), instances: [{ instance: "snmp", ts: iso(600), value: 3600, source: "snmp", endpoint: true, presence: "live" }] },
];
const instances = () => [
  tkey("link-state", "Link State", "property", "ports", "port", [cell("ge1", "up"), cell("ge2", "down"), cell("ge3", "up", { presence: "missing", missing_since: iso(120), ends_at: iso(-3600) })]),
  tkey("link-speed", "Link Speed", "metric", "port-stats", "port", [cell("ge1", 1000), cell("ge2", 100)], "Mbps"),
  tkey("outlet-state", "Outlet State", "property", "outlets", "outlet", [cell("1", "on")]),
];

const TO = FROZEN_NOW;
const FROM = TO - 24 * 3600_000;
const STEP = 300_000;
const bucket = (i: number, avg: number) => ({ ts: new Date(FROM + i * STEP).toISOString(), count: 1, avg, min: avg, max: avg, last: avg });
const span = (value: string, from: number, to: number) => ({ value, from: FROM + from * 3600_000, to: FROM + to * 3600_000 });

// What a views run holds for a set of series: metric buckets, and a
// property's value carried in with each change after it.
type Series = { metrics: Record<string, ChartBucket[]>; properties: Record<string, ValueSpan[]> };
const named = (id: string) => {
  const [key, instance] = id.split("\u0000");
  return { key, instance };
};
const wireMetrics = (m: Series["metrics"], keys: string[]) =>
  Object.entries(m).map(([id, buckets]) => ({ ...named(id), buckets })).filter((x) => keys.includes(x.key));
const wireProperties = (p: Series["properties"], keys: string[]) =>
  Object.entries(p)
    .map(([id, spans]) => ({ ...named(id), carried_in: spans[0].value, points: spans.slice(1).map((x) => ({ ts: new Date(x.from).toISOString(), value: x.value })) }))
    .filter((x) => keys.includes(x.key));

// The trends (#3094) over the last 24 hours, five-minute buckets: the
// catalog declares link-state's values down then up, so down takes the
// first colour wherever it appears.
const trends = (): Series => ({
  metrics: {
    [seriesId("cpu-utilization", "snmp")]: [bucket(0, 0.02), bucket(100, 0.2), bucket(287, 0.04)],
    [seriesId("link-speed", "ge1")]: [bucket(0, 1000), bucket(287, 1000)],
    [seriesId("link-speed", "ge2")]: [bucket(0, 100), bucket(287, 100)],
  },
  properties: {
    [seriesId("firmware", "")]: [span("2.4.1", 0, 24)],
    [seriesId("link-state", "ge1")]: [span("up", 0, 24)],
    [seriesId("link-state", "ge2")]: [span("up", 0, 12), span("down", 12, 24)],
    [seriesId("outlet-state", "1")]: [span("on", 0, 24)],
    [seriesId("icmp-reachable", "snmp")]: [span("up", 0, 24)],
  },
});

// The value drawer's reads (#3095), one key at a time: a property's changes
// through the views run, a metric's samples through its series route.
const drawerProperties = (): Series["properties"] => ({
  [seriesId("firmware", "")]: [span("2.4.1", 0, 24)],
  [seriesId("link-state", "ge1")]: [span("up", 0, 24)],
  [seriesId("link-state", "ge2")]: [span("up", 0, 12), span("down", 12, 24)],
  [seriesId("link-state", "ge3")]: [span("up", 0, 24)],
  [seriesId("icmp-reachable", "snmp")]: [span("up", 0, 24)],
});
const drawerSamples = (metric: string) =>
  metric === "cpu-utilization"
    ? [{ ts: new Date(FROM + 7200_000).toISOString(), value: 0.04, instance: "snmp", provenance: "polled" }, { ts: new Date(FROM + 3600_000).toISOString(), value: 0.02, instance: "snmp", provenance: "polled" }]
    : [];

type Binding = { primitive: "metric" | "property"; kind: string; keys: string[] };
// A list's trend read names every key it draws; the drawer's names one.
const runViews = (system: Series) => (req: Req) => {
  const { bindings } = req.body as { bindings: Binding[] };
  return {
    results: bindings.map((b) => {
      if (b.kind === "system") return b.primitive === "metric" ? { metric: wireMetrics(system.metrics, b.keys) } : { property: wireProperties(system.properties, b.keys) };
      if (b.primitive === "metric") return { metric: wireMetrics(trends().metrics, b.keys) };
      return { property: wireProperties(b.keys.length > 1 ? trends().properties : drawerProperties(), b.keys) };
    }),
  };
};

const noSeries: Series = { metrics: {}, properties: {} };

const propertyTypes = { properties: [{ name: "link-state", data_type: "string", validation: { enum: ["down", "up"] }, official: true }] };

function table(me: Me = root, over: Table = {}): Table {
  return {
    "/auth/me": me,
    "/components/{name}/properties": { properties: properties() },
    "/components/{name}/metrics": { metrics: metrics() },
    "/components/{name}/instances": { keys: instances() },
    "/property-types": propertyTypes,
    "/drivers": { drivers: [{ id: uuidFor("tt-driver"), name: "sw-snmp", label: "Switch", official: true, spec: { version: 1, transport: "snmp", polls: [{ name: "system", schedule: { every: "30s" }, request: {}, emits: [{ name: "uptime" }, { name: "cpu-utilization" }] }] } }] },
    "/components/{name}/metrics/{metric}/samples": (req: Req) => ({ samples: drawerSamples(req.params.metric) }),
    "POST /views:run": runViews(noSeries),
    "/views:watch": idleWatch,
    ...over,
  };
}

let loc: ReturnType<typeof useLocation>;
let server: Server;
async function mount(opts: { me?: Me; path?: string; host?: DetailHost; onRemove?: (i: string) => Promise<unknown>; onTimeline?: () => void; canRemove?: boolean; over?: Table } = {}) {
  window.history.pushState({}, "", opts.path ?? "/web/components/c-switch");
  server = serve(table(opts.me, opts.over));
  const r = renderRoutes(
    [
      {
        path: "/components/:id",
        component: () => {
          loc = useLocation();
          return (
            <SignedIn>
              <TelemetryTab
                id={CID}
                componentId={CID}
                host={opts.host ?? "page"}
                probes={[probe]}
                drivers={[uuidFor("tt-driver")]}
                reporter="the switch"
                canRemove={opts.canRemove ?? true}
                onRemove={(i) => opts.onRemove?.(i) ?? Promise.resolve()}
                onTimeline={() => opts.onTimeline?.()}
                range={DEFAULT_RANGE}
              />
            </SignedIn>
          );
        },
      },
      { path: "/rules", component: () => <div data-testid="rules-page" /> },
    ],
    { base: "/web" },
  );
  await server.settle();
  return r;
}

afterEach(() => {
  cleanup();
  resetAnswers();
});

const openMenu = async (row: HTMLElement) => {
  fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
  return screen.findByRole("menu");
};
// Kobalte selects an item from the keyboard (jsdom models no pointer menu).
const choose = async (menu: HTMLElement, label: RegExp) => {
  const item = within(menu).getByRole("menuitem", { name: label });
  item.focus();
  fireEvent.keyDown(item, { key: "Enter" });
};

describe("TelemetryTab", () => {
  it("lists one row per key by default, each with its kind icon, name, unit and value", async () => {
    await mount();
    const tab = await screen.findByTestId("telemetry-tab");
    expect(tab.dataset.group).toBe("key");
    const keys = within(tab).getAllByTestId(/^key-row-/).map((r) => r.dataset.testid);
    expect(keys).toEqual(["key-row-cpu-utilization", "key-row-firmware", "key-row-link-speed", "key-row-link-state", "key-row-model-number", "key-row-outlet-state", "key-row-probe:snmp:icmp-reachable", "key-row-uptime"]);
    for (const r of within(tab).getAllByTestId(/^key-row-/)) expect(within(r).getByTestId("kind-icon")).toBeInTheDocument();
    const cpu = screen.getByTestId("key-row-cpu-utilization");
    expect(within(cpu).getByTestId("kind-icon").dataset.kind).toBe("metric");
    // A ratio reads as a percent, through the shared formatter.
    expect(within(cpu).getByTestId("value").textContent).toBe("4%");
    expect(within(screen.getByTestId("key-row-uptime")).getByTestId("name-unit").textContent).toBe("s");
    expect(within(screen.getByTestId("key-row-firmware")).getByTestId("kind-icon").dataset.kind).toBe("property");
    // A probe's state reads as a property row.
    expect(screen.getByTestId("key-row-probe:snmp:icmp-reachable").textContent).toContain("answers");
    expect(screen.getByTestId("telemetry-count").textContent).toBe("11 of 11 values");
  });

  it("shows a key's instances as chips, and expands to a sub-row each", async () => {
    await mount();
    const row = await screen.findByTestId("key-row-link-state");
    expect(within(row).getByTestId("instance-tag").textContent).toBe("3 ports");
    expect(within(row).getAllByTestId(/^chip-face-/).map((c) => c.textContent)).toEqual(["ge1up", "ge2down", "ge3up"]);
    fireEvent.click(within(row).getByRole("button", { name: "Expand Link State, 3 ports" }));
    expect(screen.getAllByTestId(/^sub-row-link-state-/).map((r) => r.textContent?.slice(0, 8))).toEqual(["Port ge1", "Port ge2", "Port ge3"]);
    expect(within(row).getByTestId("key-expand")).toHaveAttribute("aria-expanded", "true");
  });

  it("groups by instance under the driver's row noun, keeps the choice in the address, and folds a one-key instance", async () => {
    await mount();
    fireEvent.click(within(await screen.findByTestId("group-by")).getByText("Instance"));
    await waitFor(() => expect(loc.search).toContain("group=instance"));
    const heads = screen.getAllByTestId(/^group-head-/).map((h) => h.textContent);
    expect(heads).toEqual(["This component · 5", "Outlets · 1", "Ports · 3", "Port ge1", "Port ge2"]);
    expect(within(screen.getByTestId("item-row-outlet-state-1")).getByTestId("folded-name").textContent).toBe("Outlet 1Outlet State");
    expect(within(screen.getByTestId("item-row-link-state-ge3")).getByTestId("folded-name").textContent).toContain("Port ge3");
  });

  it("reads its grouping and filters from the address, so a link lands on the same list", async () => {
    await mount({ path: "/web/components/c-switch?group=none&kind=metric&q=link" });
    const tab = await screen.findByTestId("telemetry-tab");
    expect(tab.dataset.group).toBe("none");
    expect(screen.getByRole("columnheader", { name: "Instance" })).toBeInTheDocument();
    expect(within(tab).getAllByTestId(/^item-row-/).map((r) => r.dataset.testid)).toEqual(["item-row-link-speed-ge1", "item-row-link-speed-ge2"]);
    expect(screen.getByTestId("telemetry-count").textContent).toBe("2 of 11 values");
  });

  it("writes the kind filter and the text filter to the address", async () => {
    await mount();
    fireEvent.click(within(await screen.findByTestId("kind-filter")).getByText("Properties"));
    await waitFor(() => expect(loc.search).toContain("kind=property"));
    fireEvent.input(screen.getByTestId("text-filter"), { target: { value: "ge2" } });
    await waitFor(() => expect(loc.search).toContain("q=ge2"));
    expect(screen.getAllByTestId(/^key-row-/).map((r) => r.dataset.testid)).toEqual(["key-row-link-state"]);
  });

  it("keeps a blade's grouping in its own state, never in the page's address", async () => {
    await mount({ host: "blade" });
    fireEvent.click(within(await screen.findByTestId("group-by")).getByText("Kind"));
    await waitFor(() => expect(screen.getByTestId("telemetry-tab").dataset.group).toBe("kind"));
    expect(loc.search).toBe("");
    expect(screen.getAllByTestId(/^group-head-/).map((h) => h.textContent)).toEqual(["Properties · 7", "Metrics · 4"]);
  });

  it("shows every value once under each grouping", async () => {
    await mount();
    await screen.findByTestId("telemetry-tab");
    const count = () =>
      screen.queryAllByTestId(/^item-row-/).length +
      screen.queryAllByTestId(/^key-row-/).reduce((n, r) => n + Math.max(1, within(r).queryAllByTestId(/^chip-face-/).length), 0);
    for (const g of ["None", "Instance", "Kind", "Key"]) {
      fireEvent.click(within(screen.getByTestId("group-by")).getByText(g));
      await waitFor(() => expect(count(), g).toBe(11));
    }
  });

  it("marks a stale value with a warning age and a trailing clock, and a contract default with a tag", async () => {
    await mount();
    const stale = within(await screen.findByTestId("key-row-uptime")).getByTestId("stale-marker");
    expect(stale).toHaveClass("text-warning");
    expect(stale.textContent).toBe("10m ago");
    // The clock follows the age, never leads it.
    expect(stale.lastElementChild?.tagName.toLowerCase()).toBe("svg");
    expect(stale.getAttribute("aria-label")).toContain("its poll runs every 30 s");
    expect(within(screen.getByTestId("key-row-cpu-utilization")).queryByTestId("stale-marker")).toBeNull();
    expect(within(screen.getByTestId("key-row-model-number")).getByTestId("default-tag").textContent).toBe("default");
    expect(within(screen.getByTestId("key-row-firmware")).queryByTestId("default-tag")).toBeNull();
    // A property's observed_at advances while it stands still (#3091); a
    // contract default stands in for a value nothing observed: no age.
    expect(screen.getByTestId("key-row-firmware").textContent).toContain("20s ago");
    expect(within(screen.getByTestId("key-row-model-number")).getByTestId("observed-none")).toBeInTheDocument();
  });

  // Every read serves observed_at (#3091): a value whose read carries none
  // shows a dash, and the list makes no series read to guess one.
  it("shows a dash for a value whose read carries no observed_at, and reads no series to guess one", async () => {
    await mount({
      over: {
        "/components/{name}/metrics": { metrics: [{ metric_type_name: "due-polls", label: "Due Polls", data_type: "float", value: 4, is_sampled: true, from_contract: true, required: false, instance: "", instance_count: 1, missing_count: 0, metric_type_id: "m3", source: "snmp", instances: [] }] },
      },
    });
    const row = await screen.findByTestId("key-row-due-polls");
    expect(within(row).getByTestId("observed-none")).toBeInTheDocument();
    await new Promise((res) => setTimeout(res, 20));
    expect(server.calls.some((c) => c.path.includes("/samples"))).toBe(false);
  });

  it("offers Source, History and Alarm on this to a viewer who may create rules; History opens the value's drawer", async () => {
    await mount();
    const menu = await openMenu(await screen.findByTestId("key-row-firmware"));
    expect(within(menu).getAllByRole("menuitem").map((i) => i.textContent?.replace("›", "").trim())).toEqual(["Source", "History", "Alarm on this"]);
    expect(menu.textContent).toContain("Firmware");
    await choose(menu, /History/);
    await waitFor(() => expect(new URLSearchParams(loc.search).get("value")).toBe("firmware"));
    expect((await screen.findByTestId("value-drawer-title")).textContent).toBe("Firmware");
  });

  // A value that came in through a managing component says so in a Source
  // column (#3739): "managed by" its label, a link when the reader may view
  // it, plain text with no id when not; a value the component polled itself
  // leaves the cell blank, and a list with none has no Source column at all.
  describe("the Source column", () => {
    const PID = uuidFor("tt-platform");
    const through = (props: object[]) => ({ "/components/{name}/properties": { properties: props } });
    const relayed = (name: string, label: string, by: object) => ({
      property_type_name: name, label, value: "on", is_set: false, from_contract: true, observed_at: iso(20),
      value_origin: { kind: "polled", label: "x", summary: "Read by ucc-rooms' rooms poll.", ...by },
    });

    it("says managed by the managing component, linked when the reader may view it, plain when not, and blank for its own polls", async () => {
      await mount({
        over: through([
          relayed("meeting-active", "Meeting Active", { managed_by: { name: "ucc-platform", label: "UCC Platform", id: PID } }),
          relayed("room-booked", "Room Booked", { managed_by: { name: "hidden-platform", label: "Hidden Platform" } }),
          ...properties(),
        ]),
      });
      expect(await screen.findByRole("columnheader", { name: "Source" })).toBeInTheDocument();
      const seen = within(await screen.findByTestId("key-row-meeting-active")).getByTestId("upstream-link");
      expect(seen.textContent).toBe("managed by UCC Platform");
      expect(within(seen).getByRole("link").getAttribute("href")).toMatch(new RegExp(`/components/${PID}\\?tab=relationships$`));
      const hidden = within(screen.getByTestId("key-row-room-booked")).getByTestId("upstream-link");
      expect(hidden.textContent).toBe("managed by Hidden Platform");
      expect(within(hidden).queryByRole("link")).toBeNull();
      expect(within(screen.getByTestId("key-row-firmware")).queryByTestId("upstream-link")).toBeNull();
    });

    it("says scheduled by for a value that came through a schedules relationship", async () => {
      await mount({ over: through([relayed("room-booked", "Room Booked", { scheduled_by: { name: "booking-calendar", label: "Booking Calendar", id: PID } }), ...properties()]) });
      expect((await within(await screen.findByTestId("key-row-room-booked")).findByTestId("upstream-link")).textContent).toBe("scheduled by Booking Calendar");
    });

    it("has no Source column when every value is the component's own", async () => {
      await mount();
      await screen.findByTestId("key-row-firmware");
      expect(screen.queryByRole("columnheader", { name: "Source" })).toBeNull();
    });
  });

  it("opens Source in the menu with the sentence of what collection did", async () => {
    await mount();
    const menu = await openMenu(await screen.findByTestId("key-row-firmware"));
    await choose(menu, /Source/);
    expect((await screen.findByTestId("menu-source-detail")).textContent).toBe("Read by the system poll of snmp.");
  });

  it("leads from a calculated value to the calc rule that wrote it", async () => {
    await mount({
      over: {
        "/components/{name}/metrics": { metrics: [{ metric_type_name: "uptime", label: "Uptime", data_type: "float", value: 120, is_sampled: true, from_contract: false, required: false, instance: "", instance_count: 1, missing_count: 0, metric_type_id: "m2", source: "", value_origin: { kind: "calculated", label: "calc rule up", summary: "Calculated by calc rule up.", rule: "up", rule_id: "r-up" } }] },
      },
    });
    const menu = await openMenu(await screen.findByTestId("key-row-uptime"));
    await choose(menu, /Calc rule up/);
    await waitFor(() => expect(`${window.location.pathname}${window.location.search}`).toBe("/web/calc-rules?open=r-up"));
  });

  it("leaves Alarm on this out for a viewer who may not create rules", async () => {
    await mount({ me: viewer });
    const menu = await openMenu(await screen.findByTestId("key-row-firmware"));
    expect(within(menu).queryByText("Alarm on this")).toBeNull();
    expect(within(menu).getByText("History")).toBeInTheDocument();
  });

  // A probe's result is a property like any other (#3094, a gap #3093's
  // capture found: the probe row had no menu).
  it("offers a probe's result its Source, History and Alarm on this", async () => {
    await mount();
    const menu = await openMenu(await screen.findByTestId("key-row-probe:snmp:icmp-reachable"));
    expect(within(menu).getAllByRole("menuitem").map((i) => i.textContent?.replace(/\W+$/, ""))).toEqual(["Source", "History", "Alarm on this"]);
    await choose(menu, /^Source/);
    expect((await screen.findByTestId("menu-source-detail")).textContent).toBe("Reported by the outpost itself over snmp.");
    cleanup();
    await mount();
    await choose(await openMenu(await screen.findByTestId("key-row-probe:snmp:icmp-reachable")), /History/);
    // A probe's result is recorded per endpoint, so its drawer is addressed by it.
    await waitFor(() => expect(new URLSearchParams(loc.search).get("value")).toBe("icmp-reachable:snmp"));
    expect((await screen.findByTestId("value-drawer-title")).textContent).toBe("Ping Answers");
  });

  it("acts on the instance chosen in the chip popover, and lists every instance there", async () => {
    await mount();
    const row = await screen.findByTestId("key-row-link-speed");
    fireEvent.keyDown(document.body, { key: "Tab" });
    fireEvent.click(within(row).getByTestId("chip-strip"));
    const pop = await screen.findByTestId("chip-popover");
    expect(within(pop).getAllByRole("button").map((b) => b.getAttribute("aria-label"))).toEqual(["Link Speed, Port ge1: 1000 Mbps", "Link Speed, Port ge2: 100 Mbps"]);
    fireEvent.click(within(pop).getByTestId("chip-ge2"));
    expect(within(row).getByTestId("row-menu")).toHaveAttribute("aria-label", "Actions for Link Speed, ge2");
  });

  it("reaches the chips from the keyboard: Enter opens the panel on a chip, the arrows move", async () => {
    await mount();
    const strip = within(await screen.findByTestId("key-row-link-speed")).getByTestId("chip-strip");
    strip.focus();
    fireEvent.keyDown(strip, { key: "Enter" });
    fireEvent.click(strip);
    const pop = await screen.findByTestId("chip-popover");
    await waitFor(() => expect(document.activeElement).toBe(within(pop).getByTestId("chip-ge1")));
    fireEvent.keyDown(document.activeElement!, { key: "ArrowRight" });
    expect(document.activeElement).toBe(within(pop).getByTestId("chip-ge2"));
  });

  // The prototype's ⋯ remounted on every poll and dropped the focus (#3061
  // pass 15): a poll hands back fresh objects, and the open menu and its
  // row stay.
  it("keeps an open menu and its row across a poll", async () => {
    await mount();
    const row = await screen.findByTestId("key-row-firmware");
    const trigger = within(row).getByTestId("row-menu");
    await openMenu(row);
    server.set("/components/{name}/properties", { properties: properties().map((p) => ({ ...p, observed_at: iso(1) })) });
    await revalidated();
    await server.settle();
    expect(screen.getByTestId("key-row-firmware")).toBe(row);
    expect(within(row).getByTestId("row-menu")).toBe(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();
  });

  it("offers Remove on a missing instance to a viewer who may update the component", async () => {
    const onRemove = vi.fn(() => Promise.resolve());
    const asked = answerConfirms(true);
    await mount({ path: "/web/components/c-switch?group=none", onRemove });
    const row = await screen.findByTestId("item-row-link-state-ge3");
    expect(within(row).getByTestId("missing-tag").textContent).toBe("missing");
    expect(within(row).getByTestId("value")).toHaveClass("opacity-50");
    const menu = await openMenu(row);
    await choose(menu, /Remove port ge3/);
    await waitFor(() => expect(onRemove).toHaveBeenCalledWith("ge3"));
    expect(asked.mock.calls[0][0]).toContain("Remove port ge3 from the list?");
    cleanup();
    await mount({ path: "/web/components/c-switch?group=none", canRemove: false });
    const menu2 = await openMenu(await screen.findByTestId("item-row-link-state-ge3"));
    expect(within(menu2).queryByText(/^Remove/)).toBeNull();
  });

  it("teaches an empty component what will land here", async () => {
    server = serve(table(root, { "/components/{name}/properties": { properties: [] }, "/components/{name}/metrics": { metrics: [] }, "/components/{name}/instances": { keys: [] } }));
    window.history.pushState({}, "", "/web/components/c-switch");
    renderRoutes([{ path: "/components/:id", component: () => <SignedIn><TelemetryTab id={CID} componentId={CID} host="page" probes={[]} drivers={[]} reporter="it" canRemove={false} onRemove={() => Promise.resolve()} onTimeline={() => {}} range={DEFAULT_RANGE} /></SignedIn> }], { base: "/web" });
    expect((await screen.findByTestId("telemetry-empty")).textContent).toContain("Nothing collected yet");
  });

  it("draws each row's trend: a sparkline, a state strip, an envelope across instances, a share over time", async () => {
    await mount();
    const kind = async (id: string) => {
      const row = await screen.findByTestId(id);
      return within(row).queryByTestId(/^trend-(spark|strip|envelope|share)$/)?.dataset.testid ?? within(row).queryByTestId("trend-none")?.dataset.testid;
    };
    expect(await kind("key-row-cpu-utilization")).toBe("trend-spark");
    expect(await kind("key-row-firmware")).toBe("trend-strip");
    expect(await kind("key-row-link-speed")).toBe("trend-envelope");
    expect(await kind("key-row-link-state")).toBe("trend-share");
    expect(await kind("key-row-probe:snmp:icmp-reachable")).toBe("trend-strip");
    // An envelope ends on its newest median, so a key read once still shows.
    expect(within(screen.getByTestId("key-row-link-speed")).getByTestId("envelope-end-dot")).toBeInTheDocument();
    // Nothing in range, nothing drawn.
    expect(await kind("key-row-uptime")).toBe("trend-none");
    // One 16px box each.
    for (const b of screen.getAllByTestId("trend-box")) expect(b).toHaveClass("h-4");
  });

  // The Trend header's left edge is the trends' (the #3061 design, passes 5
  // and 11): one column, one horizontal padding, nothing inset in either.
  // Live, at 1320x860 and 1280x800 in every grouping, the two measured 0px apart.
  it("starts the Trend header where the trends start: the same column box and padding", async () => {
    await mount();
    const box = within(await screen.findByTestId("key-row-cpu-utilization")).getByTestId("trend-box");
    const td = box.closest("td")!;
    const th = screen.getByTestId("trend-header").closest("th")!;
    const cells = [...td.parentElement!.children];
    expect([...th.parentElement!.children].indexOf(th)).toBe(cells.indexOf(td));
    const horizontal = (el: Element) => [...el.classList].filter((c) => /^(p[xls]|m[xl]|ml|pl|-?m[xl]?)-/.test(c));
    expect(horizontal(th)).toEqual(horizontal(td));
    expect(horizontal(screen.getByTestId("trend-header"))).toEqual([]);
    expect(box.parentElement).toBe(td);
    expect(horizontal(box)).toEqual([]);
  });

  it("draws a steady property quiet grey and a changing one in its values' catalog colours", async () => {
    await mount({ path: "/web/components/c-switch?group=none" });
    const steady = within(await screen.findByTestId("item-row-firmware")).getByTestId("trend-strip");
    expect(steady.dataset.steady).toBe("true");
    expect(steady.querySelector(`.${CSS.escape(STEADY_TONE.split(" ")[0])}`)).not.toBeNull();
    const ge2 = within(screen.getByTestId("item-row-link-state-ge2")).getByTestId("trend-strip");
    expect(ge2.dataset.changes).toBe("1");
    // The catalog declares down first: down is the first colour, up the second.
    const tones = [...ge2.querySelectorAll(".og-statestrip > div > div > div")].map((d) => d.className);
    expect(tones).toEqual([stateTone(1), stateTone(0)]);
  });

  it("shares one cursor: a hairline in every row, the readout only on the focused row, its time in the Trend header", async () => {
    await mount();
    const cpu = within(await screen.findByTestId("key-row-cpu-utilization")).getByTestId("trend-box");
    expect(screen.getByTestId("trend-header").textContent).toBe("Trend");
    expect(screen.queryAllByTestId("trend-hairline")).toHaveLength(0);
    cpu.focus();
    fireEvent.keyDown(cpu, { key: "End" });
    const boxes = screen.getAllByTestId("trend-box");
    await waitFor(() => expect(screen.getAllByTestId("trend-hairline")).toHaveLength(boxes.length));
    expect(screen.getByTestId("trend-header-at").textContent).toMatch(/^· \d/);
    const readout = await screen.findByTestId("trend-readout");
    expect(readout.textContent).toMatch(/^4% at /);
    expect(screen.getAllByTestId("trend-readout")).toHaveLength(1);
    // The Value column stays current.
    expect(within(screen.getByTestId("key-row-cpu-utilization")).getByTestId("value").textContent).toBe("4%");
    // The arrows move it back through the range: a hundredth a step.
    for (let i = 0; i < 50; i++) fireEvent.keyDown(cpu, { key: "ArrowLeft" });
    // Twelve hours back, the sample in force then (a sparse series' own cadence).
    await waitFor(() => expect(screen.getByTestId("trend-readout").textContent).toMatch(/^20% at /));
    fireEvent.keyDown(cpu, { key: "Escape" });
    await waitFor(() => expect(screen.queryAllByTestId("trend-hairline")).toHaveLength(0));
    expect(screen.getByTestId("trend-header").textContent).toBe("Trend");
  });

  it("reads a key across its instances at the cursor", async () => {
    await mount();
    const box = within(await screen.findByTestId("key-row-link-speed")).getByTestId("trend-box");
    box.focus();
    fireEvent.keyDown(box, { key: "End" });
    expect((await screen.findByTestId("trend-readout")).textContent).toMatch(/^median 550, min 100, max 1000 Mbps across 2 ports at /);
    fireEvent.keyDown(box, { key: "Escape" });
    const share = within(screen.getByTestId("key-row-link-state")).getByTestId("trend-box");
    share.focus();
    fireEvent.keyDown(share, { key: "End" });
    await waitFor(() => expect(screen.getByTestId("trend-readout").textContent).toMatch(/^down 1, up 1 of 3 ports at /));
  });

  it("leaves the Trend column out for a viewer without view:read, whose trends the views read would refuse", async () => {
    await mount({ me: noViews });
    await screen.findByTestId("key-row-firmware");
    expect(screen.queryByTestId("trend-header")).toBeNull();
    expect(screen.queryAllByTestId("trend-box")).toHaveLength(0);
  });

  // The value drawer (#3095): a row, or its menu's History, opens it.
  it("opens a value's drawer from its row, addressed in the page's address", async () => {
    await mount();
    const row = await screen.findByTestId("key-row-cpu-utilization");
    fireEvent.click(within(row).getAllByRole("cell")[0]);
    await waitFor(() => expect(new URLSearchParams(loc.search).get("value")).toBe("cpu-utilization"));
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("CPU Utilization");
    expect(within(dlg).getByTestId("plot-lines")).toBeInTheDocument();
  });

  it("returns the focus to the row's actions on Escape, closing the dialog before it clears the address", async () => {
    await mount();
    const row = await screen.findByTestId("key-row-firmware");
    fireEvent.click(within(row).getAllByRole("cell")[0]);
    const dlg = await screen.findByRole("dialog");
    fireEvent.keyDown(dlg, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(new URLSearchParams(loc.search).get("value")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(within(screen.getByTestId("key-row-firmware")).getByTestId("row-menu")));
  });

  it("returns the focus to the row on close, from a drawer a link opened", async () => {
    await mount({ path: "/web/components/c-switch?value=link-state:ge2" });
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("Link State, Port ge2");
    fireEvent.click(within(dlg).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(new URLSearchParams(loc.search).get("value")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(within(screen.getByTestId("key-row-link-state")).getByTestId("row-menu")));
  });

  it("opens a key across its instances, one swimlane each, and focuses one from its table", async () => {
    await mount({ path: "/web/components/c-switch?value=link-state" });
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getAllByTestId("plot-lane-label").map((l) => l.textContent)).toEqual(["ge1", "ge2", "ge3"]);
    fireEvent.click(within(dlg).getByRole("button", { name: "Open Port ge2" }));
    await waitFor(() => expect(new URLSearchParams(loc.search).get("value")).toBe("link-state:ge2"));
    // The same drawer, refocused: its range and cursor are kept.
    expect(screen.getByRole("dialog")).toBe(dlg);
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("Link State, Port ge2");
  });

  it("does not open the drawer from a click on the row's own controls", async () => {
    await mount();
    const row = await screen.findByTestId("key-row-link-state");
    fireEvent.click(within(row).getByTestId("key-expand"));
    await screen.findByTestId("sub-row-link-state-ge1");
    expect(new URLSearchParams(loc.search).get("value")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("leaves the drawer for the Timeline, clearing its address", async () => {
    const onTimeline = vi.fn();
    await mount({ path: "/web/components/c-switch?value=firmware", onTimeline });
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Show on Timeline" }));
    await waitFor(() => expect(onTimeline).toHaveBeenCalled());
    expect(new URLSearchParams(loc.search).get("value")).toBeNull();
  });

  it("opens nothing for an address the component does not hold", async () => {
    await mount({ path: "/web/components/c-switch?value=no-such-key" });
    await screen.findByTestId("key-row-firmware");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("keeps a blade's drawer in its own state, never in the page's address", async () => {
    await mount({ host: "blade" });
    fireEvent.click(within(await screen.findByTestId("key-row-firmware")).getAllByRole("cell")[0]);
    expect(within(await screen.findByRole("dialog")).getByTestId("value-drawer-title").textContent).toBe("Firmware");
    expect(loc.search).toBe("");
  });

  it("is clean under axe, with no nested interactive control", async () => {
    const r = await mount();
    await screen.findByTestId("key-row-link-state");
    expect(await axeViolations(r.container)).toEqual([]);
  });
});

// A system's own values (#3097): the same list on the system's reads, with
// the actions a system supports. Aggregating its members is #3070.
describe("TelemetryTab on a system", () => {
  const SID = "sys-room";
  const sysProps = () => [
    { property_type_name: "occupancy-mode", label: "Occupancy Mode", value: "meeting", is_set: true, from_contract: true, observed_at: iso(40), value_origin: { kind: "polled", label: "polled", summary: "Written by the room scene." } },
  ];
  const sysMetric = (value = 21.5, observed = 12) => ({ metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", unit: "C", value, is_sampled: true, from_contract: true, required: false, instance: "", instance_count: 1, missing_count: 0, metric_type_id: "m9", source: "calc", observed_at: iso(observed), instances: [], value_origin: { kind: "calculated", label: "calculated", summary: "Averaged from the room sensors." } });
  // The system's own series, read through system bindings (#3094).
  const sysSeries = (): Series => ({
    metrics: { [seriesId("room-temperature", "")]: [bucket(0, 21), bucket(287, 21.5)] },
    properties: { [seriesId("occupancy-mode", "")]: [span("idle", 0, 20), span("meeting", 20, 24)] },
  });
  async function mountSystem(me: Me = root, onTimeline: () => void = () => {}, over: Table = {}) {
    window.history.pushState({}, "", "/web/systems/sys-room");
    server = serve({
      "/auth/me": me,
      "/systems/{name}/properties": { properties: sysProps() },
      "/systems/{name}/metrics": { metrics: [sysMetric()] },
      "/systems/{name}/metrics/{metric}/samples": { samples: [] },
      "/property-types": propertyTypes,
      "POST /views:run": runViews(sysSeries()),
      "/views:watch": idleWatch,
      ...over,
    });
    const r = renderRoutes(
      [{ path: "/systems/:id", component: () => <SignedIn><TelemetryTab owner="systems" id={SID} componentId="" host="page" probes={[]} drivers={[]} reporter="the system" canRemove={false} onRemove={() => Promise.resolve()} onTimeline={onTimeline} range={DEFAULT_RANGE} /></SignedIn> }],
      { base: "/web" },
    );
    await server.settle();
    return r;
  }

  it("lists the system's own properties and metrics, each with when it was last observed", async () => {
    await mountSystem();
    const tab = await screen.findByTestId("telemetry-tab");
    const keys = within(tab).getAllByTestId(/^key-row-/).map((r) => r.dataset.testid);
    expect(keys).toEqual(["key-row-occupancy-mode", "key-row-room-temperature"]);
    expect(within(screen.getByTestId("key-row-room-temperature")).getByTestId("value").textContent).toContain("21.5");
    // observed_at (#3091) reads, so no row says "-".
    expect(within(tab).queryByTestId("observed-none")).toBeNull();
    expect(screen.getByTestId("telemetry-count").textContent).toBe("2 of 2 values");
  });

  // #4268: a value its rule works out again and again without a change.
  const busy = (over: Record<string, unknown> = {}) => ({
    property_type_name: "room-busy", label: "Room Busy", value: true, is_set: false, from_contract: false, source_rule: "room-busy", source_rule_id: uuidFor("tt-calc"), calculated_at: iso(1200),
    value_origin: { kind: "calculated", label: "calculated", summary: "Worked out by calc rule room-busy.", rule: "room-busy", rule_id: uuidFor("tt-calc") }, ...over,
  });

  it("shows when a calculated property was last worked out, names its rule and links to it", async () => {
    await mountSystem(root, () => {}, { "/systems/{name}/properties": { properties: [busy()] } });
    const row = await screen.findByTestId("key-row-room-busy");
    expect(within(row).queryByTestId("observed-none")).toBeNull();
    expect(within(row).queryByTestId("stale-marker")).toBeNull();
    expect(within(row).getByRole("link", { name: "room-busy" }).getAttribute("href")).toContain(uuidFor("tt-calc"));
  });

  it("names the rule without a link for a viewer who cannot read rules", async () => {
    await mountSystem(viewer, () => {}, { "/systems/{name}/properties": { properties: [busy()] } });
    const row = await screen.findByTestId("key-row-room-busy");
    expect(row.textContent).toContain("by calc rule room-busy");
    expect(within(row).queryByRole("link")).toBeNull();
  });

  it("warns on a calculated property whose rule has a problem, dated or not", async () => {
    await mountSystem(root, () => {}, { "/systems/{name}/properties": { properties: [busy({ calculated_at: undefined, calculation_problem: "stale_input" })] } });
    expect(within(await screen.findByTestId("key-row-room-busy")).getByTestId("stale-marker").getAttribute("aria-label")).toBe("Stale. Its calc rule left out an input that was not observed for an hour");
  });

  it("draws the system's own trends from the system's series", async () => {
    await mountSystem();
    expect(within(await screen.findByTestId("key-row-room-temperature")).getByTestId("trend-spark")).toBeInTheDocument();
    expect(within(screen.getByTestId("key-row-occupancy-mode")).getByTestId("trend-strip").dataset.changes).toBe("1");
  });

  // Nothing around a system's list polls its reads (a component's detail
  // body does), so the list follows the system's topic: a notice that the
  // system changed refetches its values, never a timer.
  it("refetches the system's values when its topic says it changed", async () => {
    let ctl!: ReadableStreamDefaultController<Uint8Array>;
    const watches: string[] = [];
    let metricReads = 0;
    await mountSystem(root, () => {}, {
      "/views:watch": (req: Req) => {
        watches.push(decodeURIComponent(req.query.toString()));
        const body = new ReadableStream<Uint8Array>({ start: (c) => (ctl = c) });
        return new Response(body, { status: 200, headers: { "content-type": "text/event-stream" } });
      },
      // The first read is the refresh a newly opened stream makes; the next is
      // the notice's.
      "/systems/{name}/metrics": () => {
        metricReads++;
        return { metrics: [sysMetric(metricReads === 1 ? 21.5 : 23.75, 1)] };
      },
    });
    await screen.findByTestId("key-row-room-temperature");
    await waitFor(() => expect(watches.some((w) => w.includes(`system:${SID}`))).toBe(true));
    const send = (event: string, data: unknown, id: string) =>
      ctl.enqueue(new TextEncoder().encode(`id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
    send("mark", { cursor: "boot.1" }, "boot.1");
    await waitFor(() => expect(metricReads).toBe(1));
    expect(within(screen.getByTestId("key-row-room-temperature")).getByTestId("value").textContent).toContain("21.5");
    send("changed", { topic: `system:${SID}`, kind: "system", id: SID, op: "update", v: 2 }, "boot.2");
    await waitFor(() => expect(metricReads).toBe(2));
    await waitFor(() => expect(within(screen.getByTestId("key-row-room-temperature")).getByTestId("value").textContent).toContain("23.75"));
  });

  it("offers Source and History but never Alarm on this: an alarm needs a component", async () => {
    await mountSystem(root);
    // root may create rules (the component's menu offers it), so the omission is the system's.
    const menu = await openMenu(await screen.findByTestId("key-row-room-temperature"));
    expect(within(menu).getByRole("menuitem", { name: /source/i })).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: /history/i })).toBeInTheDocument();
    expect(within(menu).queryByRole("menuitem", { name: /alarm on this/i })).toBeNull();
    await choose(menu, /history/i);
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("Room Temperature");
    expect(within(dlg).queryByRole("button", { name: "Alarm on this" })).toBeNull();
  });
});

import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import SystemZoom from "../pages/SystemZoom";
import { SYSTEM_LEGACY_TABS } from "./SystemDetail";
import BladeStack from "./BladeStack";
import { BladesContext, createBladeController, type BladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { FLEET_VIEW_KEY, type FleetView } from "../lib/fleet";
import { systemHealthKey, type FleetHealth } from "../lib/health";
import { systemSlotsKey } from "../lib/system_slots";
import { systemMetricsKey } from "../lib/system_metrics";
import { systemMembersKey } from "../lib/members";
import { ownerPropertiesKey } from "../lib/owner_properties";
import { SYSTEMS_KEY } from "../lib/systems";
import { COMPONENTS_KEY } from "../lib/components";
import { COMPONENT_TYPES_KEY } from "../lib/component_types";
import { SYSTEM_TYPES_KEY } from "../lib/system_types";
import { LOCATIONS_KEY } from "../lib/locations";
import { LOCATION_TYPES_KEY } from "../lib/location_types";
import { STANDARDS_KEY } from "../lib/standards";
import { PRODUCTS_KEY } from "../lib/products";
import { TAGS_KEY } from "../lib/tags";
import { ME_KEY, type Me } from "../lib/auth";
import { pendingTriage, requestTriage } from "../lib/handover";
import { uuidFor } from "../lib/testids";
import { ViewHub } from "../lib/live";
import { ENDPOINTS_KEY } from "../lib/endpoints";
import { systemGlanceKey } from "../lib/glance";
import { DRIVERS_KEY } from "../lib/drivers";
import { seedSeverityLevels } from "../lib/testseverity";
import { clickDelete } from "./configure.testkit";
import { answerConfirms } from "../lib/confirm.testkit";
import { fmtTime } from "../lib/format";
import { seedSystemHealth } from "../lib/health.testkit";
import { systemRulesKey } from "../lib/standard_rules";

// SystemDetail (#2423): the system page and the system blade render ONE body,
// so a blade shows every section, tab and action its page shows.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const SID = uuidFor("sd-sys");
const MIC = uuidFor("sd-c-mic");

const view: FleetView = {
  locations: [
    { id: uuidFor("sd-floor"), name: "level-2", label: "Level 2", location_type: "floor", parent: "", health: "degraded" },
    { id: uuidFor("sd-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", parent: uuidFor("sd-floor"), health: "degraded" },
  ],
  systems: [
    {
      id: SID, name: "boardroom", label: "Boardroom", location: uuidFor("sd-room"), health: "degraded",
      dots: [{ component: MIC, name: "mic-1", health: "outage", primary: true, shared: false }],
    },
  ],
} as unknown as FleetView;

const health: FleetHealth = {
  health: "degraded",
  slots: [
    {
      name: "room-mic", label: "Room Microphone", impact: "degraded", quorum: 1, satisfying: 0, short: 1, spare: 0,
      impaired: true, active: true, assigned_to: ["mic-1"], down: ["mic-1"],
      alarms: [{ id: "al-1", component: "mic-1", component_id: MIC, severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" }],
    },
  ],
  systems: [],
  transitions: [
    { ts: "2026-08-01T09:00:00Z", health: "healthy" },
    { ts: "2026-08-15T14:20:00Z", health: "degraded" },
  ],
} as unknown as FleetHealth;

function seed(actions: string[] = ["update", "delete", "rename"]) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  seedSeverityLevels(qc);
  qc.setQueryData([...ME_KEY], me);
  qc.setQueryData([...FLEET_VIEW_KEY], view);
  seedSystemHealth(qc, SID, health);
  qc.setQueryData([...systemSlotsKey(SID)], [
    { name: "room-mic", label: "Room Microphone", quorum: 1, assigned: 1, impact: "degraded", from_standard: true, accepted_types: [], pinned_products: [], assigned_to: ["mic-1"], positions: [1], position_labels: [] },
  ]);
  qc.setQueryData([...systemMetricsKey(SID)], [
    { metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", unit: "C", value: 21.5, is_sampled: true, from_contract: true, required: false, instance: "", instance_count: 1, missing_count: 0, metric_type_id: "m-rt", source: "calc", observed_at: new Date().toISOString(), instances: [] },
  ]);
  qc.setQueryData([...ownerPropertiesKey("system", SID)], [
    { property_type_name: "occupancy-mode", label: "Occupancy Mode", value: "meeting", is_set: true, from_contract: true, observed_at: new Date().toISOString() },
  ]);
  qc.setQueryData([...systemMembersKey(SID)], []);
  qc.setQueryData([...SYSTEMS_KEY], [{ id: SID, name: "boardroom", label: "Boardroom", standard: "huddle-room", location_id: uuidFor("sd-room"), actions }]);
  qc.setQueryData([...COMPONENTS_KEY], [{ id: MIC, name: "mic-1", label: "", actions: [] }]);
  qc.setQueryData([...COMPONENT_TYPES_KEY], []);
  qc.setQueryData([...SYSTEM_TYPES_KEY], []);
  qc.setQueryData([...LOCATIONS_KEY], [{ id: uuidFor("sd-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", actions: ["update"] }]);
  qc.setQueryData([...LOCATION_TYPES_KEY], []);
  qc.setQueryData([...STANDARDS_KEY], [{ id: uuidFor("sd-std"), name: "huddle-room", label: "Huddle Room Standard" }]);
  qc.setQueryData([...PRODUCTS_KEY], []);
  qc.setQueryData([...TAGS_KEY], []);
  qc.setQueryData([...systemGlanceKey(SID)], { keys: [], properties: [], metrics: [], instances: [], members: [] });
  return qc;
}

function mountPage(path = `/web/systems/${SID}`, qc = seed()) {
  window.history.pushState({}, "", path);
  render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route path="/systems/:id" component={SystemZoom} />
        <Route path="/explore" component={() => <div data-testid="explore-page" />} />
      </Router>
    </QueryClientProvider>
  ));
}

function mountBlade(path = "/web/explore", qc = seed()) {
  window.history.pushState({}, "", path);
  let controller!: BladeController;
  render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route
          path="/explore"
          component={() => {
            controller = createBladeController();
            controller.push({ kind: "system", id: SID });
            return (
              <BladesContext.Provider value={controller}>
                <BladeStack controller={controller} registry={fleetRegistry} />
              </BladesContext.Provider>
            );
          }}
        />
        <Route path="/systems/:id" component={() => <div data-testid="system-page" />} />
      </Router>
    </QueryClientProvider>
  ));
  return { qc, controller: () => controller };
}

const sections = (root: HTMLElement) => [...root.querySelectorAll("[data-testid]")].map((e) => e.getAttribute("data-testid")!).filter((t) => !t.startsWith("alarm-marker-"));

async function sectionsPerTab(root: () => HTMLElement) {
  const out: Record<string, string[]> = {};
  for (const tab of ["Overview", "Telemetry", "Timeline", "Configure"]) {
    fireEvent.click(within(root()).getByRole("tab", { name: tab }));
    await waitFor(() => expect(within(root()).getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
    if (tab === "Configure") await waitFor(() => expect(within(root()).getAllByTestId("entity-form").length).toBe(2));
    out[tab] = sections(root());
  }
  return out;
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("a system's blade is titled by its name and its address (#2757)", () => {
  it("titles the blade by the system's label with its location's label beside it, the blade having no path", async () => {
    mountBlade();
    const blade = await screen.findByRole("dialog");
    expect(within(blade).getByText("Boardroom", { selector: "[data-system-label]" })).toBeTruthy();
    expect(within(blade).getByText("Boardroom A", { selector: "[data-system-address]" })).toBeTruthy();
  });
});

describe("one body in two hosts", () => {
  it("the blade renders every section, on every tab, that the page renders", async () => {
    mountPage();
    const onPage = await sectionsPerTab(() => screen.getByTestId("system-detail"));
    cleanup();
    mountBlade();
    const blade = await screen.findByRole("dialog");
    await within(blade).findByTestId("system-detail");
    const inBlade = await sectionsPerTab(() => within(blade).getByTestId("system-detail"));
    // The blade's location card says where the room sits (no breadcrumb).
    expect(inBlade.Overview.filter((t) => t !== "location-path")).toEqual(onPage.Overview);
    expect(inBlade.Telemetry.filter((t) => t !== "location-path")).toEqual(onPage.Telemetry);
    expect(inBlade.Timeline.filter((t) => t !== "location-path")).toEqual(onPage.Timeline);
    expect(inBlade.Configure.filter((t) => t !== "location-path")).toEqual(onPage.Configure);
    expect(onPage.Overview).toEqual(expect.arrayContaining(["system-header", "tab-rail", "alarm-strip", "overview-tab"]));
    expect(onPage.Overview).toEqual(expect.arrayContaining(["uptime-kpi", "health-history-30d"]));
    expect(onPage.Telemetry).toEqual(expect.arrayContaining(["telemetry-tab", "key-row-room-temperature"]));
    expect(onPage.Timeline).toEqual(expect.arrayContaining(["timeline-tab"]));
    expect(onPage.Configure).toEqual(expect.arrayContaining(["configure-face-location", "configure-face"]));
    expect(within(blade).getByTestId("location-path").textContent).toBe("Level 2");
    expect(blade.getAttribute("data-blade-width")).toBe("wide");
  });

  it("each Why row offers Acknowledge, the timeline and Troubleshoot in one group, in the blade too", async () => {
    mountBlade();
    const blade = await screen.findByRole("dialog");
    const why = await within(blade).findByTestId("alarm-strip");
    const controls = within(why).getByTestId("alarm-controls");
    expect(within(controls).getByRole("button", { name: /acknowledge/i })).toBeTruthy();
    expect(within(controls).getByRole("button", { name: /^Timeline of / })).toBeTruthy();
    fireEvent.click(within(controls).getByRole("button", { name: "Troubleshoot No route to host with omnibot" }));
    expect(pendingTriage()?.ref).toMatch(/^mic-1/);
    requestTriage(undefined);
  });

  // One rule raises one alarm per endpoint: a display down on both its
  // endpoints reads two Reachability lost rows, each naming its endpoint.
  it("names each alarm's endpoint, so two alarms of one rule on one component read apart", async () => {
    const qc = seed();
    const a = health.slots![0].alarms![0];
    seedSystemHealth(qc, SID, {
      ...health,
      slots: [{ ...health.slots![0], alarms: [
        { ...a, id: "al-snmp", message: "Reachability lost", instance: "snmp" },
        { ...a, id: "al-http", message: "Reachability lost", instance: "http" },
      ] }],
    });
    mountPage(undefined, qc);
    const why = await screen.findByTestId("alarm-strip");
    await waitFor(() => expect(within(why).getAllByTestId("alarm-instance")).toHaveLength(2));
    expect(within(why).getAllByTestId("alarm-instance").map((e) => e.textContent).sort()).toEqual(["on http", "on snmp"]);
    expect(why.textContent).toContain("Reachability lost on snmp");
  });

  // The Why slot is one fixed, layout-sized height quiet or alarmed (#2568), so an
  // alarm opening moves nothing below it; web/e2e/system-why-slot.spec.ts measures it.
  it("holds the Why slot at one fixed height whether the system is quiet or alarmed", async () => {
    const qc = seed();
    mountPage(undefined, qc);
    const strip = await screen.findByTestId("alarm-strip");
    expect(strip.className).toMatch(/\bh-60\b/);
    expect(strip.className).toMatch(/sm:h-36/);
    const quiet = seed();
    seedSystemHealth(quiet, SID, { ...health, slots: health.slots!.map((r) => ({ ...r, alarms: [] })), members: [] });
    cleanup();
    mountPage(undefined, quiet);
    const clear = await screen.findByTestId("alarm-strip-clear");
    expect(clear.className).toMatch(/\bh-60\b/);
    expect(clear.className).toMatch(/sm:h-36/);
  });

  // Snooze is offered on a system's alarm as on a component's (#2448): Snooze
  // while it is not snoozed, the chip and Unsnooze once it is.
  it("an unsnoozed alarm offers Snooze, a snoozed one its chip and Unsnooze, page and blade", async () => {
    const snoozed = (until?: string) => {
      const qc = seed();
      seedSystemHealth(qc, SID, {
        ...health,
        slots: [{ ...health.slots![0], alarms: [{ ...health.slots![0].alarms![0], ...(until ? { snoozed_until: until, snoozed_by: "alice" } : {}) }] }],
      });
      return qc;
    };
    mountPage(undefined, snoozed());
    let controls = within(await screen.findByTestId("alarm-strip")).getByTestId("alarm-controls");
    expect(within(controls).getByRole("button", { name: /^Snooze/ })).toBeTruthy();
    expect(within(controls).queryByRole("button", { name: /^Unsnooze/ })).toBeNull();
    cleanup();
    const until = new Date(Date.now() + 3_600_000).toISOString();
    mountPage(undefined, snoozed(until));
    controls = within(await screen.findByTestId("alarm-strip")).getByTestId("alarm-controls");
    expect(within(controls).getByRole("button", { name: /^Unsnooze/ })).toBeTruthy();
    expect(within(controls).queryByRole("button", { name: /^Snooze/ })).toBeNull();
    cleanup();
    mountBlade(undefined, snoozed());
    const blade = await screen.findByRole("dialog");
    controls = within(await within(blade).findByTestId("alarm-strip")).getByTestId("alarm-controls");
    expect(within(controls).getByRole("button", { name: /^Snooze/ })).toBeTruthy();
    expect(within(controls).getByRole("button", { name: /acknowledge/i })).toBeTruthy();
  });

  it("a component opens over the system's blade, on the same stack", async () => {
    const r = mountBlade();
    const blade = await screen.findByRole("dialog");
    const why = await within(blade).findByTestId("alarm-strip");
    fireEvent.click(within(why).getByRole("button", { name: "mic-1" }));
    await waitFor(() => expect(r.controller().stack().map((x) => x.kind)).toEqual(["system", "component"]));
  });

  it("expands to the system page and closes the stack", async () => {
    mountBlade();
    fireEvent.click(await screen.findByRole("button", { name: "Expand" }));
    expect(await screen.findByTestId("system-page")).toBeTruthy();
  });
});

describe("a system with no components (#2464)", () => {
  const blank = () => {
    const qc = seed();
    qc.setQueryData([...FLEET_VIEW_KEY], { ...view, systems: [{ ...view.systems![0], dots: [] }] });
    seedSystemHealth(qc, SID, { ...health, slots: [], alarms: [] });
    qc.setQueryData([...systemSlotsKey(SID)], []);
    qc.setQueryData([...SYSTEMS_KEY], [{ id: SID, name: "boardroom", label: "Boardroom", location_id: uuidFor("sd-room"), actions: ["update"] }]);
    return qc;
  };
  it("the page and the blade teach and offer Add component and Start from a standard", async () => {
    mountPage(undefined, blank());
    const page = await screen.findByTestId("system-empty");
    expect(within(page).getByRole("button", { name: "Add component" })).toBeTruthy();
    expect(within(page).getByRole("button", { name: "Start from a standard" })).toBeTruthy();
    cleanup();
    mountBlade(undefined, blank());
    const blade = await screen.findByRole("dialog");
    expect(await within(blade).findByTestId("system-empty")).toBeTruthy();
  });
  it("Start from a standard lands on Configure", async () => {
    mountPage(undefined, blank());
    fireEvent.click(await screen.findByRole("button", { name: "Start from a standard" }));
    expect(await screen.findByTestId("configure-face")).toBeTruthy();
  });
  it("a system whose occupants are all hidden from the reader is not empty, and says how many (#3033)", async () => {
    const qc = blank();
    seedSystemHealth(qc, SID, { ...health, slots: [{ ...health.slots![0], assigned_to: [], down: [], alarms: [], hidden: 2, impaired: false, satisfying: 2 }], alarms: [] } as FleetHealth);
    mountPage(undefined, qc);
    expect(await screen.findByTestId("hidden-occupants")).toHaveTextContent("2 not visible to you");
    expect(screen.queryByTestId("system-empty")).toBeNull();
  });
  it("a system with members shows no empty state", async () => {
    mountPage(undefined, seed());
    await screen.findByTestId("system-detail");
    expect(screen.queryByTestId("system-empty")).toBeNull();
  });
});

describe("the blade's tab and edit are its own", () => {
  it("switching tabs in a blade leaves the page's address untouched", async () => {
    mountBlade("/web/explore?node=x");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Telemetry" }));
    expect(await within(blade).findByTestId("telemetry-tab")).toBeTruthy();
    expect(window.location.search).toBe("?node=x");
  });

  it("a blade opens on the page's range, and a range chosen in it is its own: the page's address keeps its range", async () => {
    mountBlade("/web/explore?range=1h");
    const blade = await screen.findByRole("dialog");
    const trigger = await within(blade).findByTestId("time-range-trigger");
    // The blade opens on the page's ?range=, as a component's blade does.
    expect(trigger.textContent).toContain("Last 1 hour");
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByTestId("time-range-preset-7d"));
    await waitFor(() => expect(within(blade).getByTestId("time-range-trigger").textContent).toContain("Last 7 days"));
    expect(window.location.search).toBe("?range=1h");
  });

  it("edits the system from the blade's Configure, and a page ?edit=location does not reach it", async () => {
    mountBlade("/web/explore?edit=location");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const face = await within(blade).findByTestId("configure-face");
    expect(within(blade).queryByDisplayValue("boardroom-a")).toBeNull();
    fireEvent.click(await within(await within(blade).findByTestId("tab-rail")).findByRole("button", { name: "Edit" }));
    expect(await within(face).findByDisplayValue("boardroom")).toBeTruthy();
    expect(window.location.search).toBe("?edit=location");
  });

  // A sole system's location has no page of its own (its address lands on
  // the system), so its section here carries the location's own Delete, on
  // location:delete (#2463): without it a place holding one system could not
  // be deleted from the console at all.
  it("a sole system's location section carries the location's own Delete", async () => {
    const qc = seed();
    qc.setQueryData([...LOCATIONS_KEY], [{ id: uuidFor("sd-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", actions: ["update", "delete"] }]);
    const asked = answerConfirms(false);
    mountPage(`/web/systems/${SID}?tab=configure`, qc);
    const face = await screen.findByTestId("configure-face-location");
    await clickDelete(face);
    await waitFor(() => expect(asked).toHaveBeenCalledWith(expect.stringContaining('Delete location "boardroom-a"?')));
  });

  it("the location section offers no Delete without location:delete", async () => {
    mountPage(`/web/systems/${SID}?tab=configure`);
    const face = await screen.findByTestId("configure-face-location");
    await within(face).findByRole("button", { name: "Edit" });
    expect(within(face).queryByRole("button", { name: "More actions" })).toBeNull();
  });

  it("closing the blade with unsaved drafts asks first", async () => {
    const asked = answerConfirms(false);
    const r = mountBlade();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const face = await within(blade).findByTestId("configure-face");
    fireEvent.click(await within(await within(blade).findByTestId("tab-rail")).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(face).findByDisplayValue("boardroom"), { target: { value: "boardroom-2" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    expect(r.controller().stack().length).toBe(1);
  });

  it("deletes from the blade's Configure and closes the stack", async () => {
    answerConfirms(true);
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response(null, { status: 204 }));
    const r = mountBlade();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    await clickDelete(blade);
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
  });
});

describe("the system follows its topic live (#2731)", () => {
  it("a changed notice on the stream refetches the system's health, and the page shows it without a refresh", async () => {
    let ctl!: ReadableStreamDefaultController<Uint8Array>;
    const watches: string[] = [];
    let healthReads = 0;
    const cleared = { ...health, health: "healthy", slots: [{ ...health.slots![0], impaired: false, down: [], alarms: [] }] };
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      if (url.includes("/views:watch")) {
        watches.push(decodeURIComponent(url));
        const body = new ReadableStream<Uint8Array>({ start: (c) => (ctl = c) });
        return new Response(body, { status: 200, headers: { "content-type": "text/event-stream" } });
      }
      if (url.includes(`/systems/${SID}/health`)) {
        healthReads++;
        // The first read is the refresh a newly opened stream makes of what
        // was read before it; the next is the notice's.
        return new Response(JSON.stringify(healthReads === 1 ? health : cleared), { status: 200, headers: { "content-type": "application/json" } });
      }
      return new Response(null, { status: 204 });
    });
    mountPage();
    await screen.findAllByText("No route to host");
    await waitFor(() => expect(watches.some((w) => w.includes(`topics=system:${SID}`))).toBe(true));
    const send = (event: string, data: unknown, id: string) =>
      ctl.enqueue(new TextEncoder().encode(`id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
    send("mark", { cursor: "boot.1" }, "boot.1");
    await waitFor(() => expect(healthReads).toBe(1));
    expect(screen.queryAllByText("No route to host").length).toBeGreaterThan(0);
    send("changed", { topic: `system:${SID}`, kind: "system", id: SID, op: "update", v: 2 }, "boot.2");
    await waitFor(() => expect(healthReads).toBe(2));
    await waitFor(() => expect(screen.queryByText("No route to host")).toBeNull());
  });
});

// #2723: the Uptime KPI and its 30-day strip move with the health poll that
// feeds them, not once a minute, so right after a recovery they catch up with
// the header within one poll and nobody has to refresh. They are Overview's
// since #3097 retired the Activity tab.
describe("Overview's Uptime keeps time with the poll", () => {
  afterEach(() => vi.useRealTimers());

  it("a recovery's healthy time reaches Uptime within one 5 s poll", async () => {
    const recovered = Date.parse("2026-08-20T17:00:00Z");
    vi.useFakeTimers({ now: recovered, shouldAdvanceTime: true });
    const qc = seed();
    seedSystemHealth(qc, SID, {
      ...health,
      health: "healthy",
      slots: [],
      transitions: [
        { ts: new Date(recovered - 60_000).toISOString(), health: "healthy" },
        { ts: new Date(recovered - 30_000).toISOString(), health: "degraded" },
        { ts: new Date(recovered).toISOString(), health: "healthy" },
      ],
    });
    mountPage(`/web/systems/${SID}`, qc);
    const kpi = await screen.findByTestId("uptime-kpi");
    // Healthy 30 s of the 60 s recorded so far.
    await waitFor(() => expect(kpi.textContent).toContain("50.0"));
    vi.advanceTimersByTime(5_000);
    // 35 s healthy of 65 s: the KPI took the poll's next now.
    await waitFor(() => expect(kpi.textContent).toContain("53.8"));
  });
});

// #3097: a system page has the component page's four tabs. Activity is
// retired: its events and logs are lanes on the Timeline (#3096), its health
// history is the Timeline's Health lane, and Uptime (the fixed 30-day KPI,
// with the strip behind it) is Overview's, since a figure that ignores the
// range picker does not belong on a tab the picker governs.
describe("a system page has Overview, Telemetry, Timeline and Configure (#3097)", () => {
  it("lists exactly those four tabs, Activity gone", async () => {
    mountPage();
    await screen.findByTestId("system-detail");
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Telemetry", "Timeline", "Configure"]);
    expect(screen.queryByRole("tab", { name: "Activity" })).toBeNull();
  });

  it.each(["activity", "history", "events", "logs"])("the retired ?tab=%s address lands on the Timeline", async (old) => {
    mountPage(`/web/systems/${SID}?tab=${old}`);
    await screen.findByTestId("timeline-tab");
    expect(screen.getByRole("tab", { name: "Timeline" }).getAttribute("aria-selected")).toBe("true");
  });

  it("the retired ?tab=data address lands on Telemetry, which holds the values it held", async () => {
    mountPage(`/web/systems/${SID}?tab=data`);
    await screen.findByTestId("telemetry-tab");
    expect(screen.getByRole("tab", { name: "Telemetry" }).getAttribute("aria-selected")).toBe("true");
  });

  it("maps every retired address in one place", () => {
    expect(SYSTEM_LEGACY_TABS).toEqual({ map: "overview", data: "telemetry", activity: "timeline", history: "timeline", events: "timeline", logs: "timeline" });
  });

  it("Overview carries Uptime with its 30-day strip; the Timeline carries neither", async () => {
    mountPage();
    expect(await screen.findByTestId("uptime-kpi")).toBeTruthy();
    expect(screen.getByTestId("health-history-30d")).toBeTruthy();
    fireEvent.click(screen.getByRole("tab", { name: "Timeline" }));
    await screen.findByTestId("timeline-tab");
    expect(screen.queryByTestId("uptime-kpi")).toBeNull();
    expect(screen.queryByTestId("history-tab")).toBeNull();
  });

  it("Telemetry lists the system's own values, and its rows never offer Alarm on this", async () => {
    mountPage(`/web/systems/${SID}?tab=telemetry`);
    const tab = await screen.findByTestId("telemetry-tab");
    expect(within(tab).getByTestId("key-row-room-temperature").textContent).toContain("21.5");
    expect(within(tab).getByTestId("key-row-occupancy-mode").textContent).toContain("meeting");
    for (const row of within(tab).getAllByTestId(/^key-row-/)) {
      fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
      const menu = await screen.findByRole("menu");
      expect(within(menu).queryByRole("menuitem", { name: /alarm on this/i })).toBeNull();
      fireEvent.keyDown(menu, { key: "Escape" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    }
  });

  it("a Telemetry row's History opens its value drawer, and the drawer's Show on Timeline the Timeline (#3095)", async () => {
    mountPage(`/web/systems/${SID}?tab=telemetry`);
    const row = await screen.findByTestId("key-row-room-temperature");
    fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
    const menu = await screen.findByRole("menu");
    const item = within(menu).getByRole("menuitem", { name: /history/i });
    item.focus();
    fireEvent.keyDown(item, { key: "Enter" });
    const dlg = await screen.findByRole("dialog");
    expect(within(dlg).getByTestId("value-drawer-title").textContent).toBe("Room Temperature");
    expect(window.location.search).toContain("value=room-temperature");
    fireEvent.click(within(dlg).getByRole("button", { name: "Show on Timeline" }));
    await screen.findByTestId("timeline-tab");
    expect(window.location.search).toContain("tab=timeline");
    expect(window.location.search).not.toContain("value=");
  });
});

// #2741 and #3097: the page's one range governs the Timeline and every tab but
// Configure shows its picker; the Overview's Uptime and the header's since-when
// read the current report and never the range.
describe("the page's range and the current report (#2741, #3097)", () => {
  const NOW = Date.parse("2026-08-20T16:00:00Z");
  const iso = (ms: number) => new Date(ms).toISOString();
  const HOUR = 3600_000;
  // Healthy when the hour opened, in outage for its last half.
  const hourly = {
    ...health,
    health: "outage",
    carried_in: "healthy",
    first_recorded_at: "2026-07-01T00:00:00Z",
    transitions: [{ ts: iso(NOW - HOUR / 2), health: "outage" }],
  } as unknown as FleetHealth;

  const stubHealth = (body: unknown = hourly) => {
    const reads: URL[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const req = input instanceof Request ? input : new Request(String(input));
        const url = new URL(req.url);
        if (url.pathname.endsWith(`/systems/${SID}/health`)) {
          reads.push(url);
          return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
        }
        const out = req.method === "POST" ? { results: [], cursor: "" } : [];
        return new Response(JSON.stringify(out), { status: 200, headers: { "content-type": "application/json" } });
      }),
    );
    return reads;
  };
  // A cache with no health in it, so the page's own read is the one drawn.
  const unseeded = () => {
    const qc = seed();
    qc.removeQueries({ queryKey: [...systemHealthKey(SID)] });
    return qc;
  };
  const rangedOf = (reads: URL[]) => reads.filter((u) => u.searchParams.has("since"));

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(NOW));
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("with range=1h, Uptime stays the 30-day KPI and no health read carries the range", async () => {
    const reads = stubHealth();
    mountPage(`/web/systems/${SID}?range=1h`, unseeded());
    const kpi = await screen.findByTestId("uptime-kpi");
    // Out for the last half hour of 30 days: 99.9%, whatever the picker says.
    await waitFor(() => expect(kpi.textContent).toContain("of the last 30 days"));
    expect(kpi.textContent).toContain("99.9%");
    expect(kpi.textContent).not.toContain("of the last hour");
    expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 1 hour");
    expect(rangedOf(reads)).toEqual([]);
  });

  it("with no range given, every tab but Configure shows the last 24 hours, the picker on the rail", async () => {
    stubHealth();
    mountPage(`/web/systems/${SID}`, unseeded());
    const trigger = await screen.findByTestId("time-range-trigger");
    expect(screen.getByTestId("tab-rail").contains(trigger)).toBe(true);
    expect(trigger.textContent).toContain("Last 24 hours");
    for (const tab of ["Telemetry", "Timeline"]) {
      fireEvent.click(screen.getByRole("tab", { name: tab }));
      await waitFor(() => expect(screen.getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
      expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 24 hours");
    }
    expect(window.location.search).not.toContain("range=");
    fireEvent.click(screen.getByRole("tab", { name: "Configure" }));
    await waitFor(() => expect(screen.queryByTestId("time-range-trigger")).toBeNull());
  });

  it("a pick moves every tab's range together", async () => {
    stubHealth();
    mountPage(`/web/systems/${SID}`, unseeded());
    fireEvent.click(await screen.findByTestId("time-range-trigger"));
    fireEvent.click(await screen.findByTestId("time-range-preset-7d"));
    await waitFor(() => expect(window.location.search).toContain("range=7d"));
    expect(screen.getByTestId("uptime-kpi").textContent).toContain("of the last 30 days");
    fireEvent.click(screen.getByRole("tab", { name: "Timeline" }));
    await waitFor(() => expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 7 days"));
  });

  // The header's since-when is the current report's last edge, whatever
  // range the picker holds: an outage that began 3 h ago still reads "since
  // then, 3h" with range=1h, though no edge falls inside that hour.
  it("the header's since-when reads the current report, not the range", async () => {
    const opened = NOW - 3 * HOUR;
    const bare = { ...hourly, carried_in: undefined, transitions: [{ ts: iso(NOW - 40 * 24 * HOUR), health: "healthy" }, { ts: iso(opened), health: "outage" }] };
    stubHealth(bare);
    mountPage(`/web/systems/${SID}?range=1h`, unseeded());
    const line = await screen.findByTestId("since-line");
    expect(line.textContent).toContain(fmtTime(iso(opened)));
    expect(line.textContent).toContain("3h");
  });

  // The current report follows the system's topic on every tab (#2731), never
  // a timer: no read repeats on its own.
  it("does not poll the unranged current report on Configure", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    vi.setSystemTime(new Date(NOW));
    const reads = stubHealth();
    mountPage(`/web/systems/${SID}?tab=configure`);
    const bare = () => reads.filter((u) => !u.searchParams.has("since")).length;
    // The mount's own first reads are not a poll.
    await vi.advanceTimersByTimeAsync(0);
    const atMount = bare();
    await vi.advanceTimersByTimeAsync(5_000);
    expect(bare()).toBe(atMount);
  });
});

// A system's own alarms (#3200, #3211): a standard rule's evaluation over its
// slots together reads in the Why strip with the rule's label, the slots and
// members it evaluated, a consequence under its root, and acts on the system.
describe("the Why strip holds the system's own alarms", () => {
  const sys = (over: Record<string, unknown>) => ({
    id: "sa-1", owner_kind: "system", component: "", component_id: "", system: "boardroom", system_id: SID,
    severity: "high", message: "No picture", dedup_key: "no-picture", raised_at: "2026-08-15T14:30:00Z",
    active: true, acknowledged: false, raised_by_rule: "no-picture", raised_by_rule_kind: "system_event_rule",
    slots: [{ slot: "display", component: "proj-1", component_id: uuidFor("proj-1") }, { slot: "source" }],
    ...over,
  });
  const root = sys({ id: "sa-root", message: "Routing mismatch", severity: "warning", raised_by_rule: "routing-mismatch" });
  const kid = sys({ id: "sa-kid", consequential: true, root_alarm: { id: "sa-root", component: "", component_id: "", message: "Routing mismatch", raised_at: "2026-08-15T14:29:00Z" } });
  const seeded = () => {
    const qc = seed();
    seedSystemHealth(qc, SID, { ...health, alarms: [kid, root] } as unknown as FleetHealth);
    qc.setQueryData([...STANDARDS_KEY], [{ id: uuidFor("sd-std"), namespace: "local", name: "huddle-room", label: "Huddle Room Standard" }]);
    qc.setQueryData([...systemRulesKey(SID)], [
      { name: "no-picture", rule_namespace: "local", label: "No picture on the display", severity: "high", enabled: true, fire_criteria: { expr: "x" }, fire_sustain: "0s", clear_sustain: "0s", explains: [], reads: [], standard: "huddle-room", created_at: "", updated_at: "" },
    ]);
    return qc;
  };

  it("names the rule by its label, the slots and members, and puts the consequence under its root", async () => {
    mountPage(undefined, seeded());
    const why = await screen.findByTestId("alarm-strip");
    const rows = await within(why).findAllByTestId("why-system-alarm");
    expect(rows.map((r) => r.getAttribute("data-alarm"))).toEqual(["sa-root", "sa-kid"]);
    expect(rows[1].getAttribute("data-nested")).toBe("true");
    expect(within(rows[1]).getByTestId("why-rule")).toHaveTextContent("No picture on the display");
    // The rule opens on its own catalog page, not the standard's (#3329).
    expect(within(rows[1]).getByTestId("why-rule").getAttribute("href")).toMatch(/\/event-rules\?open=system%3Alocal%2Fno-picture$/);
    // The slots by name; their members ride the tooltip.
    expect(within(rows[1]).getByTestId("why-slots")).toHaveTextContent(/^display, source$/);
    // Nested under its root, it names no root: the indent says what explains it.
    expect(within(rows[1]).queryByTestId("why-root")).toBeNull();
    // A rule with no label in reach reads by its name.
    expect(within(rows[0]).getByTestId("why-rule")).toHaveTextContent("routing-mismatch");
  });

  it("leaves the rule out when its label says what the message does", async () => {
    const qc = seed();
    seedSystemHealth(qc, SID, { ...health, alarms: [sys({ id: "sa-same", message: "No picture on the display" })] } as unknown as FleetHealth);
    qc.setQueryData([...STANDARDS_KEY], [{ id: uuidFor("sd-std"), namespace: "local", name: "huddle-room", label: "Huddle Room Standard" }]);
    qc.setQueryData([...systemRulesKey(SID)], [
      { name: "no-picture", label: "No picture on the display", severity: "high", enabled: true, fire_criteria: { expr: "x" }, fire_sustain: "0s", clear_sustain: "0s", explains: [], reads: [], standard: "huddle-room", created_at: "", updated_at: "" },
    ]);
    mountPage(undefined, qc);
    const row = (await within(await screen.findByTestId("alarm-strip")).findAllByTestId("why-system-alarm"))[0];
    expect(within(row).queryByTestId("why-rule")).toBeNull();
    expect(within(row).getByTestId("why-slots")).toHaveTextContent("display, source");
  });

  it("acknowledges a system's alarm on the system's route, never /components//", async () => {
    const calls: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      calls.push(`${req.method} ${new URL(req.url).pathname}`);
      return new Response(JSON.stringify({}), { status: 200, headers: { "content-type": "application/json" } });
    });
    mountPage(undefined, seeded());
    const why = await screen.findByTestId("alarm-strip");
    const row = (await within(why).findAllByTestId("why-system-alarm"))[0];
    fireEvent.click(within(row).getByRole("button", { name: "Acknowledge" }));
    await waitFor(() => expect(calls).toContain(`POST /api/v1/systems/${SID}/alarms/sa-root:acknowledge`));
    expect(calls.some((c) => c.includes("/components//"))).toBe(false);
  });
});

// At a glance (#3163, #3069): the system's own starred values and each
// member's, from the one system glance view: the server picks them from each
// value's provenance, so the page reads no endpoint list and no driver catalog.
describe("a system's At a glance", () => {
  const mute = { property_type_name: "mute", label: "Mute", value: "on", is_set: false, from_contract: true, observed_at: new Date().toISOString() };
  const callState = { property_type_name: "call-state", label: "Call State", value: "active", is_set: false, from_contract: false, observed_at: new Date().toISOString() };
  const empty = { keys: [], properties: [], metrics: [], instances: [] };
  const glancing = (o: { own?: boolean; member?: boolean } = { member: true }) => {
    const qc = seed();
    qc.setQueryData([...systemGlanceKey(SID)], {
      ...(o.own ? { ...empty, keys: [{ key: "call-state", lane: "property", every_seconds: 30 }], properties: [callState] } : empty),
      members: o.member ? [{ ...empty, id: MIC, component: "mic-1", keys: [{ key: "mute", lane: "property", every_seconds: 30 }], properties: [mute] }] : [],
    });
    return qc;
  };

  it("lists each member's starred values under the member, below Why", async () => {
    mountPage(`/web/systems/${SID}`, glancing());
    const outer = await screen.findByTestId("system-at-a-glance");
    const card = await within(outer).findByTestId("at-a-glance");
    expect([...card.querySelectorAll("[data-testid^=key-row-]")].map((r) => r.getAttribute("data-testid"))).toEqual(["key-row-mute"]);
    expect(within(card).getByText("mic-1")).toBeTruthy();
    expect(within(card).getByRole("button", { name: "Open mic-1" })).toBeTruthy();
    expect(within(outer).getByText("At a glance")).toBeTruthy();
  });

  // A conduit's driver stars a value it fans out to the room (a meeting
  // platform's call state): the system's own card, first.
  it("leads with the system's own starred values", async () => {
    mountPage(`/web/systems/${SID}`, glancing({ own: true, member: true }));
    const outer = await screen.findByTestId("system-at-a-glance");
    await waitFor(() => expect(within(outer).getAllByTestId("at-a-glance")).toHaveLength(2));
    const [own, member] = within(outer).getAllByTestId("at-a-glance");
    expect(own.querySelector("[data-testid^=key-row-]")?.getAttribute("data-testid")).toBe("key-row-call-state");
    expect(within(own).getByText("Boardroom")).toBeTruthy();
    expect(within(member).getByText("mic-1")).toBeTruthy();
  });

  it("renders no card when nothing is starred", async () => {
    mountPage(`/web/systems/${SID}`, glancing({}));
    await screen.findByTestId("overview-tab");
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByTestId("at-a-glance")).toBeNull();
  });

  it("keeps each member's card across a report that rebuilds the member rows", async () => {
    const qc = glancing();
    mountPage(`/web/systems/${SID}`, qc);
    const card = await screen.findByTestId("at-a-glance");
    qc.setQueryData([...systemMembersKey(SID)], [{ system: "boardroom", system_id: SID, component: "mic-1", component_id: MIC, primary: true, system_count: 1, component_health: "outage" }]);
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.getByTestId("at-a-glance")).toBe(card);
  });

  // The cards follow the system's one topic, never one per member: a topic
  // per member would pass the watch's topic cap on a large system and drop
  // the page's live notices (#3069 review).
  it("follows the system's topic, never one per member", async () => {
    const watch = vi.spyOn(ViewHub.prototype, "watch");
    mountPage(`/web/systems/${SID}`, glancing());
    await screen.findByTestId("at-a-glance");
    await waitFor(() => expect(watch.mock.calls.some(([t]) => t.includes(`system:${SID}`))).toBe(true));
    expect(watch.mock.calls.flatMap(([t]) => t)).not.toContain(`component:${MIC}`);
  });

  // In a blade, the drawer has no Show on Timeline: leaving for the member's
  // page would drop the blade stack (ADR-0129); Open pushes the member instead.
  it("offers no Show on Timeline in a blade", async () => {
    mountBlade("/web/explore", glancing());
    const card = await screen.findByTestId("at-a-glance");
    fireEvent.click(within(within(card).getByTestId("key-row-mute")).getAllByRole("cell")[0]);
    await screen.findByTestId("value-drawer");
    expect(screen.queryByRole("button", { name: "Show on Timeline" })).toBeNull();
  });

  // A reader who may not issue commands: an alarm row's Send command reads
  // both for one who may (#2466), and that is not the glance's.
  it("reads neither the endpoint list nor the driver catalog for the cards", async () => {
    const qc = glancing();
    qc.removeQueries({ queryKey: [...ENDPOINTS_KEY] });
    qc.removeQueries({ queryKey: [...DRIVERS_KEY] });
    qc.setQueryData([...ME_KEY], { ...me, permissions: ["system:read", "component:read", "view:read", "location:read"] });
    const reads: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      reads.push(String(input instanceof Request ? input.url : input));
      return new Response("[]", { status: 200, headers: { "content-type": "application/json" } });
    });
    mountPage(`/web/systems/${SID}`, qc);
    await screen.findByTestId("at-a-glance");
    await new Promise((r) => setTimeout(r, 50));
    expect(reads.filter((u) => /\/(endpoints|drivers)(\?|$)/.test(u))).toEqual([]);
  });

  it("renders the same in a blade", async () => {
    mountBlade("/web/explore", glancing());
    const card = await screen.findByTestId("at-a-glance");
    expect(card.querySelectorAll("[data-testid^=key-row-]")).toHaveLength(1);
  });

  it("opens the system's Timeline lanes on its own starred keys", async () => {
    const qc = glancing({});
    qc.setQueryData([...systemGlanceKey(SID)], { ...empty, keys: [{ key: "room-temperature", lane: "metric", every_seconds: 60 }], members: [] });
    mountPage(`/web/systems/${SID}?tab=timeline`, qc);
    const lane = await screen.findByTestId("timeline-lane-metrics");
    await waitFor(() => expect(lane.textContent).toContain("1"));
    cleanup();
    mountPage(`/web/systems/${SID}?tab=timeline`, glancing({}));
    expect((await screen.findByTestId("timeline-lane-metrics")).textContent).toContain("0");
  });
});

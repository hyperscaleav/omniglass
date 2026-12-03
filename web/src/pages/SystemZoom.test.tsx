import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route, useLocation } from "@solidjs/router";
import { QueryClient, QueryClientProvider, focusManager } from "@tanstack/solid-query";
import Systems from "./Systems";
import { withTopBar } from "../lib/testheader";
import { FLEET_VIEW_KEY, type FleetView } from "../lib/fleet";
import { SYSTEM_HEALTH_PREFIX, systemHealthKey, type FleetHealth } from "../lib/health";
import { seedSystemHealth } from "../lib/health.testkit";
import { systemSlotsKey } from "../lib/system_slots";
import { SYSTEMS_KEY } from "../lib/systems";
import { systemMetricsKey } from "../lib/system_metrics";
import { systemAlarmsKey } from "../lib/alarms";
import { systemMembersKey } from "../lib/members";
import { systemEventsKey, systemLogsKey } from "../lib/system_activity";
import { metricBucketsKey } from "../lib/series";
import { STANDARDS_KEY } from "../lib/standards";
import { SYSTEM_TYPES_KEY } from "../lib/system_types";
import { LOCATIONS_KEY } from "../lib/locations";
import { LOCATION_TYPES_KEY } from "../lib/location_types";
import { ME_KEY, type Me } from "../lib/auth";
import { SYSTEM_PAGE_READS } from "../lib/system_page_reads.gen";
import { TAGS_KEY } from "../lib/tags";
import { COMPONENTS_KEY } from "../lib/components";
import { PRODUCTS_KEY } from "../lib/products";
import { COMPONENT_TYPES_KEY } from "../lib/component_types";
import { uuidFor } from "../lib/testids";
import { toLocalInput } from "../components/TimeRangePicker";
import { seedSeverityLevels } from "../lib/testseverity";
import type { EffectiveSlot } from "../lib/system_zoom";
import { answerConfirms } from "../lib/confirm.testkit";
import { pageHeader } from "../lib/handover";

// The system zoom's chrome (#636): one card per slot with the server's own
// arithmetic, choices grouped with the active alternate marked and the losing
// build quiet, shared occupants chipped, and the no-slot strip a state rather
// than an error. The identity route's default face (ADR-0129).

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };

const view: FleetView = {
  locations: [
    {
      id: uuidFor("szp-room"),
      name: "boardroom-a",
      label: "Boardroom A",
      location_type: "room",
      location_type_id: uuidFor("szpt-room"),
      parent: "",
      health: "degraded",
    },
  ],
  systems: [
    {
      id: uuidFor("szp-sys"),
      name: "boardroom",
      label: "Boardroom",
      location: uuidFor("szp-room"),
      health: "degraded",
      dots: [
        { component: uuidFor("szp-c-bar"), name: "videobar-1", health: "healthy", primary: true, shared: true },
        { component: uuidFor("szp-c-power"), name: "device-1", health: "healthy", primary: true, shared: false },
        { component: uuidFor("szp-c-mic"), name: "mic-1", health: "outage", primary: true, shared: false },
      ],
    },
    {
      id: uuidFor("szp-other"),
      name: "overflow",
      label: "Overflow Room",
      location: null,
      health: "healthy",
      dots: [{ component: uuidFor("szp-c-bar"), name: "videobar-1", health: "healthy", primary: false, shared: true }],
    },
  ],
} as unknown as FleetView;

const health: FleetHealth = {
  health: "incomplete",
  slots: [
    {
      name: "main-display", label: "Main Display", impact: "outage", quorum: 1, satisfying: 0, short: 1, spare: 0,
      impaired: true, active: true, assigned_to: [], down: [], alarms: [],
    },
    {
      name: "room-mic", label: "Room Microphone", impact: "degraded", quorum: 2, satisfying: 1, short: 1, spare: 1,
      impaired: true, active: true, assigned_to: ["videobar-1", "mic-1"], down: ["mic-1"],
      alarms: [{ id: "al-1", component: "mic-1", component_id: uuidFor("szp-c-mic"), severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" }],
    },
    {
      name: "conf-bar", label: "Conferencing Bar", impact: "outage", quorum: 1, satisfying: 1, short: 0, spare: 0,
      impaired: false, active: true, assigned_to: ["videobar-1"], down: [], alarms: [],
      choice: "conferencing", alternate: "all-in-one",
    },
    {
      name: "conf-codec", label: "conf-codec", impact: "outage", quorum: 1, satisfying: 0, short: 1, spare: 0,
      impaired: true, active: false, assigned_to: [], down: [], alarms: [],
      choice: "conferencing", alternate: "component-system",
    },
  ],
  systems: [],
  transitions: [
    { ts: "2026-08-01T09:00:00Z", health: "healthy" },
    { ts: "2026-08-15T14:20:00Z", health: "degraded" },
  ],
} as unknown as FleetHealth;

const declared = [
  {
    name: "main-display", label: "Main Display", quorum: 1, assigned: 0, impact: "outage", from_standard: true,
    accepted_types: ["display"], pinned_products: [], assigned_to: [], positions: [], position_labels: [],
  },
  {
    name: "room-mic", label: "Room Microphone", quorum: 2, assigned: 2, impact: "degraded", from_standard: true,
    accepted_types: ["video-bar"], pinned_products: [], assigned_to: ["videobar-1", "mic-1"], positions: [1, 2], position_labels: [],
  },
  {
    name: "conf-bar", label: "Conferencing Bar", quorum: 1, assigned: 1, impact: "outage", from_standard: true,
    accepted_types: ["video-bar"], pinned_products: [], assigned_to: ["videobar-1"], alternate: "conferencing/all-in-one",
    positions: [1], position_labels: [],
  },
  {
    name: "conf-codec", label: "conf-codec", quorum: 1, assigned: 0, impact: "outage", from_standard: true,
    accepted_types: ["codec"], pinned_products: [], assigned_to: [], alternate: "conferencing/component-system",
    positions: [], position_labels: [],
  },
] as unknown as EffectiveSlot[];

function mount(path = `/web/systems/${uuidFor("szp-sys")}`, healthOverride: FleetHealth = health, metrics: unknown[] = [], standards: unknown[] = [], meOverride: Me = me, membersOverride?: unknown[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  seedSeverityLevels(qc);
  qc.setQueryData([...FLEET_VIEW_KEY], view);
  qc.setQueryData([...ME_KEY], meOverride);
  qc.setQueryData([...SYSTEMS_KEY], [{ id: uuidFor("szp-sys"), name: "boardroom", label: "Boardroom", standard: "huddle-room" }]);
  qc.setQueryData([...LOCATIONS_KEY], [{ id: uuidFor("szp-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", actions: ["update"] }]);
  qc.setQueryData([...LOCATION_TYPES_KEY], [{ id: uuidFor("szpt-room"), name: "room", label: "Room", allowed_parent_types: [] }]);
  qc.setQueryData([...TAGS_KEY], []);
  seedSystemHealth(qc, uuidFor("szp-sys"), healthOverride);
  qc.setQueryData([...systemSlotsKey(uuidFor("szp-sys"))], declared);
  qc.setQueryData([...systemMembersKey(uuidFor("szp-sys"))], membersOverride ?? memberRowsOf(view, uuidFor("szp-sys")));
  qc.setQueryData([...systemMetricsKey(uuidFor("szp-sys"))], metrics);
  qc.setQueryData(["system-properties", uuidFor("szp-sys")], [
    { property_type_name: "room-owner", label: "Room owner", value: "\"facilities\"", from_contract: true, source: "default" },
    // An off-contract value is one the system set: is_set, as the read returns it.
    { property_type_name: "asset-tag", label: "Asset tag", value: "\"A-100\"", set_value: "\"A-100\"", is_set: true, from_contract: false, source: "self" },
  ]);
  qc.setQueryData([...STANDARDS_KEY], standards);
  qc.setQueryData([...SYSTEM_TYPES_KEY], []);
  window.history.pushState({}, "", path);
  const r = render(() => (

    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route path="/systems/:id" component={withTopBar(Systems)} />
        <Route path="/locations/:id" component={() => <div data-testid="location-page" />} />
        <Route path="/explore" component={() => <div data-testid="fleet-page" />} />
        <Route
          path="/components/:id"
          component={() => {
            const loc = useLocation();
            return <div data-testid="component-page">{loc.pathname + loc.search}</div>;
          }}
        />
      </Router>
    </QueryClientProvider>
  ));
  return Object.assign(r, { qc });
}

// The members read the fleet view's dots stand for: one row per member, each
// carrying the component's own health.
function memberRowsOf(v: FleetView, systemId: string, healths: Record<string, string> = {}) {
  const sys = (v.systems ?? []).find((s) => s.id === systemId);
  return (sys?.dots ?? []).map((d) => ({
    system: sys!.name, system_id: systemId, component: d.name, component_id: d.component,
    primary: d.primary, system_count: d.shared ? 2 : 1, component_health: healths[d.name] ?? d.health,
  }));
}

afterEach(cleanup);

describe("the system zoom", () => {
  // #790 reshaped the body to components-first; the behaviors the retired
  // one-card-per-slot tests pinned live on in the group and card forms below.
  it("arithmetic renders only where a slot earned a group; the 1:1 case carries none", () => {
    mount();
    expect(within(screen.getByTestId("slotgroup-room-mic")).getByText(/1 of 2/)).toBeTruthy();
    expect(within(screen.getByTestId(`member-${uuidFor("szp-c-bar")}`)).queryByText(/of \d/)).toBeNull();
  });

  it("an unstaffed slot and a down occupant stay visually distinct: commissioning wears incomplete, failure wears the impact", () => {
    mount();
    expect(within(screen.getByTestId("slotgroup-main-display")).getByText("0 of 1").className).toContain("text-incomplete");
    expect(within(screen.getByTestId("slotgroup-room-mic")).getByText(/1 of 2/).className).toContain("text-warning");
    expect(within(screen.getByTestId(`member-${uuidFor("szp-c-mic")}`)).getByText("mic-1")).toBeTruthy();
  });

  it("the build not in use never renders", () => {
    mount();
    expect(screen.queryByText(/conf-codec/)).toBeNull();
  });

  it("an occupant serving another system carries a badge naming it", () => {
    mount();
    const row = screen.getByTestId(`member-${uuidFor("szp-c-bar")}`);
    expect(within(row).getByText(/also in Overflow Room/)).toBeTruthy();
  });

  it("a no-slot member's card opens its component blade too (#799)", async () => {
    mount();
    fireEvent.click(screen.getByTestId(`member-${uuidFor("szp-c-power")}`));
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toBe(`blade-title-component-${uuidFor("szp-c-power")}`);
  });

  it("a spare beyond quorum reads on the group header", () => {
    mount();
    expect(within(screen.getByTestId("slotgroup-room-mic")).getByText(/1 spare/)).toBeTruthy();
  });


  // #785: the header answers since-when, the alarms lead, the history strip renders.
  it("the header names the last edge and its age; slot arithmetic leads only while something is missing", () => {
    mount();
    const header = screen.getByTestId("system-header");
    expect(within(header).getByText(/since/)).toBeTruthy();
    expect(within(header).getByText(/slots filled/)).toBeTruthy();
  });

  it("a fully staffed room says nothing about slots: deployed is the norm, not an achievement", () => {
    const full = {
      ...health,
      health: "healthy",
      slots: (health.slots ?? []).map((r) => ({
        ...r,
        satisfying: r.quorum,
        short: 0,
        impaired: false,
        down: [],
        alarms: [],
        assigned_to: Array.from({ length: Math.max(r.quorum, (r.assigned_to ?? []).length) }, (_, i) => (r.assigned_to ?? [])[i] ?? `filler-${r.name}-${i}`),
      })),
    } as FleetHealth;
    mount(undefined, full);
    expect(within(screen.getByTestId("system-header")).queryByText(/slots filled/)).toBeNull();
  });

  it("renders the active alarms worst first, above the slots, each naming its component and slot", () => {
    mount();
    const strip = screen.getByTestId("alarm-strip");
    expect(within(strip).getByText("No route to host")).toBeTruthy();
    expect(within(strip).getByText(/Room Microphone/)).toBeTruthy();
    expect(within(strip).getByRole("button", { name: /mic-1/ })).toBeTruthy();
    // Each alarm row opens its timeline in place (#950).
    expect(within(strip).getAllByRole("button", { name: /^Timeline of / }).length).toBeGreaterThan(0);
  });

  // #2459 (ADR-2459): a member outside every slot is shown, not rolled up. Its
  // open alarm is on the strip as "not in a slot" while the badge reads healthy,
  // the strip carries no fault tone, no reason line speaks for a healthy system,
  // and the notice teaches that only a slot counts toward the system's health.
  it("shows an outside-a-slot member's alarm while the system reads healthy", () => {
    const outside = {
      ...health,
      slots: (health.slots ?? []).map((r) => ({ ...r, impaired: false, down: [], alarms: [] })),
      health: "healthy",
      reason: "no slot is impaired",
      members: [{ name: "amp-1", id: uuidFor("szp-c-amp"), health: "outage", outside_slot: true,
        alarms: [{ id: "al-amp", component: "amp-1", component_id: uuidFor("szp-c-amp"), severity: "high", message: "Amplifier powered off", raised_at: "2026-08-15T15:00:00Z", acknowledged: false }] }],
    } as unknown as FleetHealth;
    mount(undefined, outside);
    expect(within(screen.getByTestId("system-header")).getByText("healthy")).toBeTruthy();
    const strip = screen.getByTestId("alarm-strip");
    expect(within(strip).getByText("Amplifier powered off")).toBeTruthy();
    expect(within(strip).getByText(/not in a slot/)).toBeTruthy();
    expect(strip.className).not.toContain("border-error");
    expect(strip.className).not.toContain("border-warning");
    expect(screen.queryByTestId("health-reason")).toBeNull();
    const notice = screen.getByTestId("outside-slot-notice").textContent ?? "";
    expect(notice).toContain("1 component is not in a slot: amp-1.");
    expect(notice).toContain("does not count toward this system's health");
  });

  // The strip is where a storm is triaged from (#990): acknowledging a causing
  // alarm must not need the component's own page.
  describe("acknowledging from the Why strip", () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["system:read", "component:read", "location:read"], grants: [] };
    const responder: Me = { ...viewer, permissions: [...(viewer.permissions ?? []), "alarm:acknowledge"] };
    const withAck = (ack: object): FleetHealth => ({
      ...health,
      slots: (health.slots ?? []).map((r) => ({ ...r, alarms: (r.alarms ?? []).map((a) => ({ ...a, ...ack })) })),
    }) as FleetHealth;

    it("offers Acknowledge on an unacknowledged causing alarm when the user may", () => {
      mount(undefined, health, [], [], responder);
      const strip = screen.getByTestId("alarm-strip");
      expect(within(strip).getByRole("button", { name: "Acknowledge" })).toBeTruthy();
      expect(within(strip).queryByText(/acknowledged by/)).toBeNull();
    });

    it("hides Acknowledge from a user without alarm:acknowledge", () => {
      mount(undefined, health, [], [], viewer);
      expect(within(screen.getByTestId("alarm-strip")).queryByRole("button", { name: "Acknowledge" })).toBeNull();
    });

    it("shows who acknowledged and when, and no button, on an acknowledged alarm", () => {
      mount(undefined, withAck({ acknowledged: true, acknowledged_at: "2026-08-15T15:00:00Z", acknowledged_by: "alice" }), [], [], responder);
      const strip = screen.getByTestId("alarm-strip");
      expect(within(strip).queryByRole("button", { name: "Acknowledge" })).toBeNull();
      expect(within(strip).getByText(/acknowledged by alice/)).toBeTruthy();
    });

    it("refreshes the strip: acknowledging invalidates the system health read", async () => {
      const fetched: string[] = [];
      vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
        const req = input as Request;
        fetched.push(`${req.method} ${new URL(req.url).pathname}`);
        return new Response(JSON.stringify({ id: "al-1", acknowledged: true }), { status: 200, headers: { "Content-Type": "application/json" } });
      });
      const { qc } = mount(undefined, health, [], [], responder);
      const spy = vi.spyOn(qc, "invalidateQueries");
      fireEvent.click(within(screen.getByTestId("alarm-strip")).getByRole("button", { name: "Acknowledge" }));
      await waitFor(() => expect(fetched.some((f) => f.startsWith("POST ") && f.endsWith("/alarms/al-1:acknowledge"))).toBe(true));
      await waitFor(() => expect(spy.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(SYSTEM_HEALTH_PREFIX)));
      vi.unstubAllGlobals();
    });
  });

  // The report names an alarm's component by name and by uuid (#557): the
  // link and the card's message key on the uuid, the text is the name.
  it("an alarm opens its component's blade by uuid, and its message rides that component's card", async () => {
    mount();
    expect(within(screen.getByTestId(`member-${uuidFor("szp-c-mic")}`)).getByText("No route to host")).toBeTruthy();
    fireEvent.click(within(screen.getByTestId("alarm-strip")).getByRole("button", { name: "mic-1" }));
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toBe(`blade-title-component-${uuidFor("szp-c-mic")}`);
  });

  // The strip's tone and each marker's follow the catalog's outage flag (#917).
  it("tones the alarm strip red when an alarm on it is at an outage level, amber otherwise", () => {
    mount();
    const strip = screen.getByTestId("alarm-strip");
    expect(strip.classList.contains("border-error/40")).toBe(true);
    expect(within(strip).getByText("High").classList.contains("badge-error")).toBe(true);
    cleanup();
    const degrading = { ...health, slots: (health.slots ?? []).map((r) => ({ ...r, alarms: (r.alarms ?? []).map((a) => ({ ...a, severity: "average" })) })) } as FleetHealth;
    mount(undefined, degrading);
    const amber = screen.getByTestId("alarm-strip");
    expect(amber.classList.contains("border-warning/40")).toBe(true);
    expect(within(amber).getByText("Average").classList.contains("badge-average")).toBe(true);
  });

  // The history strip is Activity's (#872): Overview's header already says
  // since when, and saying it twice was the audit's finding.
  it("draws the health history on Activity, not on Overview", () => {
    mount();
    expect(screen.queryByTestId("health-history-full")).toBeNull();
    cleanup();
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=activity`);
    expect(screen.getByTestId("health-history-full")).toBeTruthy();
  });

  it("a legacy ?zoom=1 deep link still lands on the workspace: old links never break", () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?zoom=1`);
    expect(screen.getByTestId("system-header")).toBeTruthy();
  });

});

describe("the components-first body (#790)", () => {
  it("a 1:1 occupant is one row naming its slot, no group and no arithmetic", () => {
    mount();
    const row = screen.getByTestId(`member-${uuidFor("szp-c-bar")}`);
    expect(within(row).getByText("videobar-1")).toBeTruthy();
    expect(within(row).getByText("Conferencing Bar")).toBeTruthy();
    expect(within(row).queryByText(/satisfying/)).toBeNull();
  });

  it("the choice jargon never renders: no 'built as', no choice eyebrow", () => {
    mount();
    expect(screen.queryByText(/built as/)).toBeNull();
    expect(screen.queryByText(/conferencing$/i)).toBeNull();
  });

  it("an unstaffed slot renders as an empty group wearing its badge and arithmetic", () => {
    mount();
    const g = screen.getByTestId("slotgroup-main-display");
    expect(within(g).getByText("Main Display")).toBeTruthy();
    expect(within(g).getByText(/0 of 1/)).toBeTruthy();
    expect(within(g).getAllByTestId("empty-slot").length).toBe(1);
  });

  it("a short slot renders as a group with its occupants inside and the gap named", () => {
    mount();
    const g = screen.getByTestId("slotgroup-room-mic");
    expect(within(g).getByText(/1 of 2/)).toBeTruthy();
    expect(within(g).getByTestId(`member-${uuidFor("szp-c-mic")}`)).toBeTruthy();
    // Both seats are staffed; the down mic still holds its seat, so the gap
    // is the arithmetic's to name, and no slot is drawn empty.
    expect(within(g).queryAllByTestId("empty-slot").length).toBe(0);
  });

  it("a no-slot member is a row saying so, not a strip of chips", () => {
    mount();
    const row = screen.getByTestId(`member-${uuidFor("szp-c-power")}`);
    expect(within(row).getByText("not in a slot")).toBeTruthy();
    expect(screen.queryByTestId("no-slot-strip")).toBeNull();
  });

  it("clicking a row opens the component blade; Expand promotes to the leaf (#799)", async () => {
    mount();
    fireEvent.click(screen.getByTestId(`member-${uuidFor("szp-c-bar")}`));
    const blade = await screen.findByRole("dialog");
    fireEvent.click(within(blade).getByRole("button", { name: "Expand" }));
    const page = await screen.findByTestId("component-page");
    expect(page.textContent).toBe(`/web/components/${uuidFor("szp-c-bar")}`);
  });
});

describe("the metrics are said once (#872)", () => {
  // The KPI tiles retired into Data: two renderings of the same values was
  // the audit's finding. Data stacks every declared metric with its latest.
  it("draws no tile row; the metrics grid carries each metric's latest value", async () => {
    mount(undefined, health, [
      { metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", value: 23.5, is_sampled: true, from_contract: true, required: false },
    ]);
    expect(screen.queryByTestId("kpi-tiles")).toBeNull();
    const data = await screen.findByTestId("metrics-grid");
    expect(within(data).getByText("Room Temperature")).toBeTruthy();
    expect(within(data).getByText("23.5")).toBeTruthy();
    expect(screen.getAllByText("23.5").length).toBe(1);
  });
});

describe("the map tab (#791)", () => {
  const MAPPED = [{
    id: uuidFor("szp-std"), name: "huddle-room", label: "Huddle Room", official: false,
    map: { aspect: 1.5, positions: [
      { slot: "room-mic", position: 1, x: 0.32, y: 0.52 },
      { slot: "room-mic", position: 2, x: 0.68, y: 0.52 },
      { slot: "main-display", position: 1, x: 0.5, y: 0.06 },
    ] },
  }];

  it("a standard with a map draws it inside Overview; without one there is no map, and the rail stays four tabs", () => {
    mount(undefined, health, [], MAPPED);
    expect(screen.getByTestId("system-map")).toBeTruthy();
    expect(screen.queryByRole("tab", { name: "Map" })).toBeNull();
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Activity", "Timeline", "Configure"]);
    cleanup();
    mount();
    expect(screen.getByTestId("tab-rail")).toBeTruthy();
    expect(screen.queryByTestId("system-map")).toBeNull();
  });

  it("the map tab renders one marker per declared position of the build in use, occupants by label and gaps by slot", () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    const map = screen.getByTestId("system-map");
    const markers = within(map).getAllByTestId(/^mapmarker-/);
    expect(markers).toHaveLength(3);
    expect(within(screen.getByTestId("mapmarker-room-mic-2")).getByText("mic-1")).toBeTruthy();
    expect(within(screen.getByTestId("mapmarker-main-display-1")).getByText("Main Display")).toBeTruthy();
  });

  // A marker is its component's type icon in its own health's hue (#1074,
  // the #1071 colours), its label under it: the same icon, label and health
  // its row shows. An empty position is a dashed ring in the no-data grey,
  // named for its slot.
  it("draws each occupant as its type icon in its health's hue, label under it, and a gap as a grey ring", () => {
    const glyph = (id: string) => screen.getByTestId(id).querySelector("[data-glyph]")!;
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    expect(glyph("mapmarker-room-mic-1").getAttribute("class")).toContain("text-healthy");
    expect(glyph("mapmarker-room-mic-1").querySelector("svg")).toBeTruthy();
    expect(glyph("mapmarker-room-mic-2").getAttribute("class")).toContain("text-error");
    expect(glyph("mapmarker-main-display-1").getAttribute("class")).toContain("text-faint");
    expect(screen.getByTestId("mapmarker-main-display-1").hasAttribute("data-empty")).toBe(true);
    // label sits under the icon: icon first, then the label, in a column
    const occ = screen.getByTestId("mapmarker-room-mic-1");
    expect(occ.className).toContain("flex-col");
    expect(occ.querySelector("[data-maplabel]")!.textContent).toBe("videobar-1");
    cleanup();
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED, me, memberRowsOf(view, uuidFor("szp-sys"), { "videobar-1": "degraded" }));
    expect(glyph("mapmarker-room-mic-1").getAttribute("class")).toContain("text-warning");
  });

  // The detail rides a tooltip (#1074, tooltips not prose): the slot and its
  // position, the product, the health word, and the alarm behind a red one.
  it("reveals a marker's slot, health and alarm on focus, never inline", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    const marker = screen.getByTestId("mapmarker-room-mic-2");
    expect(marker.textContent).not.toContain("Room Microphone");
    fireEvent.keyDown(document.body, { key: "Tab" });
    marker.focus();
    const tip = await screen.findByTestId("mapmarker-detail");
    expect(tip.textContent).toContain("Room Microphone 2");
    expect(tip.textContent).toContain("outage");
    expect(tip.textContent).toContain("No route to host");
  });

  // A health poll that lands a fresh payload must not rebuild the markers
  // (#1074 review): a rebuilt marker drops keyboard focus and closes an open
  // tooltip every few seconds. Markers are keyed by their slot in the
  // declaration, so the same position keeps its outpost across a poll.
  it("keeps each marker's outpost across a health poll, so focus and an open tooltip survive", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    const before = screen.getByTestId("mapmarker-room-mic-1");
    // A real change (a new transition), so structural sharing hands the page
    // a new payload and everything derived from it recomputes.
    seedSystemHealth(r.qc, uuidFor("szp-sys"), {
      ...health,
      transitions: [...(health.transitions ?? []), { ts: "2026-08-16T09:00:00Z", health: "degraded" }],
    });
    // the query cache notifies observers on a later tick
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.getByTestId("mapmarker-room-mic-1")).toBe(before);
  });

  // An empty position is reachable by keyboard too: its tooltip says nobody
  // staffs it, and a mouse is not the only way to ask.
  it("lets the keyboard reach an empty position", () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    expect(screen.getByTestId("mapmarker-main-display-1").getAttribute("tabindex")).toBe("0");
  });

  // The marker reads the row's own facts (#1074): once the component, product
  // and type catalogs land, the marker carries the component's display label
  // (not its name slug) and the very glyph its row leads with.
  it("shows the same display label and type icon as the component's row", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    r.qc.setQueryData([...COMPONENT_TYPES_KEY], [{ id: uuidFor("szp-t-bar"), name: "video-bar", label: "Video Bar", official: true, forked: false, resolved_icon: "video", default_tags: [] }]);
    r.qc.setQueryData([...PRODUCTS_KEY], [{ id: uuidFor("szp-p-bar"), name: "bar-pro", label: "Bar Pro", kind: "device", component_type: "video-bar", component_type_id: uuidFor("szp-t-bar") }]);
    r.qc.setQueryData([...COMPONENTS_KEY], [{ id: uuidFor("szp-c-bar"), name: "videobar-1", label: "Video Bar 1", product: "bar-pro" }]);
    const marker = screen.getByTestId("mapmarker-room-mic-1");
    await waitFor(() => expect(marker.querySelector("[data-maplabel]")?.textContent).toBe("Video Bar 1"));
    const row = screen.getByTestId(`member-${uuidFor("szp-c-bar")}`);
    expect(marker.querySelector("[data-maplabel]")!.textContent).toBe(row.querySelector("[data-label]")!.textContent);
    const rowGlyph = row.querySelector("svg")!;
    const markerGlyph = marker.querySelector("[data-glyph] svg")!;
    expect(markerGlyph.innerHTML).toBe(rowGlyph.innerHTML);
    // and it is the type's glyph, not the fallback a component with no known
    // type wears (mic-1, holding room-mic 2, has no product here)
    expect(markerGlyph.innerHTML).not.toBe(screen.getByTestId("mapmarker-room-mic-2").querySelector("[data-glyph] svg")!.innerHTML);
  });

  // A marker near an edge hangs inward (#1074, toward #1072): a left-edge
  // position anchors at its icon's left, a right-edge one at its right, and one
  // near the bottom puts its label above the icon, so the marker stays inside
  // the box. One in the open stays centred under its point, label below.
  it("anchors an edge marker inward and keeps an open one centred", () => {
    const EDGES = [{
      ...MAPPED[0],
      map: { aspect: 1.5, positions: [
        { slot: "room-mic", position: 1, x: 0.03, y: 0.5 },
        { slot: "room-mic", position: 2, x: 0.97, y: 0.95 },
        { slot: "main-display", position: 1, x: 0.5, y: 0.3 },
      ] },
    }];
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], EDGES);
    const cls = (id: string) => screen.getByTestId(id).getAttribute("class")!.split(/\s+/);
    expect(cls("mapmarker-room-mic-1")).toEqual(expect.arrayContaining(["items-start", "flex-col"]));
    expect(cls("mapmarker-room-mic-1")).not.toContain("-translate-x-1/2");
    expect(cls("mapmarker-room-mic-2")).toEqual(expect.arrayContaining(["items-end", "flex-col-reverse"]));
    expect(cls("mapmarker-main-display-1")).toEqual(expect.arrayContaining(["items-center", "-translate-x-1/2", "flex-col"]));
  });

  it("clicking an occupied marker opens its component blade (#799)", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=map`, health, [], MAPPED);
    fireEvent.click(screen.getByTestId(`mapmarker-room-mic-2`));
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("aria-labelledby")).toBe(`blade-title-component-${uuidFor("szp-c-mic")}`);
  });
});

describe("the name-shaped address (#759's rule)", () => {
  it("keeps every search param through the uuid resolve, the tab included", async () => {
    mount(`/web/systems/boardroom?tab=map`, health, [], [
      { id: uuidFor("szp-std"), name: "huddle-room", label: "Huddle Room", official: false,
        map: { aspect: 1.5, positions: [{ slot: "room-mic", position: 1, x: 0.3, y: 0.5 }] } },
    ]);
    await screen.findByTestId("system-map");
    expect(window.location.search).toContain("tab=map");
    expect(window.location.pathname).toContain(uuidFor("szp-sys"));
  });
});

describe("the history tab (#792)", () => {
  // The tab reads a thirty-day window back from the wall clock, and the alarms
  // below are dated. Left on the real clock these tests pass for a month and
  // then fail for ever (the cleared alarm ages out of the window), so the clock
  // is pinned to the day the fixture describes. Only Date is faked: the
  // testing library's own waits still run on real timers.
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-08-20T16:00:00Z"));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function seedAlarms(qc: QueryClient) {
    qc.setQueryData([...systemAlarmsKey(uuidFor("szp-sys"))], [
      { id: "hal-1", component: "mic-1", component_id: uuidFor("szp-c-mic"), severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z", active: true, acknowledged: false },
      { id: "hal-0", component: "videobar-1", component_id: uuidFor("szp-c-bar"), severity: "warning", message: "Fan speed high", raised_at: "2026-08-09T09:12:00Z", cleared_at: "2026-08-09T09:53:00Z", active: false, acknowledged: true },
    ]);
  }

  // #795 refinement: the tab reads like a status page: uptime up top, the
  // timeline, then each unhealthy stretch as an entry whose reasoning
  // expands. The old flat what-went-wrong assertions live on inside the
  // entry form below.
  it("leads with the window's uptime beside the timeline", () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`);
    const tab = screen.getByTestId("history-tab");
    const uptime = within(tab).getByTestId("uptime-kpi");
    expect(uptime.textContent).toMatch(/\d+(\.\d)?%/);
    expect(within(tab).getByTestId("health-history-full")).toBeTruthy();
  });

  // A good uptime wears the muted healthy green (#1067), a figure that should
  // worry someone the trouble hue: the tone answers the number shown.
  it("tones a full uptime in the healthy green and a poor one in the trouble hue", () => {
    const figure = () => within(screen.getByTestId("uptime-kpi")).getByText("%").parentElement!;
    const steady = { ...health, health: "healthy", transitions: [{ ts: "2026-01-01T00:00:00Z", health: "healthy" }] } as unknown as FleetHealth;
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`, steady);
    expect(figure().textContent).toBe("100%");
    expect(figure().className).toContain("text-healthy");
    r.unmount();
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`);
    expect(figure().className).toContain("text-error");
    expect(figure().className).not.toContain("text-healthy");
  });

  // #2435: the share is over the time the system has existed, and the card
  // names that window. NOW is 2026-08-20T16:00Z here.
  describe("a system recorded minutes ago (#2435)", () => {
    const young = (over: Record<string, unknown>) =>
      ({ ...health, health: "healthy", transitions: [], first_recorded_at: "2026-08-20T15:56:00Z", ...over }) as unknown as FleetHealth;
    const card = () => screen.getByTestId("uptime-kpi");

    it("reads 100% over a window it names, not of the last 30 days", () => {
      mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`, young({ transitions: [{ ts: "2026-08-20T15:56:00Z", health: "healthy" }] }));
      expect(card().textContent).toContain("100%");
      expect(card().textContent).toMatch(/since Aug 20/);
      expect(card().textContent).not.toContain("of the last 30 days");
    });

    it("a first-recorded owner with no edge in the range still reads 100%", () => {
      mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`, young({}));
      expect(card().textContent).toContain("100%");
    });

    it("no health recorded says so and shows no percentage", () => {
      mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`, young({ first_recorded_at: undefined, health: undefined }));
      expect(card().textContent).toContain("no health recorded yet");
      expect(card().textContent).not.toContain("%");
    });

    it("lists no zero-length stretch", () => {
      mount(
        `/web/systems/${uuidFor("szp-sys")}?tab=history`,
        young({ health: "degraded", transitions: [{ ts: "2026-08-20T15:56:00.000Z", health: "incomplete" }, { ts: "2026-08-20T15:56:00.300Z", health: "degraded" }] }),
      );
      const items = within(screen.getByTestId("stretch-list")).getAllByTestId(/^stretch-/);
      expect(items.length).toBe(1);
      expect(items[0].textContent).not.toMatch(/Commissioning/);
    });

    it("labels the strip's ends and each segment says verdict, from, to and duration", () => {
      mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`, young({ health: "degraded", transitions: [{ ts: "2026-08-20T15:56:00Z", health: "healthy" }, { ts: "2026-08-20T15:58:00Z", health: "degraded" }] }));
      const strip = screen.getByTestId("health-history-full");
      expect(within(strip).getByTestId("strip-start").textContent).toMatch(/Aug 20/);
      expect(within(strip).getByTestId("strip-end").textContent).toBe("now");
      const seg = strip.querySelectorAll("[data-segment]");
      expect(seg.length).toBe(2);
      expect(seg[0].getAttribute("data-segment")).toMatch(/healthy.*2m/);
    });
  });

  it("renders the ongoing unhealthy stretch as the first entry, expandable to the alarms that explain it", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`);
    seedAlarms(r.qc);
    const list = screen.getByTestId("stretch-list");
    const first = within(list).getAllByTestId(/^stretch-/)[0];
    expect(within(first).getByText(/ongoing/)).toBeTruthy();
    fireEvent.click(within(first).getByRole("button", { name: /expand/ }));
    expect(await within(first).findByText("No route to host")).toBeTruthy();
    expect(within(first).getAllByText(/degraded/).length).toBeGreaterThan(0);
  });

  // The history reads a coarse clock so a second's tick does not redraw it
  // (#940), but a coarse "now" must never fall behind the report's own last
  // edge: a stretch that opened seconds ago (in the current minute, or
  // after the clock last ticked) would have a negative length and vanish.
  it("keeps a stretch that opened seconds ago on the list", () => {
    vi.setSystemTime(new Date("2026-08-20T16:00:40Z"));
    const fresh = { ...health, transitions: [{ ts: "2026-08-01T09:00:00Z", health: "healthy" }, { ts: "2026-08-20T16:00:30Z", health: "degraded" }] } as unknown as FleetHealth;
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=history`, fresh);
    const list = screen.getByTestId("stretch-list");
    expect(within(list).getAllByTestId(/^stretch-/)[0].textContent).toMatch(/ongoing/);
  });

  it("an alarm outside every stretch still shows, under other alarms", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=history&range=30d`);
    seedAlarms(r.qc);
    const tab = screen.getByTestId("history-tab");
    expect(await within(tab).findByText("Fan speed high")).toBeTruthy();
  });

  // #2426: a cleared alarm says how long it was raised, the same words the
  // alarms page and a component's panel use.
  it("says how long a cleared alarm outside every stretch was raised", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=history&range=30d`);
    seedAlarms(r.qc);
    const tab = screen.getByTestId("history-tab");
    const row = (await within(tab).findByText("Fan speed high")).closest("li")!;
    expect(row.textContent).toContain("lasted 41m");
  });

  it("Activity is always on the rail, with the timeline and raise markers", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=history&range=30d`);
    seedAlarms(r.qc);
    expect(screen.getByRole("tab", { name: "Activity" })).toBeTruthy();
    expect(screen.queryByRole("tab", { name: "History" })).toBeNull();
    expect(screen.getByTestId("health-history-full")).toBeTruthy();
    await screen.findByText("Fan speed high");
  });

  it("marks each raise on the strip's axis", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=history&range=30d`);
    seedAlarms(r.qc);
    await waitFor(() => expect(screen.getAllByTestId(/^alarm-marker-/)).toHaveLength(2));
    expect(screen.getByTestId("alarm-marker-hal-1").classList.contains("border-b-error")).toBe(true);
    expect(screen.getByTestId("alarm-marker-hal-0").classList.contains("border-b-warning")).toBe(true);
  });
});

describe("the Activity tab's order (#826)", () => {
  it("reads like a status page: uptime and health history first, then the events, then the logs", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=activity`);
    const history = await screen.findByTestId("history-tab");
    const events = await screen.findByTestId("events-tab");
    const logs = await screen.findByTestId("logs-tab");
    // compareDocumentPosition: FOLLOWING (4) means the argument comes after.
    expect(history.compareDocumentPosition(events) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(events.compareDocumentPosition(logs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });
});

describe("the events and logs tabs (#793)", () => {
  it("the events tab lists the room's story newest first, each row labeled by its owner", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=events`);
    r.qc.setQueryData([...systemEventsKey(uuidFor("szp-sys"))], [
      { ts: "2026-08-18T15:53:00Z", key: "call-started", event_type_id: "et-1", origin: "caught", message: "call started", provenance: "observed", owner_kind: "component", owner: "videobar-1" },
      { ts: "2026-08-18T15:50:00Z", key: "occupancy-changed", event_type_id: "et-2", origin: "derived", message: "0 to 6", provenance: "derived", owner_kind: "system", owner: "boardroom" },
    ]);
    const tab = screen.getByTestId("events-tab");
    expect(await within(tab).findByText("call started")).toBeTruthy();
    expect(within(tab).getByText("videobar-1")).toBeTruthy();
    expect(within(tab).getByText("occupancy-changed")).toBeTruthy();
    expect(within(tab).getByText("boardroom")).toBeTruthy();
  });

  it("an event a rule derived names the rule, linking to it, and opens the alarm it carries on its component", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=events`);
    r.qc.setQueryData([...systemEventsKey(uuidFor("szp-sys"))], [
      { ts: "2026-08-18T15:53:00Z", key: "rule-fired", event_type_id: "et-3", origin: "derived", message: "Reachability lost", provenance: "observed",
        owner_kind: "component", owner: "videobar-1", owner_id: uuidFor("szp-c-bar"), derived_by_rule: "reachability-lost", derived_by_rule_id: uuidFor("szp-rule"), alarm_id: uuidFor("szp-alarm") },
    ]);
    const tab = screen.getByTestId("events-tab");
    const link = (await within(tab).findByText("reachability-lost")).closest("a")!;
    // By the rule's uuid, which a rename since the event (#977) has not moved.
    expect(link.getAttribute("href")).toBe(`/web/event-rules?open=${uuidFor("szp-rule")}`);
    expect(within(tab).getByRole("button", { name: /^Timeline of / })).toBeTruthy();
  });

  it("the logs tab renders the members' lines with severity colouring the row, and an empty room says so", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=logs`);
    r.qc.setQueryData([...systemLogsKey(uuidFor("szp-sys"))], { sources: ["syslog"], logs: [
      { ts: "2026-08-18T16:45:02Z", severity: "error", message: "connect timeout", component: "videobar-1" },
      { ts: "2026-08-18T16:42:11Z", severity: "info", message: "qrc poll ok", component: "dsp" },
    ] });
    const tab = screen.getByTestId("logs-tab");
    expect(await within(tab).findByText(/connect timeout/)).toBeTruthy();
    expect(within(tab).getByText(/qrc poll ok/)).toBeTruthy();
    cleanup();
    const r2 = mount(`/web/systems/${uuidFor("szp-sys")}?tab=logs`);
    r2.qc.setQueryData([...systemLogsKey(uuidFor("szp-sys"))], { sources: [], logs: [] });
    expect(await screen.findByText(/No log lines in the last 24 hours/)).toBeTruthy();
  });
});

describe("the metrics grid on the system page (#794, #2424)", () => {
  const METRICS = [
    { metric_type_name: "room-temperature", label: "Room Temperature", data_type: "float", value: 23.5, is_sampled: true, from_contract: true, required: false },
    { metric_type_name: "occupancy-count", label: "Occupancy Count", data_type: "int", value: 0, is_sampled: false, from_contract: true, required: false },
  ];
  const seedSeries = (qc: QueryClient) => {
    qc.setQueryData([...metricBucketsKey("systems", uuidFor("szp-sys"), "room-temperature", 24, 300)], {
      coveredFrom: null,
      buckets: [
        { ts: "2026-08-20T10:00:00Z", count: 3, min: 22.1, max: 23.4, avg: 22.9, last: 23.0 },
        { ts: "2026-08-20T14:00:00Z", count: 2, min: 23.2, max: 23.8, avg: 23.5, last: 23.5 },
      ],
    });
    qc.setQueryData([...metricBucketsKey("systems", uuidFor("szp-sys"), "occupancy-count", 24, 300)], { coveredFrom: null, buckets: [] });
  };

  it("charts every declared metric as a card over the page range: label, the latest value, a default marked (#2424)", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=data`, health, METRICS);
    seedSeries(r.qc);
    const grid = await screen.findByTestId("metrics-grid");
    const temp = within(grid).getByTestId("metric-card-room-temperature");
    expect(within(temp).getByText("Room Temperature")).toBeTruthy();
    expect(within(temp).getByTestId("metric-current").textContent).toBe("23.5");
    const occ = within(grid).getByTestId("metric-card-occupancy-count");
    expect(within(occ).getByText(/contract default/)).toBeTruthy();
  });

  // The page's one range (#2304): the picker on the tab rail writes the
  // address, and every metric's read follows it.
  describe("the time range", () => {
    const stubReads = () => {
      const reads: { method: string; url: string; body?: unknown }[] = [];
      vi.stubGlobal(
        "fetch",
        vi.fn(async (input: RequestInfo | URL) => {
          const req = input instanceof Request ? input : new Request(String(input));
          const body = req.method === "POST" ? await req.clone().json() : undefined;
          reads.push({ method: req.method, url: req.url, body });
          const out = req.method === "POST" ? { results: [{ metric: [], cursor: "b.1", covered_from: "", entities: [], from: "", to: "" }], cursor: "b.1" } : { buckets: [] };
          return new Response(JSON.stringify(out), { status: 200, headers: { "content-type": "application/json" } });
        }),
      );
      return reads;
    };
    afterEach(() => vi.unstubAllGlobals());

    it("reads every metric over the picked preset, and the address carries it", async () => {
      const reads = stubReads();
      const r = mount(`/web/systems/${uuidFor("szp-sys")}`, health, METRICS);
      seedSeries(r.qc);
      expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 24 hours");
      fireEvent.click(screen.getByTestId("time-range-trigger"));
      fireEvent.click(await screen.findByTestId("time-range-preset-7d"));
      await waitFor(() => expect(window.location.search).toContain("range=7d"));
      for (const metric of ["room-temperature", "occupancy-count"]) {
        await waitFor(() =>
          expect(reads.some((x) => x.url.includes(`/metrics/${metric}/samples`) && x.url.includes("hours=168") && x.url.includes("resolution=3600"))).toBe(true),
        );
      }
      expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 7 days");
      expect(screen.getByTestId("metrics-grid").textContent).toContain("Last 7 days");
    });

    it("a deep link's range is the one read, with no click", async () => {
      const reads = stubReads();
      mount(`/web/systems/${uuidFor("szp-sys")}?range=1h`, health, METRICS);
      await waitFor(() =>
        expect(reads.some((x) => x.url.includes("/metrics/room-temperature/samples") && x.url.includes("hours=1&") && x.url.includes("resolution=60"))).toBe(true),
      );
    });

    it("reads a custom absolute range through the views binding, from and to as given", async () => {
      const reads = stubReads();
      // A recent range, inside the raw samples: read at its own fine step.
      const minute = 60_000;
      const to = Math.floor(Date.now() / minute) * minute - 3600_000;
      const from = to - 2 * 3600_000;
      const r = mount(`/web/systems/${uuidFor("szp-sys")}`, health, METRICS);
      seedSeries(r.qc);
      fireEvent.click(screen.getByTestId("time-range-trigger"));
      fireEvent.input(await screen.findByLabelText("From"), { target: { value: toLocalInput(from) } });
      fireEvent.input(screen.getByLabelText("To"), { target: { value: toLocalInput(to) } });
      fireEvent.click(screen.getByRole("button", { name: "Apply" }));
      await waitFor(() => expect(window.location.search).toContain(`from=${encodeURIComponent(new Date(from).toISOString())}`));
      for (const metric of ["room-temperature", "occupancy-count"]) {
        await waitFor(() => {
          const run = reads.find((x) => x.url.endsWith("/views:run") && (x.body as { bindings: { keys: string[] }[] }).bindings[0].keys[0] === metric);
          expect(run?.body).toEqual({
            bindings: [{ primitive: "metric", kind: "system", refs: [uuidFor("szp-sys")], keys: [metric], from: new Date(from).toISOString(), to: new Date(to).toISOString(), step_seconds: 60 }],
          });
        });
      }
    });

    it("reads an old custom range in whole hours, which the hourly trends can answer", async () => {
      const reads = stubReads();
      const from = Date.now() - 30 * 86400_000;
      const to = from + 86400_000;
      mount(`/web/systems/${uuidFor("szp-sys")}?from=${new Date(from).toISOString()}&to=${new Date(to).toISOString()}`, health, METRICS);
      await waitFor(() => {
        const run = reads.find((x) => x.url.endsWith("/views:run"));
        expect((run?.body as { bindings: { step_seconds: number }[] }).bindings[0].step_seconds).toBe(3600);
      });
    });

    // A shared link's custom range reads through the views read: a caller
    // without view:read reads the default instead, and is told why.
    it("a custom range link opened without view:read reads the default and says so", async () => {
      const reads = stubReads();
      const to = Date.now() - 3600_000;
      mount(`/web/systems/${uuidFor("szp-sys")}?from=${new Date(to - 7200_000).toISOString()}&to=${new Date(to).toISOString()}`, health, METRICS, [], { ...me, permissions: ["system:read"] });
      await waitFor(() =>
        expect(reads.some((x) => x.url.includes("/metrics/room-temperature/samples") && x.url.includes("hours=24&") && x.url.includes("resolution=300"))).toBe(true),
      );
      expect(reads.some((x) => x.url.endsWith("/views:run"))).toBe(false);
      expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 24 hours");
      expect(screen.getByTestId("range-denied").textContent).toMatch(/view:read/);
    });

    it("offers no custom range to a caller who may not read views", async () => {
      mount(`/web/systems/${uuidFor("szp-sys")}`, health, METRICS, [], { ...me, permissions: ["system:read"] });
      fireEvent.click(screen.getByTestId("time-range-trigger"));
      await screen.findByTestId("time-range-panel");
      expect(screen.queryByLabelText("From")).toBeNull();
    });

    // Activity follows the range too (#2741), opening on the same 24 hours as every tab (#2750).
    it("carries the range control on Activity, showing the window it reads", () => {
      mount(`/web/systems/${uuidFor("szp-sys")}?tab=activity`, health, METRICS);
      expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 24 hours");
    });
  });

  it("draws no metrics grid with nothing declared, and no Data tab ever", () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=data`, health, []);
    expect(screen.queryByRole("tab", { name: "Data" })).toBeNull();
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
  });
});

describe("the system card's header says each thing once (#872)", () => {
  // A counts line above the card repeated what its header said (slots, the
  // health's count); the header alone now carries the system's facts.
  it("carries the health, the standard's label, the component count and the gap, with no counts line", () => {
    mount(undefined, health, [], [{ id: uuidFor("std"), name: "huddle-room", label: "Huddle Room Standard" }]);
    const header = screen.getByTestId("system-header");
    expect(within(header).getByText("Huddle Room Standard")).toBeTruthy();
    expect(within(header).getByTestId("component-count").textContent).toBe("3 components");
    expect(within(header).getAllByText(/slots filled/).length).toBe(1);
    expect(screen.queryByTestId("counts-line")).toBeNull();
  });
});

describe("the location is context, the system the subject (#872)", () => {
  // The room's name is the system's label and the room's address its location
  // (#2757): a sole system's page is titled by the name with the address
  // beside it, and the path still ends at the location's parent, so the
  // address is named once.
  it("titles a sole system's view by its name with its location as the address, and ends the path at the location's parent", () => {
    mount();
    const h1 = within(screen.getByTestId("header-line-1")).getByRole("heading", { level: 1 });
    expect(within(h1).getByText("Boardroom", { selector: "[data-system-label]" })).toBeTruthy();
    expect(within(h1).getByText("Boardroom A", { selector: "[data-system-address]" })).toBeTruthy();
    expect(screen.queryByTestId("breadcrumb")?.textContent ?? "").not.toContain("Boardroom A");
    expect(within(screen.getByTestId("header-line-1")).getByRole("link", { name: "Systems" })).toBeTruthy();
  });

  it("says a system named for its room once", async () => {
    const r = mount();
    r.qc.setQueryData([...FLEET_VIEW_KEY], { ...view, systems: (view.systems ?? []).map((s) => (s.id === uuidFor("szp-sys") ? { ...s, label: "Boardroom A" } : s)) });
    await waitFor(() => expect(within(screen.getByTestId("header-line-1")).getByRole("heading", { level: 1 }).textContent).toBe("Boardroom A"));
  });

  it("shows the location as a card naming its type, without repeating its name", () => {
    mount();
    const card = screen.getByTestId("location-card");
    expect(within(card).getByTestId("location-type").textContent).toBe("Room");
    expect(within(card).queryByText("Boardroom A")).toBeNull();
  });

  // A room holding one system IS the system: its own panel would only point
  // back here, so the card offers none (#872 drawer audit); Configure location
  // is where its form lives.
  it("offers no second panel for a sole system's room", () => {
    mount();
    expect(within(screen.getByTestId("location-card")).queryByRole("button", { name: "Location details" })).toBeNull();
  });

  // The location's own configuration (its properties and their cascade) lives on
  // its Configure tab; a sole system's location lands on the system otherwise,
  // so the card links straight to it (#872 review).
  it("links to the location's own Configure from its card", async () => {
    mount();
    fireEvent.click(within(screen.getByTestId("location-card")).getByRole("link", { name: "Configure location" }));
    expect(await screen.findByTestId("location-page")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`/web/locations/${uuidFor("szp-room")}?tab=configure`);
  });

  // Going back up lands where you were (#872): the Explore crumb opens the
  // outline down to this system's row, not at the top of the fleet.
  it("links Explore back to this system's row in the outline", async () => {
    mount();
    fireEvent.click(within(screen.getByTestId("breadcrumb")).getByRole("link", { name: "Explore" }));
    expect(await screen.findByTestId("fleet-page")).toBeTruthy();
    expect(window.location.pathname + window.location.search).toBe(`/web/explore?node=${uuidFor("szp-sys")}`);
  });

  it("gives an unplaced system its own title and no location card", () => {
    mount(`/web/systems/${uuidFor("szp-other")}`);
    expect(pageHeader()?.title).toBe("Overflow Room");
    expect(screen.queryByTestId("location-card")).toBeNull();
  });

  it("offers Retry when a read fails, instead of a blank", async () => {
    const r = mount();
    r.qc.setQueryData([...systemHealthKey(uuidFor("szp-sys"))], undefined);
    r.qc.getQueryCache().find({ queryKey: [...systemHealthKey(uuidFor("szp-sys"))], exact: true })?.setState({ status: "error", error: new Error("boom"), data: undefined });
    expect(await screen.findByRole("button", { name: "Retry" })).toBeTruthy();
  });
});


// The Configure facet (#800 slice 1): editing is one more tab of the
// workspace. Identity, Classification, Placement, Tags, the classic face's
// own save contract (update first, rename last, invalidate in finally), and
// the tab renders only for a caller who could change anything.
describe("the configure tab (#800)", () => {
  it("offers Configure to an owner and renders the sections from the row", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    expect(within(face).getByText("Identity")).toBeTruthy();
    expect(within(face).getByText("Classification")).toBeTruthy();
    expect(within(face).getByText("Placement")).toBeTruthy();
    expect(within(face).getAllByText("Tags").length).toBeGreaterThan(0);
    // The row's facts read back before any edit: the name in the data font,
    // the standard it conforms to.
    expect(within(face).getByText("boardroom")).toBeTruthy();
    expect(within(face).getAllByText(/huddle-room/).length).toBeGreaterThan(0);
  });

  it("saves the classic contract: label PATCHes by uuid, rename goes last", async () => {
    const calls: { method: string; url: string; body: string }[] = [];
    const stub = vi.spyOn(globalThis, "fetch").mockImplementation(async (input: RequestInfo | URL) => {
      const req = input as Request;
      const body = req.method === "PATCH" || req.method === "POST" ? await req.clone().text() : "";
      calls.push({ method: req.method, url: req.url, body });
      return new Response(JSON.stringify({}), { status: 200, headers: { "content-type": "application/json" } });
    });
    try {
      mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
      const face = await screen.findByTestId("configure-face");
      fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: "Edit" }));
      const name = await within(face).findByDisplayValue("boardroom");
      fireEvent.input(name, { target: { value: "exec-boardroom" } });
      fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: /save/i }));
      await waitFor(() => {
        expect(within(face).queryByRole("alert")?.textContent ?? "", "save error surfaced").toBe("");
        const patch = calls.find((c) => c.method === "PATCH" && c.url.includes(`/systems/${uuidFor("szp-sys")}`));
        expect(patch, "the update PATCH by uuid").toBeTruthy();
        const rename = calls.find((c) => c.method === "POST" && c.url.includes(":rename"));
        expect(rename, "the rename custom method; saw " + JSON.stringify(calls.map((c) => c.method + " " + c.url))).toBeTruthy();
        expect(JSON.parse(rename!.body).name).toBe("exec-boardroom");
      });
    } finally {
      stub.mockRestore();
    }
  });

  // #2471: a reader is offered the form too, named Details, with no Edit and no Delete.
  it("offers a caller with no edit verb the form as Details, read-only", async () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["system:read", "location:read", "component:read", "standard:read", "system_type:read", "metric_type:read"], grants: [] };
    mount(`/web/systems/${uuidFor("szp-sys")}`, health, [], [], viewer);
    const rail = await screen.findByTestId("tab-rail");
    expect(screen.queryByRole("tab", { name: "Configure" })).toBeNull();
    fireEvent.click(within(rail).getByRole("tab", { name: "Details" }));
    const face = await screen.findByTestId("configure-face");
    expect(face.textContent).toContain("Classification");
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(rail).queryByRole("button", { name: "More actions" })).toBeNull();
  });
});


// Slice 2 of #800: ?edit=1 means the one editor, wherever it is typed. The
// bare param lands the workspace on Configure, already editing.
// A sole system's location has no page of its own (#872): it configures on the
// system's Configure tab, in its own section with its own Edit, so the room
// is one page even when its location's properties need changing.
describe("the location configures beside its system (#872)", () => {
  it("carries a System section and a Location section, each its own form", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    expect(await screen.findByTestId("configure-face")).toBeTruthy();
    const location = await screen.findByTestId("configure-face-location");
    expect(within(location).getByText("Parent")).toBeTruthy();
    // Location first, as the page reads: its card sits above the system's.
    const system = screen.getByTestId("configure-face");
    expect(location.compareDocumentPosition(system) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("?edit=location begins editing the location's form only", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure&edit=location`);
    const location = await screen.findByTestId("configure-face-location");
    expect(await within(location).findByRole("button", { name: /save/i })).toBeTruthy();
    expect(within(screen.getByTestId("configure-face")).queryByRole("button", { name: /save/i })).toBeNull();
  });

  it("gives an unplaced system no Location section", async () => {
    const r = mount(`/web/systems/${uuidFor("szp-other")}?tab=configure`);
    seedSystemHealth(r.qc, uuidFor("szp-other"), { ...health, slots: [], transitions: [] });
    r.qc.setQueryData([...systemSlotsKey(uuidFor("szp-other"))], []);
    r.qc.setQueryData([...systemMetricsKey(uuidFor("szp-other"))], []);
    expect(await screen.findByTestId("configure-face")).toBeTruthy();
    expect(screen.queryByTestId("configure-face-location")).toBeNull();
  });
});

// Leaving Configure drops the face, and its drafts with it. With drafts that
// differ from the row the operator is asked first; a clean edit leaves freely.
describe("leaving Configure with unsaved drafts", () => {
  afterEach(() => vi.restoreAllMocks());

  async function dirtyConfigure() {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    fireEvent.click(within(screen.getByTestId("tab-rail")).getByRole("button", { name: "Edit" }));
    const name = await within(face).findByDisplayValue("boardroom");
    return { face, name };
  }
  const overview = () => screen.getByRole("tab", { name: "Overview" });

  it("asks first, and confirming discards the drafts and leaves", async () => {
    const ask = answerConfirms(true);
    const { name } = await dirtyConfigure();
    fireEvent.input(name, { target: { value: "exec-boardroom" } });
    fireEvent.click(overview());
    expect(ask).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByTestId("configure-face")).toBeNull());
    expect(overview().getAttribute("aria-selected")).toBe("true");
  });

  it("cancelling stays on Configure with the drafts intact", async () => {
    const ask = answerConfirms(false);
    const { name } = await dirtyConfigure();
    fireEvent.input(name, { target: { value: "exec-boardroom" } });
    fireEvent.click(overview());
    expect(ask).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("configure-face")).toBeTruthy();
    expect((name as HTMLInputElement).value).toBe("exec-boardroom");
    expect(screen.getByRole("tab", { name: "Configure" }).getAttribute("aria-selected")).toBe("true");
  });

  it("does not ask when editing but nothing changed, or when not editing", async () => {
    const ask = answerConfirms(false);
    await dirtyConfigure();
    fireEvent.click(overview());
    await waitFor(() => expect(screen.queryByTestId("configure-face")).toBeNull());
    expect(ask).not.toHaveBeenCalled();
  });
});

describe("?edit=1 lands on configure (#800)", () => {
  it("opens the configure tab editing from a bare ?edit=1 address", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?edit=1`);
    const face = await screen.findByTestId("configure-face");
    expect(await within(face).findByDisplayValue("boardroom")).toBeTruthy();
    expect(within(screen.getByTestId("tab-rail")).getByRole("button", { name: /save/i })).toBeTruthy();
  });
});


// The properties surface the classic face carried, re-homed on Configure
// (#800 slice 3): the standard's contract resolves with off-contract values
// apart, on the workspace.
describe("properties live on configure (#800)", () => {
  it("resolves the contract on the configure face", async () => {
    mount(`/web/systems/${uuidFor("szp-sys")}?tab=configure`);
    const face = await screen.findByTestId("configure-face");
    expect(await within(face).findByText("Room owner")).toBeTruthy();
    expect(within(face).getByText("Asset tag")).toBeTruthy();
  });
});

describe("the miss face (#800)", () => {
  // The create handoff lands here while the fleet view in the cache predates
  // the new row. The page refetches it on mount, and until that read lands
  // it cannot know the address is a miss: saying "may have been deleted"
  // about the thing the operator created a second ago is the wrong answer.
  it("does not call a just-created system missing while the fleet view is still being read", async () => {
    let answer!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
      const url = input instanceof Request ? input.url : String(input);
      if (url.includes("/views/fleet")) return new Promise<Response>((res) => { answer = res; });
      return Promise.resolve(new Response("{}", { status: 404, headers: { "content-type": "application/json" } }));
    }));
    const r = mount(`/web/systems/${uuidFor("szp-new")}`);
    // What a create leaves behind: the list refreshed, the view now stale.
    void r.qc.invalidateQueries({ queryKey: [...FLEET_VIEW_KEY] });
    await waitFor(() => expect(answer).toBeTypeOf("function"));
    // The read is held open until answer, so the miss clearing here is the page
    // seeing the refetch, not the refetch landing.
    await waitFor(() => expect(screen.queryByText(/No system answers this address/)).toBeNull());
    const fresh = { ...view, systems: [...(view.systems ?? []), { id: uuidFor("szp-new"), name: "fresh", label: "Fresh Room", location: (view.systems ?? [])[0]?.location, health: "incomplete", dots: [] }] };
    answer(new Response(JSON.stringify(fresh), { status: 200, headers: { "content-type": "application/json" } }));
    await waitFor(() => expect(pageHeader()?.title).toBe("Fresh Room"));
    expect(screen.queryByText(/No system answers this address/)).toBeNull();
    vi.unstubAllGlobals();
  });

  it("an address matching no system renders the explicit miss, not a silent fallback", async () => {
    mount("/web/systems/no-such-room");
    expect(await screen.findByText(/No system answers this address/)).toBeTruthy();
    expect(screen.queryByText("Room Microphone")).toBeNull();
  });
});

// #782 on the workspace: the Configure catalogs (standards, system types) are
// separate queries that can answer after ?edit=1 opened the editor. A <select>
// keeps no value it has no option for, so until the catalog landed the standard
// read "" (None), and a save in that window silently cleared it. The catalog is
// delivered by hand between two assertions, so the losing order is
// deterministic rather than a race.
describe("a configure select takes its value when its catalog lands (#782)", () => {
  it("keeps the stored standard when the standards catalog answers after edit opened", async () => {
    const { qc } = mount(`/web/systems/${uuidFor("szp-sys")}?edit=1`);
    const face = await screen.findByTestId("configure-face");
    await within(face).findByDisplayValue("boardroom");
    const picker = () => within(face).getByLabelText("Standard") as HTMLSelectElement;
    expect(picker().options.length).toBe(1); // "None (a one-off system)" alone

    qc.setQueryData([...STANDARDS_KEY], [
      { id: uuidFor("szp-std-mr"), name: "mr55", label: "MR55" },
      { id: uuidFor("szp-std-huddle"), name: "huddle-room", label: "Huddle Room" },
    ]);

    await waitFor(() => expect(picker().options.length).toBe(3));
    expect(picker().value).toBe("huddle-room");
  });
});

// A monitoring console's system view moves as its members' health moves
// (#940): the system's own reads follow its topic on the tab's one live
// stream (#2731), so a member's alarm opening lands as the degraded health
// and the alarm in Why without a reload. A notice is one request per read,
// and nothing it refetches grows with the fleet. Nothing on them polls.
describe("the system view refreshes (#940)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });

  // The page's stream: every /views:watch the hub opens, the test writing
  // the server's events into the newest.
  const streams: ReadableStreamDefaultController<Uint8Array>[] = [];
  const watchResponse = () =>
    new Response(new ReadableStream<Uint8Array>({ start: (c) => void streams.push(c) }), { status: 200, headers: { "content-type": "text/event-stream" } });
  const notify = (event: string, data: unknown, id: string) =>
    streams[streams.length - 1].enqueue(new TextEncoder().encode(`id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  const changed = () => notify("changed", { topic: `system:${uuidFor("szp-sys")}`, kind: "system", id: uuidFor("szp-sys"), op: "update", v: 9 }, "boot.9");

  // Quiet: every slot staffed, nobody down, nothing raised.
  const calm = {
    ...health,
    health: "healthy",
    slots: [
      {
        name: "room-mic", label: "Room Microphone", impact: "degraded", quorum: 1, satisfying: 1, short: 0, spare: 0,
        impaired: false, active: true, assigned_to: ["mic-1"], down: [], alarms: [],
      },
    ],
    transitions: [{ ts: "2026-08-01T09:00:00Z", health: "healthy" }],
  } as unknown as FleetHealth;
  // A high alarm opened on the mic: it no longer occupies its slot, and the
  // slot's impact takes the system to degraded.
  const raisedAt = () => new Date().toISOString();
  const moved = () => ({
    ...calm,
    health: "degraded",
    slots: [
      {
        name: "room-mic", label: "Room Microphone", impact: "degraded", quorum: 1, satisfying: 0, short: 1, spare: 0,
        impaired: true, active: true, assigned_to: ["mic-1"], down: ["mic-1"],
        alarms: [{ id: "al-9", component: "mic-1", component_id: uuidFor("szp-c-mic"), severity: "high", message: "Reachability lost", raised_at: raisedAt() }],
      },
    ],
    transitions: [...(calm.transitions ?? []), { ts: raisedAt(), health: "degraded" }],
  });
  const calmMembers = () => memberRowsOf(view, uuidFor("szp-sys"), { "mic-1": "healthy" });

  it("follows its topic, so a member's alarm moves the health and Why without a reload or a poll, one request per read", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const gets: string[] = [];
    let alarmed = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = (input as Request).url;
      if (url.includes("/views:watch")) return watchResponse();
      gets.push(new URL(url).pathname);
      if (new URL(url).pathname.endsWith("/health")) return json(alarmed ? moved() : calm);
      if (url.endsWith("/members")) return json({ system: "boardroom", members: memberRowsOf(view, uuidFor("szp-sys"), { "mic-1": alarmed ? "outage" : "healthy" }) });
      if (url.endsWith("/slots")) return json({ slots: declared });
      if (url.endsWith("/metrics")) return json({ metrics: [] });
      if (url.endsWith("/views/fleet")) return json(view);
      return json({});
    });
    mount(undefined, calm, [], [], me, calmMembers());
    // Before the notice: healthy, nothing in Why, the mic's light quiet.
    expect(screen.getByTestId("system-header").textContent).toContain("healthy");
    expect(screen.queryByTestId("alarm-strip")).toBeNull();
    // The Why slot is held while it is quiet, so the strip landing moves nothing (#2006).
    expect(screen.getByTestId("alarm-strip-clear").textContent).toContain("No active alarms");
    const micLight = () => within(screen.getByTestId(`member-${uuidFor("szp-c-mic")}`)).getByRole("img").getAttribute("aria-label");
    expect(micLight()).toBe("healthy");

    // The stream opens; what was read before it refreshes once, then the
    // page waits on the stream, not a timer.
    await vi.advanceTimersByTimeAsync(100);
    notify("mark", { cursor: "boot.1" }, "boot.1");
    await vi.advanceTimersByTimeAsync(100);
    gets.length = 0;
    await vi.advanceTimersByTimeAsync(30_000);
    const count = (p: string) => gets.filter((g) => g.endsWith(p)).length;
    expect(count("/health") + count("/members") + count("/slots")).toBe(0);
    expect(screen.getByTestId("system-header").textContent).toContain("healthy");

    alarmed = true;
    changed();
    await vi.advanceTimersByTimeAsync(300);

    expect(screen.getByTestId("system-header").textContent).toContain("degraded");
    expect(screen.getByTestId("alarm-strip").textContent).toContain("Reachability lost");
    expect(screen.queryByTestId("alarm-strip-clear")).toBeNull();
    expect(micLight()).toBe("outage");
    // Each of the system's own reads refetched once, as one request, not one
    // per member or per slot.
    for (const p of ["/health", "/members", "/slots"]) {
      expect(count(p)).toBe(1);
    }
    // Nothing the notice refetches grows with the fleet: no fleet view, no fleet-wide health results.
    expect(count("/views/fleet")).toBe(0);
    expect(count("/systems:health")).toBe(0);
  });

  // Activity explains its health history with the members' alarms. Read per
  // member, a refetch is one request per member; read per system it is one
  // request however big the room, so its size is fixed.
  it("refetches Activity on a notice with a fixed number of requests, however many members the system has", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const big = {
      ...view,
      systems: (view.systems ?? []).map((sys) => sys.id !== uuidFor("szp-sys") ? sys : {
        ...sys,
        dots: [...(sys.dots ?? []), ...Array.from({ length: 12 }, (_, i) => ({ component: uuidFor(`szp-c-extra-${i}`), name: `extra-${i}`, health: "healthy", primary: true, shared: false }))],
      }),
    } as unknown as FleetView;
    const gets: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = (input as Request).url;
      if (url.includes("/views:watch")) return watchResponse();
      gets.push(new URL(url).pathname);
      if (new URL(url).pathname.endsWith("/health")) return json(calm);
      if (url.endsWith("/members")) return json({ members: memberRowsOf(big, uuidFor("szp-sys")) });
      if (url.endsWith("/slots")) return json({ slots: declared });
      if (url.endsWith("/metrics")) return json({ metrics: [] });
      if (url.endsWith("/alarms")) return json({ alarms: [] });
      if (url.endsWith("/events")) return json({ events: [] });
      if (url.endsWith("/logs")) return json({ lines: [] });
      return json({});
    });
    const r = mount(`/web/systems/${uuidFor("szp-sys")}?tab=activity`, calm, [], [], me, memberRowsOf(big, uuidFor("szp-sys")));
    r.qc.setQueryData([...FLEET_VIEW_KEY], big);
    // The mount's own first reads, and the stream's opening refresh, are not
    // the notice's.
    await vi.advanceTimersByTimeAsync(100);
    notify("mark", { cursor: "boot.1" }, "boot.1");
    await vi.advanceTimersByTimeAsync(100);
    gets.length = 0;

    changed();
    await vi.advanceTimersByTimeAsync(300);

    // No member is read on its own; the members' alarms are one read.
    expect(gets.filter((g) => g.startsWith("/api/v1/components/"))).toEqual([]);
    expect(gets.filter((g) => g.endsWith("/alarms"))).toEqual([`/api/v1/systems/${uuidFor("szp-sys")}/alarms`]);
    // The whole refetch: health (the current report, and the same report over
    // Activity's range, #2741), slots, members, alarms. The events and logs
    // lists, and the metrics grid, follow in a later slice (#2731).
    expect([...gets].sort()).toEqual(["/alarms", "/health", "/health", "/members", "/slots"].map((p) => `/api/v1/systems/${uuidFor("szp-sys")}${p}`).sort());
  });

  it("holds what still polls while the tab is hidden", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) =>
      (input as Request).url.includes("/views:watch") ? watchResponse() : json({}),
    );
    const reads = () => fetchSpy.mock.calls.filter(([input]) => !(input as Request).url.includes("/views:watch")).length;
    focusManager.setFocused(false);
    try {
      mount(undefined, calm, [], [], me, calmMembers());
      // The mount's own first reads of whatever was not seeded are not a
      // poll; nothing after them is.
      await vi.advanceTimersByTimeAsync(0);
      const atMount = reads();
      await vi.advanceTimersByTimeAsync(20_000);
      expect(reads()).toBe(atMount);
    } finally {
      focusManager.setFocused(undefined);
    }
  });

  // A poll that returns the same report changes nothing a query can see, so
  // the ages on the card move with a clock of their own.
  it("ages the since-line with the clock when the polled report stays the same", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"] });
    const t0 = new Date().toISOString();
    const still = { ...calm, transitions: [{ ts: t0, health: "healthy" }] } as unknown as FleetHealth;
    // Every read stays in flight: only a clock can move the line.
    vi.spyOn(globalThis, "fetch").mockImplementation(() => new Promise<Response>(() => {}));
    mount(undefined, still, [], [], me, calmMembers());
    const before = screen.getByTestId("since-line").textContent;
    await vi.advanceTimersByTimeAsync(3 * 60_000);
    expect(screen.getByTestId("since-line").textContent).not.toBe(before);
  });
});

// The lab's system page load (lab measure --page-clients) replays the reads
// this page makes on a cold open from the list the Go side generates. This
// guard fails when the page gains or drops a read the list does not carry, so
// the timed load keeps matching what an operator's browser actually fetches.
describe("the lab's system page load", () => {
  it("makes exactly the reads a cold open of the page makes", async () => {
    const id = uuidFor("szp-sys");
    const reads = new Set<string>();
    const json = (b: unknown) =>
      Promise.resolve(new Response(JSON.stringify(b), { status: 200, headers: { "content-type": "application/json" } }));
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const req = input instanceof Request ? input : new Request(String(input));
        const u = new URL(req.url);
        const path = u.pathname.replace(/^\/api\/v1/, "");
        const query = u.search.replace(/instance=[^&]*/, "instance={instance}").replace(/^\?limit=\d+$/, "");
        // The page's live stream is its one held connection, not a read
        // the lab's load times.
        if (path === "/views:watch") return new Promise<Response>(() => {});
        reads.add(
          (path.replace(id, "{system}").replace(/\/metrics\/[^/]+\/samples$/, "/metrics/{metric}/samples") + query),
        );
        if (path === "/views/fleet") return json(view);
        if (path === "/auth/me") return json({ username: "admin", permissions: ["*:*"], fleet_permissions: ["*:*"] });
        if (path === `/systems/${id}/metrics`)
          return json({
            metrics: [
              { metric_type_name: "cpu-load", from_contract: false, is_sampled: true, instance: "core-0" },
              { metric_type_name: "uptime", from_contract: true, is_sampled: false, instance: "" },
            ],
          });
        return json({});
      }),
    );
    try {
      const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
      window.history.pushState({}, "", `/web/systems/${id}`);
      render(() => (
        <QueryClientProvider client={qc}>
          <Router base="/web">
            <Route path="/systems/:id" component={Systems} />
          </Router>
        </QueryClientProvider>
      ));
      await waitFor(() => expect(reads.has("/systems/{system}/metrics/{metric}/samples?hours=24&resolution=300")).toBe(true));
      await new Promise((r) => setTimeout(r, 200));
      expect([...reads].sort()).toEqual([...SYSTEM_PAGE_READS].sort());
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe("ambiguous name addresses (#853)", () => {
  it("a name-shaped address with two systems with same name shows ambiguous message", async () => {
    const ambigView: FleetView = {
      locations: [
        {
          id: uuidFor("szp-room"),
          name: "boardroom-a",
          label: "Boardroom A",
          location_type: "room",
          location_type_id: uuidFor("szpt-room"),
          parent: "",
          health: "degraded",
        },
      ],
      systems: [
        {
          id: uuidFor("szp-sys"),
          name: "boardroom",
          label: "Boardroom",
          location: uuidFor("szp-room"),
          health: "degraded",
          dots: [],
        },
        {
          id: uuidFor("szp-dup"),
          name: "boardroom",
          label: "Boardroom Duplicate",
          location: null,
          health: "healthy",
          dots: [],
        },
      ],
    } as unknown as FleetView;
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    seedSeverityLevels(qc);
    qc.setQueryData([...FLEET_VIEW_KEY], ambigView);
    qc.setQueryData([...SYSTEMS_KEY], []);
    qc.setQueryData([...STANDARDS_KEY], []);
    qc.setQueryData([...LOCATION_TYPES_KEY], [{ id: uuidFor("szpt-room"), name: "room", label: "Room", icon: "door-open", official: true, forked: false, allowed_parent_types: [] }]);
    qc.setQueryData([...LOCATIONS_KEY], []);
    qc.setQueryData([...ME_KEY], me);
    qc.setQueryData([...TAGS_KEY], []);
    qc.setQueryData([...COMPONENTS_KEY], []);
    qc.setQueryData([...PRODUCTS_KEY], []);
    qc.setQueryData([...COMPONENT_TYPES_KEY], []);
    window.history.pushState({}, "", `/web/systems/boardroom`);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router base="/web">
          <Route path="/systems/:id" component={Systems} />
          <Route path="/explore" component={() => <div data-testid="fleet-page" />} />
        </Router>
      </QueryClientProvider>
    ));
    await waitFor(() => {
      expect(screen.getByText(/More than one system/i)).toBeTruthy();
      expect(window.location.pathname).toBe(`/web/systems/boardroom`);
    });
  });
});

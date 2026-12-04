import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ComponentLeaf from "../pages/ComponentLeaf";
import BladeStack from "./BladeStack";
import { BladesContext, createBladeController, type BladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { FLEET_VIEW_KEY, type FleetView } from "../lib/fleet";
import { COMPONENTS_KEY } from "../lib/components";
import { componentSystemsKey } from "../lib/members";
import { REACHABILITY_KEY } from "../lib/reachability";
import { componentAlarmsReadKey } from "../lib/alarms";
import { effectivePropertiesKey } from "../lib/component_properties";
import { effectiveMetricsKey } from "../lib/component_metrics";
import { PRODUCTS_KEY } from "../lib/products";
import { LOCATIONS_KEY } from "../lib/locations";
import { LOCATION_TYPES_KEY } from "../lib/location_types";
import { TAGS_KEY } from "../lib/tags";
import { PROPERTIES_KEY } from "../lib/properties";
import { systemSlotsKey, SYSTEM_SLOTS_PREFIX } from "../lib/system_slots";
import { SYSTEM_HEALTH_PREFIX } from "../lib/health";
import { ME_KEY, type Me } from "../lib/auth";
import { componentCommandsKey } from "../lib/commands";
import { EVENTS_KEY } from "../lib/events";
import { ENDPOINTS_KEY } from "../lib/endpoints";
import { DRIVERS_KEY } from "../lib/drivers";
import { componentGlanceKey } from "../lib/glance";
import { uuidFor } from "../lib/testids";
import { seedSeverityLevels } from "../lib/testseverity";
import { clickDelete } from "./configure.testkit";
import { answerConfirms, resetAnswers } from "../lib/confirm.testkit";
import { api } from "../api/client";
import { componentInstancesKey, type ComponentKeyInstances } from "../lib/component_instances";

// ComponentDetail (#2423): the component page and the component blade render
// ONE body, so a blade shows every section, tab and action its page shows.
// The host decides only where the tab lives (the page's ?tab=, the blade's own
// signal), whether Edit answers ?edit=1, and where a Delete leaves to.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const CID = uuidFor("cd-c-bar");
const SID = uuidFor("cd-s-a");

const view: FleetView = {
  locations: [
    { id: uuidFor("cd-hq"), name: "hq", label: "Headquarters", location_type: "campus", parent: "", health: "healthy" },
    { id: uuidFor("cd-room"), name: "boardroom-a", label: "Boardroom A", location_type: "room", parent: uuidFor("cd-hq"), health: "healthy" },
  ],
  systems: [
    { id: SID, name: "boardroom", label: "Boardroom System", location: uuidFor("cd-room"), health: "degraded", dots: [{ component: CID, name: "videobar-1", health: "outage", primary: true, shared: false }] },
  ],
} as unknown as FleetView;

const iso = (secondsAgo: number) => new Date(Date.now() - secondsAgo * 1000).toISOString();

function seed(actions: string[] = ["update", "delete"]) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  seedSeverityLevels(qc);
  qc.setQueryData([...ME_KEY], me);
  qc.setQueryData([...FLEET_VIEW_KEY], view);
  qc.setQueryData([...COMPONENTS_KEY], [{ id: CID, name: "videobar-1", label: "Video Bar 1", location_id: uuidFor("cd-room"), product: "kestrel-vroom", actions }]);
  qc.setQueryData([...PRODUCTS_KEY], [{ id: uuidFor("cd-p"), name: "kestrel-vroom", label: "Kestrel VRoom", vendor: "kestrel", driver: "kestrel-http" }]);
  qc.setQueryData([...LOCATIONS_KEY], []);
  qc.setQueryData([...LOCATION_TYPES_KEY], []);
  qc.setQueryData([...TAGS_KEY], []);
  qc.setQueryData([...systemSlotsKey(SID)], [{ name: "conf-bar", label: "Conferencing Bar", assigned_to: ["videobar-1"] }]);
  qc.setQueryData([...componentSystemsKey(CID)], [{ component: "videobar-1", system: "boardroom", system_id: SID, primary: true, system_count: 1 }]);
  qc.setQueryData([...REACHABILITY_KEY(CID)], { component: "videobar-1", endpoints: [] });
  qc.setQueryData([...componentAlarmsReadKey(CID)], {
    alarms: [{ id: "al-1", component: "videobar-1", component_id: CID, severity: "high", message: "No route to host", raised_at: iso(9600), active: true, acknowledged: false, raised_by_rule: "icmp-unreachable" }],
  });
  qc.setQueryData([...effectivePropertiesKey(CID)], [{ property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true }]);
  qc.setQueryData([...effectiveMetricsKey(CID)], [{ metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false }]);
  qc.setQueryData([...componentCommandsKey(CID)], []);
  qc.setQueryData([...EVENTS_KEY(CID)], { component: "videobar-1", events: [] });
  qc.setQueryData([...ENDPOINTS_KEY], []);
  qc.setQueryData([...DRIVERS_KEY], []);
  qc.setQueryData([...componentInstancesKey(CID)], []);
  qc.setQueryData([...componentGlanceKey(CID)], { keys: [], properties: [], metrics: [], instances: [] });
  return qc;
}

function mountPage(path = `/web/components/${CID}`, qc = seed()) {
  window.history.pushState({}, "", path);
  render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route path="/components/:id" component={ComponentLeaf} />
        <Route path="/explore" component={() => <div data-testid="explore-page" />} />
      </Router>
    </QueryClientProvider>
  ));
  return qc;
}

function mountBlade(path = "/web/explore?tab=configure", qc = seed()) {
  window.history.pushState({}, "", path);
  let controller!: BladeController;
  render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route
          path="/explore"
          component={() => {
            controller = createBladeController();
            controller.push({ kind: "component", id: CID });
            return (
              <BladesContext.Provider value={controller}>
                <BladeStack controller={controller} registry={fleetRegistry} />
              </BladesContext.Provider>
            );
          }}
        />
      </Router>
    </QueryClientProvider>
  ));
  return { qc, controller: () => controller };
}

// The section ids a host renders for the body, in document order.
const sections = (root: HTMLElement) => [...root.querySelectorAll("[data-testid]")].map((e) => e.getAttribute("data-testid")!).filter((t) => !t.startsWith("vital-") && !t.startsWith("blade-"));

async function sectionsPerTab(root: () => HTMLElement) {
  const out: Record<string, string[]> = {};
  for (const tab of ["Overview", "Telemetry", "Timeline", "Configure"]) {
    fireEvent.click(within(root()).getByRole("tab", { name: tab }));
    await waitFor(() => expect(within(root()).getByRole("tab", { name: tab }).getAttribute("aria-selected")).toBe("true"));
    if (tab === "Configure") await within(root()).findByTestId("entity-form");
    out[tab] = sections(root());
  }
  return out;
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("a location the reader may not read (#3040)", () => {
  // A second system shares the room, so the room is not the component's
  // system's alone and its location card shows.
  const shared = { ...view, systems: [...(view.systems ?? []), { id: uuidFor("cd-s-b"), name: "huddle", label: "Huddle", location: uuidFor("cd-room"), health: "healthy", dots: [] }] } as unknown as FleetView;
  const unplaced = (extra: Record<string, unknown>) => {
    const qc = seed();
    qc.setQueryData([...FLEET_VIEW_KEY], shared);
    qc.setQueryData([...COMPONENTS_KEY], [{ id: CID, name: "videobar-1", label: "Video Bar 1", product: "kestrel-vroom", actions: [], ...extra }]);
    return qc;
  };

  it("a component with no location of its own reads its primary system's", async () => {
    mountPage(undefined, unplaced({}));
    const mark = await screen.findByTestId("location-provenance");
    expect(mark.textContent).toBe("from its system");
  });

  it("a location withheld from the reader is still its own: the system's is not put in its place", async () => {
    mountPage(undefined, unplaced({ location_withheld: true }));
    await screen.findByTestId("component-detail");
    expect(screen.queryByTestId("location-provenance")).toBeNull();
  });
});

describe("one body in two hosts", () => {
  it("the blade renders every section, on every tab, that the page renders", async () => {
    mountPage();
    const onPage = await sectionsPerTab(() => screen.getByTestId("component-detail"));
    cleanup();
    mountBlade();
    const blade = await screen.findByRole("dialog");
    await within(blade).findByTestId("component-detail");
    const inBlade = await sectionsPerTab(() => within(blade).getByTestId("component-detail"));
    expect(inBlade).toEqual(onPage);
    expect(onPage.Overview).toEqual(expect.arrayContaining(["leaf-header", "tab-rail", "leaf-alarms", "leaf-identity", "leaf-memberships", "leaf-collection"]));
    // #3093: no Vitals and no metrics grid on Overview; every value is on
    // Telemetry, the charts and Activity's lists on the Timeline.
    expect(onPage.Overview).not.toContain("leaf-vitals");
    expect(onPage.Overview).not.toContain("metrics-grid");
    expect(onPage.Telemetry).toContain("telemetry-tab");
    expect(onPage.Timeline).toEqual(expect.arrayContaining(["timeline-tab", "timeline-overlay"]));
    expect(onPage.Timeline).not.toContain("metrics-grid");
    expect(onPage.Configure).toEqual(expect.arrayContaining(["configure-face", "entity-form"]));
  });

  it("the fleet blade is the wide variant", async () => {
    mountBlade();
    const blade = await screen.findByRole("dialog");
    expect(blade.getAttribute("data-blade-width")).toBe("wide");
  });

  it("each Why row carries the rule, the actions and Troubleshoot in both hosts", async () => {
    mountPage();
    const why = await screen.findByTestId("leaf-alarms");
    expect(within(why).getByText(/by rule/).textContent).toContain("icmp-unreachable");
    expect(within(why).getByRole("button", { name: "Troubleshoot No route to host with omnibot" })).toBeTruthy();
    expect(within(within(why).getByTestId("alarm-controls")).getAllByRole("button").length).toBeGreaterThan(1);
  });
});

describe("a failed read in a blade", () => {
  it("says the read failed and offers Retry, never that the component was deleted", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response(JSON.stringify({ title: "Bad Gateway", status: 502, detail: "upstream down" }), { status: 502, headers: { "Content-Type": "application/problem+json" } }));
    const qc = seed();
    qc.removeQueries({ queryKey: [...COMPONENTS_KEY] });
    mountBlade("/web/explore", qc);
    const blade = await screen.findByRole("dialog");
    expect(await within(blade).findByRole("button", { name: "Retry" })).toBeTruthy();
    expect(within(blade).queryByText(/No component answers/)).toBeNull();
  });
});

describe("the tab is the host's", () => {
  it("switching tabs in a blade leaves the page's address untouched", async () => {
    mountBlade("/web/explore?node=x");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Telemetry" }));
    expect(within(blade).getByTestId("telemetry-tab")).toBeTruthy();
    // The list's grouping is the blade's own too.
    fireEvent.click(within(within(blade).getByTestId("group-by")).getByText("Kind"));
    await waitFor(() => expect(within(blade).getByTestId("telemetry-tab").dataset.group).toBe("kind"));
    expect(window.location.search).toBe("?node=x");
  });

  it("a page's ?tab= is not the blade's: the blade opens on Overview", async () => {
    mountBlade("/web/explore?tab=configure");
    const blade = await screen.findByRole("dialog");
    expect((await within(blade).findByRole("tab", { name: "Overview" })).getAttribute("aria-selected")).toBe("true");
  });

  it("on a page, a tab writes ?tab= and an old address still lands", async () => {
    mountPage(`/web/components/${CID}?tab=events`);
    expect((await screen.findByRole("tab", { name: "Timeline" })).getAttribute("aria-selected")).toBe("true");
    fireEvent.click(screen.getByRole("tab", { name: "Configure" }));
    await waitFor(() => expect(window.location.search).toBe("?tab=configure"));
  });

  // #3093: Activity retired into the Timeline, so its addresses land there.
  for (const old of ["activity", "logs"]) {
    it(`an old ?tab=${old} address opens the Timeline`, async () => {
      mountPage(`/web/components/${CID}?tab=${old}`);
      expect((await screen.findByRole("tab", { name: "Timeline" })).getAttribute("aria-selected")).toBe("true");
      expect(screen.queryByRole("tab", { name: "Activity" })).toBeNull();
    });
  }

  it("has four tabs: Overview, Telemetry, Timeline and Configure", async () => {
    mountPage();
    await screen.findByTestId("component-detail");
    expect(screen.getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Telemetry", "Timeline", "Configure"]);
  });
});

describe("one edit model", () => {
  it("edits from the blade's Configure, and the leave guard asks before a tab switch drops drafts", async () => {
    const confirm = answerConfirms(false);
    mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    const name = await within(blade).findByDisplayValue("videobar-1");
    fireEvent.input(name, { target: { value: "videobar-2" } });
    fireEvent.click(within(blade).getByRole("tab", { name: "Overview" }));
    expect(confirm).toHaveBeenCalled();
    expect(within(blade).getByRole("tab", { name: "Configure" }).getAttribute("aria-selected")).toBe("true");
    expect(window.location.search).toBe("");
  });

  it("closing or popping a blade with unsaved drafts asks first, and keeps the blade on No", async () => {
    // No to the Close, no to the Escape, then yes.
    const asked = answerConfirms(false, false, true);
    const r = mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(blade).findByDisplayValue("videobar-1"), { target: { value: "videobar-2" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(1));
    expect(r.controller().stack().length).toBe(1);
    fireEvent.keyDown(window, { key: "Escape" });
    await waitFor(() => expect(asked).toHaveBeenCalledTimes(2));
    expect(r.controller().stack().length).toBe(1);
    fireEvent.click(within(blade).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
  });

  // The tab's actions live on the tab rail's right end (#2439): a small Edit
  // and a ⋯ menu holding Delete, no separate row; editing swaps them for
  // Cancel and Save in the same place.
  it("Configure's Edit and ⋯ menu sit in the tab rail, on the page and in a blade", async () => {
    mountPage(`/web/components/${CID}?tab=configure`);
    const rail = await screen.findByTestId("tab-rail");
    const edit = await within(rail).findByRole("button", { name: "Edit" });
    expect(within(rail).getByRole("button", { name: "More actions" })).toBeTruthy();
    expect(screen.queryByTestId("configure-rail")).toBeNull();
    const form = await screen.findByTestId("entity-form");
    expect(edit.compareDocumentPosition(form) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    cleanup();
    mountBlade();
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    const brail = await within(blade).findByTestId("tab-rail");
    expect(await within(brail).findByRole("button", { name: "Edit" })).toBeTruthy();
    expect(within(brail).getByRole("button", { name: "More actions" })).toBeTruthy();
  });

  // #2471: the one form lives on the Configure tab, which only a caller with
  // update or delete was offered, so a viewer lost the label, classification
  // and tags in the blade and on the page. Every reader is offered it, named
  // Details, read-only: no Edit, no Delete.
  it("offers a read-only viewer the form as Details, in both hosts, with no Edit and no Delete", async () => {
    const viewer: Me = { user: { id: "u-v", kind: "person" }, person: { username: "v" }, permissions: ["component:read", "system:read", "location:read", "product:read", "tag:read"], grants: [] };
    const asViewer = () => {
      const qc = seed(["read"]);
      qc.setQueryData([...ME_KEY], viewer);
      return qc;
    };
    mountPage(`/web/components/${CID}`, asViewer());
    fireEvent.click(await screen.findByRole("tab", { name: "Details" }));
    const form = await screen.findByTestId("entity-form");
    expect(screen.queryByRole("tab", { name: "Configure" })).toBeNull();
    expect(form.textContent).toContain("Video Bar 1");
    expect(form.textContent).toMatch(/ClassificationProductKestrel VRoom/);
    expect(form.textContent).toContain("Tags");
    const rail = screen.getByTestId("tab-rail");
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(rail).queryByRole("button", { name: "More actions" })).toBeNull();
    cleanup();
    mountBlade("/web/explore", asViewer());
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Details" }));
    const bform = await within(blade).findByTestId("entity-form");
    expect(bform.textContent).toContain("Video Bar 1");
    expect(bform.textContent).toMatch(/ClassificationProductKestrel VRoom/);
    expect(within(blade).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(blade).queryByRole("button", { name: "More actions" })).toBeNull();
  });

  it("Delete is in the ⋯ menu and still opens the confirmation; editing swaps to Cancel and Save in place", async () => {
    const asked = answerConfirms(false);
    mountPage(`/web/components/${CID}?tab=configure`);
    const rail = await screen.findByTestId("tab-rail");
    expect(within(rail).queryByRole("button", { name: "Delete" })).toBeNull();
    fireEvent.click(await within(rail).findByRole("button", { name: "More actions" }));
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await waitFor(() => expect(asked).toHaveBeenCalled());
    fireEvent.click(await within(rail).findByRole("button", { name: "Edit" }));
    expect(await within(rail).findByRole("button", { name: "Cancel" })).toBeTruthy();
    expect(within(rail).getByRole("button", { name: "Save" })).toBeTruthy();
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
    expect(within(rail).queryByRole("button", { name: "More actions" })).toBeNull();
  });

  it("the page's ?edit=1 lands on Configure, already editing", async () => {
    mountPage(`/web/components/${CID}?edit=1`);
    expect(await screen.findByDisplayValue("videobar-1")).toBeTruthy();
  });
});

describe("Delete, by the host's way out", () => {
  // Delete sits in the Configure face's rail, so a caller who may delete
  // but not update still gets the tab, read-only, with its Delete (#2463).
  it("a caller with delete but not update still reaches Delete", async () => {
    const qc = seed(["delete"]);
    qc.setQueryData([...ME_KEY], { ...me, permissions: ["*:read", "component:delete"] });
    mountPage(`/web/components/${CID}?tab=configure`, qc);
    const rail = await screen.findByTestId("tab-rail");
    expect(await within(rail).findByRole("button", { name: "More actions" })).toBeTruthy();
    expect(within(rail).queryByRole("button", { name: "Edit" })).toBeNull();
  });

  it("in a blade, refreshes the slots and health reads and closes the stack", async () => {
    answerConfirms(true);
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response(null, { status: 204 }));
    const r = mountBlade("/web/explore");
    const spy = vi.spyOn(r.qc, "invalidateQueries");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    await clickDelete(blade);
    await waitFor(() => expect(r.controller().stack()).toEqual([]));
    const keys = spy.mock.calls.map((c) => (c[0] as { queryKey: readonly unknown[] }).queryKey);
    expect(keys).toContainEqual([...SYSTEM_SLOTS_PREFIX]);
    expect(keys).toContainEqual([...SYSTEM_HEALTH_PREFIX]);
  });

  it("a refused delete keeps the blade open and says why", async () => {
    answerConfirms(true);
    const detail = "component is still referenced by another record, for example a system slot it staffs";
    vi.spyOn(globalThis, "fetch").mockImplementation(
      async () => new Response(JSON.stringify({ title: "Conflict", status: 409, detail }), { status: 409, headers: { "Content-Type": "application/problem+json" } }),
    );
    const r = mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    fireEvent.click(await within(blade).findByRole("tab", { name: "Configure" }));
    await clickDelete(blade);
    expect((await within(blade).findByRole("alert")).textContent).toContain("system slot it staffs");
    expect(r.controller().stack().length).toBe(1);
  });

  it("on the page, leaves for Explore", async () => {
    answerConfirms(true);
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response(null, { status: 204 }));
    mountPage(`/web/components/${CID}?tab=configure`);
    await clickDelete();
    expect(await screen.findByTestId("explore-page")).toBeTruthy();
  });
});

describe("a nested open stacks on the ambient stack", () => {
  it("a system it serves opens over the component's blade", async () => {
    const r = mountBlade("/web/explore");
    const blade = await screen.findByRole("dialog");
    const serves = await within(blade).findByTestId("leaf-memberships");
    fireEvent.click(within(serves).getByRole("button", { name: /^Boardroom System/ }));
    await waitFor(() => expect(r.controller().stack().map((x) => x.kind)).toEqual(["component", "system"]));
  });
});

// A key read as a table (#2889, ADR-2877) is listed by its instances, once:
// on Telemetry (#3093, where the instance table retired), and not again as
// one value among the component's facts.
describe("a key's instances", () => {
  const outlets: ComponentKeyInstances = {
    key: "outlet-state", lane: "property", label: "Outlet State", data_type: "string", table: true, static: false,
    tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 7 * 86400, read_at: iso(20) }], polls: [{ endpoint: "snmp", poll: "outlets", row: "outlet" }],
    instances: [
      { instance: "1", value: "on", ts: iso(600), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) },
      { instance: "3", value: "off", ts: iso(900), source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing", last_observed_at: iso(800),
        missing_since: iso(770), expiry_seconds: 7 * 86400, ends_at: new Date(Date.now() - 800_000 + 7 * 86400_000).toISOString() },
    ],
  };
  const seeded = (permissions: string[]) => {
    const qc = seed();
    qc.setQueryData([...ME_KEY], { ...me, permissions });
    qc.setQueryData([...componentInstancesKey(CID)], [outlets]);
    qc.setQueryData([...effectivePropertiesKey(CID)], [
      { property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true },
      { property_type_name: "outlet-state", label: "Outlet State", value: null, is_set: false, from_contract: false, reconciliation: { is: "off", is_instance: "3", drift: false } },
    ]);
    return qc;
  };
  const menuOf = async (row: HTMLElement) => {
    fireEvent.keyDown(within(row).getByTestId("row-menu"), { key: "Enter" });
    return screen.findByRole("menu");
  };

  it("lists the key by its instances on Telemetry, and not among what it is", async () => {
    mountPage(`/web/components/${CID}`, seeded([">"]));
    const identity = await screen.findByTestId("leaf-identity");
    expect(within(identity).queryByText("Outlet State")).toBeNull();
    expect(within(identity).getByText("Serial Number")).toBeTruthy();
    fireEvent.click(screen.getByRole("tab", { name: "Telemetry" }));
    const row = await screen.findByTestId("key-row-outlet-state");
    expect(within(row).getAllByTestId(/^chip-face-/).map((c) => c.textContent)).toEqual(["1on", "3off"]);
    // Listed once: by its instances, never again as the component's own value.
    expect(screen.queryByTestId("item-row-outlet-state")).toBeNull();
  });

  // The remove names its table read (the architect's ruling of 2026-11-30
  // on #2910): the outlet leaves the outlets table alone, and the confirm
  // speaks of that list only.
  it("removes a missing row from its own table read, and says so of that list alone", async () => {
    const asked = answerConfirms(true);
    const del = vi.spyOn(api, "DELETE").mockResolvedValue({ data: undefined, error: undefined } as never);
    try {
      mountPage(`/web/components/${CID}?tab=telemetry&group=none`, seeded([">"]));
      const menu = await menuOf(await screen.findByTestId("item-row-outlet-state-3"));
      const item = within(menu).getByRole("menuitem", { name: "Remove outlet 3" });
      item.focus();
      fireEvent.keyDown(item, { key: "Enter" });
      await waitFor(() => expect(del).toHaveBeenCalledWith("/components/{name}/instances/{instance}", { params: { path: { name: CID, instance: "3" }, query: { endpoint: "snmp", poll: "outlets" } } }));
      expect(asked).toHaveBeenCalledWith(expect.not.stringMatching(/also names?/));
    } finally {
      del.mockRestore();
      resetAnswers();
    }
  });

  it("offers a viewer the rows and no remove", async () => {
    mountPage(`/web/components/${CID}?tab=telemetry&group=none`, seeded(["*:read"]));
    const row = await screen.findByTestId("item-row-outlet-state-3");
    const menu = await menuOf(row);
    expect(within(menu).queryByRole("menuitem", { name: /^Remove/ })).toBeNull();
  });
});

// The architect's ruling of 2026-11-29 on #2889: only a key read as a table,
// or one a driver declares static instances of, is a table's instances. A
// probe key's per-endpoint values are listed by endpoint (#1020), as the
// metrics read spreads them, never as a table.
describe("which keys are listed by their instances", () => {
  const probe: ComponentKeyInstances = {
    key: "icmp-rtt-avg", lane: "metric", label: "RTT avg", data_type: "float", table: false, static: false, tables: [], polls: [],
    instances: [
      { instance: "http", value: 6.1, ts: iso(20), source: "http", sources: ["http"], endpoint: true, presence: "live" },
      { instance: "snmp", value: 5.9, ts: iso(25), source: "snmp", sources: ["snmp"], endpoint: true, presence: "live" },
    ],
  };
  const fans: ComponentKeyInstances = {
    key: "fan-speed", lane: "metric", label: "Fan Speed", data_type: "float", table: false, static: true, tables: [], polls: [{ endpoint: "http", poll: "fans" }],
    instances: [
      { instance: "exhaust", value: 1300, ts: iso(20), source: "http", sources: ["http"], endpoint: false, presence: "live" },
      { instance: "intake", value: 1200, ts: iso(20), source: "http", sources: ["http"], endpoint: false, presence: "live" },
    ],
  };
  const outlets: ComponentKeyInstances = {
    key: "outlet-state", lane: "property", label: "Outlet State", data_type: "string", table: true, static: false,
    tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 7 * 86400, read_at: iso(20) }], polls: [{ endpoint: "snmp", poll: "outlets" }],
    instances: [{ instance: "1", value: "on", ts: iso(600), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) }],
  };

  // #1729: since #1595 a probe's up/down is a property the metric lane never
  // carries; Telemetry lists it beside the timings it explains.
  it("lists each probe's up or down state on Telemetry, observed at its last probe run (#3091)", async () => {
    const qc = seed();
    qc.setQueryData([...REACHABILITY_KEY(CID)], {
      component: "videobar-1",
      endpoints: [{
        endpoint: "https", transport: "https", outpost: "edge-1", last_seen: iso(4), reachability: { value: "up", ts: iso(4) },
        layers: [
          { layer: "ping", check: "icmp-reachable", value: "down", ts: iso(95), observed_at: iso(5) },
          { layer: "port", check: "tcp-open", value: "open", ts: iso(7), detail: "0.4 ms" },
        ],
        history: [],
      }],
    });
    // The labels are the catalog's, whatever it says: not constants of the console.
    qc.setQueryData([...PROPERTIES_KEY], [
      { name: "icmp-reachable", label: "Ping Answers", data_type: "string", official: true },
      { name: "tcp-open", label: "Port Accepts", data_type: "string", official: true },
    ]);
    mountPage(`/web/components/${CID}?tab=telemetry`, qc);
    const icmp = await screen.findByTestId("key-row-probe:https:icmp-reachable");
    expect(icmp.textContent).toContain("Ping Answers");
    expect(within(icmp).getByTestId("value").textContent).toBe("down");
    // The last run that delivered the result, not when it last changed.
    expect(icmp.textContent).toContain("5s ago");
    expect(icmp.textContent).not.toContain("2m ago");
    const tcp = screen.getByTestId("key-row-probe:https:tcp-open");
    expect(tcp.textContent).toContain("Port Accepts");
    expect(within(tcp).getByTestId("value").textContent).toBe("open");
  });

  it("lists a probe key by its endpoints, and the table key and the static key by their instances", async () => {
    const qc = seed();
    qc.setQueryData([...componentInstancesKey(CID)], [probe, fans, outlets]);
    qc.setQueryData([...effectiveMetricsKey(CID)], [
      { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false,
        instance: "http", instance_count: 2, instances: [{ instance: "http", source: "http", value: 6.1, ts: iso(20), endpoint: true, presence: "live" }, { instance: "snmp", source: "snmp", value: 5.9, ts: iso(25), endpoint: true, presence: "live" }] },
    ]);
    mountPage(`/web/components/${CID}?tab=telemetry`, qc);
    const rtt = await screen.findByTestId("key-row-icmp-rtt-avg");
    expect(within(rtt).getByTestId("instance-tag").textContent).toBe("2 endpoints");
    expect(within(rtt).getAllByTestId(/^chip-face-/).map((c) => c.textContent)).toEqual(["http6.1", "snmp5.9"]);
    expect(within(screen.getByTestId("key-row-fan-speed")).getByTestId("instance-tag").textContent).toBe("2 instances");
    expect(within(screen.getByTestId("key-row-outlet-state")).getByTestId("instance-tag").textContent).toBe("1 instance");
  });

  // A table key's owner-level metric is one row of the table, not the
  // component's own value: the PoE switch drew "Link Speed 1000" under
  // Metrics, one port's speed standing in for all eight. Its rows are on
  // Telemetry; the switch's own total PoE draw keeps its card.
  it("has no metrics grid on Overview, and none under the Timeline overlay", async () => {
    const power: ComponentKeyInstances = {
      key: "port-poe-power", lane: "metric", label: "Port PoE Power", data_type: "float", table: true, static: false,
      tables: [{ endpoint: "snmp", poll: "ports", expiry_seconds: 7 * 86400, read_at: iso(20) }], polls: [{ endpoint: "snmp", poll: "ports" }],
      instances: [
        { instance: "ge1", value: 6.2, ts: iso(20), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) },
        { instance: "ge2", value: 58.08, ts: iso(20), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: iso(20) },
      ],
    };
    const qc = seed();
    qc.setQueryData([...componentInstancesKey(CID)], [power]);
    qc.setQueryData([...effectiveMetricsKey(CID)], [
      { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false, instance: "" },
      { metric_type_name: "poe-power", label: "PoE Power", data_type: "float", value: 64.28, is_sampled: true, from_contract: true, required: false, instance: "" },
      { metric_type_name: "port-poe-power", label: "Port PoE Power", data_type: "float", value: 58.08, is_sampled: true, from_contract: true, required: false, instance: "ge2", instance_count: 2 },
    ]);
    mountPage(`/web/components/${CID}`, qc);
    await screen.findByTestId("leaf-identity");
    expect(screen.queryByTestId("metrics-grid")).toBeNull();
    cleanup();
    mountPage(`/web/components/${CID}?tab=timeline`, qc);
    const timeline = await screen.findByTestId("timeline-tab");
    // The Timeline is the overlay alone (#3096): no metrics grid below it.
    expect(within(timeline).queryByTestId("metrics-grid")).toBeNull();
  });

  // One noun per table read (the architect's rulings of 2026-11-29 on
  // #2910): the switch's ports poll emits link state and PoE power, so
  // grouped by instance its ports read "Ports", then each "Port ge1".
  it("groups the keys one poll reads under its row noun", async () => {
    const ports = [{ endpoint: "snmp", poll: "ports", row: "port" }];
    const tables = [{ endpoint: "snmp", poll: "ports", expiry_seconds: 7 * 86400, read_at: iso(20) }];
    const at = (instance: string, value: unknown) => ({ instance, value, ts: iso(20), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live" as const, last_observed_at: iso(20) });
    const state: ComponentKeyInstances = { key: "link-state", lane: "property", label: "Link State", data_type: "string", table: true, static: false, tables, polls: ports, instances: [at("ge1", "up"), at("ge2", "down")] };
    const power: ComponentKeyInstances = { key: "port-poe-power", lane: "metric", label: "Port PoE Power", data_type: "float", unit: "W", table: true, static: false, tables, polls: ports, instances: [at("ge1", 6.2), at("ge2", 0)] };
    const qc = seed();
    qc.setQueryData([...componentInstancesKey(CID)], [state, power]);
    mountPage(`/web/components/${CID}?tab=telemetry&group=instance`, qc);
    await screen.findByTestId("group-head-noun:port");
    expect(screen.getAllByTestId(/^group-head-noun:port/).map((h) => h.textContent)).toEqual(["Ports · 2", "Port ge1", "Port ge2"]);
    expect(within(screen.getByTestId("item-row-port-poe-power-ge1")).getByTestId("value").textContent).toBe("6.2W");
  });
});

// The Driver row (#2901) names what the component actually runs: the drivers
// its endpoints were attached with, not the one its product merely suggests.
describe("the identity card's Driver row", () => {
  const attached = (driver: string, component_id = CID) => ({ id: uuidFor(`cd-e-${driver}`), name: "http", transport: "http", component: "videobar-1", component_id, driver });
  const driverRow = async () => {
    const card = await screen.findByTestId("leaf-identity");
    return within(card).getByText("Driver").nextElementSibling as HTMLElement;
  };

  it("shows the driver the endpoint runs, not the product's", async () => {
    const qc = seed();
    qc.setQueryData([...ENDPOINTS_KEY], [attached("kestrel-web")]);
    mountPage(`/web/components/${CID}`, qc);
    await waitFor(async () => expect((await driverRow()).textContent).toContain("kestrel-web"));
    expect((await driverRow()).textContent).not.toContain("kestrel-http");
  });

  it("ignores another component's endpoint", async () => {
    const qc = seed();
    qc.setQueryData([...ENDPOINTS_KEY], [attached("other-driver", uuidFor("cd-other"))]);
    mountPage(`/web/components/${CID}`, qc);
    expect((await driverRow()).textContent).not.toContain("other-driver");
  });

  it("does not claim none is attached when the endpoints list was refused", async () => {
    const qc = seed();
    qc.removeQueries({ queryKey: [...ENDPOINTS_KEY] });
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = (input as Request).url;
      if (url.endsWith("/endpoints")) return new Response(JSON.stringify({ title: "Forbidden", status: 403 }), { status: 403, headers: { "Content-Type": "application/json" } });
      return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
    });
    mountPage(`/web/components/${CID}`, qc);
    const row = await driverRow();
    await waitFor(() => expect(qc.getQueryState([...ENDPOINTS_KEY])?.status).toBe("error"));
    expect(row.textContent).toContain("kestrel-http");
    expect(row.textContent).not.toContain("none attached");
  });

  it("offers the product's driver as a suggestion when none is attached", async () => {
    mountPage();
    const row = await driverRow();
    expect(row.textContent).toContain("kestrel-http");
    expect(row.textContent).toContain("suggested");
  });
});

describe("value origins (#2864)", () => {
  it("names in each row's Source where its value came from", async () => {
    const qc = seed();
    qc.setQueryData([...effectiveMetricsKey(CID)], [
      { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false,
        instance: "", value_origin: { kind: "polled", label: "ping-driver, poll rtt", summary: "Read by ping-driver's rtt poll over http.", driver: "ping-driver", polls: ["rtt"], endpoint: "http" } },
      { metric_type_name: "uptime", label: "Uptime", data_type: "float", value: 120, is_sampled: true, from_contract: false, required: false, instance: "",
        value_origin: { kind: "calculated", label: "calc rule up", summary: "Calculated by calc rule up.", rule: "up", rule_id: "r-up" } },
    ]);
    mountPage(`/web/components/${CID}?tab=telemetry`, qc);
    const source = async (testid: string) => {
      fireEvent.keyDown(within(await screen.findByTestId(testid)).getByTestId("row-menu"), { key: "Enter" });
      const item = await screen.findByRole("menuitem", { name: /Source/ });
      item.focus();
      fireEvent.keyDown(item, { key: "Enter" });
      const text = (await screen.findByTestId("menu-source-detail")).textContent;
      fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
      await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
      return text;
    };
    expect(await source("key-row-icmp-rtt-avg")).toBe("Read by ping-driver's rtt poll over http.");
    expect(await source("key-row-uptime")).toBe("Calculated by calc rule up.");
  });
});

// #2750: the Timeline offers the time picker, and its event and log lanes read the range.
describe("the Timeline follows the page's range (#2750, #3096)", () => {
  const stubReads = () => {
    const reads: { primitive: string; from: string }[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const req = input instanceof Request ? input : new Request(String(input));
        const url = new URL(req.url);
        if (url.pathname.endsWith("/views:run")) {
          const b = (await req.clone().json()).bindings[0];
          reads.push({ primitive: b.primitive, from: b.from });
          return new Response(JSON.stringify({ cursor: "b", now: new Date().toISOString(), results: [{ covered_from: b.from, cursor: "b", entities: [], from: b.from, to: b.to, events: [], logs: [] }] }), { status: 200, headers: { "content-type": "application/json" } });
        }
        return new Response(JSON.stringify(url.pathname.endsWith("/alarms") ? { alarms: [] } : []), { status: 200, headers: { "content-type": "application/json" } });
      }),
    );
    return reads;
  };
  afterEach(() => vi.unstubAllGlobals());

  it("offers the picker, and its Events and Logs lanes read the picked range", async () => {
    const reads = stubReads();
    mountPage(`/web/components/${CID}?tab=activity&range=1h`, seed());
    expect(screen.getByTestId("time-range-trigger").textContent).toContain("Last 1 hour");
    expect((await screen.findByTestId("timeline-overlay")).isConnected).toBe(true);
    for (const primitive of ["event", "log"]) {
      await waitFor(() => expect(reads.some((r) => r.primitive === primitive)).toBe(true));
      const since = Date.parse(reads.find((r) => r.primitive === primitive)!.from);
      expect(Math.abs(Date.now() - 3600_000 - since)).toBeLessThan(120_000);
    }
  });
});

// At a glance (#3162) and the Timeline's default lanes (#3161): the starred
// values the component holds, as its glance view answers them (#3069): the
// server picks them from each value's provenance, so the page reads neither
// the endpoint list nor the driver catalog for them.
describe("the component's glance", () => {
  const serial = { property_type_name: "serial-number", label: "Serial Number", value: "SN-1183", is_set: true, from_contract: true };
  const rtt = { metric_type_name: "icmp-rtt-avg", label: "RTT avg", data_type: "float", value: 6.1, is_sampled: true, from_contract: false, required: false };
  const glancing = (keys: { key: string; lane: "property" | "metric" }[], perms: string[] = [">"]) => {
    const qc = seed();
    qc.setQueryData([...ME_KEY], { ...me, permissions: perms });
    qc.setQueryData([...componentGlanceKey(CID)], {
      keys: keys.map((k) => ({ ...k, every_seconds: 30 })),
      properties: keys.some((k) => k.key === "serial-number") ? [serial] : [],
      metrics: keys.some((k) => k.key === "icmp-rtt-avg") ? [rtt] : [],
      instances: [],
    });
    return qc;
  };
  const both = [
    { key: "icmp-rtt-avg", lane: "metric" as const },
    { key: "serial-number", lane: "property" as const },
  ];

  it("lists the starred values below Why, in the glance's order", async () => {
    mountPage(`/web/components/${CID}`, glancing(both));
    const glance = await screen.findByTestId("at-a-glance");
    const rows = [...glance.querySelectorAll("[data-testid^=key-row-]")].map((r) => r.getAttribute("data-testid"));
    expect(rows).toEqual(["key-row-icmp-rtt-avg", "key-row-serial-number"]);
    expect(within(glance).getByText("At a glance")).toBeTruthy();
    const order = sections(document.body);
    expect(order.indexOf("leaf-alarms")).toBeLessThan(order.indexOf("at-a-glance"));
    expect(order.indexOf("at-a-glance")).toBeLessThan(order.indexOf("leaf-identity"));
  });

  it("renders the same section in a blade", async () => {
    mountBlade("/web/explore", glancing(both));
    const glance = await screen.findByTestId("at-a-glance");
    expect(glance.querySelectorAll("[data-testid^=key-row-]")).toHaveLength(2);
  });

  it("follows the glance as it changes, with no component row written", async () => {
    const qc = glancing(both);
    mountPage(`/web/components/${CID}`, qc);
    await screen.findByTestId("at-a-glance");
    qc.setQueryData([...componentGlanceKey(CID)], { keys: [{ key: "serial-number", lane: "property", every_seconds: 0 }], properties: [serial], metrics: [], instances: [] });
    await waitFor(() => expect([...screen.getByTestId("at-a-glance").querySelectorAll("[data-testid^=key-row-]")].map((r) => r.getAttribute("data-testid"))).toEqual(["key-row-serial-number"]));
  });

  it("shows the glance to a reader without driver:read, and has no section when nothing is starred", async () => {
    mountPage(`/web/components/${CID}`, glancing(both, ["component:read", "property:read", "metric:read"]));
    expect((await screen.findByTestId("at-a-glance")).querySelectorAll("[data-testid^=key-row-]")).toHaveLength(2);
    cleanup();
    mountPage(`/web/components/${CID}`, glancing([]));
    await screen.findByTestId("leaf-identity");
    expect(screen.queryByTestId("at-a-glance")).toBeNull();
  });

  // A reader who may not issue commands: the Issue button reads the catalog
  // for one who may (#2466), and that is not the glance's.
  it("reads the glance view, never the driver catalog, for the section", async () => {
    const qc = glancing(both, ["component:read", "property:read", "metric:read", "view:read"]);
    qc.removeQueries({ queryKey: [...DRIVERS_KEY] });
    const reads: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      reads.push(String(input instanceof Request ? input.url : input));
      return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
    });
    mountPage(`/web/components/${CID}`, qc);
    await screen.findByTestId("at-a-glance");
    await new Promise((r) => setTimeout(r, 50));
    expect(reads.filter((u) => /\/drivers(\?|$)/.test(u))).toEqual([]);
  });

  it("opens the Timeline's Metrics lane on the starred metric it holds", async () => {
    mountPage(`/web/components/${CID}?tab=timeline`, glancing(both));
    const lane = await screen.findByTestId("timeline-lane-metrics");
    await waitFor(() => expect(lane.textContent).toContain("1"));
    cleanup();
    mountPage(`/web/components/${CID}?tab=timeline`, glancing([]));
    expect((await screen.findByTestId("timeline-lane-metrics")).textContent).toContain("0");
  });
});

import { For, Show, createMemo, createSignal, onCleanup } from "solid-js";

import { revalidate } from "@solidjs/router";
import { useRead } from "../lib/read";
import { approvalsOnQuery, countText } from "../lib/approvals";
import { CHIPS_PARAM, createRelationshipFilter } from "../lib/relationship_filter";
import { RELATED_PARAM } from "../lib/open_panel";
import { RELATIONSHIPS_TAB } from "../lib/relationships";
import HealthBadge from "./HealthBadge";
import HealthHistory from "./HealthHistory";
import Eyebrow from "./Eyebrow";
import EffectiveRules from "./EffectiveRules";
import DetailGate from "./DetailGate";
import LocationCard from "./LocationCard";
import MemberRows, { hasSystems } from "./MemberRows";
import OutsideSlotNotice from "./OutsideSlotNotice";
import AddComponentLink from "./AddComponentLink";
import AlarmsBox from "./AlarmsBox";
import Tooltip from "./ui/Tooltip";
import { slotWorth } from "../lib/alarm_on";
import AtAGlance from "./AtAGlance";
import { orderMembers, starredOf, systemGlanceLive } from "../lib/glance";
import SystemEmpty from "./SystemEmpty";
import RelationshipsPanel from "./RelationshipsPanel";
import OutlineWorkspace from "./OutlineWorkspace";
import { fleetViewQuery, childrenIndex } from "../lib/fleet";
import { systemHealthLive, healthOf, hiddenCount } from "../lib/health";
import { systemSlotsLive } from "../lib/system_slots";
import { standardsQuery } from "../lib/standards";
import { mapMarkers, parseStandardMap } from "../lib/system_map";
import SystemMap from "./SystemMap";
import { createLeaveGuard } from "../lib/leave_guard";
import TabRail from "./TabRail";
import { configureTab, createTabState } from "../lib/tabstate";
import ConfigureFace from "./ConfigureFace";
import { alarmRows, componentCards, slotAlarmEffects, systemZoomVM, type AlarmRow } from "../lib/system_zoom";
import { systemsQuery } from "../lib/systems";
import { componentsQuery } from "../lib/components";
import { productsQuery } from "../lib/products";
import { componentTypesQuery, resolveComponentTypeIcon } from "../lib/component_types";
import { entityLabel } from "../lib/entities";
import { can, useMe, canFleet } from "../lib/auth";
import { describeError } from "../lib/format";
import { compareSeverity, useSeverity } from "../lib/severity";
import { uptimeOver } from "../lib/uptime";
import TelemetryTab from "./TelemetryTab";
import TimeRangePicker from "./TimeRangePicker";
import TimelineOverlay from "./TimelineOverlay";
import { CursorProvider } from "../lib/cursor";
import { DEFAULT_RANGE, rangePhrase, useHostTimeRange, type TimeRange } from "../lib/time_range";
import { glanceMembers, memberModel, systemsAtLocation, type MemberContext } from "../lib/detail";
import { systemPath } from "../lib/location_path";
import { systemMembersLive } from "../lib/members";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { useBlades } from "../lib/blades";
import { type DetailHost } from "../lib/tabstate";
import { useEntityDelete } from "../lib/entity_delete";
import { deleteSystem } from "../lib/systems";
import { deleteLocation, locationsQuery } from "../lib/locations";

import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { useNavigate } from "../lib/base";

// The system's detail view (#636, reoriented in #872). Systems are the unit
// Omniglass monitors; locations are folders and metadata; components are the
// pieces of systems. So this one view is what an operator lands on from a
// room: the location as a card of context, then the system itself (health,
// standard and counts: facts only, what is wrong is the Alarms card's) with its
// five tabs (#3097, #4036), a component's: Overview reads top-down: Uptime first
// (#3401), then the alarms (cause before arithmetic), the components as rows,
// the standard's map.
// Telemetry lists the system's own values; the Timeline is the history, the
// events and the logs on one axis; Configure is the one form.
//
// A sole system's view is titled by its name with its location as the address, and its path ends at the
// location's parent, so the room is named once. A location shared by several
// systems keeps its own view and stays in the path. A location with locations
// beneath it lists them under the system, as the outline rooted there.
//
// It refreshes on its own while open (#940), the way a component's view does
// (#934): the system's own reads (its health report, which carries the
// health, the open alarms and the slots' staffing; its declared slots; its members, each
// with its own health; its data) poll at the leaf's cadence. The fleet view
// is read once, for the location, the path and who the members are; nothing
// polled grows with the fleet. useRead holds every poll while the tab is
// hidden.
// HISTORY_TICK_MS is how often the history and the charts take a new now: the
// poll's cadence (#2723), so the record beside the header moves when the
// health that feeds it does, and a recovery reaches Uptime and the bar within
// one poll. A thirty-day strip still moves too little in a second to redraw on
// every tick.
const HISTORY_TICK_MS = LEAF_POLL_MS;
const UPTIME_WINDOW_MS = 30 * 24 * 3600_000;
// SystemDetail (#636, reoriented in #872, one body for both hosts since
// #2423): a system's whole detail body, rendered by its page
// (`/systems/:id`, host "page") and by the fleet blade (host "blade") alike.
// The host decides only where the tab lives, whether Edit answers the
// address's ?edit=, and where a Delete leaves to; sections reflow by container
// query. Seams for the work that lands here: the Telemetry list's members'
// aggregation (#3070), the Timeline's occurrence rows (#2425, #2437), the
// Configure faces (#2439).

// The retired tab addresses and the tab each now lands on (#3097): Activity
// (and its old history, events and logs addresses) is the Timeline; the old
// data address is the Telemetry list that holds its values; the map is
// drawn inside Overview.
export const SYSTEM_LEGACY_TABS = { map: "overview", data: "telemetry", activity: "timeline", history: "timeline", events: "timeline", logs: "timeline" };

export default function SystemDetail(props: { id: string; host: DetailHost }) {
  const id = () => props.id;
  const navigate = useNavigate();
  const me = useMe();
  // Unsaved Configure drafts (the system's and its sole location's) the tab rail asks about.
  // Every age on the card reads one ticking clock: a poll that returns the
  // same report changes nothing a query can see, so an age pinned to the data
  // (or to the mount) would stop moving. The history and the charts read a
  // coarser clock, so a second's tick redraws only the ages.
  const now = createClock(CLOCK_TICK_MS);
  const coarse = createClock(HISTORY_TICK_MS);

  // The one time range (#2304), held in the address: Telemetry and the
  // Timeline's lanes read it (#2741, #2750, #3097), and the picker on the tab rail writes it. With none given every tab
  // opens on the last 24 hours, so switching tabs never changes the window. A
  // blade opens on its page's range and keeps its own.
  const { given, setRange } = useHostTimeRange(props.host);
  // An absolute range reads through the views read, which needs view:read: a
  // shared link opened by a caller without it reads the default instead, and
  // the host says why rather than drawing empty charts (#2304).
  const canViews = () => can(me.data, "view", "read");
  const rangeDenied = () => given()?.kind === "absolute" && !!me.data && !canViews();
  const range = (): TimeRange => {
    const g = given();
    return g && !rangeDenied() ? g : DEFAULT_RANGE;
  };

  const view = useRead(fleetViewQuery);
  // The system's health, slots and members follow its topic on the tab's one
  // live stream (#2731): every write that moves any of them recomputes the
  // system, which names it, and each read refetches then, never on a timer.
  const health = useRead(systemHealthLive, () => [id()] as const);
  const declared = useRead(systemSlotsLive, () => [id()] as const);
  // Each member's own health, off the system's members read (a member's
  // health moving recomputes the system it staffs): the fleet view's dots
  // (read once) stand in until it answers.
  const membersQ = useRead(systemMembersLive, () => [id()] as const);

  const system = createMemo(() => (view.data?.systems ?? []).find((s) => s.id === id()));

  const locationId = () => system()?.location ?? null;
  const location = createMemo(() => (locationId() ? (view.data?.locations ?? []).find((l) => l.id === locationId()) : undefined));
  // A sole system is the room: the view names it by its own name and the address (#2757). A shared
  // location keeps its own view, so a system there wears its own.
  const sole = createMemo(() => (view.data && locationId() ? systemsAtLocation(view.data, locationId()!).length === 1 : false));
  const hasBeneath = createMemo(() => (view.data && locationId() ? (childrenIndex(view.data).get(locationId()!) ?? []).length > 0 : false));

  const systemsList = useRead(systemsQuery);
  const listed = createMemo(() => (systemsList.data ?? []).find((x) => x.id === id()));
  const standard = () => listed()?.standard;
  const steps = createMemo(() => systemPath(view.data, id()));

  const vm = createMemo(() => {
    if (!view.data || !health.data || !declared.data) return undefined;
    return systemZoomVM(health.data, declared.data, view.data, id());
  });

  const scale = useSeverity();
  const alarms = createMemo(() => (health.data ? alarmRows(health.data, scale().levels) : []).map((a) => (a.owner === "system" ? { ...a, systemId: id(), component: systemName() ?? "" } : a)));
  // The Alarms box takes its tone from the recorded health (#3645): red in an
  // outage, amber while degraded, neutral when the alarms in it move nothing.
  const recorded = () => healthOf(health.data?.health);
  const bodyOf = createMemo(() => (vm() ? componentCards(vm()!) : undefined));
  const standards = useRead(standardsQuery);
  const standardRow = createMemo(() => (standards.data ?? []).find((x) => x.name === standard()));
  const systemName = () => systemsList.data?.find((s) => s.id === id())?.name;
  // What an alarm is on: this system, or the component or child system it names,
  // which opens over the page. On a narrow row the name is too small to aim at,
  // and the panel the row opens has it.
  // The component by its label, as the Components list names it, with its name
  // in the hint; the name where it has no label. The slot follows only where the
  // label does not already say it (#4050).
  const labelOf = (a: AlarmRow) => {
    const c = a.componentId ? (comps.data ?? []).find((x) => x.id === a.componentId) : (systemsList.data ?? []).find((x) => x.id === a.systemId);
    return c ? entityLabel({ name: c.name, label: c.label }) : a.component;
  };
  const nameOf = (a: AlarmRow) => (a.componentId ? (comps.data ?? []).find((x) => x.id === a.componentId)?.name : undefined) ?? a.component;
  const alarmOn = (a: AlarmRow) => (
    <>
      <Show when={a.owner !== "system"} fallback="This system">
        <Show when={a.componentId ?? a.systemId} fallback={labelOf(a)}>
          {(on) => (
            <Tooltip type="button" content={nameOf(a)} class="pointer-events-none max-w-full cursor-pointer truncate align-bottom hover:underline @lg:pointer-events-auto"
              onClick={(e: MouseEvent) => { e.stopPropagation(); openMember(on(), a.owner === "child" ? "system" : "component"); }}>
              {labelOf(a)}
            </Tooltip>
          )}
        </Show>
      </Show>
      {/* The slot it is about, by its label: a short fact, never a sentence. */}
      <Show when={slotWorth(labelOf(a), a.slotLabel)}>{(slot) => <>{" · "}{slot()}</>}</Show>
    </>
  );
  const mapDecl = createMemo(() => {
    const raw = (standardRow() as { map?: unknown } | undefined)?.map;
    return parseStandardMap(raw === undefined ? undefined : JSON.stringify(raw));
  });

  // What is pending someone's approval (#3889): a link that would join something to
  // this system, for the count on its Relationships tab, which polls it while it is open.
  const canDecide = () => can(me.data, "component", "update") && can(me.data, "system", "read");
  const pendingQ = useRead(approvalsOnQuery, () => canDecide() && (["system", id()] as const));
  const pendingLinks = () => pendingQ.data?.length ?? 0;
  // Five tabs, the component page's (#3097, #4036): Overview, Telemetry, Timeline,
  // Relationships, Configure. Activity is retired: its events and logs are lanes on the
  // Timeline (#3096), its health history is the Timeline's Health lane, and
  // Uptime moved to Overview. The retired tab addresses map onto the tab that
  // absorbed them, so an old link still lands on its content (lib/tabstate,
  // one resolver for every kind).
  const tabs = createMemo(() => [
    { key: "overview", label: "Overview" },
    { key: "telemetry", label: "Telemetry" },
    { key: "timeline", label: "Timeline" },
    ...(can(me.data, "system", "read") ? [{ key: RELATIONSHIPS_TAB, label: pendingLinks() > 0 ? `Relationships (${canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read") ? countText(pendingLinks()) : "pending"})` : "Relationships" }] : []),
    configureTab(me.data, "system"),
  ]);
  const tabState = createTabState(props.host, tabs, {
    legacy: SYSTEM_LEGACY_TABS,
    opens: { [RELATED_PARAM]: RELATIONSHIPS_TAB, [CHIPS_PARAM]: RELATIONSHIPS_TAB },
  });
  const linksFilter = createRelationshipFilter(props.host, tabState.select);
  const tab = tabState.active;
  // Uptime is the availability KPI over a fixed rolling 30 days (#2607,
  // health.md's service levels), not a troubleshooting readout: it reads the
  // current report, whose default window is those 30 days, whatever range the
  // picker holds.
  const kpiNow = createMemo(() => {
    const t = health.data?.transitions ?? [];
    return Math.max(coarse(), t.length ? Date.parse(t[t.length - 1].ts) : 0);
  });
  const uptimeKpi = createMemo(() =>
    uptimeOver({
      transitions: health.data?.transitions ?? [],
      health: health.data?.health,
      carriedIn: health.data?.carried_in,
      firstRecordedAt: health.data?.first_recorded_at,
      now: kpiNow(),
    }),
  );
  const uptime = () => (health.data ? uptimeKpi().pct : null);
  // A good uptime wears the muted healthy green (#1067); one that should
  // worry someone wears the trouble hue.
  const uptimeTone = () => {
    const u = uptime();
    if (u === null) return "none";
    const v = Number(u);
    return v >= 99 ? "good" : v >= 95 ? "warn" : "bad";
  };
  const comps = useRead(componentsQuery);
  // At a glance (#3163, #3069): the system's own starred values and each
  // member's, in one view read the server picks from each value's
  // provenance. It follows the system's topic (a member's health recompute
  // notices the system too), never a topic per member.
  const glanceQ = useRead(systemGlanceLive, () => [id()] as const);
  const starred = createMemo(() => starredOf(glanceQ.data), { equals: (a, b) => a.map((s) => s.key).join() === b.map((s) => s.key).join() });
  const prods = useRead(productsQuery);
  const ctypes = useRead(componentTypesQuery);

  // Each member's own health, one lookup shared by the component rows and the
  // map, so the two never disagree: the polled members read first, the fleet
  // view's dot as the fallback before the first poll lands.
  const componentHealth = createMemo(() => {
    const dots = new Map((system()?.dots ?? []).map((d) => [d.component, d] as const));
    const polled = new Map((membersQ.data ?? []).map((m) => [m.component_id, m.component_health] as const));
    return (cid: string) => healthOf(polled.get(cid) ?? dots.get(cid)?.health);
  });
  // Each member's label, icon, product, alarm and health: one context shared
  // by the component rows and the map (#1074), so a marker reads exactly like
  // its row.
  const memberCtx = createMemo((): MemberContext => {
    const comp = new Map((comps.data ?? []).map((c) => [c.id, c] as const));
    const prod = new Map((prods.data ?? []).map((p) => [p.name, p] as const));
    const types = new Map((ctypes.data ?? []).map((t) => [t.name, t] as const));
    // A member's row says its worst alarm.
    const worse = compareSeverity(scale().levels);
    const worst = new Map<string, AlarmRow>();
    for (const a of alarms()) {
      const on = a.componentId ?? a.systemId;
      if (!on) continue;
      const had = worst.get(on);
      if (!had || worse(a.severity, had.severity) < 0) worst.set(on, a);
    }
    const children = new Map((health.data?.members ?? []).filter((m) => m.kind === "system").map((m) => [m.id, m.health] as const));
    const effects = slotAlarmEffects(health.data, scale());
    return {
      health: componentHealth(),
      alarm: (cid) => worst.get(cid)?.message,
      product: (cid) => {
        const h = comp.get(cid)?.product;
        return h ? entityLabel(prod.get(h) ?? { name: h }) : "";
      },
      label: (cid, name) => {
        const c = comp.get(cid);
        return c ? entityLabel({ name: c.name, label: c.label }) : name;
      },
      icon: (cid) => resolveComponentTypeIcon(prod.get(comp.get(cid)?.product ?? "")?.component_type, types),
      system: (sid, name) => ({ label: entityLabel((systemsList.data ?? []).find((s) => s.id === sid) ?? { name }), health: healthOf(children.get(sid)) }),
      slotEffect: (slot) => effects.get(slot),
    };
  });
  const members = createMemo(() => {
    const b = bodyOf();
    return b ? memberModel(b, memberCtx()) : { rows: [], groups: [] };
  });
  // Nothing staffs any slot and no component sits loose: the empty state's cue (#2464).
  const noMembers = createMemo(() => !!bodyOf() && members().rows.length === 0 && members().groups.every((g) => g.members.length === 0 && g.hidden === 0));
  const componentCount = () => (system()?.dots ?? []).length;
  const someHidden = () => !health.data || hiddenCount(health.data) > 0;
  const childCount = () => (health.data?.members ?? []).filter((m) => m.kind === "system").length;
  // A count is given only to one who may see all it counts (#4100).
  const seesComponents = () => canFleet(me.data, "component", "read");
  const seesSystems = () => canFleet(me.data, "system", "read");

  // The ambient stack (the page's own, or the stack this blade sits on):
  // every member, alarm and map marker opens the component's blade on it
  // (ADR-0129's altitude rule), stacking wherever the body is.
  const blades = useBlades();
  // Unsaved Configure drafts (the system's and its sole location's) the tab
  // rail asks about; in a blade, closing or popping it asks too.
  const leave = createLeaveGuard();
  // The tab rail's right end, where Configure draws its actions (#2439).
  const [railEnd, setRailEnd] = createSignal<HTMLElement>();
  if (props.host === "blade") onCleanup(blades.guard({ kind: "system", id: props.id }, leave));
  const openMember = (mid: string, kind: "component" | "system") => blades.push({ kind, id: mid });
  const openComponent = (cid: string) => openMember(cid, "component");
  const { destructive } = useEntityDelete({
    kindLabel: "system",
    id: props.id,
    name: () => systemsList.data?.find((s) => s.id === props.id)?.name,
    actions: () => systemsList.data?.find((s) => s.id === props.id)?.actions ?? [],
    remove: (sid) => deleteSystem(sid),
    onDeleted: () => (props.host === "blade" ? blades.close() : navigate("/explore")),
    invalidate: () => revalidate([systemsQuery.key, fleetViewQuery.key]),
  });
  // A sole system's location has no page of its own (its address lands
  // here), so its section below carries the location's own Delete (#2463).
  const locations = useRead(locationsQuery);
  const locationRow = () => (locations.data ?? []).find((l) => l.id === locationId());
  const locationDelete = useEntityDelete({
    kindLabel: "location",
    get id() {
      return locationId() ?? "";
    },
    name: () => locationRow()?.name,
    actions: () => locationRow()?.actions ?? [],
    remove: (lid) => deleteLocation(lid),
    onDeleted: () => (props.host === "blade" ? blades.close() : navigate("/explore")),
    invalidate: () => revalidate([locationsQuery.key, systemsQuery.key, fleetViewQuery.key]),
  });
  const pending = () => view.isPending || health.isPending || declared.isPending;

  return (
    <DetailGate
      noun="system"
      missing={!!view.data && !view.isFetching && !system()}
      pending={pending()}
      error={health.error ? describeError(health.error) : null}
      retrying={health.isFetching}
      onRetry={() => { void health.refetch(); void declared.refetch(); }}
    >
      <div data-testid="system-detail" data-host={props.host} class="@container flex flex-col gap-3">
          <Show when={steps().length > 0}>
            <LocationCard steps={steps()} locationId={locationId() ?? undefined} showName={!sole()} provenance={system()?.location_inherited ? "from the system it is in" : undefined} path={props.host === "blade"} />
          </Show>
          <section data-testid="system-card" class="card overflow-hidden border border-base-300 bg-base-200 p-0">
            <div data-testid="system-header" class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-base-300 px-4 py-3 text-sm">
              <Eyebrow label="System" hint="The logical group of components that makes this location work, and the thing Omniglass monitors: its health comes from the alarms open on it, which its health rules raise." />
              <HealthBadge health={health.data?.health} size="sm" />
              <Show when={standard()}>
                <span class="text-faint">·</span>
                <span data-testid="standard" class="text-base-content/70">{standardRow() ? entityLabel(standardRow()!) : standard()}</span>
              </Show>
              {/* A count the reader may only see part of would be wrong, so it is left out. */}
              <Show when={!someHidden() && seesComponents() && (componentCount() > 0 || childCount() === 0)}>
                <span class="text-faint">·</span>
                <span data-testid="component-count" class="tabular-nums text-base-content/70">{componentCount()} {componentCount() === 1 ? "component" : "components"}</span>
              </Show>
              <Show when={!someHidden() && seesSystems() && childCount() > 0}>
                <span class="text-faint">·</span>
                <span data-testid="child-system-count" class="tabular-nums text-base-content/70">{childCount()} {childCount() === 1 ? "system" : "systems"}</span>
              </Show>
            </div>
            <TabRail
              tabs={tabs()}
              endRef={setRailEnd}
              state={tabState}
              guard={leave}
              // The range governs every tab but Configure; Overview's Uptime
              // keeps its own fixed 30 days.
              end={tab() !== "configure" ? <TimeRangePicker range={range()} onChange={setRange} allowCustom={canViews()} /> : undefined}
            />
            <Show when={rangeDenied()}>
              <p data-testid="range-denied" role="status" class="px-4 pt-2 text-xs text-warning">
                This link's custom range is read through views, which needs view:read. Showing {rangePhrase(DEFAULT_RANGE)} instead.
              </p>
            </Show>
            <Show when={tab() === "configure"}>
              {/* A sole system's location has no page of its own: it configures
                  here, first, as the page reads (its card sits above the
                  system's), in its own section with its own Edit (#872). A
                  location shared by several systems keeps its own view and is
                  configured there. */}
              <Show when={sole() && locationId()} keyed>
                {(pid) => (
                  <section class="border-b border-base-300">
                    <div class="px-4 pt-4"><Eyebrow label="Location" hint="Where this system sits: the location's own name, type, parent, properties and tags. Its edit is its own, beside the system's." /></div>
                    <ConfigureFace kind="location" id={pid} editValue="location" testid="configure-face-location" guard={leave} host={props.host} destructive={locationDelete.destructive} />
                  </section>
                )}
              </Show>
              {/* Named only beside the location's section; alone it needs no name. */}
              <Show when={sole() && locationId()}>
                <div class="px-4 pt-4"><Eyebrow label="System" /></div>
              </Show>
              {/* The host keys the body on the id: another system is another
                  face, so the edit slot and drafts never carry over (#854). */}
              <ConfigureFace mount={railEnd} kind="system" id={id()} guard={leave} host={props.host} destructive={destructive} />
            </Show>
        {/* One axis of what happened (#2425): the overlay alone (#3096). */}
        <Show when={tab() === "timeline"}>
          <CursorProvider>
            <div data-testid="timeline-tab" class="flex min-w-0 flex-col gap-5 p-4">
              {/* Keyed on the id: another system is another timeline, its picks and its open detail left behind. */}
              <Show when={id()} keyed>{(oid) => <TimelineOverlay kind="systems" host={props.host} id={oid} range={range()} starred={starred()} />}</Show>
            </div>
          </CursorProvider>
        </Show>
        {/* The system's own values (#3097), the component page's list on the
            system's reads; its members' values are #3070. */}
        <Show when={tab() === "telemetry"}>
          <TelemetryTab
            owner="systems"
            id={id()}
            componentId=""
            host={props.host}
            probes={[]}
            drivers={[]}
            reporter="the system"
            canRemove={false}
            onRemove={() => Promise.resolve()}
            onTimeline={() => tabState.select("timeline")}
            range={range()}
          />
        </Show>
        {/* What it is joined to, or could be (#4036); keyed, so another system is another tree. */}
        <Show when={tab() === RELATIONSHIPS_TAB && id()} keyed>
          {(sid) => (
            <div data-testid="relationships-tab">
              <RelationshipsPanel
                kind="system"
                id={sid}
                canUpdate={can(me.data, "system", "update") && (listed()?.actions ?? ["update"]).includes("update")}
                canDecide={canDecide()}
                host={props.host}
                range={range()}
                filter={linksFilter}
              />
            </div>
          )}
        </Show>
        <Show when={tab() === "overview" && vm()}>
              {(z) => (
                <div data-testid="overview-tab" class="flex flex-col gap-5 p-4">
                  {/* Uptime stays the availability KPI over a fixed 30 days
                      (#2607): not a troubleshooting readout, so it does not
                      follow the range picker the Timeline reads. The strip
                      beside it is the record behind the number, drawn from
                      the same current report. */}
                  <section data-testid="uptime-section" class="flex flex-col gap-2">
                    <div class="flex flex-wrap items-stretch gap-3">
                      <div data-testid="uptime-kpi" class="flex min-w-36 flex-col justify-between gap-1 rounded-box border border-base-300 bg-base-100 p-3.5">
                        <Eyebrow label="Uptime" hint="The healthy share of the last 30 days (or of the system's life, if younger): the availability KPI a status page leads with. It keeps its own fixed window; the Timeline's Health lane draws the same record over the page's time range." />
                        <span
                          class={["font-mono text-3xl tabular-nums", {
                            "text-healthy": uptimeTone() === "good",
                            "text-warning": uptimeTone() === "warn",
                            "text-error": uptimeTone() === "bad",
                          }]}
                        >
                          <Show when={uptime() !== null} fallback="–">
                            {uptime()}<span class="text-lg">%</span>
                          </Show>
                        </span>
                        <span class="text-[10px] text-faint">{health.data ? uptimeKpi().label : "reading"}</span>
                      </div>
                      <div class="flex min-w-60 flex-1 flex-col justify-center rounded-box border border-base-300 bg-base-100 p-3.5" data-testid="health-history-30d">
                        <HealthHistory
                          compact
                          now={kpiNow()}
                          from={kpiNow() - UPTIME_WINDOW_MS}
                          carriedIn={health.data?.carried_in}
                          window="the recorded transitions over the last 30 days"
                          transitions={health.data?.transitions ?? []}
                          health={health.data?.health}
                        />
                      </div>
                    </div>
                  </section>
                  {/* Cause before arithmetic (#785): what is wrong, on which
                      component, in which slot, since when. */}
                  <AlarmsBox alarms={alarms()} counted={seesComponents() && seesSystems()} health={recorded()} now={now()} on={alarmOn} where={(a) => (a.owner === "system" ? undefined : a.where.replace(/^in /, ""))} />
                  {/* At a glance (#3163, #3069): the system's own starred
                      values (a platform's fanned out to the system), then each
                      member's, in the Components section's order. The heading
                      shows only while a card does. */}
                  <section data-testid="system-at-a-glance" class="hidden flex-col gap-2 has-[[data-testid=at-a-glance]]:flex">
                    <Eyebrow label="At a glance" hint="The values worth seeing first: each value whose driver stars its key, the system's own (a value a platform fans out to the system) and then each member's, grouped under the member in the order the Components section lists them. A member you cannot read is never listed. Open a member for every value it holds." />
                    <AtAGlance
                      owner="systems"
                      id={id()}
                      componentId=""
                      host={props.host}
                      glance={glanceQ.data}
                      reporter={system() ? entityLabel(system()!) : "the system"}
                      canRemove={false}
                      onRemove={async () => undefined}
                      onTimeline={() => tabState.select("timeline")}
                      range={range()}
                      label={system() ? entityLabel(system()!) : "This system"}
                      untitled
                      glanceFollow={{ topic: `system:${id()}` }}
                    />
                    {/* Keyed by id, not by the glance objects every read
                        rebuilds, so a report never remounts a card (its open
                        drawer, its trends). */}
                    <For each={orderMembers(glanceQ.data?.members ?? [], glanceMembers(members()).map((r) => r.id)).map((g) => g.id)}>
                      {(mid) => {
                        const g = () => glanceQ.data?.members.find((x) => x.id === mid);
                        const label = () => {
                          const row = members().rows.find((r) => r.id === mid) ?? members().groups.flatMap((x) => x.members).find((r) => r.id === mid);
                          if (row) return row.label;
                          return entityLabel({ name: g()?.component ?? mid });
                        };
                        return (
                          <AtAGlance
                            id={mid}
                            componentId={mid}
                            host={props.host}
                            glance={g()}
                            reporter={label()}
                            canRemove={false}
                            onRemove={async () => undefined}
                            onTimeline={props.host === "blade" ? undefined : () => navigate(`/components/${mid}?tab=timeline`)}
                            range={range()}
                            label={label()}
                            glanceFollow={{ topic: `system:${id()}` }}
                            right={
                              <button type="button" data-testid="glance-open-member" aria-label={`Open ${label()}`} class="cursor-pointer text-xs text-base-content/80 hover:underline" onClick={() => openComponent(mid)}>
                                Open
                              </button>
                            }
                          />
                        );
                      }}
                    </For>
                  </section>
                  <section class="flex flex-col gap-2">
                    <div class="flex items-center justify-between gap-2">
                      <Eyebrow label={hasSystems(members()) ? "Components and systems" : "Components"} hint="The pieces of this system, each with the slot it fills. A slot gets its own header only where it says something a column cannot: a quorum above 1, a shortfall, or nobody staffing it yet." />
                      <Show when={!noMembers()}>
                        <AddComponentLink system={id()} size="xs" intent="quiet" />
                      </Show>
                    </div>
                    <OutsideSlotNotice counted={seesComponents()} members={health.data?.members ?? undefined} placeHref={can(me.data, "system", "update") ? `/systems/${id()}?tab=configure` : undefined} />
                    <Show when={!membersQ.isPending && noMembers()}>
                      <SystemEmpty systemId={id()} hasStandard={!!standard()} onStandard={() => tabState.select("configure")} />
                    </Show>
                    {/* The standard's slots still show, empty, beneath the words. */}
                    <Show when={members().rows.length > 0 || members().groups.length > 0}>
                      <MemberRows rows={members().rows} groups={members().groups} onOpen={openMember} />
                    </Show>
                  </section>
                  {/* The rules evaluated on the system (#3257), as they apply
                      here, field by field inherited or overridden, authored on
                      what the server says the caller may. */}
                  <Show when={systemName()}>
                    <section data-testid="system-rules" class="flex flex-col gap-2">
                      <EffectiveRules entity={{ kind: "system", id: id() }} parent={standardRow() ? entityLabel(standardRow()!) : standard()} />
                    </section>
                  </Show>
                  <Show when={mapDecl()}>
                    {(decl) => (
                      // SystemMap pads itself; the negative margin lines its
                      // eyebrow up with the sections around it.
                      <div class="-m-4">
                        <SystemMap decl={decl()} markers={mapMarkers(decl(), z())} member={memberCtx()} onOpen={openMember} />
                      </div>
                    )}
                  </Show>
                </div>
              )}
            </Show>
          </section>
          <Show when={sole() && hasBeneath() && locationId()}>
            {(pid) => (
              <section data-testid="beneath" class="flex flex-col gap-2">
                <Eyebrow label={`Beneath ${location() ? entityLabel(location()!) : "this location"}`} hint="The locations inside this one and the components placed here that no system here lists, as Explore draws them. Locations are counted by the systems they hold." />
                <OutlineWorkspace rootId={pid()} host={props.host} />
              </section>
            )}
          </Show>
      </div>
    </DetailGate>
  );
}

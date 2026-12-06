import Tooltip from "./ui/Tooltip";
import { For, Show, createMemo, createSignal, createUniqueId, onCleanup } from "solid-js";
import AlarmInstance from "./AlarmInstance";
import { A, useNavigate } from "@solidjs/router";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import HealthBadge from "./HealthBadge";
import ImpactedBy from "./ImpactedBy";
import { rootSuffix, rootWords } from "../lib/consequence";
import HealthHistory from "./HealthHistory";
import Eyebrow from "./Eyebrow";
import EffectiveRules from "./EffectiveRules";
import DetailGate from "./DetailGate";
import LocationCard from "./LocationCard";
import MemberRows from "./MemberRows";
import HealthReason from "./HealthReason";
import OutsideSlotNotice from "./OutsideSlotNotice";
import AddComponentLink from "./AddComponentLink";
import AtAGlance from "./AtAGlance";
import { orderMembers, starredOf, systemGlance, systemGlanceKey } from "../lib/glance";
import SystemEmpty from "./SystemEmpty";
import OutlineWorkspace from "./OutlineWorkspace";
import { FLEET_VIEW_KEY, fleetView, childrenIndex } from "../lib/fleet";
import { systemHealth, systemHealthKey, healthOf } from "../lib/health";
import { systemSlots, systemSlotsKey } from "../lib/system_slots";
import { STANDARDS_KEY, listStandards } from "../lib/standards";
import { listSystemRules, ruleLabel, systemRulesKey } from "../lib/standard_rules";
import { drawerHref } from "../lib/drawer_address";
import { catalogAddress } from "../lib/catalog_key";
import { mapMarkers, parseStandardMap } from "../lib/system_map";
import SystemMap from "./SystemMap";
import { createLeaveGuard } from "../lib/leave_guard";
import TabRail from "./TabRail";
import { configureTab, createTabState } from "../lib/tabstate";
import ConfigureFace from "./ConfigureFace";
import { alarmRows, componentCards, sinceOf, systemZoomVM } from "../lib/system_zoom";
import { slotStrip } from "../lib/slot_strip";
import { SYSTEMS_KEY, listSystems } from "../lib/systems";
import { COMPONENTS_KEY, listComponents } from "../lib/components";
import { PRODUCTS_KEY, listProducts } from "../lib/products";
import { COMPONENT_TYPES_KEY, listComponentTypes, resolveComponentTypeIcon } from "../lib/component_types";
import { entityLabel } from "../lib/entities";
import { can, useMe } from "../lib/auth";
import { describeError, fmtTime } from "../lib/format";
import { durationText } from "../lib/timeline";
import { useSeverity } from "../lib/severity";
import AlarmTimeline, { createTimelineToggles } from "./AlarmTimeline";
import SeverityBadge from "./SeverityBadge";
import AlarmActions from "./AlarmActions";
import { SnoozedBadge } from "./SnoozeButton";
import { uptimeOver } from "../lib/uptime";
import TelemetryTab from "./TelemetryTab";
import TimeRangePicker from "./TimeRangePicker";
import TimelineOverlay from "./TimelineOverlay";
import { CursorProvider } from "../lib/cursor";
import { DEFAULT_RANGE, rangePhrase, useHostTimeRange, type TimeRange } from "../lib/time_range";
import { glanceMembers, memberModel, systemsAtLocation, type MemberContext } from "../lib/detail";
import { systemMembers, systemMembersKey } from "../lib/members";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { liveQuery } from "../lib/live";
import { useBlades } from "../lib/blades";
import { type DetailHost } from "../lib/tabstate";
import { useEntityDelete } from "../lib/entity_delete";
import { deleteSystem } from "../lib/systems";
import { LOCATIONS_KEY, deleteLocation, listLocations } from "../lib/locations";

import { CLOCK_TICK_MS, createClock } from "../lib/clock";

// The system's detail view (#636, reoriented in #872). Systems are the unit
// Omniglass monitors; locations are folders and metadata; components are the
// pieces of systems. So this one view is what an operator lands on from a
// room: the location as a card of context, then the system itself (health,
// since-when, standard, slots only while something is missing) with its
// four tabs (#3097), a component's: Overview reads top-down: why (cause
// before arithmetic), the components as rows, the standard's map, Uptime.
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
// health, Why and the slots' staffing; its declared slots; its members, each
// with its own health; its data) poll at the leaf's cadence. The fleet view
// is read once, for the location, the path and who the members are; nothing
// polled grows with the fleet. TanStack holds every poll while the tab is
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

// The Why slot's fixed height (#2568), sized by layout rather than by a guessed
// one-alarm row: room for three one-line alarm rows from the small breakpoint up,
// two wrapped rows (message over the action buttons) on a phone, the list
// scrolling inside beyond that. Quiet or alarmed, the slot is this tall, so the
// Components section and the map below it never move when an alarm opens. An
// open alarm timeline releases it, since that is an operator's own action.
const WHY_SLOT = "h-60 sm:h-36";

// The retired tab addresses and the tab each now lands on (#3097): Activity
// (and its old history, events and logs addresses) is the Timeline; the old
// data address is the Telemetry list that holds its values; the map is
// drawn inside Overview.
export const SYSTEM_LEGACY_TABS = { map: "overview", data: "telemetry", activity: "timeline", history: "timeline", events: "timeline", logs: "timeline" };

export default function SystemDetail(props: { id: string; host: DetailHost }) {
  const id = () => props.id;
  const navigate = useNavigate();
  const qc = useQueryClient();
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

  const view = useQuery(() => ({ queryKey: FLEET_VIEW_KEY, queryFn: fleetView }));
  // The system's health, slots and members follow its topic on the tab's one
  // live stream (#2731): every write that moves any of them recomputes the
  // system, which names it, and each read refetches then, never on a timer.
  const topics = () => [`system:${id()}`];
  const health = liveQuery(() => ({ queryKey: systemHealthKey(id()), queryFn: () => systemHealth(id()), topics: topics() }));
  const declared = liveQuery(() => ({ queryKey: systemSlotsKey(id()), queryFn: () => systemSlots(id()), topics: topics() }));
  // Each member's own health, off the system's members read (a member's
  // health moving recomputes the system it staffs): the fleet view's dots
  // (read once) stand in until it answers.
  const membersQ = liveQuery(() => ({ queryKey: systemMembersKey(id()), queryFn: () => systemMembers(id()), topics: topics() }));

  const system = createMemo(() => (view.data?.systems ?? []).find((s) => s.id === id()));

  const locationId = () => system()?.location ?? null;
  const location = createMemo(() => (locationId() ? (view.data?.locations ?? []).find((l) => l.id === locationId()) : undefined));
  // A sole system is the room: the view names it by its own name and the address (#2757). A shared
  // location keeps its own view, so a system there wears its own.
  const sole = createMemo(() => (view.data && locationId() ? systemsAtLocation(view.data, locationId()!).length === 1 : false));
  const hasBeneath = createMemo(() => (view.data && locationId() ? (childrenIndex(view.data).get(locationId()!) ?? []).length > 0 : false));

  const strip = createMemo(() => (health.data ? slotStrip(health.data) : undefined));
  const systemsList = useQuery(() => ({ queryKey: SYSTEMS_KEY, queryFn: listSystems }));
  const standard = createMemo(() => (systemsList.data ?? []).find((x) => x.id === id())?.standard);

  const vm = createMemo(() => {
    if (!view.data || !health.data || !declared.data) return undefined;
    return systemZoomVM(health.data, declared.data, view.data, id());
  });

  const scale = useSeverity();
  const alarms = createMemo(() => (health.data ? alarmRows(health.data, scale().levels) : []));
  // Each alarm row in the Why strip opens its timeline in place (#950).
  const timelines = createTimelineToggles();
  const snoozeSurface = createUniqueId();
  // The strip reads red when any alarm on it is at an outage level (the
  // catalog's flag, #917), amber when they only degrade.
  // An alarm on a member outside every slot moves nothing above it (ADR-2459),
  // so it gives the strip no fault tone: red only for an outage-level alarm on a
  // slotted member, amber while one of those is on it, neutral when the strip
  // holds only alarms that do not count toward the system's health.
  const inOutage = createMemo(() => alarms().some((a) => !a.outsideSlot && scale().outage(a.severity)));
  const counts = createMemo(() => alarms().some((a) => !a.outsideSlot));
  const bodyOf = createMemo(() => (vm() ? componentCards(vm()!) : undefined));
  const standards = useQuery(() => ({ queryKey: STANDARDS_KEY, queryFn: listStandards }));
  const standardRow = createMemo(() => (standards.data ?? []).find((x) => x.name === standard()));
  // The system's own alarms name their rule (#3211, #3253): its label among
  // the rules bound to the system, else its name.
  const systemName = () => systemsList.data?.find((s) => s.id === id())?.name;
  const standardRules = useQuery(() => ({
    queryKey: systemRulesKey(id()),
    queryFn: () => listSystemRules(systemName()!),
    enabled: !!systemName() && can(me.data, "system", "read"),
  }));
  const ruleWords = (name: string) => {
    const r = (standardRules.data ?? []).find((x) => x.name === name);
    return r ? ruleLabel(r) : name;
  };
  const rulesHref = () => {
    const std = standardRow();
    return std?.namespace ? drawerHref("standard", catalogAddress(std)) : undefined;
  };
  const mapDecl = createMemo(() => {
    const raw = (standardRow() as { map?: unknown } | undefined)?.map;
    return parseStandardMap(raw === undefined ? undefined : JSON.stringify(raw));
  });

  // Four tabs, the component page's (#3097): Overview, Telemetry, Timeline,
  // Configure. Activity is retired: its events and logs are lanes on the
  // Timeline (#3096), its health history is the Timeline's Health lane, and
  // Uptime moved to Overview. The retired tab addresses map onto the tab that
  // absorbed them, so an old link still lands on its content (lib/tabstate,
  // one resolver for every kind).
  const tabs = createMemo(() => [
    { key: "overview", label: "Overview" },
    { key: "telemetry", label: "Telemetry" },
    { key: "timeline", label: "Timeline" },
    configureTab(me.data, "system"),
  ]);
  const tabState = createTabState(props.host, tabs, { legacy: SYSTEM_LEGACY_TABS });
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
  const comps = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents }));
  // At a glance (#3163, #3069): the system's own starred values and each
  // member's, in one view read the server picks from each value's
  // provenance. It follows the system's topic (a member's health recompute
  // notices the system too), never a topic per member.
  const glanceQ = liveQuery(() => ({ queryKey: systemGlanceKey(id()) as readonly unknown[], queryFn: () => systemGlance(id()), topics: [`system:${id()}`] }));
  const starred = createMemo(() => starredOf(glanceQ.data), [], { equals: (a, b) => a.map((s) => s.key).join() === b.map((s) => s.key).join() });
  const prods = useQuery(() => ({ queryKey: PRODUCTS_KEY, queryFn: listProducts }));
  const ctypes = useQuery(() => ({ queryKey: COMPONENT_TYPES_KEY, queryFn: listComponentTypes }));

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
    const alarmOf = new Map(alarms().filter((a) => a.componentId).map((a) => [a.componentId!, a.message] as const));
    return {
      health: componentHealth(),
      alarm: (cid) => alarmOf.get(cid),
      product: (cid) => {
        const h = comp.get(cid)?.product;
        return h ? entityLabel(prod.get(h) ?? { name: h }) : "";
      },
      label: (cid, name) => {
        const c = comp.get(cid);
        return c ? entityLabel({ name: c.name, label: c.label }) : name;
      },
      icon: (cid) => resolveComponentTypeIcon(prod.get(comp.get(cid)?.product ?? "")?.component_type, types),
    };
  });
  const members = createMemo(() => {
    const b = bodyOf();
    return b ? memberModel(b, memberCtx()) : { rows: [], groups: [] };
  });
  // Nothing staffs any slot and no component sits loose: the empty state's cue (#2464).
  const noMembers = createMemo(() => !!bodyOf() && members().rows.length === 0 && members().groups.every((g) => g.members.length === 0 && g.hidden === 0));
  const componentCount = () => (system()?.dots ?? []).length;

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
  const openComponent = (cid: string) => blades.push({ kind: "component", id: cid });
  const { destructive, err } = useEntityDelete({
    kindLabel: "system",
    id: props.id,
    name: () => systemsList.data?.find((s) => s.id === props.id)?.name,
    actions: () => systemsList.data?.find((s) => s.id === props.id)?.actions ?? [],
    remove: (sid) => deleteSystem(sid),
    onDeleted: () => (props.host === "blade" ? blades.close() : navigate("/explore")),
    invalidate: () => Promise.all([qc.invalidateQueries({ queryKey: [...SYSTEMS_KEY] }), qc.invalidateQueries({ queryKey: [...FLEET_VIEW_KEY] })]),
  });
  // A sole system's location has no page of its own (its address lands
  // here), so its section below carries the location's own Delete (#2463).
  const locations = useQuery(() => ({ queryKey: LOCATIONS_KEY, queryFn: listLocations }));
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
    invalidate: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: [...LOCATIONS_KEY] }),
        qc.invalidateQueries({ queryKey: [...SYSTEMS_KEY] }),
        qc.invalidateQueries({ queryKey: [...FLEET_VIEW_KEY] }),
      ]),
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
        <Show when={err()}>
          <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
        </Show>
          <Show when={locationId()}>
            {(pid) => <LocationCard locationId={pid()} showName={!sole()} path={props.host === "blade"} />}
          </Show>
          <section data-testid="system-card" class="card overflow-hidden border border-base-300 bg-base-200 p-0">
            <div data-testid="system-header" class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-base-300 px-4 py-3 text-sm">
              <Eyebrow label="System" hint="The logical group of components that makes this location work, and the thing Omniglass monitors: its health is what the components filling its slots add up to." />
              <HealthBadge health={health.data?.health} size="sm" />
              <ImpactedBy health={health.data} />
              <HealthReason health={health.data?.health} reason={health.data?.reason} />
              <Show when={health.data && sinceOf(health.data, now())}>
                {(sc) => <span data-testid="since-line" class="tabular-nums text-base-content/70">since {fmtTime(sc().ts)} · {durationText(sc().ms)}</span>}
              </Show>
              <Show when={standard()}>
                <span class="text-faint">·</span>
                <span data-testid="standard" class="text-base-content/70">{standardRow() ? entityLabel(standardRow()!) : standard()}</span>
              </Show>
              <span class="text-faint">·</span>
              <span data-testid="component-count" class="tabular-nums text-base-content/70">{componentCount()} {componentCount() === 1 ? "component" : "components"}</span>
              {/* Slot arithmetic speaks only when hardware is MISSING: a
                  deployed room fills every slot (#785), and a down occupant
                  is a failure the alarms explain, not a gap. */}
              <Show when={strip() && strip()!.empty > 0}>
                <span class="text-faint">·</span>
                <span data-testid="slots-short" class="tabular-nums text-incomplete">{strip()!.filled} of {strip()!.total} slots filled</span>
              </Show>
              <Show when={strip() && strip()!.hidden > 0}>
                <span class="text-faint">·</span>
                <span data-testid="hidden-occupants-note" class="tabular-nums text-muted">{strip()!.hiddenNote}</span>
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
        <Show when={tab() === "overview" && vm()}>
              {(z) => (
                <div data-testid="overview-tab" class="flex flex-col gap-5 p-4">
                  {/* Cause before arithmetic (#785): what is wrong, on which
                      component, impairing which slot, since when. */}
                  <Show
                    when={alarms().length > 0}
                    fallback={
                      // The slot is held while quiet at the height of the alarm
                      // strip, so an alarm opening moves nothing (#2006, #2568).
                      <section data-testid="alarm-strip-clear" class={`flex flex-col gap-1.5 rounded-box border border-base-300 p-3 ${WHY_SLOT}`}>
                        <h2 class="eyebrow">Why</h2>
                        <p class="text-sm text-faint">No active alarms.</p>
                      </section>
                    }
                  >
                    <section data-testid="alarm-strip" class="flex flex-col gap-1.5 rounded-box border p-3" classList={{ [WHY_SLOT]: !alarms().some((a) => timelines.isOpen(a.id)), "border-error/40 bg-error/5": inOutage(), "border-warning/40 bg-warning/5": counts() && !inOutage(), "border-base-300": !counts() }}>
                      <h2 class="eyebrow">Why</h2>
                      <div class="flex min-h-0 flex-1 flex-col gap-1.5 overflow-y-auto">
                      <For each={alarms()}>
                        {(a) => (
                          <div
                            class="flex flex-col gap-1.5"
                            classList={{ "ml-3 border-l-2 border-base-300 pl-2.5": a.nested }}
                            data-testid={a.owner === "system" ? "why-system-alarm" : undefined}
                            data-alarm={a.id}
                            data-nested={a.nested ? "true" : undefined}
                          >
                            {/* The controls sit in one right-aligned group, so
                                every row's buttons line up whatever the
                                message's width. */}
                            <div class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
                              <SeverityBadge name={a.severity} />
                              <span class="min-w-0 break-words">{a.message}<AlarmInstance instance={a.instance} /></span>
                              <Show
                                when={a.owner === "system"}
                                fallback={
                                  <Show when={a.componentId} fallback={<span class="font-mono text-xs text-muted">{a.component}</span>}>
                                    {(cid) => <button type="button" class="cursor-pointer font-mono text-xs text-base-content/80 hover:underline" onClick={() => openComponent(cid())}>{a.component}</button>}
                                  </Show>
                                }
                              >
                                {/* A standard rule's evaluation over the slots together
                                    (#3211): the rule, then the slots and members it evaluated. */}
                                {/* The rule's label only where it adds to the message:
                                    a shipped rule's label is often its message. */}
                                <Show when={a.rule && ruleWords(a.rule).trim().toLowerCase() !== a.message.trim().toLowerCase()}>
                                  <Show when={rulesHref()} fallback={<span data-testid="why-rule" class="font-data text-xs text-base-content/80">{ruleWords(a.rule)}</span>}>
                                    {(href) => <A data-testid="why-rule" href={href()} class="font-data text-xs text-base-content/80 hover:underline">{ruleWords(a.rule)}</A>}
                                  </Show>
                                </Show>
                                {/* The slots by name: on the system's own page a slot
                                    names its member; the members ride the tooltip. */}
                                <Show when={a.slotNames}>
                                  <Tooltip as="span" tabIndex={0} data-testid="why-slots" class="font-data text-xs text-muted" content={a.slots}>{a.slotNames}</Tooltip>
                                </Show>
                              </Show>
                              <span class="text-xs text-faint">{a.where} · {durationText(now() - Date.parse(a.raisedAt))}</span>
                              {/* Nested under its root, the indent says what explains it. */}
                              <Show when={a.consequential && !a.nested}>
                                <span data-testid="why-root" class="text-xs text-base-content/80">
                                  <Show when={a.root} fallback="upstream outage">
                                    {(r) => (
                                      <Show when={r().component_id} fallback={<>explained by {rootWords(r(), fmtTime)}</>}>
                                        <>upstream <button type="button" class="cursor-pointer font-mono hover:underline" onClick={() => openComponent(r().component_id)}>{r().component}</button>{rootSuffix(r(), fmtTime)}</>
                                      </Show>
                                    )}
                                  </Show>
                                </span>
                              </Show>
                              <Show when={a.acknowledged}>
                                <span class="text-xs text-faint">
                                  · acknowledged{a.acknowledgedBy ? ` by ${a.acknowledgedBy}` : ""}{a.acknowledgedAt ? ` ${fmtTime(a.acknowledgedAt)}` : ""}
                                </span>
                              </Show>
                              <span data-testid="alarm-controls" class="ml-auto flex min-w-0 max-w-full items-center gap-1">
                                <SnoozedBadge alarm={{ id: a.id, snoozed_until: a.snoozedUntil ?? undefined, snoozed_by: a.snoozedBy }} />
                                <AlarmActions
                                  componentId={a.componentId ?? ""}
                                  systemId={a.owner === "system" ? id() : undefined}
                                  alarm={{ id: a.id, message: a.message, component: a.component, raised_at: a.raisedAt, acknowledged: a.acknowledged, snoozed_until: a.snoozedUntil ?? undefined, snoozed_by: a.snoozedBy }}
                                  surface={snoozeSurface}
                                  wrap
                                  show={{ ack: !!a.componentId || a.owner === "system", snooze: !!a.componentId || a.owner === "system", troubleshoot: true, command: !!a.componentId, timeline: a.componentId ? timelines : undefined }}
                                />
                              </span>
                            </div>
                            <Show when={a.componentId && timelines.isOpen(a.id)}>
                              <AlarmTimeline component={a.componentId!} alarmId={a.id} id={timelines.panelId(a.id)} label={timelines.label(a.message)} />
                            </Show>
                          </div>
                        )}
                      </For>
                      </div>
                    </section>
                  </Show>
                  {/* At a glance (#3163, #3069): the system's own starred
                      values (a platform's fanned out to the room), then each
                      member's, in the Components section's order. The heading
                      shows only while a card does. */}
                  <section data-testid="system-at-a-glance" class="hidden flex-col gap-2 has-[[data-testid=at-a-glance]]:flex">
                    <Eyebrow label="At a glance" hint="The values worth seeing first: each value whose driver stars its key, the system's own (a value a platform fans out to the room) and then each member's, grouped under the member in the order the Components section lists them. A member you cannot read is never listed. Open a member for every value it holds." />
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
                      <Eyebrow label="Components" hint="The pieces of this system, each with the slot it fills. A slot gets its own header only where it says something a column cannot: more than one wanted, a shortfall, or nobody staffing it yet." />
                      <Show when={!noMembers()}>
                        <AddComponentLink system={id()} size="xs" intent="quiet" />
                      </Show>
                    </div>
                    <OutsideSlotNotice members={health.data?.members ?? undefined} placeHref={can(me.data, "system", "update") ? `/systems/${id()}?tab=configure` : undefined} />
                    <Show when={!membersQ.isPending && noMembers()}>
                      <SystemEmpty systemId={id()} hasStandard={!!standard()} onStandard={() => tabState.select("configure")} />
                    </Show>
                    {/* The standard's slots still show, empty, beneath the words. */}
                    <Show when={members().rows.length > 0 || members().groups.length > 0}>
                      <MemberRows rows={members().rows} groups={members().groups} onOpen={openComponent} />
                    </Show>
                  </section>
                  {/* The rules evaluated on the system (#3257), as they apply
                      here, field by field inherited or overridden, authored on
                      its update permission. */}
                  <Show when={systemName()}>
                    {(name) => (
                      <section data-testid="system-rules" class="flex flex-col gap-2">
                        <EffectiveRules
                          entity={{ kind: "system", id: id() }}
                          names={[name()]}
                          parent={standardRow() ? entityLabel(standardRow()!) : standard()}
                          canEdit={can(me.data, "rule", "read") && can(me.data, "system", "update")}
                        />
                      </section>
                    )}
                  </Show>
                  <Show when={mapDecl()}>
                    {(decl) => (
                      // SystemMap pads itself; the negative margin lines its
                      // eyebrow up with the sections around it.
                      <div class="-m-4">
                        <SystemMap decl={decl()} markers={mapMarkers(decl(), z())} member={memberCtx()} onOpen={openComponent} />
                      </div>
                    )}
                  </Show>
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
                          class="font-mono text-3xl tabular-nums"
                          classList={{
                            "text-healthy": uptimeTone() === "good",
                            "text-warning": uptimeTone() === "warn",
                            "text-error": uptimeTone() === "bad",
                          }}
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
                          window="the recorded edges over the last 30 days"
                          transitions={health.data?.transitions ?? []}
                          health={health.data?.health}
                        />
                      </div>
                    </div>
                  </section>
                </div>
              )}
            </Show>
          </section>
          <Show when={sole() && hasBeneath() && locationId()}>
            {(pid) => (
              <section data-testid="beneath" class="flex flex-col gap-2">
                <Eyebrow label={`Beneath ${location() ? entityLabel(location()!) : "this location"}`} hint="The locations inside this one, as Explore draws them, counted by the systems they hold." />
                <OutlineWorkspace rootId={pid()} host={props.host} />
              </section>
            )}
          </Show>
      </div>
    </DetailGate>
  );
}

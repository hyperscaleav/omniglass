import { isRefusal } from "../api/client";
import { For, Show, createEffect, createMemo, createSignal, onCleanup } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { keyPrefix, revalidated, useRead, useReads } from "../lib/read";
import TabRail from "./TabRail";
import ConfigureFace from "./ConfigureFace";
import PortsCard from "./PortsCard";
import PowerCard from "./PowerCard";
import { portsQuery } from "../lib/ports";
import { approvalsOnQuery, countText } from "../lib/approvals";
import { RELATIONSHIPS_TAB, relationshipsPollMs, subjectRelationshipsQuery } from "../lib/relationships";
import { RELATED_PARAM } from "../lib/open_panel";
import { dependenciesQuery } from "../lib/dependencies";
import { createLooseRecords } from "../lib/loose_records";
import { unmatchedRecordsQuery } from "../lib/service_records";
import RelationshipsPanel from "./RelationshipsPanel";
import RelationshipCounts from "./RelationshipCounts";
import { CHIPS_PARAM, createRelationshipFilter } from "../lib/relationship_filter";
import { countRows, gridRows } from "../lib/relationship_tree";
import Button from "./Button";
import { Plus, RefreshCw } from "./icons";
import SystemsStrip, { type StripSystem } from "./SystemsStrip";
import HealthBadge from "./HealthBadge";
import CascadeSource from "./CascadeSource";
import ComponentIdentity from "./ComponentIdentity";
import { placementSource } from "../lib/placement";
import Eyebrow from "./Eyebrow";
import AlarmsBox from "./AlarmsBox";
import { rowOfAlarm } from "../lib/alarm_row";
import AtAGlance from "./AtAGlance";
import DetailGate from "./DetailGate";
import LocationCard from "./LocationCard";
import SimulationSection from "./SimulationSection";
import { SimFaultChipFor } from "./SimFaultChip";
import ReachLadder from "./ReachLadder";
import SessionPill from "./SessionPill";
import SessionNotice from "./SessionNotice";
import PollTest from "./PollTest";
import TelemetryTab from "./TelemetryTab";
import LoadFailed from "./LoadFailed";
import ListProblems from "./ListProblems";
import EffectiveRules from "./EffectiveRules";
import { COMPONENT_INSTANCES_PREFIX, removeInstance } from "../lib/component_instances";
import { useBlades } from "../lib/blades";
import { createLeaveGuard } from "../lib/leave_guard";
import { configureTab, createTabState, type DetailHost } from "../lib/tabstate";
import { useEntityDelete } from "../lib/entity_delete";
import { historyWarning } from "../lib/delete_warning";
import { useSeverity } from "../lib/severity";
import { ladderObserved } from "../lib/session";
import { fleetViewQuery } from "../lib/fleet";
import { componentsQuery, deleteComponent, previewDeleteComponent, type Component as FleetComponent } from "../lib/components";
import { componentSystemsQuery } from "../lib/members";
import { reachabilityQuery, lastSeenAt, type ReachEndpoint } from "../lib/reachability";
import { componentAlarmsReadQuery, splitAlarms } from "../lib/alarms";
import { lifecycleRows } from "../lib/lifecycle";
import { effectivePropertiesQuery } from "../lib/component_properties";
import { effectiveMetricsQuery } from "../lib/component_metrics";
import TimelineOverlay from "./TimelineOverlay";
import ReportedEvents from "./ReportedEvents";
import ReportedValues from "./ReportedValues";
import type { CommandTarget } from "./IssueCommand";
import TimeRangePicker from "./TimeRangePicker";
import { CursorProvider } from "../lib/cursor";
import { DEFAULT_RANGE, useHostTimeRange, type TimeRange } from "../lib/time_range";
import { outpostQuery } from "../lib/outposts";
import { productsQuery } from "../lib/products";
import { vendorsQuery } from "../lib/vendors";
import { endpointsQuery } from "../lib/endpoints";
import { propertiesQuery } from "../lib/properties";
import { LEAF_OUTPOST_POLL_MS, LEAF_POLL_MS, collectionState, dotHealth, runningDriverIds, membershipRows, probeRows } from "../lib/component_leaf";
import { componentGlanceQuery, starredOf } from "../lib/glance";
import { entityLabel } from "../lib/entities";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { systemSlotsQuery, SYSTEM_SLOTS_PREFIX } from "../lib/system_slots";
import { SYSTEM_HEALTH_PREFIX, componentHealthsQuery, systemHealthsQuery } from "../lib/health";
import { slotsOf } from "../lib/detail";
import { componentPath } from "../lib/location_path";
import { can, useMe, canFleet } from "../lib/auth";
import { describeError } from "../lib/format";
import { useNavigate } from "../lib/base";

// ComponentDetail (#637, reoriented in #872, one body for both hosts since
// #2423): a component's whole detail body, rendered by its page
// (`/components/:id`, host "page") and by the fleet blade (host "blade") alike,
// so a blade shows everything the page shows. The host decides only what a
// host must: where the tab lives (the page's ?tab=, the blade's own signal),
// whether Edit answers the address's ?edit=1, and where a Delete leaves to.
// Sections lay out by container query, never the viewport, so the same body
// reads as two columns on a page and one in a blade.
//
// A component is a piece of a system. Its location is a card of context (its
// own, or its system's standing in for one it does not have, and the card says
// which); then the component itself: health
// and its five tabs (#3093, #4036). Overview only sums up: its alarms, the
// values worth seeing first, how many things it manages, and collection in
// context: the one place an outpost appears to an operator, because the
// distinction that matters is stated here plainly (a healthy outpost with a
// stale sample means the component or the path, not collection). Anything to
// filter, look into or change is on another tab: Telemetry lists every value it
// holds; Timeline is everything that happened over the page's range;
// Relationships is what it is linked to; Configure holds its form and its rules.
//
// Seams for the work that lands on this body: the Overview's section grid
// (#1836, #2424), the Timeline's occurrence rows (#2425, #2437), the
// Collection section's endpoint rows (#2436), the Configure face (#2439).

// ageWords renders a sample age in plain words, coarse on purpose: the card
// answers "how stale", not "how many milliseconds".
function ageWords(ts: string, now: number = Date.now()): string {
  const s = Math.max(0, Math.round((now - new Date(ts).getTime()) / 1000));
  if (s < 90) return `${s} s ago`;
  const m = Math.round(s / 60);
  if (m < 90) return `${m} min ago`;
  const h = Math.round(m / 60);
  if (h < 36) return `${h} h ago`;
  return `${Math.round(h / 24)} d ago`;
}

export default function ComponentDetail(props: { id: string; host: DetailHost }) {
  const id = () => props.id;
  const navigate = useNavigate();
  const me = useMe();
  // The ambient stack: the page's own, or the stack this blade sits on, so a
  // nested open stacks on whichever host it is in.
  const blades = useBlades();
  const leave = createLeaveGuard();
  // The tab rail's right end, where Configure draws its actions (#2439).
  const [railEnd, setRailEnd] = createSignal<HTMLElement>();
  // In a blade, closing or popping it asks the same guard a tab switch does.
  if (props.host === "blade") onCleanup(blades.guard({ kind: "component", id: props.id }, leave));
  // Five tabs: Overview, Telemetry, Timeline, Relationships, Configure.
  // Activity's commands, events and logs moved onto the Timeline (#3093), so an
  // older ?tab=activity (or ?tab=events, ?tab=logs) address lands there. The lists
  // of what it is linked to moved off the Overview (#4036), so an older address
  // that opened one lands on Relationships, whose tab counts what is pending.
  const [pendingLinks, setPendingLinks] = createSignal(0);
  const leafTabs = createMemo(() => [
    { key: "overview", label: "Overview" },
    { key: "telemetry", label: "Telemetry" },
    { key: "timeline", label: "Timeline" },
    { key: RELATIONSHIPS_TAB, label: pendingLinks() > 0 ? `Relationships (${canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read") ? countText(pendingLinks()) : "pending"})` : "Relationships" },
    configureTab(me.data, "component"),
  ]);
  const tabState = createTabState(props.host, leafTabs, { legacy: { activity: "timeline", events: "timeline", logs: "timeline" }, opens: { [RELATED_PARAM]: RELATIONSHIPS_TAB, [CHIPS_PARAM]: RELATIONSHIPS_TAB } });
  const linksFilter = createRelationshipFilter(props.host, tabState.select);
  const leafTab = tabState.active;
  // The time range (#2304): the metrics grid and the timeline read over it. A
  // blade opens on its page's range and keeps its own.
  const { range: asked, setRange } = useHostTimeRange(props.host);
  // An absolute range reads through the views read, which needs view:read: a
  // shared link opened by a caller without it reads the default instead, and
  // the host says why rather than drawing empty charts (#2304).
  const canViews = () => can(me.data, "view", "read");
  const rangeDenied = () => asked().kind === "absolute" && !!me.data && !canViews();
  const range = (): TimeRange => (rangeDenied() ? DEFAULT_RANGE : asked());
  // A command asked for by address (an issue's toast opens its row): a page's
  // fact; a blade has no address of its own.
  const openCommand = props.host === "page" ? useCommandParam() : () => undefined;

  // What the commands lane offers: Issue a command, and the empty lane's
  // answer to why nothing can be sent (#1155, #2466).
  const commandTarget = (): CommandTarget | undefined =>
    can(me.data, "command", "read")
      ? {
          component: id(),
          name: component()?.name ?? id(),
          componentId: component()?.id,
          productDriver: product()?.driver,
          onAddEndpoint: can(me.data, "endpoint", "create") ? () => blades.push({ kind: "endpoint-create", id: component()?.id ?? id() }) : undefined,
        }
      : undefined;

  const view = useRead(fleetViewQuery);
  const components = useRead(componentsQuery);
  const products = useRead(productsQuery);
  // The property types' own labels name the probe rows on Telemetry (#1729); a
  // caller who cannot read the catalog sees the check's name.
  const propertyTypes = useRead(propertiesQuery, () => can(me.data, "property", "read") && ([] as const));
  const component = createMemo<FleetComponent | undefined>(() => (components.data ?? []).find((c) => c.id === id()));
  // The endpoints list is the cache the commands panel and the endpoint blade
  // also read. The body asks for it on Telemetry alone, which reads which
  // drivers this component runs.
  const endpointsQ = useRead(endpointsQuery, () => leafTab() === "telemetry" && !!component() && ([] as const));
  const driverIds = createMemo(() => runningDriverIds(endpointsQ.data ?? [], component()?.id ?? id()));
  // At a glance (#3069): the starred values the component holds, picked by
  // the server from each value's provenance; polled with the values beside it.
  const glanceQ = useRead(componentGlanceQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  const starred = createMemo(() => starredOf(glanceQ.data), { equals: (a, b) => a.map((s) => s.key).join() === b.map((s) => s.key).join() });

  const memberships = useRead(componentSystemsQuery, () => !!component() && ([id()] as const));
  const reach = useRead(reachabilityQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  const alarmsQ = useRead(componentAlarmsReadQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  // Polled like the metrics beside it: a property a poll or a command moves
  // (an input switched, firmware updated) lands without a reload.
  const propsQ = useRead(effectivePropertiesQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  const metricsQ = useRead(effectiveMetricsQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  // Every age on the card reads one ticking clock: a poll that returns the
  // same data changes nothing a query can see, so an age pinned to the data
  // would keep reading fresh after its outpost died.
  const pageNow = createClock(CLOCK_TICK_MS);
  const scale = useSeverity();
  const activeAlarms = createMemo(() => splitAlarms(alarmsQ.data?.alarms ?? [], scale().levels).active);
  const boxAlarms = createMemo(() => (alarmsQ.data ? activeAlarms().map(rowOfAlarm) : undefined));
  // The Alarms box reads red when any active alarm is at an outage level (the
  // level's declared health effect, #2558), amber when they only degrade, and
  // neutral when every one declares no effect.
  const inOutage = createMemo(() => activeAlarms().some((a) => scale().outage(a.severity)));
  const affectsHealth = createMemo(() => activeAlarms().some((a) => scale().effect(a.severity) !== "none"));
  // The component's own health rides on its alarms read, polled; the fleet
  // view's dot (read once, for the location and the path) stands in until then.
  const componentHealth = createMemo(() => alarmsQ.data?.health ?? (view.data ? dotHealth(view.data, component()?.id ?? "") : null));
  // Its ports (#3808), on the same poll, so a port going down shows.
  const portsQ = useRead(portsQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  const canUpdate = () => can(me.data, "component", "update") && (Array.isArray(component()?.actions) ? component()!.actions!.includes("update") : true);
  // Its unmatched records, for the Overview's counts. Only a component that reports on
  // others has any: one that manages or schedules something, or did, or a new one
  // whose records are all unmatched. It stays one after the last of them is linked,
  // though the components list was read before that.
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => !!component() && canUpdate() && ([component()!.id] as const), {
    refetchInterval: (data) => (leafTab() === "overview" && (component()?.reports_on_others || (data?.records ?? []).length > 0) ? LEAF_POLL_MS : false),
  });
  const reports = createMemo<{ id: string; on: boolean }>((was) => ({
    id: id(),
    on: !!component()?.reports_on_others || (unmatchedQ.data?.records ?? []).length > 0 || (was?.id === id() && was.on),
  }));
  const reportsOnOthers = () => reports().on;
  // What is pending someone's approval (#3889, #2875), at either end of the link: on
  // its own records, and what a platform or a network switch would link to it. The tab
  // counts it on every component.
  const canDecide = () => can(me.data, "component", "update");
  // The Relationships tab polls the two itself while it is open.
  const pendingPoll = { refetchInterval: () => (leafTab() === RELATIONSHIPS_TAB ? false : LEAF_POLL_MS) as number | false };
  const pendingQ = useRead(approvalsOnQuery, () => !!component() && canDecide() && (["component", component()!.id] as const), pendingPoll);
  createEffect(() => (pendingQ.data ?? []).length, (n) => { setPendingLinks(n); });
  // Its unmatched records, less the ones pending: a record is in one state.
  const loose = createLooseRecords(() => unmatchedQ.data && (unmatchedQ.data.records ?? []), () => (canDecide() && pendingQ.isPending ? undefined : (pendingQ.data ?? [])));
  // The Overview's counts (#4036) are of the tab's own rows: read there alone, and
  // never for a component that reports on nothing else.
  const counting = () => leafTab() === "overview" && reportsOnOthers();
  const relsQ = useRead(subjectRelationshipsQuery, () => !!component() && counting() && (["component", component()!.id] as const), { refetchInterval: (data) => relationshipsPollMs((data?.relationships ?? []).length) });
  const depsQ = useRead(dependenciesQuery, () => !!component() && counting() && ([component()!.id] as const), { refetchInterval: LEAF_POLL_MS });
  const counts = createMemo(() =>
    countRows(
      !counting() || relsQ.isPending || depsQ.isPending
        ? []
        : gridRows({ kind: "component", id: component()?.id ?? id(), relationships: relsQ.data?.relationships, dependencies: depsQ.data, approvals: pendingQ.data, unmatched: loose() }),
    ),
  );
  // An operator's remove (the audited soft DELETE): the instance leaves the table, and
  // the reads that count instances or hold an alarm on one read it again.
  const removeRow = async (instance: string, reads: { endpoint: string; poll: string }[]) => {
    await removeInstance(id(), instance, reads);
    await revalidated([
      COMPONENT_INSTANCES_PREFIX,
      keyPrefix(effectiveMetricsQuery, id()),
      keyPrefix(effectivePropertiesQuery, id()),
      keyPrefix(componentAlarmsReadQuery, id()),
      keyPrefix(componentGlanceQuery, id()),
    ]);
  };
  const lifecycle = createMemo(() => lifecycleRows(propsQ.data ?? [], metricsQ.data ?? []));
  // A probe's up or down is a property, not a metric (#1595, #1729): it rides
  // the reachability read, so Telemetry lists it beside the timings it explains.
  const probeLabels = createMemo(() => new Map((propertyTypes.data ?? []).map((t) => [t.name, t.label])));
  const probes = createMemo(() => probeRows(reach.data?.endpoints ?? [], probeLabels()));
  // Nothing collects from it and there is nothing else to sum up: every read
  // that could say otherwise has answered with nothing.
  const bare = createMemo(
    () =>
      reach.isSuccess && (reach.data?.endpoints ?? []).length === 0 &&
      alarmsQ.isSuccess && activeAlarms().length === 0 &&
      glanceQ.isSuccess && (glanceQ.data?.keys ?? []).length === 0 &&
      portsQ.isSuccess && (portsQ.data?.ports ?? []).length === 0 &&
      lifecycle().length === 0 &&
      !unmatchedQ.isLoading && (!reportsOnOthers() || (relsQ.isSuccess && depsQ.isSuccess)) &&
      counts().systems + counts().components + pendingLinks() + (unmatchedQ.data?.records ?? []).length === 0,
  );

  const product = createMemo(() => (products.data ?? []).find((p) => p.name === component()?.product));
  // The vendor's own label and its address; the product names the vendor alone.
  const vendors = useRead(vendorsQuery, () => !!product()?.vendor_id && can(me.data, "vendor", "read") && ([] as const));
  const vendor = createMemo(() => (vendors.data ?? []).find((v) => v.id === product()?.vendor_id));
  const rows = createMemo(() => (view.data && memberships.data ? membershipRows(memberships.data, view.data) : []));
  // The outpost behind each endpoint, read one by one: a component has an outpost
  // or two, the fleet has many, and only these are on the card.
  const outpostNames = createMemo(() => [...new Set((reach.data?.endpoints ?? []).map((e) => e.outpost).filter((n): n is string => !!n))], {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  // Only a fleet-wide outpost:read is admitted (#4376): a scoped grant carries the
  // permission and is refused, so canFleet, not can.
  const outpostReads = useReads(outpostQuery, () => canFleet(me.data, "outpost", "read") && outpostNames().map((n) => [n] as const), { refetchInterval: LEAF_OUTPOST_POLL_MS });
  const outpostByName = createMemo(() => new Map(outpostReads().filter((q) => q.data).map((q) => [q.data!.name, q.data!])));
  // The collection rows are kept by endpoint id, never by the objects a poll
  // hands back (each poll is fresh: last_seen moves), so a row's ladder
  // tooltip and a retry waiting on its session survive the next poll (#1059).
  const reachKey = (it: ReachEndpoint, i: number) => it.id ?? `${it.endpoint}#${i}`;
  const reachKeys = createMemo(() => (reach.data?.endpoints ?? []).map(reachKey), {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  const reachByKey = createMemo(() => new Map((reach.data?.endpoints ?? []).map((it, i) => [reachKey(it, i), it])));
  // The slot this component fills in each system it serves: a membership
  // says THAT it belongs; the system's declared slots say what it does there.
  const slotReads = useReads(systemSlotsQuery, () => rows().filter((r) => r.systemId).map((r) => [r.systemId!] as const), { staleTime: 30_000 });
  const slotsIn = (systemId: string | null) => {
    if (!systemId) return [];
    const i = rows().filter((r) => r.systemId).findIndex((r) => r.systemId === systemId);
    const data = i >= 0 ? slotReads()[i]?.data : undefined;
    return data ? slotsOf(component()?.name ?? "", data) : [];
  };

  const primary = createMemo(() => rows().find((r) => r.primary) ?? rows()[0]);
  // The strip's row for each system it is part of (#3803): its name and address, its
  // health from the fleet view, the slot this component fills there, and whether it is
  // the primary. A system the reader may not open has no id on the wire: its name alone (#3869).
  const stripSystems = createMemo<StripSystem[]>(() =>
    rows().map((r) => ({
      key: r.systemId ?? r.system,
      label: r.label,
      address: r.where,
      href: r.systemId ? `/systems/${r.systemId}` : undefined,
      health: r.systemId ? (view.data?.systems ?? []).find((x) => x.id === r.systemId)?.health : undefined,
      slots: slotsIn(r.systemId),
      primary: r.primary,
    })),
  );
  // Its own location, or (when it has none) that of the component it sits in, or
  // its primary system's standing in (lib/location_path).
  const steps = createMemo(() => componentPath(view.data, component(), primary()?.systemId));
  const systemLocation = createMemo(() => {
    const sid = primary()?.systemId;
    if (!sid || component()?.location_withheld) return null;
    return (view.data?.systems ?? []).find((s) => s.id === sid)?.location ?? null;
  });
  const inherited = () => component()?.location_inherited;
  const locationId = () => component()?.location_id ?? (inherited() ? steps().at(-1)?.id : systemLocation());
  const provenance = () => (component()?.location_id ? "set here" : inherited() ? "from the component it is in" : steps().length > 0 && !component()?.location_withheld ? "from its system" : undefined);

  // Delete leaves by the host's own way out. A blade is page-level, so it may
  // sit over a system workspace whose slot cards and health read their own
  // keys: refresh those too, or the deleted component's card stays.
  const { destructive } = useEntityDelete({
    kindLabel: "component",
    id: props.id,
    name: () => component()?.name,
    actions: () => component()?.actions ?? [],
    warning: async (cid) => historyWarning(await previewDeleteComponent(cid), "component"),
    remove: (cid) => deleteComponent(cid),
    onDeleted: () => (props.host === "blade" ? blades.close() : navigate("/explore")),
    invalidate: () =>
      revalidated([componentsQuery.key, fleetViewQuery.key, SYSTEM_SLOTS_PREFIX, SYSTEM_HEALTH_PREFIX, systemHealthsQuery.key, componentHealthsQuery.key]),
  });
  // A blade has no gate of its own above it: the body says pending and miss.
  const pending = () => view.isPending || components.isPending;
  // The fleet view failed with nothing loaded. On a page the page says so and
  // this body is not drawn; a blade has only this body to say it.
  const viewLost = () => !!view.error && view.data === undefined;
  // The memberships read names every system; when the server refuses it, the
  // component's own count still says it is in some. Any other loss is said.
  const refusal = () => isRefusal(memberships.error);
  const stripRefused = () => (refusal() ? (component()?.system_count ?? 0) : 0);
  const systemsLost = () => !!memberships.error && memberships.data === undefined && !refusal();

  return (
    <DetailGate
      noun="component"
      missing={!pending() && !component() && !components.isFetching && !components.error}
      pending={pending()}
      error={components.error ? describeError(components.error) : viewLost() ? describeError(view.error) : null}
      loaded={!!component()}
      retrying={components.isFetching || view.isFetching}
      onRetry={() => { void components.refetch(); if (viewLost()) void view.refetch(); }}
    >
      <div data-testid="component-detail" data-host={props.host} class="@container flex flex-col gap-3">
        {/* The systems it is part of, then where it is: both cards always show,
            reading None where there is nothing, so the page has the same shape
            every time. A blade has no breadcrumb, so its location
            strip says where the location sits. A plain click on a system
            opens it over this view. */}
        {/* Both are read off the fleet view: unread is not None (#4398). */}
        <Show when={!viewLost()}>
          <Show when={!systemsLost()} fallback={<LoadFailed what="its systems" error={memberships.error} retrying={memberships.isFetching} onRetry={() => void memberships.refetch()} />}>
            <SystemsStrip systems={stripSystems()} refused={stripRefused()} loading={view.isPending || memberships.isPending} onOpen={(id) => blades.push({ kind: "system", id })} />
            <ListProblems reads={slotReads().map((q) => ["slot names", q] as const)} />
          </Show>
          {/* With no location of its own it takes a system's: unread is not None. */}
          <Show when={steps().length > 0 || !systemsLost()}>
            <LocationCard steps={steps()} locationId={locationId() ?? undefined} provenance={provenance()} path={props.host === "blade"} />
          </Show>
        </Show>
          <section data-testid="component-card" class="card overflow-hidden border border-base-300 bg-base-200 p-0">
            {/* Health and facts, the header every detail view opens with. What
                is wrong, since when and what caused it are the Alarms card's
                (#4050). */}
            <div data-testid="leaf-header" class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-base-300 px-4 py-2 text-sm">
              <Eyebrow label="Component" hint="A piece of a system. Its health is what its own checks and alarms say; the systems it serves read it through the slots it fills." />
              <HealthBadge health={componentHealth() ?? undefined} size="sm" />
              <SimFaultChipFor componentId={component()?.id ?? id()} name={component()?.name} />
              <span class="font-data text-xs text-muted">{component()?.name}</span>
              {/* Which component this is (#4039), on every tab: off the glance
                  read the page already makes, so its values cost no request. */}
              <ComponentIdentity productName={component()?.product} product={product()} loading={products.isPending || (!!product()?.vendor_id && vendors.isPending && can(me.data, "vendor", "read"))} vendor={vendor()} values={glanceQ.data?.identity ?? []} />
            </div>
            <TabRail
              tabs={leafTabs()}
              endRef={setRailEnd}
              state={tabState}
              guard={leave}
              // The one range (#2750) every tab but Configure reads: the
              // Timeline's lanes and Telemetry's trends (#3094).
              end={leafTab() !== "configure" ? <TimeRangePicker range={range()} onChange={setRange} allowCustom={canViews()} /> : undefined}
            />
            <Show when={rangeDenied()}>
              <p data-testid="range-denied" role="status" class="px-4 pt-2 text-xs text-warning">
                This link's custom range is read through views, which needs view:read. Showing the last 24 hours instead.
              </p>
            </Show>
            <Show when={leafTab() === "configure"}>
              {/* The host keys the body on the id, so another component is
                  another face, never this one's drafts (#854). */}
              <ConfigureFace mount={railEnd} kind="component" id={id()} guard={leave} host={props.host} destructive={destructive} />
              {/* The rules that apply here (#3257): each as it applies to this
                  component, field by field inherited or overridden, authored
                  as the server says the caller may. */}
              <Show when={component()}>
                {(c) => (
                  <section data-testid="leaf-rules" class="mx-4 mb-4 rounded-box border border-base-300 bg-base-100 p-3.5 text-sm not-has-[section]:hidden">
                    <EffectiveRules entity={{ kind: "component", id: c().id }} parent={product() ? entityLabel(product()!) : c().product} />
                  </section>
                )}
              </Show>
            </Show>
            {/* One axis of what happened (#2425): health, alarms, properties,
                metrics, and the events, logs and commands the Activity tab held
                until #3093, each a lane on the one overlay (#3096). */}
            <Show when={leafTab() === "timeline"}>
              <CursorProvider>
                <div data-testid="timeline-tab" class="flex min-w-0 flex-col gap-5 p-4">
                  {/* Keyed on the id: another component is another timeline, its picks and its open detail left behind. */}
                  <Show when={id()} keyed>{(oid) => <TimelineOverlay kind="components" host={props.host} id={oid} range={range()} openCommand={openCommand()} commands={commandTarget()} starred={starred()} />}</Show>
                  <Show when={component()?.reports_on_others && id()} keyed>{(oid) => <ReportedEvents component={oid} range={range()} />}</Show>
                </div>
              </CursorProvider>
            </Show>
            {/* Every value it holds, in one list (#3093). */}
            <Show when={leafTab() === "telemetry"}>
              <TelemetryTab
                id={id()}
                componentId={component()?.id ?? id()}
                host={props.host}
                probes={probes()}
                probesPending={reach.isPending}
                probesError={reach.data === undefined ? reach.error : undefined}
                onRetryProbes={() => void reach.refetch()}
                drivers={driverIds()}
                reporter={component() ? entityLabel(component()!) : "the component"}
                canRemove={canUpdate()}
                onRemove={removeRow}
                onTimeline={() => tabState.select("timeline")}
                range={range()}
              />
              <Show when={component()?.reports_on_others}><div class="px-4"><Show when={id()} keyed>{(oid) => <ReportedValues component={oid} />}</Show></div></Show>
            </Show>
            {/* What it is linked to (#4036); keyed, so another component is another list. */}
            <Show when={leafTab() === RELATIONSHIPS_TAB && component()?.id} keyed>
              {(cid) => (
                <div data-testid="relationships-tab">
                  <RelationshipsPanel kind="component" id={cid} canUpdate={canUpdate()} canDecide={canDecide()} host={props.host} range={range()} filter={linksFilter} />
                </div>
              )}
            </Show>
            <Show when={leafTab() === "overview"}>
              <div class="flex min-w-0 flex-1 flex-col gap-5 p-4">
                <AlarmsBox
                  alarms={boxAlarms()}
                  error={alarmsQ.error}
                  onRetry={() => void alarmsQ.refetch()}
                  health={inOutage() ? "outage" : affectsHealth() ? "degraded" : undefined}
                  now={pageNow()}
                  record={(a) => activeAlarms().find((x) => x.id === a.id)}
                />
                {/* What it manages, in numbers; the lists are on the tab (#4036). */}
                <RelationshipCounts counts={counts()} error={relsQ.error ?? depsQ.error} onRetry={() => { relsQ.refetch(); depsQ.refetch(); }} onOpen={linksFilter.open} />
                {/* At a glance (#3162, #3069): its starred values, below Alarms. */}
                <Show when={glanceQ.error && !glanceQ.data}>
                  <LoadFailed what="starred values" error={glanceQ.error} retrying={glanceQ.isFetching} onRetry={() => glanceQ.refetch()} />
                </Show>
                <AtAGlance
                  id={id()}
                  componentId={component()?.id ?? id()}
                  host={props.host}
                  glance={glanceQ.data}
                  reporter={component() ? entityLabel(component()!) : "the component"}
                  canRemove={canUpdate()}
                  onRemove={removeRow}
                  onTimeline={() => tabState.select("timeline")}
                  range={range()}
                />
                {/* Without both reads, the dates shown may not be all of them. */}
                <Show when={(propsQ.error && !propsQ.data) || (metricsQ.error && !metricsQ.data)}>
                  <LoadFailed
                    what="lifecycle dates"
                    error={propsQ.error ?? metricsQ.error}
                    retrying={propsQ.isFetching || metricsQ.isFetching}
                    onRetry={() => [propsQ, metricsQ].forEach((q) => q.error && q.refetch())}
                  />
                </Show>
                <Show when={lifecycle().length > 0}>
                  <section data-testid="leaf-lifecycle" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
                    <Eyebrow label="Lifecycle" hint="Install, warranty, support and end-of-life dates, and what replacing it costs. Set on the product, overridden here where this one differs." />
                    <dl class="mt-2 grid grid-cols-[8rem_1fr] items-baseline gap-x-3 gap-y-1">
                      <For each={lifecycle()}>
                        {(row) => (
                          <>
                            <dt class="text-faint">{row.label}</dt>
                            <dd class="font-mono text-xs" data-lifecycle={row.name}>{row.text}</dd>
                          </>
                        )}
                      </For>
                    </dl>
                  </section>
                </Show>
            <Show when={bare()}>
              <div data-testid="overview-bare" class="flex flex-wrap items-center gap-3 text-sm text-muted">
                Nothing is collected from this component.
                <Show when={can(me.data, "endpoint", "create")}>
                  <Button size="xs" icon={Plus} onClick={() => blades.push({ kind: "endpoint-create", id: component()?.id ?? id() })}>Add endpoint</Button>
                </Show>
              </div>
            </Show>
            <Show when={reach.error || reachKeys().length > 0}>
            <section data-testid="leaf-collection" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
              <Eyebrow label="Collection" hint="How this component is read: each endpoint, the outpost collecting it, and the ladder it climbs bottom up (a ping, informational only; the transport answering, the gate; then the login). A held session's state sits beside it. A stale sample under a healthy outpost points at the component or the path, not at collection." />
              <ListProblems reads={outpostReads().map((q) => ["its outpost", q] as const)} />
              <Show when={reach.error}>
                {(err) => (
                  <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
                    <span class="flex-1">Could not read its endpoints: {describeError(err())}</span>
                    <Button reads size="xs" icon={RefreshCw} onClick={() => void reach.refetch()}>Retry</Button>
                  </div>
                )}
              </Show>
              <Show when={reachKeys().length > 0}>
                <ul class="mt-1 flex flex-col gap-1.5">
                  <For each={reachKeys()}>
                    {(key) => (
                      <Show when={reachByKey().get(key)}>
                        {(iface) => {
                          const state = () => collectionState(iface(), iface().outpost ? outpostByName().get(iface().outpost!) : undefined, pageNow());
                          return (
                            <li class="flex flex-col gap-1.5">
                              <div class="flex flex-wrap items-center gap-2 text-xs">
                                <span class="min-w-14 font-medium">{iface().endpoint}</span>
                                {/* The ladder (#1059), so component-versus-path
                                    reads at a glance and the layered gate is
                                    visible: the ping answers the path, the
                                    transport answers the service, the login
                                    answers the credential. */}
                                {/* A push endpoint (#1024) has no ladder and
                                    no session: a sender posts to it on the
                                    server, and it reads last heard. */}
                                <Show
                                  when={iface().webhook}
                                  fallback={
                                    <>
                                      <Show when={ladderObserved(iface())}>
                                        <ReachLadder iface={iface()} />
                                      </Show>
                                      <SessionPill iface={iface()} now={pageNow()} />
                                    </>
                                  }
                                >
                                  <span class="text-muted">hosted by the server</span>
                                </Show>
                                {/* Where it was set is the tip (#3514); changed on Configure. */}
                                <Show when={iface().outpost}>
                                  <CascadeSource class="text-muted" source={iface().placement ? placementSource(iface().placement!) : undefined} data-testid={`via-${iface().endpoint}`}>via {iface().outpost}</CascadeSource>
                                </Show>
                                <Show when={iface().collected_by === "server"}>
                                  <CascadeSource class="text-muted" source={iface().placement ? placementSource(iface().placement!) : undefined} data-testid={`via-${iface().endpoint}`}>via the server</CascadeSource>
                                </Show>
                                <Show when={lastSeenAt(iface())}>
                                  {(ts) => <span class="text-faint">{iface().webhook ? "last heard" : "last seen"} {ageWords(ts(), pageNow())}</span>}
                                </Show>
                                {/* Where it is, and the driver that reads it. */}
                                <Show when={iface().address}>
                                  <span class="font-data text-muted">{iface().address}</span>
                                </Show>
                                <Show when={iface().driver}>
                                  <span class="font-data text-muted">{iface().driver}</span>
                                </Show>
                                <span data-testid={`collection-${iface().endpoint}`} class={`rounded border px-1.5 py-0.5 ${state().kind === "outpost-upgrade" ? "badge-soft badge-error border-transparent" : "border-base-content/20"}`}>
                                  {
                                    {
                                      collecting: "collecting",
                                      "component-or-path": "stale sample; the outpost is healthy, so check the component or the path",
                                      "outpost-offline": "outpost offline",
                                      "outpost-upgrade": "outpost upgrade required",
                                      "no-outpost": "no outpost collecting it",
                                      down: "component reports down",
                                      "no-answer": "no answer (silence over a datagram transport: host off, agent stopped, wrong v2c community, or filtered)",
                                      "port-closed": "port closed (the host answered with an ICMP port-unreachable: nothing is listening on it)",
                                      rejected: "polls stopped",
                                      "session-down": "polls failing",
                                      stale: "stale sample",
                                      unknown: "no sample yet",
                                      listening: "listening",
                                    }[state().kind]
                                  }
                                </span>
                              </div>
                              <SessionNotice
                                iface={iface()}
                                component={component()?.id ?? id()}
                                now={pageNow()}
                                onFix={iface().id && can(me.data, "endpoint", "read") ? () => blades.push({ kind: "endpoint", id: iface().id! }) : undefined}
                                fixLabel="Open endpoint"
                              />
                              <Show when={iface().id}>{(eid) => <PollTest endpoint={eid()} />}</Show>
                            </li>
                          );
                        }}
                      </Show>
                    )}
                  </For>
                </ul>
              </Show>
            </section>
            </Show>
            {/* Its ports, each with everything reported under it (#3808).
                Nothing renders on a component with no ports. */}
            <PortsCard read={portsQ} />
            {/* What feeds it, and its power cycle (#3753). */}
            <Show when={component()}>{(c) => <PowerCard id={c().id} name={entityLabel(c())} />}</Show>
            {/* A simulated component says so, with its live hits (#890). */}
            <Show when={component()}>{(c) => <SimulationSection componentId={c().id} />}</Show>
              </div>
            </Show>
          </section>
      </div>
    </DetailGate>
  );
}

function useCommandParam(): () => number | undefined {
  const [search] = useSearchParams();
  return () => {
    const raw = Array.isArray(search.command) ? search.command[0] : search.command;
    const n = raw ? Number(raw) : NaN;
    return Number.isInteger(n) && n > 0 ? n : undefined;
  };
}

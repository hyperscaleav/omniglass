import { For, Show, createMemo, createSignal, onCleanup } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { keyPrefix, revalidated, useRead, useReads } from "../lib/read";
import TabRail from "./TabRail";
import ConfigureFace from "./ConfigureFace";
import DependenciesPanel from "./DependenciesPanel";
import PortsCard from "./PortsCard";
import { portsQuery } from "../lib/ports";
import { approvalsQuery } from "../lib/approvals";
import { unmatchedRecordsQuery } from "../lib/service_records";
import RelationshipsPanel from "./RelationshipsPanel";
import ServiceApprovals from "./ServiceApprovals";
import SystemsStrip, { type StripSystem } from "./SystemsStrip";
import HealthBadge from "./HealthBadge";
import ImpactedBy from "./ImpactedBy";
import CascadeSource from "./CascadeSource";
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
import { CalcRuleLink } from "./RuleLink";
import TelemetryTab from "./TelemetryTab";
import EffectiveRules from "./EffectiveRules";
import { COMPONENT_INSTANCES_PREFIX, componentInstancesQuery, removeInstance, instanceTableKeys } from "../lib/component_instances";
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
import { durationText } from "../lib/timeline";
import TimelineOverlay from "./TimelineOverlay";
import ReportedEvents from "./ReportedEvents";
import ReportedValues from "./ReportedValues";
import type { CommandTarget } from "./IssueCommand";
import TimeRangePicker from "./TimeRangePicker";
import { CursorProvider } from "../lib/cursor";
import { DEFAULT_RANGE, useHostTimeRange, type TimeRange } from "../lib/time_range";
import { outpostQuery } from "../lib/outposts";
import { productsQuery } from "../lib/products";
import { endpointsQuery } from "../lib/endpoints";
import { propertiesQuery } from "../lib/properties";
import { LEAF_OUTPOST_POLL_MS, LEAF_POLL_MS, collectionState, dotHealth, identityRows, runningDriverIds, runningDrivers, leafAlarmSince, membershipRows, probeRows } from "../lib/component_leaf";
import { componentGlanceQuery, starredOf } from "../lib/glance";
import { entityLabel } from "../lib/entities";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { systemSlotsQuery, SYSTEM_SLOTS_PREFIX } from "../lib/system_slots";
import { SYSTEM_HEALTH_PREFIX, systemHealthsQuery, componentHealthQuery } from "../lib/health";
import { slotsOf } from "../lib/detail";
import { can, useMe } from "../lib/auth";
import { describeError, fmtTime } from "../lib/format";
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
// which); then the component itself: health, since-when (what took it down),
// and its four tabs (#3093). Overview reads its alarms, what it is, the systems it
// serves and the slot it fills in each, and collection in context: the one
// place an outpost appears to an operator, because the distinction that matters
// is stated here plainly (a healthy outpost with a stale sample means the
// component or the path, not collection). Telemetry lists every value it
// holds; Timeline is everything that happened over the page's range.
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
  // Four tabs (#3093): Overview, Telemetry, Timeline, Configure. Activity's
  // commands, events and logs moved onto the Timeline, so an older
  // ?tab=activity (or ?tab=events, ?tab=logs) address lands there.
  const leafTabs = createMemo(() => [
    { key: "overview", label: "Overview" },
    { key: "telemetry", label: "Telemetry" },
    { key: "timeline", label: "Timeline" },
    configureTab(me.data, "component"),
  ]);
  const tabState = createTabState(props.host, leafTabs, { legacy: { activity: "timeline", events: "timeline", logs: "timeline" } });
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
  // also read; the Driver row reads which drivers this component runs.
  const endpointsQ = useRead(endpointsQuery, () => !!component() && ([] as const));
  const drivers = createMemo(() => runningDrivers(endpointsQ.data ?? [], component()?.id ?? id()));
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
  const since = createMemo(() => leafAlarmSince(alarmsQ.data?.alarms ?? [], pageNow(), scale().levels));
  // The component's own health rides on its alarms read, polled; the fleet
  // view's dot (read once, for the location and the path) stands in until then.
  // The cause beside the badge (#3102): an impacted component names the
  // upstream outage behind it. Read only while something pulls it down.
  const causeQ = useRead(componentHealthQuery, () => activeAlarms().some((a) => a.caused) && ([component()?.id ?? id()] as const), { refetchInterval: LEAF_POLL_MS, retry: false });
  const componentHealth = createMemo(() => alarmsQ.data?.health ?? (view.data ? dotHealth(view.data, component()?.id ?? "") : null));
  // A key read as a table, or declared with static instances (#2889), is
  // listed by its instances on Telemetry, so What it is leaves it out.
  const instancesQ = useRead(componentInstancesQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  // Its ports (#3808), on the same poll, so a port going down shows.
  const portsQ = useRead(portsQuery, () => !!component() && ([id()] as const), { refetchInterval: LEAF_POLL_MS });
  const instanceKeys = createMemo(() => instanceTableKeys(instancesQ.data));
  const canUpdate = () => can(me.data, "component", "update") && (Array.isArray(component()?.actions) ? component()!.actions!.includes("update") : true);
  // What waits for an approver on its records (#3889), on the same poll. Only a
  // component that reports on others has any: one that manages or schedules
  // something, or did, or a new one whose records are all unmatched.
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => !!component() && canUpdate() && ([component()!.id] as const));
  const reportsOnOthers = createMemo(() => !!component()?.reports_on_others || (unmatchedQ.data?.records ?? []).length > 0);
  const waitingQ = useRead(approvalsQuery, () => canUpdate() && reportsOnOthers() && (["", "", component()!.id] as const), { refetchInterval: LEAF_POLL_MS });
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
  const identity = createMemo(() => identityRows(propsQ.data ?? []).filter((r) => !instanceKeys().has(r.name)));
  const lifecycle = createMemo(() => lifecycleRows(propsQ.data ?? [], metricsQ.data ?? []));
  // A probe's up or down is a property, not a metric (#1595, #1729): it rides
  // the reachability read, so Telemetry lists it beside the timings it explains.
  const probeLabels = createMemo(() => new Map((propertyTypes.data ?? []).map((t) => [t.name, t.label])));
  const probes = createMemo(() => probeRows(reach.data?.endpoints ?? [], probeLabels()));

  const product = createMemo(() => (products.data ?? []).find((p) => p.name === component()?.product));
  const rows = createMemo(() => (view.data && memberships.data ? membershipRows(memberships.data, view.data) : []));
  // The outpost behind each endpoint, read one by one: a component has an outpost
  // or two, the fleet has many, and only these are on the card.
  const outpostNames = createMemo(() => [...new Set((reach.data?.endpoints ?? []).map((e) => e.outpost).filter((n): n is string => !!n))], {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  const outpostReads = useReads(outpostQuery, () => outpostNames().map((n) => [n] as const), { refetchInterval: LEAF_OUTPOST_POLL_MS });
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
  // Its own location, or (when it has none) its primary system's standing in.
  // A location this reader may not open is still its own: it is named, and
  // nothing stands in for it (#3869).
  const systemLocation = createMemo(() => {
    const sid = primary()?.systemId;
    if (!sid || component()?.location_withheld) return null;
    return (view.data?.systems ?? []).find((s) => s.id === sid)?.location ?? null;
  });
  const locationId = () => component()?.location_id ?? systemLocation();
  const plainLocation = () => {
    const c = component();
    return c?.location_withheld && c.location ? entityLabel({ name: c.location, label: c.location_label }) : undefined;
  };
  const provenance = () => (component()?.location_id ? "set here" : systemLocation() ? "from its system" : undefined);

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
      revalidated([componentsQuery.key, fleetViewQuery.key, SYSTEM_SLOTS_PREFIX, SYSTEM_HEALTH_PREFIX, systemHealthsQuery.key]),
  });
  // A blade has no gate of its own above it: the body says pending and miss.
  const pending = () => view.isPending || components.isPending;
  // The memberships read names every system; when it is refused, the
  // component's own count still says it is in some.
  const stripRefused = () => (memberships.error ? (component()?.system_count ?? 0) : 0);

  return (
    <DetailGate
      noun="component"
      missing={!pending() && !component() && !components.isFetching && !components.error}
      pending={pending()}
      error={components.error && !component() ? describeError(components.error) : null}
      retrying={components.isFetching}
      onRetry={() => { void components.refetch(); }}
    >
      <div data-testid="component-detail" data-host={props.host} class="@container flex flex-col gap-3">
        {/* The systems it is part of, then where it is: both cards always show,
            reading None where there is nothing, so the page has the same shape
            every time. A blade has no breadcrumb, so its location
            strip says where the location sits. A plain click on a system
            opens it over this view. */}
        <SystemsStrip systems={stripSystems()} refused={stripRefused()} loading={view.isPending || memberships.isPending} onOpen={(id) => blades.push({ kind: "system", id })} />
        <LocationCard locationId={locationId() ?? undefined} plainName={plainLocation()} showName provenance={provenance()} path={props.host === "blade"} />
          <section data-testid="component-card" class="card overflow-hidden border border-base-300 bg-base-200 p-0">
            {/* State, age, identity: the header every detail view opens with.
                A component has no transitions read, so since-when is what
                took it down: the worst active alarm's age (#786). */}
            <div data-testid="leaf-header" class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-base-300 px-4 py-2 text-sm">
              <Eyebrow label="Component" hint="A piece of a system. Its health is what its own checks and alarms say; the systems it serves read it through the slots it fills." />
              <HealthBadge health={componentHealth() ?? undefined} size="sm" />
              <Show when={activeAlarms().some((a) => a.caused)}>
                <ImpactedBy health={causeQ.data} />
              </Show>
              <Show when={since()}>
                {(sc) => <span data-testid="since-line" class="tabular-nums text-base-content/70">since {fmtTime(sc().ts)} · {durationText(sc().ms)}</span>}
              </Show>
              <SimFaultChipFor componentId={component()?.id ?? id()} name={component()?.name} />
              <span class="text-faint">·</span>
              <span class="font-data text-xs text-muted">{component()?.name}</span>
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
                drivers={driverIds()}
                reporter={component() ? entityLabel(component()!) : "the component"}
                canRemove={canUpdate()}
                onRemove={removeRow}
                onTimeline={() => tabState.select("timeline")}
                range={range()}
              />
              <Show when={component()?.reports_on_others}><div class="px-4"><Show when={id()} keyed>{(oid) => <ReportedValues component={oid} />}</Show></div></Show>
            </Show>
            <Show when={leafTab() === "overview"}>
              <div class="flex min-w-0 flex-1 flex-col gap-5 p-4">
                {/* What waits for a decision comes first (#3889); keyed, so another component is another list. */}
                <Show when={canUpdate() && component()?.id} keyed>
                  {(cid) => <ServiceApprovals id={cid} rows={waitingQ.data ?? []} />}
                </Show>
                <AlarmsBox
                  alarms={boxAlarms()}
                  error={alarmsQ.error}
                  onRetry={() => void alarmsQ.refetch()}
                  health={inOutage() ? "outage" : affectsHealth() ? "degraded" : undefined}
                  now={pageNow()}
                  record={(a) => activeAlarms().find((x) => x.id === a.id)}
                />
                {/* At a glance (#3162, #3069): its starred values, below Alarms. */}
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
                <div class="grid grid-cols-1 gap-3 @3xl:grid-cols-2 @3xl:[&>:last-child:nth-child(odd)]:col-span-2">
              <section data-testid="leaf-identity" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
                <Eyebrow label="What it is" />
                {/* Rows align on their first baseline (#1379): a
                    monospace driver or model number
                    beside the card's text label. */}
                <dl class="mt-2 grid grid-cols-[6rem_1fr] items-baseline gap-x-3 gap-y-1">
                  <dt class="text-faint">Product</dt>
                  <dd class="flex flex-wrap items-baseline gap-x-2">
                    <span>{product() ? entityLabel(product()!) : (component()?.product ?? "no product")}</span>
                    <Show when={product() && entityLabel(product()!) !== product()!.name}>
                      <span class="font-mono text-xs text-faint">{product()!.name}</span>
                    </Show>
                  </dd>
                  <Show when={product()?.vendor}>
                    <dt class="text-faint">Vendor</dt>
                    <dd>{product()!.vendor}</dd>
                  </Show>
                  {/* What runs: the drivers its endpoints were attached with
                      (#2901). The product's driver is only a suggestion, shown
                      as one while nothing is attached. */}
                  <Show
                    when={drivers().length > 0}
                    fallback={
                      <Show when={product()?.driver}>
                        <dt class="text-faint">Driver</dt>
                        <dd class="flex flex-wrap items-baseline gap-x-2 font-mono text-xs">
                          <span>{product()!.driver}</span>
                          {/* Said only once the endpoints list has answered: a
                              reader who cannot list endpoints, or a read still
                              in flight, has not learned that none is attached. */}
                          <Show when={endpointsQ.isSuccess}>
                            <span class="font-sans text-faint">suggested by the product, none attached</span>
                          </Show>
                        </dd>
                      </Show>
                    }
                  >
                    <dt class="text-faint">Driver</dt>
                    <dd class="font-mono text-xs">{drivers().join(", ")}</dd>
                  </Show>
                  {/* The resolved properties with a value: serial, firmware,
                      model, whatever the contract answered. The RMA facts. */}
                  <For each={identity()}>
                    {(row) => (
                      <>
                        <dt class="text-faint">{row.label}</dt>
                        <dd class="flex items-baseline gap-1.5 font-mono text-xs">
                          <span>{String(row.value)}</span>
                          <Show when={row.sourceRuleId}>
                            <CalcRuleLink name={row.sourceRule!} id={row.sourceRuleId!} />
                          </Show>
                        </dd>
                      </>
                    )}
                  </For>
                </dl>
              </section>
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
                </div>
            <section data-testid="leaf-collection" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
              <Eyebrow label="Collection" hint="How this component is read: each endpoint, the outpost collecting it, and the ladder it climbs bottom up (a ping, informational only; the transport answering, the gate; then the login). A held session's state sits beside it. A stale sample under a healthy outpost points at the component or the path, not at collection." />
              <Show when={reach.data && (reach.data.endpoints ?? []).length > 0} fallback={<p class="text-muted">No endpoint declared yet, so nothing collects from this component.</p>}>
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
            {/* Its ports, each with everything reported under it (#3808).
                Nothing renders on a component with no ports. */}
            <PortsCard read={portsQ} />
            {/* What it needs and what needs it (#2428). */}
            <Show when={component()}>
              {(c) => (
                <DependenciesPanel
                  component={c().id}
                  canUpdate={can(me.data, "component", "update") && (Array.isArray(c().actions) ? c().actions!.includes("update") : true)}
                  canDecide={can(me.data, "component", "update")}
                />
              )}
            </Show>
            {/* The rules that apply here (#3257): each as it applies to this
                component, field by field inherited or overridden, authored
                as the server says the caller may. */}
            <Show when={component()}>
              {(c) => (
                <section data-testid="leaf-rules" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
                  <EffectiveRules entity={{ kind: "component", id: c().id }} parent={product() ? entityLabel(product()!) : c().product} />
                </section>
              )}
            </Show>
            {/* What manages it, and a service's records, managed
                and unmatched (#3633). Nothing renders on a quiet component. */}
            <Show when={component()}>
              {(c) => (
                <RelationshipsPanel
                  kind="component"
                  id={c().id}
                  canUpdate={can(me.data, "component", "update") && (Array.isArray(c().actions) ? c().actions!.includes("update") : true)}
                  range={range()}
                />
              )}
            </Show>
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

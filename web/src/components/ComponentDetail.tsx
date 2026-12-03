import { For, Index, Show, createMemo, createSignal, createUniqueId, onCleanup } from "solid-js";
import AlarmInstance from "./AlarmInstance";
import { A, useNavigate, useSearchParams } from "@solidjs/router";
import { useQueries, useQuery, useQueryClient } from "@tanstack/solid-query";
import TabRail from "./TabRail";
import ConfigureFace from "./ConfigureFace";
import OccurrenceList from "./OccurrenceList";
import CommandsPanel from "./CommandsPanel";
import DependenciesPanel from "./DependenciesPanel";
import IdentitiesPanel from "./IdentitiesPanel";
import SystemName from "./SystemName";
import HealthBadge from "./HealthBadge";
import ImpactedBy from "./ImpactedBy";
import { rootSuffix } from "../lib/consequence";
import Eyebrow from "./Eyebrow";
import DetailGate from "./DetailGate";
import LocationCard from "./LocationCard";
import AlarmActions from "./AlarmActions";
import { SnoozedBadge } from "./SnoozeButton";
import AlarmTimeline, { createTimelineToggles } from "./AlarmTimeline";
import SeverityBadge from "./SeverityBadge";
import SimulationSection from "./SimulationSection";
import { SimFaultChipFor } from "./SimFaultChip";
import ReachLadder from "./ReachLadder";
import SessionPill from "./SessionPill";
import SessionNotice from "./SessionNotice";
import PollTest from "./PollTest";
import InfoTip from "./InfoTip";
import { ChevronRight } from "./icons";
import { CalcRuleLink } from "./RuleLink";
import ValueOrigin from "./ValueOrigin";
import AlarmOnThis from "./AlarmOnThis";
import InstanceTable from "./InstanceTable";
import { instanceGroups } from "../lib/instance_groups";
import KeyedFor from "./KeyedFor";
import { COMPONENT_INSTANCES_PREFIX, componentInstances, componentInstancesKey, removeInstance, instanceTableKeys, sparkLimit, sparkLines, tableKeys } from "../lib/component_instances";
import { SERIES_POLL_MS, metricSeries, metricSeriesKey, propertySeries, propertySeriesKey } from "../lib/series";
import { useBlades } from "../lib/blades";
import { createLeaveGuard } from "../lib/leave_guard";
import { configureTab, createTabState, type DetailHost } from "../lib/tabstate";
import { useEntityDelete } from "../lib/entity_delete";
import { useSeverity } from "../lib/severity";
import { ladderObserved } from "../lib/session";
import { FLEET_VIEW_KEY, fleetView } from "../lib/fleet";
import { COMPONENTS_KEY, deleteComponent, listComponents, type Component as FleetComponent } from "../lib/components";
import { componentSystemsKey, componentSystems } from "../lib/members";
import { REACHABILITY_KEY, getReachability, lastSeenAt, type ReachEndpoint } from "../lib/reachability";
import { componentAlarmsRead, componentAlarmsReadKey, splitAlarms } from "../lib/alarms";
import { lifecycleRows } from "../lib/lifecycle";
import { effectiveProperties, effectivePropertiesKey } from "../lib/component_properties";
import { effectiveMetrics, effectiveMetricsKey } from "../lib/component_metrics";
import { durationText } from "../lib/timeline";
import MetricsGrid from "./MetricsGrid";
import TimelineOverlay from "./TimelineOverlay";
import TimeRangePicker from "./TimeRangePicker";
import { CursorProvider } from "../lib/cursor";
import { DEFAULT_RANGE, useHostTimeRange, type TimeRange } from "../lib/time_range";
import { getOutpost, outpostKey } from "../lib/outposts";
import { PRODUCTS_KEY, listProducts } from "../lib/products";
import { ENDPOINTS_KEY, listEndpoints } from "../lib/endpoints";
import { PROPERTIES_KEY, listProperties } from "../lib/properties";
import { LEAF_OUTPOST_POLL_MS, LEAF_POLL_MS, collectionState, dotHealth, identityRows, instanceName, runningDrivers, leafAlarmSince, membershipRows, probeRows, spreadSummary, vitalRows, vitalValueText } from "../lib/component_leaf";
import { entityLabel } from "../lib/entities";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { createToggles } from "../lib/toggles";
import { systemSlots, systemSlotsKey, SYSTEM_SLOTS_PREFIX } from "../lib/system_slots";
import { SYSTEM_HEALTH_PREFIX, SYSTEM_HEALTHS_KEY, componentHealth as readComponentHealth, componentHealthKey } from "../lib/health";
import { isRoomOf, slotsOf } from "../lib/detail";
import { can, useMe } from "../lib/auth";
import { describeError, fmtTime } from "../lib/format";
import Tooltip from "./ui/Tooltip";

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
// and its three tabs. Overview reads why, what it is, the systems it serves and
// the slot it fills in each, its vitals, and collection in context: the one
// place an outpost appears to an operator, because the distinction that matters
// is stated here plainly (a healthy outpost with a stale sample means the
// component or the path, not collection).
//
// Seams for the work that lands on this body: the Overview's section grid
// (#1836, #2424), the Activity tab's occurrence rows (#2425, #2437), the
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
  const qc = useQueryClient();
  const me = useMe();
  // The ambient stack: the page's own, or the stack this blade sits on, so a
  // nested open stacks on whichever host it is in.
  const blades = useBlades();
  const leave = createLeaveGuard();
  // The tab rail's right end, where Configure draws its actions (#2439).
  const [railEnd, setRailEnd] = createSignal<HTMLElement>();
  // In a blade, closing or popping it asks the same guard a tab switch does.
  if (props.host === "blade") onCleanup(blades.guard({ kind: "component", id: props.id }, leave));
  // Three tabs (#826): Overview, Activity, Configure. A legacy ?tab=events
  // address lands on Activity, which absorbed it.
  const leafTabs = createMemo(() => [
    { key: "overview", label: "Overview" },
    { key: "activity", label: "Activity" },
    { key: "timeline", label: "Timeline" },
    configureTab(me.data, "component"),
  ]);
  const tabState = createTabState(props.host, leafTabs, { legacy: { events: "activity" } });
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

  const view = useQuery(() => ({ queryKey: FLEET_VIEW_KEY, queryFn: fleetView }));
  const components = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents }));
  const products = useQuery(() => ({ queryKey: PRODUCTS_KEY, queryFn: listProducts }));
  // The property types' own labels name the probe rows in Vitals (#1729); a
  // caller who cannot read the catalog sees the check's name.
  const propertyTypes = useQuery(() => ({ queryKey: PROPERTIES_KEY, queryFn: listProperties, enabled: can(me.data, "property", "read") }));
  const component = createMemo<FleetComponent | undefined>(() => (components.data ?? []).find((c) => c.id === id()));
  // The endpoints list is the cache the commands panel and the endpoint blade
  // also read; the Driver row reads which drivers this component runs.
  const endpointsQ = useQuery(() => ({ queryKey: ENDPOINTS_KEY, queryFn: listEndpoints, enabled: !!component() }));
  const drivers = createMemo(() => runningDrivers(endpointsQ.data ?? [], component()?.id ?? id()));

  const memberships = useQuery(() => ({
    queryKey: componentSystemsKey(id()),
    queryFn: () => componentSystems(id()),
    enabled: !!component(),
  }));
  const reach = useQuery(() => ({
    queryKey: REACHABILITY_KEY(id()),
    queryFn: () => getReachability(id()),
    enabled: !!component(),
    refetchInterval: LEAF_POLL_MS,
  }));
  const alarmsQ = useQuery(() => ({
    queryKey: componentAlarmsReadKey(id()),
    queryFn: () => componentAlarmsRead(id()),
    enabled: !!component(),
    refetchInterval: LEAF_POLL_MS,
  }));
  // Polled like the vitals beside it: a property a poll or a command moves
  // (an input switched, firmware updated) lands without a reload.
  const propsQ = useQuery(() => ({
    queryKey: effectivePropertiesKey(id()),
    queryFn: () => effectiveProperties(id()),
    enabled: !!component(),
    refetchInterval: LEAF_POLL_MS,
  }));
  const metricsQ = useQuery(() => ({
    queryKey: effectiveMetricsKey(id()),
    queryFn: () => effectiveMetrics(id()),
    enabled: !!component(),
    refetchInterval: LEAF_POLL_MS,
  }));
  // Every age on the card reads one ticking clock: a poll that returns the
  // same data changes nothing a query can see, so an age pinned to the data
  // would keep reading fresh after its outpost died.
  const pageNow = createClock(CLOCK_TICK_MS);
  const scale = useSeverity();
  // Each alarm row opens its timeline in place (#950).
  const timelines = createTimelineToggles();
  const snoozeSurface = createUniqueId();
  const activeAlarms = createMemo(() => splitAlarms(alarmsQ.data?.alarms ?? [], scale().levels).active);
  // The strip reads red when any active alarm is at an outage level (the
  // level's declared health effect, #2558), amber when they only degrade, and
  // neutral when every one declares no effect.
  const inOutage = createMemo(() => activeAlarms().some((a) => scale().outage(a.severity)));
  const affectsHealth = createMemo(() => activeAlarms().some((a) => scale().effect(a.severity) !== "none"));
  const since = createMemo(() => leafAlarmSince(alarmsQ.data?.alarms ?? [], pageNow(), scale().levels));
  // The component's own health rides on its alarms read, polled; the fleet
  // view's dot (read once, for the location and the path) stands in until then.
  // The cause beside the badge (#3102): an impacted component names the
  // upstream outage behind it. Read only while something pulls it down.
  const causeQ = useQuery(() => ({
    queryKey: componentHealthKey(component()?.id ?? id()),
    queryFn: () => readComponentHealth(component()?.id ?? id()),
    enabled: activeAlarms().some((a) => a.consequential),
    refetchInterval: LEAF_POLL_MS,
    retry: false,
  }));
  const componentHealth = createMemo(() => alarmsQ.data?.health ?? (view.data ? dotHealth(view.data, component()?.id ?? "") : null));
  // A key read as a table, or declared with static instances (#2889), is
  // drawn as its instance table, polled with the vitals; its rows' sparklines read
  // the key's series on the slower series clock (a property's last day, a
  // metric's last hour).
  const instancesQ = useQuery(() => ({
    queryKey: componentInstancesKey(id()),
    queryFn: () => componentInstances(id()),
    enabled: !!component(),
    refetchInterval: LEAF_POLL_MS,
  }));
  const drawn = createMemo(() => tableKeys(instancesQ.data));
  const groups = createMemo(() => instanceGroups(drawn()));
  const instanceKeys = createMemo(() => instanceTableKeys(instancesQ.data));
  const sparkHours = (lane: string) => (lane === "metric" ? 1 : 24);
  const instanceSeries = useQueries(() => ({
    queries: drawn().map((k) =>
      k.lane === "metric"
        ? { queryKey: [...metricSeriesKey("components", id(), k.key, 1), sparkLimit((k.instances ?? []).length, "metric")], queryFn: () => metricSeries("components", id(), k.key, 1, sparkLimit((k.instances ?? []).length, "metric")), refetchInterval: SERIES_POLL_MS }
        : { queryKey: [...propertySeriesKey("components", id(), k.key, 24), sparkLimit((k.instances ?? []).length, "property")], queryFn: () => propertySeries("components", id(), k.key, 24, sparkLimit((k.instances ?? []).length, "property")), refetchInterval: SERIES_POLL_MS },
    ),
  }));
  const sparkByKey = createMemo(() => {
    const out = new Map<string, { lines: ReturnType<typeof sparkLines>; at: number }>();
    drawn().forEach((k, i) => {
      const q = instanceSeries[i];
      if (q?.data) out.set(k.key, { lines: sparkLines(q.data, k.lane, k.instances), at: q.dataUpdatedAt || pageNow() });
    });
    return out;
  });
  const canUpdate = () => can(me.data, "component", "update") && (Array.isArray(component()?.actions) ? component()!.actions!.includes("update") : true);
  // An operator's remove (the audited soft DELETE): the instance leaves the table, and
  // the reads that count instances or hold an alarm on one read it again.
  const removeRow = async (instance: string, reads: { endpoint: string; poll: string }[]) => {
    await removeInstance(id(), instance, reads);
    await Promise.all([
      qc.invalidateQueries({ queryKey: [...COMPONENT_INSTANCES_PREFIX] }),
      qc.invalidateQueries({ queryKey: effectiveMetricsKey(id()) }),
      qc.invalidateQueries({ queryKey: effectivePropertiesKey(id()) }),
      qc.invalidateQueries({ queryKey: componentAlarmsReadKey(id()) }),
    ]);
  };
  const identity = createMemo(() => identityRows(propsQ.data ?? []).filter((r) => !instanceKeys().has(r.name)));
  const lifecycle = createMemo(() => lifecycleRows(propsQ.data ?? [], metricsQ.data ?? []));
  const vitals = createMemo(() => vitalRows(metricsQ.data ?? []).filter((v) => !instanceKeys().has(v.name)));
  // A probe's up or down is a property, not a metric (#1595, #1729): it rides
  // the reachability read, so Vitals draws it beside the timings it explains.
  const probeLabels = createMemo(() => new Map((propertyTypes.data ?? []).map((t) => [t.name, t.label])));
  const probes = createMemo(() => probeRows(reach.data?.endpoints ?? [], probeLabels()));
  const probeEndpoints = createMemo(() => new Set(probes().map((p) => p.endpoint)).size);
  // The vitals rows are kept by metric name, never by the objects a poll
  // hands back (each poll is fresh), so an opened row and its tooltip survive
  // the next poll, the rule the collection rows below follow (#1059).
  const vitalKeys = createMemo(() => vitals().map((v) => v.name), undefined, {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  const vitalByKey = createMemo(() => new Map(vitals().map((v) => [v.name, v])));
  const vitalSpreads = createToggles("vital-instances");

  const product = createMemo(() => (products.data ?? []).find((p) => p.name === component()?.product));
  const rows = createMemo(() => (view.data && memberships.data ? membershipRows(memberships.data, view.data) : []));
  // The outpost behind each endpoint, read one by one: a component has an outpost
  // or two, the fleet has many, and only these are on the card.
  const outpostNames = createMemo(() => [...new Set((reach.data?.endpoints ?? []).map((e) => e.outpost).filter((n): n is string => !!n))], undefined, {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  const outpostReads = useQueries(() => ({
    queries: outpostNames().map((n) => ({ queryKey: outpostKey(n), queryFn: () => getOutpost(n), refetchInterval: LEAF_OUTPOST_POLL_MS })),
  }));
  const outpostByName = createMemo(() => new Map(outpostReads.filter((q) => q.data).map((q) => [q.data!.name, q.data!])));
  // The collection rows are kept by endpoint id, never by the objects a poll
  // hands back (each poll is fresh: last_seen moves), so a row's ladder
  // tooltip and a retry waiting on its session survive the next poll (#1059).
  const reachKey = (it: ReachEndpoint, i: number) => it.id ?? `${it.endpoint}#${i}`;
  const reachKeys = createMemo(() => (reach.data?.endpoints ?? []).map(reachKey), undefined, {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  const reachByKey = createMemo(() => new Map((reach.data?.endpoints ?? []).map((it, i) => [reachKey(it, i), it])));
  // The slot this component fills in each system it serves: a membership
  // says THAT it belongs; the system's declared slots say what it does there.
  const slotReads = useQueries(() => ({
    queries: rows().filter((r) => r.systemId).map((r) => ({
      queryKey: systemSlotsKey(r.systemId!),
      queryFn: () => systemSlots(r.systemId!),
      staleTime: 30_000,
    })),
  }));
  const slotsIn = (systemId: string | null) => {
    if (!systemId) return [];
    const i = rows().filter((r) => r.systemId).findIndex((r) => r.systemId === systemId);
    const data = i >= 0 ? slotReads[i]?.data : undefined;
    return data ? slotsOf(component()?.name ?? "", data) : [];
  };

  const primary = createMemo(() => rows().find((r) => r.primary) ?? rows()[0]);
  // Its own location, or (when it has none) its primary system's standing in.
  // A location withheld from this reader is still its own: no stand-in (#3040).
  const systemLocation = createMemo(() => {
    const sid = primary()?.systemId;
    if (!sid || component()?.location_withheld) return null;
    return (view.data?.systems ?? []).find((s) => s.id === sid)?.location ?? null;
  });
  const locationId = () => component()?.location_id ?? systemLocation();
  const provenance = () => (component()?.location_id ? "set here" : systemLocation() ? "from its system" : undefined);

  // Delete leaves by the host's own way out. A blade is page-level, so it may
  // sit over a system workspace whose slot cards and health read their own
  // keys: refresh those too, or the deleted component's card stays.
  const { destructive, err } = useEntityDelete({
    kindLabel: "component",
    id: props.id,
    name: () => component()?.name,
    actions: () => component()?.actions ?? [],
    remove: (cid) => deleteComponent(cid),
    onDeleted: () => (props.host === "blade" ? blades.close() : navigate("/explore")),
    invalidate: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: [...COMPONENTS_KEY] }),
        qc.invalidateQueries({ queryKey: [...FLEET_VIEW_KEY] }),
        qc.invalidateQueries({ queryKey: [...SYSTEM_SLOTS_PREFIX] }),
        qc.invalidateQueries({ queryKey: [...SYSTEM_HEALTH_PREFIX] }),
        qc.invalidateQueries({ queryKey: [...SYSTEM_HEALTHS_KEY] }),
      ]),
  });
  // A blade has no gate of its own above it: the body says pending and miss.
  const pending = () => view.isPending || components.isPending;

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
        <Show when={err()}>
          <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
        </Show>
        {/* In the room a system it serves makes, the location and the system
            are one thing, named under Systems it serves. A blade has no
            breadcrumb, so its card says where the location sits. */}
        <Show when={locationId() && !(view.data && isRoomOf(view.data, locationId(), rows().map((r) => r.systemId)))}>
          <LocationCard locationId={locationId()!} showName provenance={provenance()} path={props.host === "blade"} />
        </Show>
          <section data-testid="component-card" class="card overflow-hidden border border-base-300 bg-base-200 p-0">
            {/* State, age, identity: the header every detail view opens with.
                A component has no transitions read, so since-when is what
                took it down: the worst active alarm's age (#786). */}
            <div data-testid="leaf-header" class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-base-300 px-4 py-2 text-sm">
              <Eyebrow label="Component" hint="A piece of a system. Its health is what its own checks and alarms say; the systems it serves read it through the slots it fills." />
              <HealthBadge health={componentHealth() ?? undefined} size="sm" />
              <Show when={activeAlarms().some((a) => a.consequential)}>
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
              // The range governs Overview's metrics grid (#2424) and the Timeline.
              end={leafTab() === "overview" || leafTab() === "timeline" ? <TimeRangePicker range={range()} onChange={setRange} allowCustom={canViews()} /> : undefined}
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
            {/* One axis of what happened (#2425), above the metrics on the same cursor. */}
            <Show when={leafTab() === "timeline"}>
              <CursorProvider>
                <div data-testid="timeline-tab" class="flex min-w-0 flex-col gap-5 p-4">
                  {/* Keyed on the id: another component is another timeline, its picks and its open detail left behind. */}
                  <Show when={id()} keyed>{(oid) => <TimelineOverlay kind="components" id={oid} range={range()} />}</Show>
                  <MetricsGrid kind="components" id={id()} range={range()} omit={instanceKeys()} />
                </div>
              </CursorProvider>
            </Show>
            <Show when={leafTab() === "activity"}>
              <div data-testid="activity-tab" class="flex flex-col gap-5 p-4">
                {/* What it was told and where each command stands (#1155),
                    above what it has been saying. */}
                <Show when={can(me.data, "command", "read")}>
                  <CommandsPanel component={id()} name={component()?.name ?? id()} componentId={component()?.id} open={openCommand()} productDriver={product()?.driver} onAddEndpoint={can(me.data, "endpoint", "create") ? () => blades.push({ kind: "endpoint-create", id: component()?.id ?? id() }) : undefined} />
                </Show>
                <OccurrenceList
                  kind="events"
                  scope={{ type: "component", name: id() }}
                  hint="Discrete occurrences a component published natively (its driver maps them to their event types) or a rule derived, as opposed to the sampled metric and state values above. Newest first, last 24 hours."
                />
                {/* The component's own words beside its occurrences (#1145):
                    the log lines its driver read and its listeners left
                    unclaimed. */}
                <OccurrenceList
                  kind="logs"
                  scope={{ type: "component", name: id() }}
                  hint="Raw log lines the component emitted, the ingest lane, untyped, that a rule may later derive events from: what its driver read as a log line, and anything its listeners did not claim. Newest first, last 24 hours."
                />
              </div>
            </Show>
            <Show when={leafTab() === "overview"}>
              <div class="flex min-w-0 flex-1 flex-col gap-5 p-4">
                <Show when={activeAlarms().length > 0}>
                  <section data-testid="leaf-alarms" class="flex flex-col gap-1.5 rounded-box border p-3" classList={{ "border-error/40 bg-error/5": inOutage(), "border-warning/40 bg-warning/5": !inOutage() && affectsHealth(), "border-base-300": !affectsHealth() }}>
                    <h2 class="eyebrow">Why</h2>
                    <For each={activeAlarms()}>
                      {(a) => (
                        <div class="flex flex-col gap-1.5">
                          {/* The message takes the slack and the controls sit in
                              one right-aligned group, so every row's buttons
                              line up whatever its message's width. */}
                          <div class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
                            <SeverityBadge name={a.severity} />
                            <Show when={scale().effect(a.severity) === "none"}>
                              <span class="shrink-0 text-[11px] text-faint" data-testid="alarm-no-effect">does not affect health</span>
                            </Show>
                            <span class="min-w-0 flex-1 basis-48 break-words" data-testid="alarm-message">{a.message}<AlarmInstance instance={a.instance} /></span>
                            <Show when={a.raised_by_rule}>
                              {(rule) => <span class="shrink-0 text-[11px] text-faint">by rule <span class="font-data">{rule()}</span></span>}
                            </Show>
                            <Show when={a.consequential}>
                              <span data-testid="why-root" class="shrink-0 text-xs text-base-content/80">
                                <Show when={a.root_alarm} fallback="upstream outage">
                                  {(r) => <>upstream <A href={`/components/${r().component_id}`} class="font-data hover:underline">{r().component}</A>{rootSuffix(r(), fmtTime)}</>}
                                </Show>
                              </span>
                            </Show>
                            <span class="shrink-0 text-xs text-faint">
                              {durationText(pageNow() - Date.parse(a.raised_at))} · {a.acknowledged ? "acknowledged" : "unacknowledged"}
                            </span>
                            <span data-testid="alarm-controls" class="ml-auto flex shrink-0 items-center gap-1">
                              <SnoozedBadge alarm={a} />
                              <AlarmActions componentId={component()?.id ?? id()} alarm={a} surface={snoozeSurface} show={{ ack: true, snooze: true, troubleshoot: true, command: true, timeline: timelines }} />
                            </span>
                          </div>
                          <Show when={timelines.isOpen(a.id)}>
                            <AlarmTimeline component={component()?.id ?? id()} alarmId={a.id} id={timelines.panelId(a.id)} label={timelines.label(a.message)} />
                          </Show>
                        </div>
                      )}
                    </For>
                  </section>
                </Show>
                <div class="grid grid-cols-1 gap-3 @3xl:grid-cols-2">
              <section data-testid="leaf-identity" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
                <Eyebrow label="What it is" />
                {/* Rows align on their first baseline (#1379), as the
                    Vitals below do: a monospace driver or model number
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
                  <section data-testid="leaf-memberships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
                    <Eyebrow label="Systems it serves" hint="Each system this component belongs to, and the slot it fills there. The primary is the system answered when a question names none." />
                    <Show when={rows().length > 0} fallback={<p class="mt-2 text-muted">Not in any system yet.</p>}>
                      <ul class="mt-2 divide-y divide-base-300 rounded-field border border-base-300">
                        <For each={rows()}>
                          {(row) => (
                            <li class="flex flex-wrap items-center gap-x-2 gap-y-0.5 px-3 py-1.5">
                              {/* The system's name with its address beside it (#2757). */}
                              <Show when={row.systemId} fallback={<SystemName label={row.label} address={row.where} />}>
                                <button type="button" class="min-w-0 cursor-pointer text-left hover:underline" onClick={() => blades.push({ kind: "system", id: row.systemId! })}><SystemName label={row.label} address={row.where} /></button>
                              </Show>
                              <For each={slotsIn(row.systemId)}>
                                {(r) => <span class="badge badge-ghost badge-sm">{r}</span>}
                              </For>
                              <Show when={row.primary && rows().length > 1}>
                                <span class="ml-auto rounded-field border border-primary/40 px-1.5 py-0.5 text-[10px] uppercase tracking-wider text-primary">primary</span>
                              </Show>
                            </li>
                          )}
                        </For>
                      </ul>
                    </Show>
                  </section>
                </div>
            <Show when={vitals().length > 0 || probes().length > 0}>
              <section data-testid="leaf-vitals" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
                <Eyebrow label="Vitals" hint="The latest sample per series; a dot marks the component speaking, not a contract default standing in. A probe row is its last result, up or down, with its age. A metric several endpoints collect shows the newest of them and says which." />
                {/* Rows align on their first baseline (#1379): the label is
                    the card's text and the value smaller monospace, and a
                    stretched row would start each at the top, lifting the
                    value above its label. */}
                <dl class="mt-2 grid grid-cols-[minmax(7rem,max-content)_minmax(5rem,max-content)_1fr] items-baseline gap-x-3 gap-y-1">
                  <For each={vitalKeys()}>
                    {(key) => (
                      <Show when={vitalByKey().get(key)}>
                        {(row) => (
                          <>
                            <dt class="text-faint">{row().label}</dt>
                            <dd data-testid={`vital-${key}`} class="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-mono text-xs">
                              <Tooltip as="span" tabIndex={0} content={vitalValueText(row().value) !== String(row().value) ? String(row().value) : undefined}>
                                {vitalValueText(row().value)}
                                <Show when={row().unit}>
                                  {" "}
                                  <span data-testid="vital-unit" class="text-faint">{row().unit}</span>
                                </Show>
                              </Tooltip>
                              <Show when={row().sampled} fallback={<Show when={!row().origin}><span class="text-[10px] text-faint">contract default</span></Show>}>
                                {/* Centered on the value's digits, not on its line box,
                                    which rests the dot on the baseline (#1379). */}
                                <Tooltip as="span" tabIndex={0} class="h-1.5 w-1.5 flex-none -translate-y-px self-center rounded-full bg-success" content="live series" />
                              </Show>
                              <ValueOrigin quiet origin={row().origin} />
                              <AlarmOnThis reads={key} componentId={component()?.id ?? id()} label={row().label} />
                            </dd>
                            {/* Several endpoints collect it (#1020): the row
                                shows the newest, says which and of how many,
                                and opens to each one's latest. Its own column,
                                so the captions align whatever the values' widths. */}
                            <dd data-testid={`vital-spread-${key}`} class="flex items-baseline">
                              <Show when={row().spread}>
                                {(sp) => (
                                  <span class="inline-flex items-center gap-1 self-center text-[11px] text-muted">
                                    <button
                                      type="button"
                                      class="inline-flex cursor-pointer items-center gap-0.5 hover:text-base-content"
                                      aria-expanded={vitalSpreads.isOpen(key)}
                                      aria-controls={vitalSpreads.panelId(key)}
                                      onClick={() => vitalSpreads.toggle(key)}
                                    >
                                      <span class={`text-faint transition-transform ${vitalSpreads.isOpen(key) ? "rotate-90" : ""}`}><ChevronRight size={11} /></span>
                                      {spreadSummary(sp())}
                                    </button>
                                    <InfoTip
                                      label={`which endpoint ${row().label} shows`}
                                      text="This metric has more than one live series here, one for each endpoint that collects it (or the component as a whole). The row shows the newest sample across them and names the one it came from; open it for each one's latest. An endpoint since deleted is left out."
                                    />
                                  </span>
                                )}
                              </Show>
                            </dd>
                            <Show when={row().spread && vitalSpreads.isOpen(key) ? row().spread : undefined}>
                              {(sp) => (
                                <dd class="col-span-2 col-start-2 mb-1">
                                  <ul id={vitalSpreads.panelId(key)} data-testid={`vital-instances-${key}`} class="flex flex-col gap-0.5 border-l border-base-300 pl-2.5 text-xs">
                                    <For each={sp().instances}>
                                      {(it) => (
                                        <li class="flex items-baseline gap-2">
                                          <span class="min-w-14 text-muted" classList={{ "font-medium text-base-content/85": it.instance === sp().shown }}>{instanceName(it.instance)}</span>
                                          <Tooltip as="span" tabIndex={0} class="font-data" content={vitalValueText(it.value) !== String(it.value) ? String(it.value) : undefined}>
                                            {vitalValueText(it.value)}
                                            <Show when={row().unit}>{" "}<span class="text-faint">{row().unit}</span></Show>
                                          </Tooltip>
                                          <span class="text-[11px] text-faint">{ageWords(it.ts, pageNow())}</span>
                                          <ValueOrigin quiet origin={it.origin} />
                                        </li>
                                      )}
                                    </For>
                                  </ul>
                                </dd>
                              )}
                            </Show>
                          </>
                        )}
                      </Show>
                    )}
                  </For>
                  {/* Each probe's last result, up or down, with its age (#1729). */}
                  <Index each={probes()}>
                    {(p) => (
                      <>
                        <dt class="text-faint">
                          {p().label}
                          <Show when={probeEndpoints() > 1}>
                            <span class="ml-1 text-[11px] text-faint">{p().endpoint}</span>
                          </Show>
                        </dt>
                        <dd data-testid={`vital-${p().check}`} class="flex items-baseline gap-x-1.5 font-mono text-xs">
                          {p().word}
                          <span class="inline-block size-1.5 flex-none -translate-y-px self-center rounded-full" classList={{ "bg-success": p().up, "bg-error": !p().up }} />
                        </dd>
                        <dd data-testid={`vital-probe-age-${p().check}`} class="text-[11px] text-faint">{ageWords(p().ts, pageNow())}</dd>
                      </>
                    )}
                  </Index>
                </dl>
              </section>
            </Show>
            {/* Each table read (an outlet, a port per row), one table with a
                column per key it reads (#2889). */}
            <KeyedFor each={groups()} by={(g) => g.id}>
              {(g) => (
                <InstanceTable
                  group={g()}
                  componentId={component()?.id ?? id()}
                  reporter={component() ? entityLabel(component()!) : "the component"}
                  series={(key) => sparkByKey().get(key)?.lines}
                  seriesHours={sparkHours}
                  seriesNow={sparkByKey().get(g().keys[0].key)?.at ?? pageNow()}
                  now={pageNow()}
                  canRemove={canUpdate()}
                  onRemove={(instance) => removeRow(instance, g().reads)}
                />
              )}
            </KeyedFor>
            {/* Seam: each endpoint row below is what #2436's shared
                endpoint body takes over. */}
            <MetricsGrid kind="components" id={id()} range={range()} omit={instanceKeys()} />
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
                                <Show when={iface().outpost}>
                                  <span class="text-muted">via {iface().outpost}</span>
                                </Show>
                                <Show when={lastSeenAt(iface())}>
                                  {(ts) => <span class="text-faint">{iface().webhook ? "last heard" : "last seen"} {ageWords(ts(), pageNow())}</span>}
                                </Show>
                                <span data-testid={`collection-${iface().endpoint}`} class="rounded border border-base-content/20 px-1.5 py-0.5">
                                  {
                                    {
                                      collecting: "collecting",
                                      "component-or-path": "stale sample; the outpost is healthy, so check the component or the path",
                                      "outpost-offline": "outpost offline",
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
            {/* A component that speaks for many owners (a conduit, #1389):
                the identities it fans out and the ones it heard unbound. It
                renders nothing on a component that speaks only for itself. */}
            <Show when={component()}>
              {(c) => (
                <IdentitiesPanel
                  component={c().id}
                  canUpdate={can(me.data, "component", "update") && (Array.isArray(c().actions) ? c().actions!.includes("update") : true)}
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

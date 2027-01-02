import { For, Show, createMemo, createSignal, createTrackedEffect } from "solid-js";
import type { JSX } from "@solidjs/web";

import Popover from "./ui/Popover";
import { useRead, useReads } from "../lib/read";
import Button from "./Button";
import InfoTip from "./InfoTip";
import CommandItem from "./CommandItem";
import IssueCommand, { NoReach, createCommandReach, type CommandTarget } from "./IssueCommand";
import AlarmTimeline from "./AlarmTimeline";
import { ChevronDown, ChevronRight, Sliders } from "./icons";
import { useCursor } from "../lib/cursor";
import { addAll, createLanePicks, laneDefault, ownedPicks, starredKeys } from "../lib/lane_picks";
import type { StarredKey } from "../lib/glance";
import { CLOCK_TICK_MS, createClock, createMinuteClock } from "../lib/clock";
import { fmtClock, fmtDay, fmtTime } from "../lib/format";
import { durationText } from "../lib/timeline";
import { nearestByTime } from "../lib/chart";
import { rangeStepSeconds, resolveRange, type TimeRange } from "../lib/time_range";
import { useSeverity } from "../lib/severity";
import { can, useMe, canFleet } from "../lib/auth";
import { eventRulesQuery } from "../lib/event_rules";
import { effectiveMetricsQuery } from "../lib/component_metrics";
import { systemMetricsQuery } from "../lib/system_metrics";
import { propertiesQuery } from "../lib/properties";
import { declaredValues, stateFill, valueColorIndex } from "../lib/state_palette";
import { ownerPropertiesQuery } from "../lib/owner_properties";
import { systemMembersQuery, type Member } from "../lib/members";
import { metricBucketsBetweenQuery } from "../lib/series";
import { LOG_SEVERITIES, type LogSeverity } from "../lib/logs";
import { commandsPollMs, type Command } from "../lib/commands";
import { entityLabel } from "../lib/entities";
import { componentsQuery } from "../lib/components";
import { displayUnit, valueWords } from "../lib/value_format";
import {
  alarmsOverQuery,
  commandsOverQuery,
  eventsOverQuery,
  healthOverQuery,
  logsOverQuery,
  propertiesOverQuery,
  PROPERTY_KEYS_MAX,
  type TimelineEvent,
  type TimelineKind,
  type TimelineLog,
} from "../lib/timeline_reads";
import {
  alarmSpans,
  alarmTip,
  changedPropertyKeys,
  clusterMarkers,
  cursorStep,
  healthSpans,
  historyBegins,
  markersInRange,
  metricLine,
  propertyBands,
  ruleInputs,
  spanAt,
  valueSpanTip,
  xOf,
  type AlarmSpan,
  type Cluster,
  type LaneFrame,
  type TimeWindow,
  type ValueSpan,
} from "../lib/timeline_lanes";
import EventsRelated from "./EventsRelated";
import UpstreamLink from "./UpstreamLink";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { createSizeWatch } from "../lib/size_watch";

// TimelineOverlay (#2425): one component's or one system's history on one time
// axis. Lanes stack top down: health (a system adds a row per member), every
// alarm raised in range as its own span, the properties and metrics the
// operator picks (by default the owner's starred keys from its glance view, #3069; Pick
// offers what changed in range, and the picks live in the page's address), then events, log lines and commands as markers. It
// reads the page's range and shares the page's cursor (lib/cursor), so the
// crosshair crosses every lane and any metrics grid under the same provider,
// and the readout above the lanes says what each lane holds at that instant.
// Hovering a mark says what it is; clicking opens it below: an alarm's history,
// the event, log or command rows of a marker (a crowd of them is one counted
// marker). The derivation is lib/timeline_lanes, pure; this draws it.
//
// Plain props and no page logic, like MetricsGrid: a page mounts it with its
// own kind, id and range.

const HEALTH_FILL: Record<string, string> = {
  healthy: "var(--og-fill-up)",
  incomplete: "var(--og-incomplete)",
  degraded: "var(--og-fill-rejected)",
  outage: "var(--og-fill-down)",
};
const healthFill = (v: string) => HEALTH_FILL[v] ?? "color-mix(in oklch, var(--color-base-content) 20%, transparent)";

const SEVERITY_FILL: Record<string, string> = {
  gray: "color-mix(in oklch, var(--color-base-content) 45%, transparent)",
  blue: "var(--og-fill-busy)",
  green: "var(--og-fill-up)",
  yellow: "var(--og-fill-rejected)",
  orange: "var(--og-average)",
  red: "var(--og-fill-down)",
  darkred: "var(--og-disaster)",
};

const LOG_RANK: Record<string, number> = Object.fromEntries(LOG_SEVERITIES.map((s, i) => [s, i]));
const logFill = (sev?: string) => {
  const r = sev ? LOG_RANK[sev] : undefined;
  if (r === undefined) return "color-mix(in oklch, var(--color-base-content) 45%, transparent)";
  if (r <= LOG_RANK.error) return "var(--og-fill-down)";
  if (r === LOG_RANK.warning) return "var(--og-fill-rejected)";
  return "color-mix(in oklch, var(--color-base-content) 45%, transparent)";
};

const FRAME: LaneFrame = { width: 640, padLeft: 0, padRight: 0 };
const ALARM_ROWS_SHOWN = 8;
const CLUSTER_GAP_PX = 18;

type Selected =
  | { kind: "alarm"; span: AlarmSpan }
  | { kind: "events"; rows: TimelineEvent[] }
  | { kind: "logs"; rows: TimelineLog[] }
  // Commands are held by id and read live, so an item in flight keeps moving.
  | { kind: "commands"; ids: number[]; open?: number };

type Group = "health" | "members" | "alarms" | "properties" | "metrics" | "events" | "logs" | "commands";

export default function TimelineOverlay(props: {
  kind: TimelineKind;
  id: string;
  range: TimeRange;
  // A component's commands lane offers Issue a command, and, where nothing can
  // reach it, says why (#1155, #2466).
  commands?: CommandTarget;
  // A command asked for by address (an issue's toast): its mark's detail opens
  // on it.
  openCommand?: number;
  // Where the lane picks live: a page's address, or a blade's own state. A
  // host that does not say keeps them in its own state.
  host?: "page" | "blade";
  // The owner's starred keys (#3069), the lanes' default before any pick: its
  // glance view's, the values whose producing driver stars them.
  starred?: readonly StarredKey[];
}): JSX.Element {
  // A minute's tick slides a preset, and every lane's key moves with it, so
  // each lane re-reads once a minute without a poll of its own; an absolute
  // range holds still and is read once. A preset ends at the next whole
  // minute, not the last one, so what happened seconds ago (the command just
  // sent, the alarm it cleared) is inside the window. The clock ticks when the
  // minute turns, so the window moves before anything can fall outside it. The
  // end is always after now, so a tick on the exact minute still looks ahead.
  const now = createMinuteClock();
  const win = createMemo<TimeWindow>(() => resolveRange(props.range, (Math.floor(now() / 60_000) + 1) * 60_000), {
    equals: (a, b) => a.from === b.from && a.to === b.to,
  });
  const isComponent = () => props.kind === "components";
  // A range still running past now (an absolute one ending later today) has
  // no sliding key to re-read it, so it polls; a range wholly past holds.
  const tail = () => (props.range.kind === "absolute" && win().to > now() ? 60_000 : false);
  const scale = useSeverity();
  // Events, logs, property changes and metric lines read through the views
  // read, which needs view:read; without it those lanes say so instead.
  const me = useMe();
  const views = () => can(me.data, "view", "read");
  // The commands lane reads only for a caller who may read commands.
  const cmdRead = () => can(me.data, "command", "read");

  // The plot's width, measured, so a drawer and a page draw at 1:1.
  const [width, setWidth] = createSignal(FRAME.width);
  const frame = createMemo<LaneFrame>(() => ({ ...FRAME, width: width() }));
  const measure = createSizeWatch((e) => setWidth(Math.max(Math.round(e.contentRect.width), 120)));
  const x = (t: number) => xOf(t, win(), frame());

  // ---- reads ---------------------------------------------------------------
  // A range still running re-reads on its timer, and a re-read keeps the last
  // answer on screen until the new one lands.
  const live = { keepPrevious: true, refetchInterval: () => tail() };
  const healthQ = useRead(healthOverQuery, () => [props.kind, props.id, win().from, win().to] as const, live);
  const alarmsQ = useRead(alarmsOverQuery, () => [props.kind, props.id, win().from, win().to] as const, live);
  const membersQ = useRead(systemMembersQuery, () => !isComponent() && ([props.id] as const));
  // A member the reader cannot open has no id, and so no lane to read.
  const members = () => (isComponent() ? [] : (membersQ.data ?? []).filter((m): m is Member & { component_id: string } => !!m.component_id));
  // A member reads by its label where it has one (the catalog's word, as the
  // Components list reads it), its name where it has none.
  const componentsQ = useRead(componentsQuery, () => !isComponent() && ([] as const), { staleTime: 60_000 });
  const memberLabel = (id: string, name: string) => {
    const c = (componentsQ.data ?? []).find((x) => x.id === id);
    return c ? entityLabel(c) : name;
  };
  // A system's alarm lane reads by the member's label (its full name shares the
  // system's prefix and truncates), or "This system" for a system-level alarm.
  const alarmLabel = (a: { component: string; componentId?: string; rule?: string; message: string }) => {
    const what = a.rule ?? a.message;
    if (isComponent()) return what;
    return `${a.component ? memberLabel(a.componentId ?? "", a.component) : "This system"} · ${what}`;
  };
  const alarmTitle = (a: { component: string; message: string }) => (isComponent() || !a.component ? a.message : `${a.component}: ${a.message}`);
  const memberHealthQ = useReads(healthOverQuery, () => members().map((m) => ["components", m.component_id, win().from, win().to] as const), live);
  // A component's own commands; a system's are its members'.
  const commandOwners = () => (isComponent() ? [props.id] : members().map((m) => m.component_id));
  const commandsQ = useReads(commandsOverQuery, () => cmdRead() && commandOwners().map((c) => [c, win().from, win().to] as const), {
    keepPrevious: true,
    // A command in flight is read at its own pace, so its item moves with it.
    refetchInterval: (d) => (d?.commands.some((x) => x.status === "issued") ? commandsPollMs(d.commands) : tail()),
  });
  const eventsQ = useRead(eventsOverQuery, () => views() && ([props.kind, props.id, win().from, win().to] as const), live);
  const [logSeverity, setLogSeverity] = createSignal<LogSeverity>("warning");
  const logsQ = useRead(logsOverQuery, () => views() && ([props.kind, props.id, win().from, win().to, logSeverity()] as const), live);
  const rulesQ = useRead(eventRulesQuery, undefined, { staleTime: 60_000 });
  const propsListQ = useRead(ownerPropertiesQuery, () => [isComponent() ? "component" : "system", props.id] as const);
  // The catalog's declared values give a band its colour (lib/state_palette),
  // the same one the Telemetry list and the value drawer draw it in.
  const typesQ = useRead(propertiesQuery, () => can(me.data, "property", "read") && ([] as const), { staleTime: 300_000 });
  const declared = createMemo(() => declaredValues(typesQ.data ?? []));
  const componentMetricsQ = useRead(effectiveMetricsQuery, () => isComponent() && ([props.id] as const));
  const systemMetricsQ = useRead(systemMetricsQuery, () => !isComponent() && ([props.id] as const));
  const metricsList = () => (isComponent() ? componentMetricsQ.data : systemMetricsQ.data);

  // ---- lanes ---------------------------------------------------------------
  const health = createMemo(() =>
    healthSpans(healthQ.data?.transitions ?? [], win(), { carriedIn: healthQ.data?.carriedIn, current: healthQ.data?.health, now: now() }),
  );
  const memberRows = createMemo(() =>
    members().map((m, i) => {
      const d = memberHealthQ()[i]?.data;
      return { name: m.component, begins: historyBegins(d?.firstRecordedAt, win()) ?? null, label: memberLabel(m.component_id, m.component), id: m.component_id, spans: healthSpans(d?.transitions ?? [], win(), { carriedIn: d?.carriedIn, current: d?.health ?? m.component_health, now: now() }) };
    }),
  );
  // Where the owner's history begins, when that is inside the window (#3573):
  // the time before it is "before recording", not missing data. A member
  // lane marks its own first record: null there means no band (an older
  // member, or its read not back yet), never the system's band. Only the
  // owner's own rows leave begins unset and fall back to the owner's start.
  const firstAt = createMemo(() => historyBegins(healthQ.data?.firstRecordedAt, win()));
  const alarms = createMemo(() => alarmSpans(alarmsQ.data?.alarms ?? [], win(), now()));
  const [allAlarms, setAllAlarms] = createSignal(false);
  const shownAlarms = () => (allAlarms() ? alarms() : alarms().slice(-ALARM_ROWS_SHOWN));
  const inputs = createMemo(() =>
    ruleInputs(
      alarms(),
      (rulesQ.data ?? []).map((r) => ({ id: r.id, name: r.name, sample_lane: r.sample_lane, sample_key: r.sample_key })),
    ),
  );

  // The effective properties, and whatever an alarming rule watches even when
  // it is no declared property (a per-endpoint signal such as reachability).
  // The rule inputs go first, so the 50-key cap never drops one.
  const propertyKeys = createMemo(() => [...new Set([...inputs().properties, ...(propsListQ.data ?? []).map((p) => p.property_type_name).sort()])].slice(0, PROPERTY_KEYS_MAX), {
    equals: (a, b) => a.join() === b.join(),
  });
  const propsQ = useRead(propertiesOverQuery, () => views() && propertyKeys().length > 0 && ([props.kind, props.id, propertyKeys(), win().from, win().to] as const), live);

  // Rows read by the catalog's label, as the Telemetry list names them; the
  // raw key is the row's tooltip.
  const labelOf = (key: string): string => {
    const p = (propsListQ.data ?? []).find((x) => x.property_type_name === key);
    if (p) return entityLabel({ name: key, label: p.label });
    const m = (metricsList() ?? []).find((x) => x.metric_type_name === key);
    return entityLabel({ name: key, label: m?.label });
  };

  const propertySeries = createMemo(() => propsQ.data ?? []);
  const picks = createLanePicks(props.host ?? "blade");
  const starred = createMemo(() => starredKeys(props.starred ?? []));
  const shownProps = createMemo(() => ownedPicks(picks.properties(), propertyKeys()) ?? laneDefault(starred().properties, propertyKeys()), { equals: (a, b) => a.join() === b.join() });
  // What changed in range (a first observation is no change), for Pick's quick-adds.
  const changedProps = createMemo(() => changedPropertyKeys(propertySeries(), win(), now()).filter((k) => propertyKeys().includes(k)), { equals: (a, b) => a.join() === b.join() });
  const propertyRows = createMemo(() =>
    shownProps().flatMap((key) =>
      propertySeries()
        .filter((s) => s.key === key)
        .map((s) => ({
          key,
          label: s.instance ? `${key} [${s.instance}]` : key,
          instance: s.instance,
          bands: propertyBands(s.points ?? [], s.carried_in, win(), now()),
        })),
    ),
  );

  const metricNames = createMemo(() => [...new Set([...(metricsList() ?? []).filter((m) => m.from_contract || m.is_sampled).map((m) => m.metric_type_name), ...inputs().metrics])]);
  const shownMetrics = createMemo(() => ownedPicks(picks.metrics(), metricNames()) ?? laneDefault(starred().metrics, metricNames()), {
    equals: (a, b) => a.join() === b.join(),
  });
  const alarmedMetrics = createMemo(() => inputs().metrics.filter((k) => metricNames().includes(k)));
  // An absolute range reaching back past a day steps in whole hours, which the
  // hourly trends answer (#2304).
  const stepS = () => rangeStepSeconds(win().to - win().from, props.range.kind === "absolute" && win().from < Date.now() - 86400_000 ? true : undefined);
  const metricQ = useReads(metricBucketsBetweenQuery, () => views() && shownMetrics().map((m) => [props.kind, props.id, m, win().from, win().to, stepS()] as const), live);
  const METRIC_H = 36;
  const metricLines = createMemo(() =>
    shownMetrics().map((name, i) => ({
      name,
      unit: (metricsList() ?? []).find((m) => m.metric_type_name === name)?.unit,
      // This row's own read failed with nothing loaded (#4398).
      lost: !!metricQ()[i]?.isError && metricQ()[i]?.data === undefined,
      layout: metricLine(metricQ()[i]?.data?.buckets ?? [], win(), { ...frame(), height: METRIC_H, padY: 4 }, stepS() * 1000),
    })),
  );

  const commands = createMemo(() => commandsQ().flatMap((q) => q.data?.commands ?? []));
  const commandsMore = () => commandsQ().some((q) => q.data?.more);
  const reach = createCommandReach(() => (isComponent() ? props.commands : undefined));
  const eventClusters = createMemo(() => clusterMarkers(markersInRange(eventsQ.data?.events ?? [], (e) => e.ts, win()), win(), frame(), CLUSTER_GAP_PX));
  // A log line sits at the time it carried; one whose device clock puts it
  // outside the range (the range reads by arrival) sits at its arrival.
  const logAt = (l: TimelineLog) => {
    const t = Date.parse(l.ts);
    return t >= win().from && t <= win().to ? l.ts : (l.received_at ?? l.ts);
  };
  const logClusters = createMemo(() => clusterMarkers(markersInRange(logsQ.data?.logs ?? [], logAt, win()), win(), frame(), CLUSTER_GAP_PX));
  const count = <T,>(cs: Cluster<T>[]) => cs.reduce((n, c) => n + c.items.length, 0);
  const commandClusters = createMemo(() => clusterMarkers(markersInRange(commands(), (c) => c.issued_at, win()), win(), frame(), CLUSTER_GAP_PX));

  // ---- interaction ---------------------------------------------------------
  const cursor = useCursor();
  const [hovered, setHovered] = createSignal<string | undefined>(undefined);
  const [selected, setSelected] = createSignal<Selected | undefined>(undefined);
  // A group opens by default only when it has something in range (a system's
  // members stay folded, a count on the header); its chevron overrides that
  // either way.
  const [override, setOverride] = createSignal<Partial<Record<Group, boolean>>>({});
  const hasContent = (g: Group): boolean =>
    ({
      health: true,
      members: false,
      alarms: alarms().length > 0,
      properties: propertyRows().length > 0,
      metrics: metricLines().length > 0,
      events: (!!me.data && !views()) || count(eventClusters()) > 0,
      logs: (!!me.data && !views()) || count(logClusters()) > 0,
      commands: (!!me.data && !cmdRead()) || count(commandClusters()) > 0 || reach.unreachable(),
    })[g];
  // The commands whose detail is open, held by id so a poll does not close one.
  const [opened, setOpened] = createSignal<ReadonlySet<number>>(new Set());
  const toggleOpen = (id: number) =>
    setOpened((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  const isOpen = (g: Group) => override()[g] ?? hasContent(g);
  const toggle = (g: Group) => setOverride({ ...override(), [g]: !isOpen(g) });
  // A command asked for by address opens its detail once it has been read, and
  // its lane with it.
  // It opens once per address: a later read (a poll moving the clusters) must
  // not reopen a detail the operator closed.
  let asked: number | undefined;
  createTrackedEffect(() => {
    const id = props.openCommand;
    if (!id || asked === id) return;
    const c = commandClusters().find((k) => k.items.some((x) => x.id === id));
    if (!c) return;
    asked = id;
    setSelected((cur) => (cur?.kind === "commands" && cur.open === id ? cur : { kind: "commands", ids: c.items.map((x) => x.id), open: id }));
    setOpened((prev) => (prev.has(id) ? prev : new Set(prev).add(id)));
  });
  const cursorX = () => {
    const t = cursor.at();
    return t === undefined || t < win().from || t > win().to ? undefined : x(t);
  };
  const onMove = (e: MouseEvent & { currentTarget: Element }) => {
    const r = e.currentTarget.getBoundingClientRect();
    if (r.width <= 0) return;
    const f = Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1);
    cursor.set(win().from + f * (win().to - win().from));
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") {
      cursor.set(undefined);
      return;
    }
    const dir = e.key === "ArrowLeft" ? -1 : e.key === "ArrowRight" ? 1 : 0;
    if (!dir) return;
    e.preventDefault();
    cursor.set(cursorStep(cursor.at(), win(), dir));
  };
  const fmt = (iso: string) => fmtTime(iso);
  const spanTip = (s: ValueSpan) => valueSpanTip(s, fmt, now());
  const clusterTip = (c: Cluster<unknown>, noun: string, one: (item: never) => string) =>
    c.items.length === 1 ? one(c.items[0] as never) : `${c.items.length} ${noun} from ${fmt(new Date(c.from).toISOString())} to ${fmt(new Date(c.to).toISOString())}`;
  const eventTip = (e: TimelineEvent) => `${e.key} · ${e.message || "event"} · ${fmt(e.ts)}`;
  const logTip = (l: TimelineLog) => `${l.severity ?? "log"} · ${l.message} · ${fmt(l.ts)}${logAt(l) !== l.ts ? `, arrived ${fmt(logAt(l))}` : ""}`;
  const commandTip = (c: Command) => `${c.command_type} on ${c.component} · ${c.status} · issued ${fmt(c.issued_at)}${c.issuer ? ` by ${c.issuer}` : ""}`;

  // What every lane reads at the cursor: the instant, the health in force, the
  // alarms raised, and each shown metric's nearest bucket.
  const readout = createMemo(() => {
    const t = cursor.at();
    if (t === undefined || t < win().from || t > win().to) return undefined;
    const parts = [fmt(new Date(t).toISOString())];
    const begins = firstAt();
    if (begins !== undefined && t < begins) return `${parts[0]} · before this ${isComponent() ? "component" : "system"}'s history began`;
    const h = spanAt(health(), t);
    if (h) parts.push(`health ${h.value}`);
    const up = alarms().filter((a) => t >= a.from && t <= a.to);
    // Each alarm raised at the instant, and how long it was raised in all.
    if (up.length === 0) parts.push("no alarm raised");
    for (const a of up.slice(-3)) parts.push(`${isComponent() ? "" : `${a.component} `}${a.rule ?? a.message} ${a.clearedAt === undefined ? `raised ${durationText(a.duration)} so far` : `raised for ${durationText(a.duration)}`}`);
    if (up.length > 3) parts.push(`${up.length - 3} more alarms raised`);
    for (const r of propertyRows()) {
      const b = spanAt(r.bands, t);
      if (b) parts.push(`${labelOf(r.key)}${r.instance ? ` [${r.instance}]` : ""} ${b.value}`);
    }
    for (const m of metricLines()) {
      const p = nearestByTime(m.layout.points, t, stepS() * 1000);
      if (p) parts.push(`${labelOf(m.name)} ${valueWords(p.value, m.unit)}`);
    }
    return parts.join(" · ");
  });

  const sevFill = (name: string) => SEVERITY_FILL[scale().levels.find((l) => l.name === name)?.color ?? "gray"] ?? SEVERITY_FILL.gray;

  // ---- drawing helpers -----------------------------------------------------
  // A lane row: its label, and a plot strip that carries the crosshair.
  const Row = (p: { label: JSX.Element; height: number; testid?: string; children?: JSX.Element; title?: string; begins?: number | null }) => (
    <div class="flex items-stretch" data-testid={p.testid}>
      <Tooltip as="div" class="flex w-24 shrink-0 @lg:w-36 items-center gap-1 truncate pr-2 text-[11px] text-base-content/70" content={p.title} style={{ height: `${p.height}px` }}>
        {p.label}
      </Tooltip>
      <svg class="block min-w-0 flex-1 overflow-visible" height={p.height} viewBox={`0 0 ${width()} ${p.height}`} preserveAspectRatio="none" onMouseMove={onMove}>
        <Show when={p.begins === undefined ? firstAt() : p.begins}>
          {(b) => (
            <>
              <rect data-testid="timeline-history-band" x={0} y={0} width={x(b())} height={p.height} class="fill-base-content/10">
                <title>History begins {fmt(new Date(b()).toISOString())}</title>
              </rect>
              <rect x={0} y={0} width={x(b())} height={p.height} fill="url(#og-before-history)" pointer-events="none" />
              <line x1={x(b())} x2={x(b())} y1="0" y2={p.height} class="stroke-base-content/50" stroke-width="1" pointer-events="none" />
            </>
          )}
        </Show>
        {p.children}
        <Show when={cursorX() !== undefined}>
          <line data-testid="timeline-cursor" x1={cursorX()} x2={cursorX()} y1="0" y2={p.height} class="stroke-base-content/45" stroke-width="1" stroke-dasharray="3 2" pointer-events="none" />
        </Show>
      </svg>
    </div>
  );

  // A system's rows are the ones the reader may read, so they are numbered only
  // for one who may read them all (#4100). A component's own are all there.
  const counted = (resource: "component" | "system") => canFleet(me.data, resource, "read");
  const alarmsCounted = () => isComponent() || (counted("component") && counted("system"));
  const Header = (p: { group: Group; label: string; count?: number; right?: JSX.Element; hint: string; lead?: JSX.Element }) => (
    <div class="mt-1 flex min-h-7 items-center gap-1.5 bg-base-200/50 px-1 py-0.5">
      {p.lead}
      <Tooltip
        type="button"
        class="flex cursor-pointer items-center gap-1 text-[11px] font-semibold uppercase tracking-wide text-base-content/80 hover:text-base-content"
        aria-expanded={isOpen(p.group) ? "true" : "false"}
        data-testid={`timeline-lane-${p.group}`}
        content={p.hint}
        onClick={() => toggle(p.group)}
      >
        <Show when={isOpen(p.group)} fallback={<ChevronRight size={12} />}>
          <ChevronDown size={12} />
        </Show>
        {p.label}
        <Show when={p.count !== undefined}>
          <span class="font-normal normal-case tabular-nums text-faint">{p.count}</span>
        </Show>
      </Tooltip>
      <span class="ml-auto flex items-center gap-1">{p.right}</span>
    </div>
  );

  const Spans = (p: { spans: ValueSpan[]; height: number; fill: (v: string) => string; labels?: boolean }) => (
    <For each={p.spans}>
      {(s) => {
        const w = () => Math.max(x(s.to) - x(s.from), 1);
        return (
          <g onMouseEnter={() => setHovered(spanTip(s))} onMouseLeave={() => setHovered(undefined)}>
            {/* A hairline of card parts two bands, where the band can spare it. */}
            <rect x={x(s.from)} y={2} width={w() >= 3 ? w() - 1 : w()} height={p.height - 4} rx="2" style={{ fill: p.fill(s.value) }}>
              <title>{spanTip(s)}</title>
            </rect>
            <Show when={p.labels && w() > s.value.length * 6 + 8}>
              <text x={x(s.from) + 4} y={p.height / 2 + 3.5} font-size="10" class="og-lane-label fill-base-content" pointer-events="none">
                {s.value}
              </text>
            </Show>
          </g>
        );
      }}
    </For>
  );

  const Markers = <T,>(p: { clusters: Cluster<T>[]; height: number; fill: (c: Cluster<T>) => string; tip: (c: Cluster<T>) => string; onPick: (c: Cluster<T>) => void; shape: "dot" | "diamond" | "triangle" }) => (
    <For each={p.clusters}>
      {(c) => {
        const cy = p.height / 2;
        const many = () => c.items.length > 1;
        const pick = () => p.onPick(c);
        return (
          <g
            role="button"
            tabindex="0"
            aria-label={p.tip(c)}
            class="cursor-pointer outline-none focus-visible:[&>*:first-child]:stroke-primary"
            onMouseEnter={() => setHovered(p.tip(c))}
            onMouseLeave={() => setHovered(undefined)}
            onFocus={() => {
              setHovered(p.tip(c));
              cursor.set((c.from + c.to) / 2);
            }}
            onClick={pick}
            onKeyDown={(e) => {
              if (e.key === "Enter" || e.key === " ") {
                e.preventDefault();
                pick();
              }
            }}
          >
            <title>{p.tip(c)}</title>
            <Show
              when={many()}
              fallback={
                p.shape === "dot" ? (
                  <circle cx={c.x} cy={cy} r="4" style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
                ) : p.shape === "diamond" ? (
                  <rect x={c.x - 3.5} y={cy - 3.5} width="7" height="7" transform={`rotate(45 ${c.x} ${cy})`} style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
                ) : (
                  <path d={`M${c.x - 5},${cy + 4} L${c.x + 5},${cy + 4} L${c.x},${cy - 5} Z`} style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
                )
              }
            >
              <circle cx={c.x} cy={cy} r="8" style={{ fill: p.fill(c) }} class="stroke-base-100" stroke-width="1.5" />
              <text x={c.x} y={cy + 3.5} text-anchor="middle" font-size="9" class="fill-base-100 font-medium" pointer-events="none">
                {c.items.length > 99 ? "99+" : c.items.length}
              </text>
            </Show>
            {/* A hit target wider than the mark. */}
            <rect x={c.x - 9} y={0} width="18" height={p.height} fill="transparent" />
          </g>
        );
      }}
    </For>
  );

  const axisTicks = createMemo(() => {
    const span = win().to - win().from;
    const long = span > 2 * 86400_000;
    return [0, 0.25, 0.5, 0.75, 1].map((f) => {
      const t = win().from + f * span;
      const d = new Date(t);
      return {
        x: x(t),
        anchor: (f === 0 ? "start" : f === 1 ? "end" : "middle") as "start" | "end" | "middle",
        text: long ? fmtDay(d.toISOString(), { local: true }) : fmtClock(d.toISOString()),
      };
    });
  });

  const loading = () => healthQ.isLoading || alarmsQ.isLoading;
  // A lane whose read failed with nothing loaded says no "none" line and
  // counts nothing (#4398).
  const lost = (...qs: { isError: boolean; data: unknown }[]) => qs.some((q) => q.isError && q.data === undefined);
  const commandsLost = () => lost(...commandsQ());
  const propsLost = () => lost(propsListQ, propsQ);
  const metricsLost = () => lost(isComponent() ? componentMetricsQ : systemMetricsQ);
  // A system's members, unread, are not none.
  const membersLost = () => lost(membersQ);
  const failed = () => [healthQ, alarmsQ, eventsQ, logsQ, propsListQ, propsQ, componentMetricsQ, systemMetricsQ, membersQ].some((q) => q.isError) || [...commandsQ(), ...metricQ(), ...memberHealthQ()].some((q) => q.isError);

  return (
    <section data-testid="timeline-overlay" class="@container flex flex-col gap-1">
      <Show when={failed()}>
        <div role="alert" class="alert alert-warning alert-soft py-1 text-xs">
          <span>Some lanes could not be read.</span>
          <Button reads size="xs" intent="quiet" onClick={() => void Promise.all([healthQ.refetch(), alarmsQ.refetch(), eventsQ.refetch(), logsQ.refetch(), ...[propsListQ, propsQ, componentMetricsQ, systemMetricsQ, membersQ, ...commandsQ(), ...metricQ(), ...memberHealthQ()].map((q) => q.refetch())])}>
            Retry
          </Button>
        </div>
      </Show>
      <div
        class="flex flex-col rounded-field focus:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
        tabindex="0"
        role="group"
        aria-label="Timeline lanes; the arrow keys move the cursor, Escape clears it"
        aria-keyshortcuts="ArrowLeft ArrowRight Escape"
        onKeyDown={onKey}
        onMouseLeave={() => {
          cursor.set(undefined);
          setHovered(undefined);
        }}
      >
        {/* The measured plot column: an empty row the width of every strip. */}
        <div class="flex">
          <div class="w-24 shrink-0 @lg:w-36" />
          <div class="min-w-0 flex-1" ref={measure} />
        </div>

        <Header
          group="health"
          label="Health"
          hint="The health in force over the range, from the recorded transitions: one transition, one boundary."
          lead={<InfoTip label="About the timeline" text="Everything this recorded over the page's time range on one axis: health, each alarm from raise to clear, the properties and metrics you pick, events, log lines and commands. Hover the lanes, or focus them and use the arrow keys, to read every lane at one instant (the reading shows on this line); click a mark to open it. A group with nothing in range stays folded; open it by its chevron." />}
          right={
            <Tooltip as="span" data-testid="timeline-readout" data-at={cursorX() === undefined ? undefined : "cursor"} class="max-w-[60ch] truncate text-[11px] font-normal normal-case tabular-nums text-base-content/75" aria-live="polite" content={hovered() ?? readout()}>
              {hovered() ?? readout() ?? ""}
            </Tooltip>
          }
        />
        <Show when={isOpen("health")}>
          <Row label={<span class="font-medium text-base-content/80">{isComponent() ? "This component" : "This system"}</span>} height={16} testid="timeline-health-row">
            <Spans spans={health()} height={16} fill={healthFill} labels />
          </Row>
          <Show when={!loading() && !lost(healthQ) && health().length === 0}>
            <p class="pl-24 @lg:pl-36 text-[11px] text-faint">No health recorded in this range.</p>
          </Show>
        </Show>

        <Show when={!isComponent()}>
          <Header group="members" label="Members" count={counted("component") && !membersLost() && !membersQ.isLoading ? memberRows().length : undefined} hint="Each member's health over the range, by the label its catalog gives it. Folded by default; open it to compare them." />
          <Show when={isOpen("members")}>
            <For each={memberRows()} keyed={(m) => m.id}>
              {(m) => (
                <Row label={<a href={withBase(`/components/${m().id}`)} class="link-hover truncate">{m().label}</a>} height={11} title={m().name} begins={m().begins} testid="timeline-member-row">
                  <Spans spans={m().spans} height={11} fill={healthFill} />
                </Row>
              )}
            </For>
          </Show>
        </Show>

        <Header
          group="alarms"
          label="Alarms"
          count={alarmsCounted() && !lost(alarmsQ) ? alarms().length : undefined}
          hint="Each alarm raised during the range, its own row, from raise to clear (or to now while still raised), in its severity's color."
          right={
            <Show when={alarms().length > ALARM_ROWS_SHOWN}>
              <Button reads size="xs" intent="quiet" onClick={() => setAllAlarms(!allAlarms())}>
                {allAlarms() ? `Newest ${ALARM_ROWS_SHOWN}` : alarmsCounted() ? `All ${alarms().length}` : "All"}
              </Button>
            </Show>
          }
        />
        <Show when={isOpen("alarms")}>
          <Show when={alarms().length > 0} fallback={<p class="pl-24 @lg:pl-36 text-[11px] text-faint">{loading() ? "Reading…" : lost(alarmsQ) ? "" : "No alarm raised in this range."}</p>}>
            <For each={shownAlarms()}>
              {(a) => {
                const tip = () => alarmTip(a, fmt);
                const w = () => Math.max(x(a.to) - x(a.from), 2);
                const open = () => {
                  setSelected({ kind: "alarm", span: a });
                };
                return (
                  <Row label={<span class="truncate">{alarmLabel(a)}</span>} title={alarmTitle(a)} height={14} testid="timeline-alarm-row">
                    <g
                      role="button"
                      tabindex="0"
                      aria-label={tip()}
                      data-testid="timeline-alarm-span"
                      class="cursor-pointer outline-none"
                      onMouseEnter={() => setHovered(tip())}
                      onMouseLeave={() => setHovered(undefined)}
                      onFocus={() => {
                        setHovered(tip());
                        cursor.set(a.from);
                      }}
                      onClick={open}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          open();
                        }
                      }}
                    >
                      <title>{tip()}</title>
                      <rect class={{ "opacity-60": a.acknowledged }} x={x(a.from)} y={3} width={w()} height={8} rx={a.open ? 0 : 2} style={{ fill: sevFill(a.severity) }} />
                      <Show when={w() > 40}>
                        <text x={x(a.from) + 4} y={10} font-size="8.5" class="fill-base-100 font-medium" pointer-events="none">
                          {durationText(a.duration)}
                        </text>
                      </Show>
                      <rect x={x(a.from) - 2} y={0} width={w() + 4} height={14} fill="transparent" />
                    </g>
                  </Row>
                );
              }}
            </For>
          </Show>
          <Show when={alarmsQ.data?.more}>
            <p class="pl-24 @lg:pl-36 text-[11px] text-warning">The read stops at 500 alarms; narrow the range to see the rest.</p>
          </Show>
        </Show>

        <Header
          group="properties"
          label="Properties"
          count={propsLost() ? undefined : propertyRows().length}
          hint="The value each picked property held over the range, a band per value. By default: the ones the driver stars. Pick offers the ones that changed in range."
          right={<KeyPicker label="Properties" labelOf={labelOf} all={propertyKeys()} shown={shownProps()} onChange={picks.setProperties} suggest={{ keys: changedProps(), heading: (n) => `${n} changed in this range`, addAll: "Add all changed" }} />}
        />
        <Show when={isOpen("properties")}>
          <For each={propertyRows()} fallback={<Show when={!propsLost()}><p class="pl-24 @lg:pl-36 text-[11px] text-faint">No property picked; pick one to show it.</p></Show>}>
            {(r) => (
              <Row label={<span class="truncate">{labelOf(r.key)}{r.instance ? ` [${r.instance}]` : ""}</span>} title={r.label} height={16} testid="timeline-property-row">
                <Spans
                  spans={r.bands}
                  height={16}
                  labels
                  fill={(v) =>
                    stateFill(
                      valueColorIndex(
                        declared().get(r.key),
                        v,
                        propertySeries().filter((s) => s.key === r.key).flatMap((s) => (s.points ?? []).map((p) => String(p.value))),
                        r.key,
                      ),
                    )
                  }
                />
              </Row>
            )}
          </For>
        </Show>

        <Header
          group="metrics"
          label="Metrics"
          count={metricsLost() ? undefined : metricLines().length}
          hint="Each picked metric as its line over the range (the band is each bucket's low to high). By default: the ones the driver stars. Pick offers the ones an alarming rule watches."
          right={<KeyPicker label="Metrics" labelOf={labelOf} all={metricNames()} shown={shownMetrics()} onChange={picks.setMetrics} suggest={{ keys: alarmedMetrics(), heading: (n) => `${n} behind an alarm in this range`, addAll: "Add all" }} />}
        />
        <Show when={isOpen("metrics")}>
          <For each={metricLines()} fallback={<Show when={!metricsLost()}><p class="pl-24 @lg:pl-36 text-[11px] text-faint">No metric picked; pick one to lay it on the timeline.</p></Show>}>
            {(m) => (
              <Row label={<span class="truncate">{labelOf(m.name)}{displayUnit(m.unit) ? ` (${displayUnit(m.unit)})` : ""}</span>} title={m.name} height={METRIC_H} testid="timeline-metric-row">
                <path d={m.layout.bandPath} class="fill-primary/20" />
                <path d={m.layout.linePath} class="stroke-primary" stroke-width="1.5" fill="none" stroke-linejoin="round" />
                <Show when={m.layout.linePath === "" && !m.lost}>
                  <text x={4} y={METRIC_H / 2 + 3} font-size="10" class="fill-base-content/45">No data in range</text>
                </Show>
              </Row>
            )}
          </For>
        </Show>

        <Header group="events" label="Events" count={lost(eventsQ) ? undefined : count(eventClusters())} hint="Each event recorded in range; a crowd of them is one marker with its count." />
        <Show when={isOpen("events")}>
          <Show when={count(eventClusters()) === 0 && views() && !eventsQ.isLoading && !lost(eventsQ)}>
            <p class="pl-24 @lg:pl-36 text-[11px] text-faint">No event recorded in this range.</p>
          </Show>
          <Row label={<span class="text-faint">{!views() ? "needs view:read" : eventsQ.isLoading ? "Reading…" : eventsQ.data?.more ? "newest 3000" : ""}</span>} height={20} testid="timeline-events-row">
            <Markers
              clusters={eventClusters()}
              height={20}
              shape="diamond"
              fill={() => "var(--og-fill-busy)"}
              tip={(c) => clusterTip(c, "events", eventTip)}
              onPick={(c) => setSelected({ kind: "events", rows: c.items })}
            />
          </Row>
        </Show>

        <Header
          group="logs"
          label="Logs"
          count={lost(logsQ) ? undefined : count(logClusters())}
          hint="Each log line at or above the severity picked here, colored by its severity."
          right={
            <select
              class="select select-xs w-auto"
              aria-label="Log severity at least"
              value={logSeverity()}
              onChange={(e) => setLogSeverity(e.currentTarget.value as LogSeverity)}
            >
              <For each={LOG_SEVERITIES}>{(s) => <option value={s}>{s} and worse</option>}</For>
            </select>
          }
        />
        <Show when={isOpen("logs")}>
          <Show when={count(logClusters()) === 0 && views() && !logsQ.isLoading && !lost(logsQ)}>
            <p class="pl-24 @lg:pl-36 text-[11px] text-faint">No log line in this range.</p>
          </Show>
          <Row label={<span class="text-faint">{!views() ? "needs view:read" : logsQ.isLoading ? "Reading…" : logsQ.data?.more ? "newest 3000" : ""}</span>} height={20} testid="timeline-logs-row">
            <Markers
              clusters={logClusters()}
              height={20}
              shape="dot"
              fill={(c) => logFill([...c.items].sort((a, b) => (LOG_RANK[a.severity ?? ""] ?? 9) - (LOG_RANK[b.severity ?? ""] ?? 9))[0]?.severity)}
              tip={(c) => clusterTip(c, "log lines", logTip)}
              onPick={(c) => setSelected({ kind: "logs", rows: c.items })}
            />
          </Row>
        </Show>

        <Header
          group="commands"
          label="Commands"
          count={commandsLost() ? undefined : count(commandClusters())}
          hint="Each command issued in range; open one to follow its arc from issue to settle."
          right={
            <Show when={isComponent() && props.commands}>
              {(t) => <IssueCommand target={t()} reach={reach} />}
            </Show>
          }
        />
        <Show when={isOpen("commands")}>
          <Show when={reach.unreachable() && count(commandClusters()) === 0}>
            <div class="pl-24 @lg:pl-36 text-[11px] text-muted">
              <NoReach gap={reach.gap()} onAdd={props.commands?.onAddEndpoint} />
            </div>
          </Show>
          <Show when={cmdRead() && count(commandClusters()) === 0 && !reach.unreachable() && !commandsQ().some((q) => q.isLoading) && !commandsLost()}>
            <p class="pl-24 @lg:pl-36 text-[11px] text-faint">No command issued in this range.</p>
          </Show>
          <Row label={<span class="text-faint">{!cmdRead() ? "needs command:read" : commandsMore() ? "newest 500 each" : ""}</span>} height={20} testid="timeline-commands-row">
            <Markers
              clusters={commandClusters()}
              height={20}
              shape="triangle"
              fill={(c) => (c.items.some((x) => x.status === "failed" || x.status === "timed-out") ? "var(--og-fill-down)" : "var(--color-primary)")}
              tip={(c) => clusterTip(c, "commands", commandTip)}
              onPick={(c) => setSelected({ kind: "commands", ids: c.items.map((x) => x.id) })}
            />
          </Row>
        </Show>

        <div class="mt-1 flex">
          <div class="w-24 shrink-0 @lg:w-36" />
          <svg class="block min-w-0 flex-1 overflow-visible" height="14" viewBox={`0 0 ${width()} 14`} preserveAspectRatio="none">
            <defs>
              <pattern id="og-before-history" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
                <line x1="0" y1="0" x2="0" y2="6" class="stroke-base-content/25" stroke-width="2" />
              </pattern>
            </defs>
            <line x1="0" x2={width()} y1="0.5" y2="0.5" class="stroke-base-content/15" />
            <For each={axisTicks()}>
              {(t) => (
                <text x={t.x} y="11" text-anchor={t.anchor} font-size="9.5" class="fill-base-content/50" style={{ "font-variant-numeric": "tabular-nums" }}>
                  {t.text}
                </text>
              )}
            </For>
          </svg>
        </div>
      </div>

      <Show when={selected()}>
        {(sel) => (
          <Detail kind={props.kind} id={props.id}
            sel={sel()}
            onClose={() => setSelected(undefined)}
            fmt={fmt}
            command={(id) => commands().find((c) => c.id === id)}
            opened={opened()}
            toggleOpen={toggleOpen}
          />
        )}
      </Show>
    </section>
  );
}


// KeyPicker chooses which properties or metrics a lane shows.
// suggest lists keys worth adding with one click each, and one to add them all.
function KeyPicker(props: {
  label: string;
  // A key as the catalog names it; the raw key stays the value kept in the address.
  labelOf: (key: string) => string;
  all: string[];
  shown: string[];
  onChange: (keys: string[]) => void;
  suggest?: { keys: string[]; heading: (n: number) => string; addAll: string };
}): JSX.Element {
  const toAdd = () => (props.suggest?.keys ?? []).filter((k) => !props.shown.includes(k));
  const toggle = (k: string) => {
    const set = new Set(props.shown);
    if (set.has(k)) set.delete(k);
    else set.add(k);
    props.onChange(props.all.filter((x) => set.has(x)));
  };
  return (
    <Popover class="btn btn-quiet btn-xs gap-1 font-normal"
      placement="bottom-end"
      gutter={6}
      aria-label={`Pick ${props.label.toLowerCase()}`}
      disabled={props.all.length === 0}
      contentLabel={`${props.label} on the timeline`}
      contentClass="z-50 flex max-h-80 w-80 max-w-[calc(100vw-1rem)] flex-col gap-0.5 overflow-auto rounded-box border border-base-300 bg-base-100 p-2 text-sm shadow-2xl focus:outline-none"
      content={
        <>
          <Show when={props.suggest && props.suggest.keys.length > 0}>
            <div data-testid="pick-suggestions" class="mb-1 flex flex-col gap-0.5 border-b border-base-300 pb-1.5">
              <p class="menu-title px-1 pt-0 pb-1 text-[10.5px]">{props.suggest!.heading(props.suggest!.keys.length)}</p>
              <For each={toAdd()}>
                {(k) => (
                  <Button reads size="xs" label={`Add ${props.labelOf(k)}`} class="justify-start font-normal" onClick={() => props.onChange(addAll(props.shown, [k], props.all))}>
                    + <span class="truncate">{props.labelOf(k)}</span>
                    <span class="ml-auto truncate font-data text-[10px] text-faint">{k}</span>
                  </Button>
                )}
              </For>
              <Button reads size="xs" class="justify-start font-normal" disabled={toAdd().length === 0} onClick={() => props.onChange(addAll(props.shown, toAdd(), props.all))}>
                {props.suggest!.addAll}
              </Button>
            </div>
          </Show>
          <p class="menu-title px-1 pt-0 pb-1 text-[10.5px]">{props.label} on the timeline</p>
          <For each={props.all}>
            {(k) => (
              <label class="flex cursor-pointer items-center gap-2 rounded-field px-1 py-1 hover:bg-base-content/5">
                <input type="checkbox" class="checkbox checkbox-xs" checked={props.shown.includes(k)} onChange={() => toggle(k)} />
                <span class="truncate text-xs">{props.labelOf(k)}</span>
                <span class="ml-auto truncate font-data text-[10px] text-faint">{k}</span>
              </label>
            )}
          </For>
        </>
      }
    >
      <Sliders size={12} />
      Pick
    </Popover>
  );
}

// Detail is what a click opens under the lanes: an alarm's own history, or the
// rows a marker stands for.
function Detail(props: {
  kind: TimelineKind;
  id: string;
  sel: Selected;
  onClose: () => void;
  fmt: (iso: string) => string;
  command: (id: number) => Command | undefined;
  opened: ReadonlySet<number>;
  toggleOpen: (id: number) => void;
}): JSX.Element {
  const s = () => props.sel;
  // The ages in the opened list read a clock of their own, a second grain, so
  // a command sent seconds ago says how long ago. The range's clock only moves
  // once a minute and would put a fresh command in the future.
  const ageNow = createClock(CLOCK_TICK_MS);
  return (
    <div data-testid="timeline-detail" class="mt-2 flex flex-col gap-1.5 rounded-box border border-base-300 bg-base-100 p-2.5">
      <div class="flex items-center gap-2">
        <span class="eyebrow">
          {s().kind === "alarm" ? "Alarm" : s().kind === "events" ? "Events" : s().kind === "logs" ? "Log lines" : "Commands"}
        </span>
        <Button reads size="xs" intent="quiet" class="ml-auto" onClick={props.onClose}>
          Close
        </Button>
      </div>
      <Show when={s().kind === "alarm" && (s() as { span: AlarmSpan }).span}>
        {(a) => (
          <>
            <p class="text-[12px] text-base-content/80">{alarmTip(a(), props.fmt)}</p>
            <AlarmTimeline component={a().componentId ?? a().component} alarmId={a().id} label={`Timeline of ${a().message}`} />
          </>
        )}
      </Show>
      <Show when={s().kind === "events" && (s() as { rows: TimelineEvent[] }).rows}>
        {(rows) => (
          <EventsRelated kind={props.kind} id={props.id} rows={rows()}>
            {(e) => (
              <span class="flex gap-2">
                <span class="shrink-0 tabular-nums text-faint">{props.fmt(e.ts)}</span>
                <span class="shrink-0 font-data">{e.key}</span>
                <span class="min-w-0 truncate text-base-content/70">{e.message}</span>
                <UpstreamLink of={e} />
              </span>
            )}
          </EventsRelated>
        )}
      </Show>
      <Show when={s().kind === "logs" && (s() as { rows: TimelineLog[] }).rows}>
        {(rows) => (
          <ul class="flex max-h-64 flex-col gap-0.5 overflow-auto text-[11.5px]">
            <For each={rows()}>
              {(l) => (
                <li class="flex gap-2">
                  <span class="shrink-0 tabular-nums text-faint">{props.fmt(l.ts)}</span>
                  <span class="shrink-0 font-data" style={{ color: logFill(l.severity) }}>{l.severity ?? "-"}</span>
                  <Tooltip as="span" class="min-w-0 truncate text-base-content/70" content={l.message}>{l.message}</Tooltip>
                  <UpstreamLink of={l} />
                </li>
              )}
            </For>
          </ul>
        )}
      </Show>
      <Show when={s().kind === "commands" && (s() as { ids: number[]; open?: number })}>
        {(sel) => (
          <ol class="flex max-h-96 flex-col divide-y divide-base-300 overflow-auto rounded-box border border-base-300" aria-label="Commands">
            <For each={sel().ids}>
              {(id) => (
                <Show when={props.command(id)}>
                  {(c) => (
                    <CommandItem
                      c={c()}
                      now={ageNow()}
                      open={props.opened.has(id)}
                      onToggle={() => props.toggleOpen(id)}
                      id={`timeline-command-${id}`}
                      href={`/components/${c().component_id}?tab=timeline&command=${id}`}
                    />
                  )}
                </Show>
              )}
            </For>
          </ol>
        )}
      </Show>
    </div>
  );
}

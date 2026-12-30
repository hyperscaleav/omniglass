import { For, Match, Show, Switch, createEffect, createMemo, createSignal, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useSearchParams } from "@solidjs/router";
import { useNavigate } from "../lib/base";
import FlatTable, { type FlatColumn } from "./FlatTable";
import UpstreamLink from "./UpstreamLink";
import { upstreamOf } from "../lib/relationships";
import { TrendCell, TrendHeader } from "./TelemetryTrend";
import InfoTip from "./InfoTip";
import Eyebrow from "./Eyebrow";
import { KindIcon, Observed, ValueCell } from "./TelemetryValue";
import ValueDrawer from "./ValueDrawer";
import Menu, { type MenuGroupDef } from "./ui/Menu";
import Popover from "./ui/Popover";
import SegmentedControl from "./ui/SegmentedControl";
import Tooltip from "./ui/Tooltip";
import { ChevronRight, MoreHorizontal, Search } from "./icons";
import { can, canFleet, useMe } from "../lib/auth";
import { CursorProvider } from "../lib/cursor";
import { useRead } from "../lib/read";
import { propertiesQuery } from "../lib/properties";
import { declaredValues, valueColorIndex } from "../lib/state_palette";
import { itemTrend, keyTrend, telemetryTrendsLive, trendKeys, trendsArgs, trendReadout, type RowTrend } from "../lib/telemetry_trends";
import { rangePhrase, type TimeRange } from "../lib/time_range";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { confirmAction } from "../lib/confirm";
import { effectiveMetricsQuery } from "../lib/component_metrics";
import { effectivePropertiesQuery } from "../lib/component_properties";
import { systemMetricsLive } from "../lib/system_metrics";
import { systemPropertiesLive } from "../lib/owner_properties";
import { componentInstancesQuery } from "../lib/component_instances";
import { instanceName, type ProbeRow } from "../lib/component_leaf";
import { glanceIntervals, type Glance } from "../lib/glance";
import { driversQuery } from "../lib/drivers";
import { nounWords, removeWords, type InstanceGroup } from "../lib/instance_groups";
import { alarmOnThisHref } from "../lib/rule_form";
import { calcRuleHref } from "../lib/calc_rules";
import { CalcRuleLink, ruleHref } from "./RuleLink";
import type { DetailHost } from "../lib/tabstate";
import {
  DEFAULT_GROUP,
  driverIntervals,
  filterItems,
  instanceLabel,
  glanceEntries,
  listEntries,
  parseGroup,
  parseKind,
  staleness,
  telemetryItems,
  type GroupBy,
  type KeyRow,
  type KindFilter,
  type TelemetryEntry,
  type TelemetryItem,
} from "../lib/telemetry";
import { displayUnit, formatValue, valueWords } from "../lib/value_format";
import { addressOf, parseValueAddress, resolveAddress, valueAddress, type DrawerTarget, type ValueAddress } from "../lib/value_drawer";
import { createSizeWatch } from "../lib/size_watch";
import LoadFailed from "./LoadFailed";

// TelemetryTab (#3093, the #3061 design): every value a component holds in
// one quiet list on FlatTable, grouped by key (the default), instance, kind or
// not at all, with a kind filter and a text filter; the page keeps all three
// in its address, a blade in its own state. A row reads kind, name and unit,
// the current value, and when collection last observed it; freshness shows
// only by exception (a stale age, a default tag), each marker after its
// value. A key with instances shows them as one line of chips fading off,
// every one a hover or an Enter away in a popover. Each row's ⋯ menu offers
// what the viewer may do with the value: its Source, its History, a rule on
// it, and Remove on a missing instance.
//
// Trend (#3094) takes the spare width: each value over the page's range, on
// one cursor shared by every row (components/TelemetryTrend). The Value
// column always reads the current value; the hovered row's readout reads the
// cursor's instant.
//
// Clicking a row, or its menu's History, opens the value's drawer (#3095,
// components/ValueDrawer), addressed by ?value=key or ?value=key:instance (a
// blade's in its own state). Closing it closes the dialog first, then clears
// the address, and the focus lands back on the row's ⋯.

const telemetryHint = (system: boolean) =>
  `Every value this ${system ? "system" : "component"} holds now: a property (a state it is in) or a metric (a measurement), with when collection last observed it and its trend over the page's range. Point at any trend to read every row at that instant. A key read from a table lists its instances inline, and its trend runs across all of them; open it for a row each, or point at the chips to see every one. A calculated value shows when its rule last worked it out. A stale age means collection has not seen the value for three of its polls, or the calc rule behind it has a problem; a default tag means the contract's default stands in for a value the ${system ? "system" : "component"} never reported. Each row's menu says where the value came from, opens its history${system ? "" : ", or starts a rule on it"}.`;

const glanceHint = (system: boolean) =>
  `The values worth seeing first: each value whose driver stars its key, the driver that read it (a value a platform fans out to this ${system ? "system" : "component"} counts its platform driver's stars), each as its Telemetry row (its value, when collection last observed it, and its trend over the page's range). The driver decides them, so a change to its stars changes every page it reads for.`;

const first = (v: string | string[] | undefined) => (Array.isArray(v) ? v[0] : v);

// The list's state: the page's address (?group=, ?kind=, ?q=, and the open
// drawer's ?value=), the default
// carrying no param; a blade's own signals, so a blade never rewrites the
// page's address.
function createListState(host: DetailHost) {
  if (host === "page") {
    const [search, setSearch] = useSearchParams();
    return {
      group: () => parseGroup(first(search.group)),
      setGroup: (g: GroupBy) => setSearch({ group: g === DEFAULT_GROUP ? undefined : g }),
      kind: () => parseKind(first(search.kind)),
      setKind: (k: KindFilter) => setSearch({ kind: k === "all" ? undefined : k }),
      text: () => first(search.q) ?? "",
      setText: (t: string) => setSearch({ q: t || undefined }, { replace: true }),
      value: () => first(search.value),
      setValue: (v: string | undefined) => setSearch({ value: v }),
    };
  }
  const [group, setGroup] = createSignal<GroupBy>(DEFAULT_GROUP);
  const [kind, setKind] = createSignal<KindFilter>("all");
  const [text, setText] = createSignal("");
  const [value, setValue] = createSignal<string>();
  return { group, setGroup, kind, setKind, text, setText, value, setValue };
}

export type TelemetryTabProps = {
  // Whose values the list holds (#3097): a component's (the default) or a
  // system's own. A system has no instances, probes or drivers of its own, and
  // an alarm needs a component, so its rows offer no "Alarm on this".
  owner?: "components" | "systems";
  // The component's address (its name), which the reads key on.
  id: string;
  componentId: string;
  host: DetailHost;
  probes: ProbeRow[];
  // The read the probes come from, while it is out or lost: without it the
  // list is short, and so would a count be.
  probesPending?: boolean;
  probesError?: unknown;
  onRetryProbes?: () => void;
  // The ids of the drivers its endpoints run: each key's poll interval comes from them.
  drivers: string[];
  // Who reports the instances, as the remove's confirm says it ("the PDU").
  reporter: string;
  canRemove: boolean;
  onRemove: (instance: string, reads: { endpoint: string; poll: string }[]) => Promise<unknown>;
  // The value drawer's Show on Timeline: the page's Timeline tab. A host with
  // no Timeline to show (a member's card in a blade) leaves it out.
  onTimeline?: () => void;
  // The page's time range, which the trends draw over.
  range: TimeRange;
  // At a glance (#3162, #3069): the owner's glance view (its starred keys in
  // order and the rows holding them), shown as a card on Overview with no
  // toolbar and no reads of its own; its drawer keeps its own state, never the
  // page's address, so several sections on one page never open each other's.
  glance?: Glance;
  // The card's eyebrow (a system's member card names the member), and its
  // right end (where that card opens the member).
  glanceLabel?: string;
  glanceRight?: JSX.Element;
  // The card takes no eyebrow of its own (#4050).
  glanceUntitled?: boolean;
  // A card hosted off its own component's page (a system's member card)
  // follows the host's topic for its trends instead of its own, so a page of
  // many cards stays one topic on the stream, under the watch's topic cap.
  glanceFollow?: { topic: string };
};

export default function TelemetryTab(props: TelemetryTabProps): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  const state = createListState(props.glance ? "blade" : props.host);
  // A component's reads share their query keys with the detail body around
  // it, which polls them, so the tab adds no poll of its own. Nothing around
  // a system's list keeps its reads fresh, so on a system they follow the
  // system's topic on the tab's stream, as its trends do (never a timer).
  const ofSystem = () => props.owner === "systems";
  // At a glance reads nothing itself: its host reads the glance view.
  const own = () => !props.glance;
  const sysProps = useRead(systemPropertiesLive, () => ofSystem() && own() && ([props.id] as const));
  const compProps = useRead(effectivePropertiesQuery, () => !ofSystem() && own() && ([props.id] as const));
  const sysMetrics = useRead(systemMetricsLive, () => ofSystem() && own() && ([props.id] as const));
  const compMetrics = useRead(effectiveMetricsQuery, () => !ofSystem() && own() && ([props.id] as const));
  const propsQ = () => (ofSystem() ? sysProps : compProps);
  const metricsQ = () => (ofSystem() ? sysMetrics : compMetrics);
  const instancesQ = useRead(componentInstancesQuery, () => !ofSystem() && own() && ([props.id, undefined] as const));
  const driversQ = useRead(driversQuery, () => own() && props.drivers.length > 0 && can(me.data, "driver", "read") && ([] as const), { staleTime: 60_000 });
  const intervals = createMemo(() => (props.glance ? glanceIntervals(props.glance) : driverIntervals(driversQ.data ?? [], props.drivers)));
  const items = createMemo(() =>
    props.glance
      ? telemetryItems({ properties: props.glance.properties, metrics: props.glance.metrics, instances: props.glance.instances, probes: [], intervals: intervals() })
      : telemetryItems({ properties: propsQ().data ?? [], metrics: metricsQ().data ?? [], instances: instancesQ.data ?? [], probes: props.probes, intervals: intervals() }),
  );
  const glanceKeys = createMemo(() => (props.glance?.keys ?? []).map((k) => k.key));
  const shown = createMemo(() => filterItems(items(), state.kind(), state.text()));
  const [expanded, setExpanded] = createSignal<ReadonlySet<string>>(new Set());
  const toggle = (key: string) =>
    setExpanded((s) => {
      const n = new Set(s);
      if (n.has(key)) n.delete(key);
      else n.add(key);
      return n;
    });
  const entries = createMemo(() => (props.glance ? glanceEntries(items(), glanceKeys(), expanded()) : listEntries(shown(), state.group(), expanded(), ofSystem() ? "This system" : "This component")));
  // A key row's active instance: the chip chosen in its popover, which the
  // row's ⋯ menu then acts on, until the menu closes.
  const [active, setActive] = createSignal<Record<string, TelemetryItem | undefined>>({});
  const setActiveFor = (key: string, x: TelemetryItem | undefined) => setActive((a) => ({ ...a, [key]: x }));
  // The first of the value reads that failed with nothing to show. What did
  // load is listed, but a count of it would be short (#4398).
  const reads = () => [propsQ(), metricsQ(), ...(ofSystem() ? [] : [instancesQ])];
  const lost = () => reads().filter((q) => q.error && q.data === undefined);
  const failed = () => (props.glance ? undefined : (lost()[0]?.error ?? props.probesError ?? undefined));
  const pending = () => !props.glance && (reads().some((q) => q.isPending) || !!props.probesPending);
  const retry = () => {
    for (const q of lost()) void q.refetch();
    if (props.probesError) props.onRetryProbes?.();
  };

  // The trends (#3094): every key the list holds over the page's range, in
  // one views run that follows the component's topic on the tab's stream
  // (never a timer). It reads through the views binding, so a viewer
  // without view:read sees no Trend column.
  const canTrend = () => can(me.data, "view", "read");
  // At a glance trends only the keys it lists.
  const trended = createMemo(() => (props.glance ? items().filter((x) => !x.probe && glanceKeys().includes(x.key)) : items()));
  const keys = createMemo(() => trendKeys(trended()), { equals: (a, b) => JSON.stringify(a) === JSON.stringify(b) });
  const trendsQ = useRead(
    telemetryTrendsLive,
    () =>
      canTrend() &&
      keys().metrics.length + keys().properties.length > 0 &&
      trendsArgs(props.id, keys().metrics, keys().properties, props.range, props.owner, props.glanceFollow?.topic ?? ""),
  );
  // A value's colour is its place in the catalog's declared values, so it
  // keeps one colour in every row, view and range.
  const typesQ = useRead(propertiesQuery, () => can(me.data, "property", "read") && ([] as const), { staleTime: 300_000 });
  const declared = createMemo(() => declaredValues(typesQ.data ?? []));
  const colorOf = (key: string, value: string, seen: readonly string[]) => valueColorIndex(declared().get(key), value, seen, key);
  const trendOf = (e: TelemetryEntry): RowTrend | undefined => (e.kind === "key" ? keyTrend(trendsQ.data, e.row) : e.kind === "item" ? itemTrend(trendsQ.data, e.item) : undefined);
  const trendWindow = () => trendsQ.data && { from: trendsQ.data.from, to: trendsQ.data.to, stepMs: trendsQ.data.stepMs };

  // The value drawer (#3095): its address, the value it names (none while
  // the reads load, or for a value this list does not hold), and whether its
  // dialog is open. The drawer is kept by its row's id, never by the row
  // object a poll rebuilds, so its range, toggle and cursor survive a poll
  // and a move between the key and one of its instances.
  const address = createMemo(() => parseValueAddress(state.value()));
  const drawerTarget = createMemo<DrawerTarget | undefined>((prev) => {
    const a = address();
    if (!a) return undefined;
    return resolveAddress(items(), a) ?? (pending() ? prev : undefined);
  });
  const [drawerOpen, setDrawerOpen] = createSignal(true);
  createEffect(() => state.value(), (v) => { if (v) setDrawerOpen(true); });
  // A row's ⋯ is where the focus returns: it takes it before the drawer
  // opens (the dialog restores whatever had it), and again on close when
  // nothing had it (a drawer a link opened).
  const rowMenu = (a: ValueAddress) =>
    document.querySelector<HTMLElement>(`[data-value="${CSS.escape(valueAddress(a))}"] [data-testid=row-menu]`) ??
    document.querySelector<HTMLElement>(`[data-value="${CSS.escape(a.key)}"] [data-testid=row-menu]`);
  const openValue = (a: ValueAddress, opener?: HTMLElement | null) => {
    (opener ?? rowMenu(a))?.focus();
    state.setValue(valueAddress(a));
  };
  const closeDrawer = (after?: () => void) => {
    const a = address();
    setDrawerOpen(false);
    setTimeout(() => {
      state.setValue(undefined);
      // Nothing had it, or it is still in the closing drawer (a busy machine
      // can run this before the drawer is gone): the row takes it.
      const at = document.activeElement;
      if (a && (!at || at === document.body || at.closest("[role=dialog]"))) rowMenu(a)?.focus();
      after?.();
    }, 0);
  };
  const onRowClick = (e: TelemetryEntry, ev: MouseEvent) => {
    if (e.kind === "group") return;
    // A control of the row's own (its ⋯, its chips, its expand) keeps its click.
    if ((ev.target as Element | null)?.closest("button, a, input, [role=menuitem]")) return;
    const a = e.kind === "item" ? addressOf(e.item) : e.row.probe && e.row.own ? addressOf(e.row.own) : { key: e.row.key };
    openValue(a, (ev.currentTarget as HTMLElement).querySelector<HTMLElement>("[data-testid=row-menu]"));
  };

  const ctx: RowCtx = {
    now,
    componentId: () => props.componentId,
    canAlarm: () => !ofSystem() && canFleet(me.data, "rule", "create"),
    canRemove: () => props.canRemove,
    onHistory: (a, opener) => openValue(a, opener),
    remove: (g, instance) => {
      const w = removeWords(g.noun, instanceName(instance), props.reporter);
      void confirmAction({ title: w.title, body: w.body, confirmLabel: w.confirm, tone: "danger", run: () => props.onRemove(instance, g.reads) });
    },
  };

  // Cells are drawn once per kept row (cellAt) and read the newest entry
  // through their accessor: a poll every five seconds must not close an open
  // chip popover or menu, or drop the focus inside one.
  const calcRule = (e: TelemetryEntry) => {
    const o = props.glance ? undefined : entryItem(e)?.origin;
    return o?.kind === "calculated" && o.rule && o.rule_id ? { name: o.rule, id: o.rule_id } : undefined;
  };
  const sourced = createMemo(() => entries().some((e) => !!upstreamOf(entryItem(e)?.origin) || !!calcRule(e)));
  const columns = createMemo<FlatColumn<TelemetryEntry>[]>(() => [
    { key: "name", label: "Name", headClass: "min-w-56 whitespace-nowrap", cellClass: "whitespace-nowrap", cellAt: (e) => <NameCell entry={e} group={state.group()} open={(k) => expanded().has(k)} onToggle={toggle} /> },
    ...(state.group() === "none"
      ? [{ key: "instance", label: "Instance", headClass: "whitespace-nowrap", cellClass: "whitespace-nowrap font-data text-xs text-muted", cell: (e: TelemetryEntry) => (e.kind === "item" && instanceLabel(e.item)) || <span class="text-faint">-</span> }]
      : []),
    {
      key: "value",
      label: "Value",
      headClass: "w-44 whitespace-nowrap",
      cellAt: (e) => {
        const many = () => {
          const x = e();
          return x.kind === "key" && x.row.instances.length > 0 ? x.row : undefined;
        };
        return (
          <Show when={many()} fallback={<Show when={entryItem(e())}>{(it) => <div class="w-44 truncate"><ValueCell item={it()} /></div>}</Show>}>
            {(row) => <ChipStrip row={row()} now={now()} active={active()[row().key]} onActive={(x) => setActiveFor(row().key, x)} />}
          </Show>
        );
      },
    },
    { key: "observed", label: "Last observed", headClass: "whitespace-nowrap", cellClass: "whitespace-nowrap text-xs text-muted", cell: (e) => <Observed item={observedItem(e)} now={now()} /> },
    // Where a value came in from, when a managing component sent it (#3739):
    // "managed by" or "scheduled by" it; or the calc rule that works it out
    // (#4268; a card leaves that to the row's menu). Blank for the component's own polls,
    // and no column at all when every value is its own.
    ...(sourced()
      ? [{ key: "source", label: "Source", headClass: "whitespace-nowrap", cellClass: "whitespace-nowrap", cell: (e: TelemetryEntry) => <Show when={calcRule(e)} fallback={<UpstreamLink of={entryItem(e)?.origin} />}>{(r) => <CalcRuleLink name={r().name} id={r().id} link={can(me.data, "rule", "read")} />}</Show> }]
      : []),
    ...(canTrend()
      ? [
          {
            key: "trend",
            label: "Trend",
            head: () => <TrendHeader rangeText={rangePhrase(props.range)} />,
            headClass: "w-full min-w-24",
            cellClass: "w-full min-w-24 py-1",
            cellAt: (e: () => TelemetryEntry) => {
              const tr = () => trendOf(e());
              return (
                <TrendCell
                  trend={tr()}
                  window={trendWindow()}
                  label={entryLabel(e())}
                  colorOf={colorOf}
                  readout={(t) => (tr() ? trendReadout(tr()!, t, trendsQ.data?.stepMs ?? 60_000, (key) => (v) => colorOf(key, v, [])) : "")}
                />
              );
            },
          } satisfies FlatColumn<TelemetryEntry>,
        ]
      : []),
  ]);

  // The list and the value drawer, shared by the tab and the At a glance
  // section (#3162): one row, one menu, one drawer on both.
  const tableView = () => (
    <div class="overflow-x-auto">
      <CursorProvider>
      <FlatTable
        label={props.glance ? (props.glanceLabel ?? "At a glance") : "Telemetry"}
        class="w-full"
        columns={columns()}
        rows={entries()}
        rowKey={(e) => e.id}
        heading={(e) => (e.kind === "group" ? { label: e.label, level: e.level } : undefined)}
        rowProps={(e) => ({ "data-testid": rowTestId(e), "data-value": rowAddress(e) })}
        rowClass={(e) => (e.kind === "group" ? "" : "cursor-pointer hover:bg-base-200/40")}
        onRowClick={onRowClick}
        trailingLabel="Actions"
        trailingAt={(e) => {
          const key = () => {
            const x = e();
            return x.kind === "key" ? x.row.key : undefined;
          };
          return <RowActions entry={e()} ctx={ctx} active={key() ? active()[key()!] : undefined} onMenuClosed={() => key() && setActiveFor(key()!, undefined)} />;
        }}
        fallback={
          <tr>
            <td colspan={columns().length + 1} class="py-6 text-center text-faint">
              {pending() ? "Loading…" : failed() ? "" : "No value matches the filter."}
            </td>
          </tr>
        }
      />
      </CursorProvider>
    </div>
  );
  const drawerView = () => (
    <Show when={drawerTarget()?.row.id} keyed>
      {(_) => (
        <Show when={drawerTarget()}>
          {(t) => (
            <ValueDrawer
              target={t()}
              owner={props.owner ?? "components"}
              id={props.id}
              componentId={props.componentId}
              range={props.range}
              now={now()}
              colorOf={colorOf}
              canAlarm={ctx.canAlarm()}
              canViews={canTrend()}
              open={drawerOpen()}
              onClose={() => closeDrawer()}
              onFocus={(instance) => state.setValue(valueAddress({ key: t().row.key, instance }))}
              onTimeline={props.onTimeline ? () => closeDrawer(() => props.onTimeline!()) : undefined}
            />
          )}
        </Show>
      )}
    </Show>
  );

  // At a glance (#3162): the starred keys the owner holds, in star order, in
  // a card on Overview; absent while nothing starred is held.
  if (props.glance) {
    return (
      <Show when={entries().length > 0}>
        <section data-testid="at-a-glance" class="flex min-w-0 flex-col gap-1 rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
          <Show when={!props.glanceUntitled}>
            <Eyebrow label={props.glanceLabel ?? "At a glance"} hint={glanceHint(ofSystem())} right={props.glanceRight} />
          </Show>
          {tableView()}
          {drawerView()}
        </section>
      </Show>
    );
  }

  return (
    <section data-testid="telemetry-tab" data-group={state.group()} class="flex min-w-0 flex-col px-4 pt-1 pb-4 text-sm">
      <div data-testid="telemetry-toolbar" class="flex min-h-10 flex-wrap items-center gap-x-3 gap-y-1 py-1">
        <span class="inline-flex items-center gap-1.5">
          <span class="text-xs text-muted" aria-hidden="true">Group by</span>
          <InfoTip label="About telemetry" text={telemetryHint(ofSystem())} />
        </span>
        <SegmentedControl
          data-testid="group-by"
          size="xs"
          label="Group by"
          value={state.group()}
          onChange={(v) => state.setGroup(parseGroup(v))}
          options={[
            { value: "none", label: "None" },
            { value: "key", label: "Key" },
            { value: "instance", label: "Instance" },
            { value: "kind", label: "Kind" },
          ]}
        />
        <SegmentedControl
          data-testid="kind-filter"
          size="xs"
          label="Kind"
          value={state.kind()}
          onChange={(v) => state.setKind(parseKind(v))}
          options={[
            { value: "all", label: "All" },
            { value: "property", label: "Properties" },
            { value: "metric", label: "Metrics" },
          ]}
        />
        <label class="ml-auto flex h-8 w-56 items-center gap-1.5 rounded-field border border-[color-mix(in_oklch,var(--color-base-content)_14%,transparent)] bg-base-200 px-2.5 focus-within:border-primary/60">
          <span class="inline-flex text-faint" aria-hidden="true"><Search size={14} /></span>
          <input
            data-testid="text-filter"
            type="search"
            class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint"
            placeholder="filter by name or instance"
            aria-label="Filter values by name or instance"
            value={state.text()}
            onInput={(e) => state.setText(e.currentTarget.value)}
          />
        </label>
        <Show when={!failed() && !pending()}>
          <span data-testid="telemetry-count" class="text-xs text-faint">{shown().length} of {items().length} values</span>
        </Show>
      </div>
      <Show when={failed()}>
        <LoadFailed what="every value" error={failed()} onRetry={retry} />
      </Show>
      <Show
        when={!pending() && !failed() && items().length === 0}
        fallback={
          tableView()
        }
      >
        <p data-testid="telemetry-empty" class="py-6 text-center text-muted">
          Nothing collected yet: no property or metric has a value here. {ofSystem() ? "Once the system has a value of its own, it lands in this list." : "Once an endpoint is collecting from this component, its values land in this list."}
        </p>
      </Show>
      {drawerView()}
    </section>
  );
}

// ---- cells ------------------------------------------------------------------

// A row's name, as its trend's accessible name says it.
function entryLabel(e: TelemetryEntry): string {
  if (e.kind === "key") return e.row.label;
  if (e.kind === "item") return e.item.instance ? `${e.item.label}, ${instanceLabel(e.item)}` : e.item.label;
  return "";
}

export const entryItem = (e: TelemetryEntry): TelemetryItem | undefined => (e.kind === "item" ? e.item : e.kind === "key" ? (e.row.own ?? e.row.instances[0]) : undefined);

// A key row's Last observed is its newest value's.
export function observedItem(e: TelemetryEntry): TelemetryItem | undefined {
  if (e.kind !== "key") return entryItem(e);
  const all = [...(e.row.own ? [e.row.own] : []), ...e.row.instances];
  return [...all].sort((a, b) => (b.observed.at ?? "").localeCompare(a.observed.at ?? ""))[0];
}

// rowAddress is the value a row opens, where its ⋯ is found again on close.
function rowAddress(e: TelemetryEntry): string | undefined {
  if (e.kind === "item") return valueAddress(addressOf(e.item));
  if (e.kind === "key") return e.row.probe && e.row.own ? valueAddress(addressOf(e.row.own)) : e.row.key;
  return undefined;
}

function rowTestId(e: TelemetryEntry): string {
  if (e.kind === "group") return `group-head-${e.id}`;
  if (e.kind === "key") return `key-row-${e.row.id}`;
  const base = `${e.item.probe ? e.item.id : e.item.key}${e.item.instance ? `-${e.item.instance}` : ""}`;
  return e.variant === "sub" ? `sub-row-${base}` : `item-row-${base}`;
}

function NameLabel(p: { label: string; unit?: string; keyName: string }): JSX.Element {
  return (
    <>
      {/* The catalog key behind the label, on hover. */}
      <Show when={p.keyName !== p.label} fallback={<span>{p.label}</span>}>
        <Tooltip as="span" content={p.keyName}>{p.label}</Tooltip>
      </Show>
      <Show when={displayUnit(p.unit)}>{(u) => <span data-testid="name-unit" class="text-xs text-faint">{u()}</span>}</Show>
    </>
  );
}

export function NameCell(p: { entry: () => TelemetryEntry; group: GroupBy; open: (key: string) => boolean; onToggle: (key: string) => void }): JSX.Element {
  // An entry's id names its kind and variant, so a kept row's branch never
  // changes; its figures follow the newest entry.
  const keyRow = () => {
    const e = p.entry();
    return e.kind === "key" ? e.row : undefined;
  };
  const itemEntry = () => {
    const e = p.entry();
    return e.kind === "item" ? e : undefined;
  };
  return (
    <Show when={keyRow()} fallback={<Show when={itemEntry()}>{(e) => <ItemName entry={e()} group={p.group} />}</Show>}>
      {(r) => {
        const words = () => nounWords(r().group?.noun ?? "");
        const n = () => r().instances.length;
        const body = (
          <>
            <KindIcon lane={r().lane} probe={r().probe} />
            <NameLabel label={r().label} unit={r().unit} keyName={r().key} />
            <Show when={n() > 0}>
              <span data-testid="instance-tag" class="text-xs text-faint">{n()} {n() === 1 ? words().one : words().many}</span>
            </Show>
          </>
        );
        return (
          <Show when={n() > 0} fallback={<span class="inline-flex items-center gap-2 pl-5">{body}</span>}>
            <button
              type="button"
              data-testid="key-expand"
              class="inline-flex cursor-pointer items-center gap-2 text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
              aria-expanded={p.open(r().key) ? "true" : "false"}
              aria-label={`${p.open(r().key) ? "Collapse" : "Expand"} ${r().label}, ${n()} ${words().many}`}
              onClick={() => p.onToggle(r().key)}
            >
              <span class={`inline-flex w-3 text-faint transition-transform ${p.open(r().key) ? "rotate-90" : ""}`}><ChevronRight size={12} /></span>
              {body}
            </button>
          </Show>
        );
      }}
    </Show>
  );
}

function ItemName(p: { entry: Extract<TelemetryEntry, { kind: "item" }>; group: GroupBy }): JSX.Element {
  const it = () => p.entry.item;
  return (
    <Switch>
      <Match when={p.entry.variant === "sub"}>
        <span class="pl-14 font-data text-xs text-muted">{instanceLabel(it())}</span>
      </Match>
      <Match when={p.entry.variant === "folded"}>
        <span class="inline-flex items-center gap-2 pl-5">
          <KindIcon lane={it().lane} probe={it().probe} />
          <span data-testid="folded-name" class="inline-flex items-baseline gap-2">
            <span class="font-data text-xs">{p.entry.folded}</span>
            <span class="text-xs text-faint">{it().label}<Show when={displayUnit(it().unit)}> {displayUnit(it().unit)}</Show></span>
          </span>
        </span>
      </Match>
      <Match when={true}>
        <span class={["inline-flex items-center gap-2", { "pl-14": p.entry.variant === "indent", "pl-5": p.entry.variant !== "indent" }]}>
          <KindIcon lane={it().lane} probe={it().probe} />
          <NameLabel label={it().label} unit={it().unit} keyName={it().key} />
          {/* Grouped by kind, nothing else says which instance a row is. */}
          <Show when={p.group === "kind" && it().instance}>
            <span class="font-data text-xs text-faint">{instanceLabel(it())}</span>
          </Show>
        </span>
      </Match>
    </Switch>
  );
}

// ---- the chips --------------------------------------------------------------

const chipStale = (x: TelemetryItem, now: number) => x.presence === "missing" || !!staleness(x, now);

function ChipFace(p: { item: TelemetryItem; now: number; active: boolean }): JSX.Element {
  const f = () => formatValue(p.item.value, p.item.unit);
  return (
    <>
      <span class="font-data text-faint">{instanceName(p.item.instance)}</span>
      <span class={["font-data tabular-nums", { "opacity-50": p.item.presence === "missing" }]}>{f().text}<Show when={f().unit === "%"}>%</Show></span>
      <Show when={chipStale(p.item, p.now)}>
        <span aria-hidden="true" class={["inline-block size-1.5 self-center rounded-full", { "bg-base-content/30": p.item.presence === "missing", "bg-warning": p.item.presence !== "missing" }]} />
      </Show>
    </>
  );
}

const CHIP = "inline-flex flex-none items-baseline gap-1 rounded-field border px-1 py-px text-[11px] leading-4";

// The value cell of a key with instances: its chips on one line in the Value
// column's width, the last partly visible one faded out so the row reads as
// continuing. The strip is one tab stop, a Popover trigger: pointing at it or
// Enter opens a portalled panel of every instance as a real chip, the arrow
// keys move between them, and choosing one makes it the row's active
// instance, the one its ⋯ menu acts on. Escape returns to the strip.
export function ChipStrip(p: { row: KeyRow; now: number; active?: TelemetryItem; onActive: (x: TelemetryItem) => void }): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [overflow, setOverflow] = createSignal(false);
  // Opened by pointing, the focus stays put (the panel takes it, quietly):
  // no chip wears a focus ring the pointer did not ask for. Opened from the
  // keyboard, the chosen chip (else the first) takes it, for the arrows.
  let byPointer = false;
  let closeTimer: number | undefined;
  const hold = () => window.clearTimeout(closeTimer);
  const later = () => {
    hold();
    closeTimer = window.setTimeout(() => setOpen(false), 180);
  };
  onCleanup(hold);
  const check = (el: HTMLElement) => setOverflow(el.scrollWidth > el.clientWidth + 1);
  const watch = createSizeWatch((_e, el) => check(el));
  // Measure once on mount even with no ResizeObserver, then follow resizes.
  const measure = (el: HTMLElement) => {
    watch(el);
    queueMicrotask(() => check(el));
  };
  const words = () => nounWords(p.row.group?.noun ?? "");
  const move = (e: KeyboardEvent) => {
    const step: Record<string, number> = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 };
    if (!(e.key in step)) return;
    const chips = [...(e.currentTarget as HTMLElement).querySelectorAll<HTMLButtonElement>("button")];
    const i = chips.indexOf(document.activeElement as HTMLButtonElement);
    const next = chips[Math.max(0, Math.min(chips.length - 1, (i < 0 ? 0 : i) + step[e.key]))];
    if (next) {
      e.preventDefault();
      next.focus();
    }
  };
  const fade = "linear-gradient(to right, #000 calc(100% - 32px), transparent)";
  return (
    <Popover
      data-testid="chip-strip"
      class="block w-44 cursor-default rounded-field text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
      aria-label={`${p.row.label}: ${p.row.instances.length} ${words().many}; open to see each`}
      placement="bottom-start"
      open={open()}
      onOpenChange={setOpen}
      onMouseEnter={() => {
        hold();
        if (!open()) byPointer = true;
        setOpen(true);
      }}
      onKeyDown={() => (byPointer = false)}
      onMouseLeave={later}
      contentLabel={`${p.row.label}, every ${words().one}`}
      contentClass="z-50 w-[26rem] max-w-[calc(100vw-1rem)] rounded-box border border-base-300 bg-base-100 p-2 shadow-2xl focus:outline-none"
      initialFocus={(panel) => (byPointer ? panel : (panel.querySelector<HTMLElement>("[data-active=true]") ?? panel.querySelector<HTMLElement>("button")))}
      content={
        <div data-testid="chip-popover" class="flex flex-wrap gap-1" onMouseEnter={hold} onMouseLeave={later} onKeyDown={move}>
          <For each={p.row.instances}>
            {(x) => (
              <button
                type="button"
                data-testid={`chip-${x.instance}`}
                data-active={p.active?.id === x.id ? "true" : undefined}
                class={[`${CHIP} cursor-pointer focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60`, { "border-primary/60 bg-base-200 ring-1 ring-primary/40": p.active?.id === x.id, "border-base-300 hover:border-base-content/30": p.active?.id !== x.id }]}
                aria-pressed={p.active?.id === x.id ? "true" : "false"}
                aria-label={`${p.row.label}, ${instanceLabel(x)}: ${valueWords(x.value, x.unit)}${x.presence === "missing" ? ", missing" : staleness(x, p.now) ? ", stale" : ""}`}
                onClick={() => p.onActive(x)}
              >
                <ChipFace item={x} now={p.now} active={p.active?.id === x.id} />
              </button>
            )}
          </For>
        </div>
      }
    >
      <span
        ref={measure}
        data-testid="chips"
        data-overflow={overflow() ? "true" : "false"}
        class="flex gap-1 overflow-hidden whitespace-nowrap"
        style={overflow() ? { "mask-image": fade, "-webkit-mask-image": fade } : undefined}
      >
        <For each={p.row.instances}>
          {(x) => (
            <span data-testid={`chip-face-${x.instance}`} class={[CHIP, { "border-primary/60 bg-base-200 ring-1 ring-primary/40": p.active?.id === x.id, "border-base-300": p.active?.id !== x.id }]}>
              <ChipFace item={x} now={p.now} active={p.active?.id === x.id} />
            </span>
          )}
        </For>
      </span>
    </Popover>
  );
}

// ---- the ⋯ menu ------------------------------------------------------------

type RowCtx = {
  now: () => number;
  componentId: () => string;
  canAlarm: () => boolean;
  canRemove: () => boolean;
  onHistory: (a: ValueAddress, opener?: HTMLElement | null) => void;
  remove: (g: InstanceGroup, instance: string) => void;
};

// What the row's menu acts on: a value, or a key across its instances.
type Target = { key: string; label: string; instance?: string; item?: TelemetryItem; probe?: boolean };

function targetOf(e: TelemetryEntry, active?: TelemetryItem): Target | undefined {
  if (e.kind === "group") return undefined;
  if (e.kind === "item") return { key: e.item.key, label: e.item.label, instance: e.item.instance || undefined, item: e.item, probe: e.item.probe };
  const x = active ?? (e.row.instances.length ? undefined : e.row.own);
  return x ? { key: x.key, label: x.label, instance: x.instance || undefined, item: x, probe: x.probe } : { key: e.row.key, label: e.row.label, probe: e.row.probe };
}

// The menu's groups: Inspect (Source, the rule that wrote the value,
// History), Act (Alarm on this, Remove a missing instance). Only what this
// viewer may do is passed. A probe's result is a property like any other
// (icmp-reachable, tcp-open in the catalog), so it has every one: its Source
// is the outpost's own probe.
export function rowMenuGroups(t: Target, c: { canAlarm: boolean; canRemove: boolean; onHistory: () => void; onAlarm: () => void; onRemove: () => void; onRule: (href: string) => void }): MenuGroupDef[] {
  const origin = t.item?.origin;
  // A rule's output keeps the way to its rule (#2864): the calc rule or event
  // rule that wrote the value, by id so a rename leaves it working.
  const rule = origin?.rule && origin.rule_id && (origin.kind === "calculated" || origin.kind === "derived") ? origin : undefined;
  const missing = !!t.item && t.item.presence === "missing" && !!t.item.group;
  return [
    {
      label: "Inspect",
      items: [
        ...(origin ? [{ label: "Source", testid: "menu-source", detail: <span data-testid="menu-source-detail">{origin.summary}</span> }] : []),
        ...(rule ? [{ label: `${rule.kind === "calculated" ? "Calc rule" : "Event rule"} ${rule.rule}`, testid: "menu-rule", reads: true, onSelect: () => c.onRule(rule.kind === "calculated" ? calcRuleHref(rule.rule_id!) : ruleHref(rule.rule_id!)) }] : []),
        { label: "History", testid: "menu-history", reads: true, onSelect: c.onHistory },
      ],
    },
    {
      label: "Act",
      items: [
        ...(c.canAlarm ? [{ label: "Alarm on this", testid: "menu-alarm", onSelect: c.onAlarm }] : []),
        ...(missing && c.canRemove ? [{ label: removeWords(t.item!.group!.noun, instanceName(t.instance ?? ""), "").label, testid: "menu-remove", onSelect: c.onRemove }] : []),
      ],
    },
  ];
}

function RowActions(p: { entry: TelemetryEntry; ctx: RowCtx; active?: TelemetryItem; onMenuClosed: () => void }): JSX.Element {
  const navigate = useNavigate();
  const target = () => targetOf(p.entry, p.active);
  // The ⋯ itself: History hands it the focus before the drawer opens.
  let host: HTMLSpanElement | undefined;
  return (
    <Show when={target()}>
      {(t) => {
        const name = () => (t().instance ? `${t().label}, ${instanceName(t().instance!)}` : t().label);
        const groups = () =>
          rowMenuGroups(t(), {
            canAlarm: p.ctx.canAlarm(),
            canRemove: p.ctx.canRemove(),
            onHistory: () => p.ctx.onHistory(t().item ? addressOf(t().item!) : { key: t().key }, host?.querySelector<HTMLElement>("[data-testid=row-menu]")),
            onAlarm: () => navigate(alarmOnThisHref(t().key, p.ctx.componentId())),
            onRule: (href) => navigate(href),
            onRemove: () => t().item?.group && p.ctx.remove(t().item!.group!, t().instance ?? ""),
          });
        return (
          <Show when={groups().some((g) => g.items.length > 0)}>
            <span ref={host} class="contents">
            <Menu
              testid="row-menu"
              label={`Actions for ${name()}`}
              heading={name()}
              groups={groups()}
              onOpenChange={(v) => !v && p.onMenuClosed()}
              class="relative inline-flex size-6 cursor-pointer items-center justify-center rounded-field text-faint after:absolute after:-inset-y-2 after:-inset-x-1 after:content-[''] hover:bg-base-content/10 group-hover:text-base-content group-focus-within:text-base-content focus-visible:text-base-content focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60 data-[expanded]:bg-base-content/10 data-[expanded]:text-base-content"
            >
              <MoreHorizontal size={14} />
            </Menu>
            </span>
          </Show>
        );
      }}
    </Show>
  );
}

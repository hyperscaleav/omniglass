import { For, Show, createEffect, createMemo, createSignal, on } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useNavigate } from "@solidjs/router";
import Button from "./Button";
import Drawer from "./Drawer";
import DrawerPlot, { type PlotLane, type PlotLine } from "./DrawerPlot";
import TimeRangePicker from "./TimeRangePicker";
import { TrendCell, type ColorOf } from "./TelemetryTrend";
import { Observed, ValueCell } from "./TelemetryValue";
import SegmentedControl from "./ui/SegmentedControl";
import { ActivityIcon, ToggleIcon } from "./icons";
import { CursorProvider, createCursor } from "../lib/cursor";
import { fmtCount } from "../lib/format";
import { nounWords } from "../lib/instance_groups";
import { instanceName } from "../lib/component_leaf";
import { liveQuery } from "../lib/live";
import { alarmOnThisHref } from "../lib/rule_form";
import { metricSeriesRange, metricSeriesRefresh, type MetricPoint } from "../lib/series";
import { instanceLabel, spanWords, type TelemetryItem } from "../lib/telemetry";
import { trendReadout } from "../lib/telemetry_trends";
import { rangeKey, resolveRange, type TimeRange } from "../lib/time_range";
import { propertiesOver } from "../lib/timeline_reads";
import { propertyBands, type ValueSpan } from "../lib/timeline_lanes";
import { envelope } from "../lib/trends";
import { stateFill } from "../lib/state_palette";
import { displayUnit, valueWords } from "../lib/value_format";
import {
  HISTORY_PAGE,
  changeWords,
  heldTotals,
  historyTime,
  laneLabel,
  metricHistory,
  metricStats,
  pointsBy,
  propertyHistory,
  samplesAsBuckets,
  seriesOf,
  valueDrawerKey,
  type DrawerData,
  type DrawerTarget,
  type Pt,
} from "../lib/value_drawer";

// ValueDrawer (#3095, the #3061 design): one value, opened from its
// Telemetry row or its ⋯ menu's History, in the wide house Drawer. It is
// addressed by ?value=key (a key across its instances) or ?value=key:instance
// (one of them), and reads over a range of its own, the page's to start.
//
// Top to bottom: the value now (the drawer title carries its kind, name and
// unit), when collection last observed it and where it came from, what to do
// with it; its chart over the range on one cursor every chart here shares;
// for a key with instances, its instances; then its history, newest first,
// fifty rows a page. A metric with instances draws its range across them or
// each one's line; a property with instances draws a swimlane each. Pointing
// at an instance's line, lane or row highlights it everywhere in the drawer.

const STEP_MS = 1000;

export type ValueDrawerProps = {
  target: DrawerTarget;
  owner: "components" | "systems";
  id: string;
  componentId: string;
  // The page's range, which the drawer's own starts from.
  range: TimeRange;
  now: number;
  colorOf: ColorOf;
  canAlarm: boolean;
  // A property's changes read through the views read (view:read); a metric's
  // samples through the series route, which needs none of its own.
  canViews: boolean;
  open: boolean;
  onClose: () => void;
  // Focus the drawer on one instance, or (undefined) across them all.
  onFocus: (instance: string | undefined) => void;
  // Absent where the host has no Timeline to show.
  onTimeline?: () => void;
};

export default function ValueDrawer(p: ValueDrawerProps): JSX.Element {
  const navigate = useNavigate();
  // The page's range is where the drawer starts; it keeps its own after.
  const [range, setRange] = createSignal<TimeRange>(p.range);
  const row = () => p.target.row;
  const focus = () => p.target.focus;
  const metric = () => row().lane === "metric";
  const many = () => !focus() && row().instances.length > 0;
  const noun = () => nounWords(row().group?.noun ?? "");
  const kind = () => (p.owner === "systems" ? "system" : "component");

  // One read over the drawer's range, resolved when it runs (a preset slides
  // to now on each refetch), refreshed by the owner's topic on the stream.
  // A metric's range walks its pages once; a topic notice then reads only
  // what came after the newest sample held. A range change (another key) or
  // Retry (reload) walks the whole range again.
  let held: { key: string; samples: MetricPoint[] } | undefined;
  let reload = false;
  const q = liveQuery(() => ({
    queryKey: valueDrawerKey(p.owner, p.id, row().key, row().lane, range()),
    queryFn: async (): Promise<DrawerData> => {
      const now = Date.now();
      const w = resolveRange(range(), now);
      const to = Math.min(w.to, now);
      if (metric()) {
        const key = JSON.stringify(valueDrawerKey(p.owner, p.id, row().key, row().lane, range()));
        const prior = !reload && held?.key === key ? held.samples : [];
        reload = false;
        const samples = prior.length
          ? await metricSeriesRefresh(p.owner, p.id, row().key, prior, w.from, to)
          : await metricSeriesRange(p.owner, p.id, row().key, w.from, to);
        held = { key, samples };
        return { from: w.from, to, points: pointsBy(samples, w.from, to), spans: new Map<string, ValueSpan[]>() };
      }
      const series = await propertiesOver(p.owner, p.id, [row().key], w.from, to);
      const spans = new Map<string, ValueSpan[]>();
      for (const s of series) spans.set(s.instance ?? "", propertyBands(s.points ?? [], s.carried_in, { from: w.from, to }, now));
      return { from: w.from, to, points: new Map<string, Pt[]>(), spans };
    },
    topics: [`${kind()}:${p.id}`],
    enabled: metric() || p.canViews,
  }));
  const unreadable = () => !metric() && !p.canViews;
  const from = () => q.data?.from ?? resolveRange(range(), p.now).from;
  const to = () => q.data?.to ?? p.now;
  const points = () => q.data?.points ?? new Map<string, Pt[]>();
  const spans = () => q.data?.spans ?? new Map<string, ValueSpan[]>();

  // The focused value's series: its instance's, a probe's endpoint's, the
  // owner-level one, else the one observed last.
  const ownSeries = createMemo(() => {
    const f = focus();
    if (!f) return undefined;
    const newest = new Map<string, number>();
    if (metric()) for (const [k, v] of points()) newest.set(k, v.at(-1)?.t ?? 0);
    else for (const [k, v] of spans()) newest.set(k, v.at(-1)?.from ?? 0);
    return seriesOf(newest, f);
  });
  const ownPoints = () => points().get(ownSeries() ?? "") ?? [];
  const ownSpans = () => spans().get(ownSeries() ?? "") ?? [];

  // One cursor for every chart here, one highlighted instance.
  const cursor = createCursor();
  const [hl, setHl] = createSignal<string>();
  const [each, setEach] = createSignal(false);
  const [shown, setShown] = createSignal(HISTORY_PAGE);
  createEffect(on([() => rangeKey(range()), () => focus()?.id], () => setShown(HISTORY_PAGE), { defer: true }));

  const instances = () => row().instances.map((x) => x.instance);
  const lines = createMemo<PlotLine[]>(() => instances().map((i) => ({ id: i, label: instanceName(i), points: points().get(i) ?? [] })).filter((l) => l.points.length > 0));
  const env = createMemo(() => envelope(lines().map((l) => samplesAsBuckets(l.points)), STEP_MS));
  const lanes = createMemo<PlotLane[]>(() => instances().map((i) => ({ id: i, label: laneLabel(i, row().group?.noun ?? ""), spans: spans().get(i) ?? [] })));

  const legendSpans = () => (many() ? lanes().flatMap((l) => l.spans) : ownSpans());
  const order = (v: string) => p.colorOf(row().key, v, legendSpans().map((s) => s.value));
  const legend = createMemo(() => heldTotals(legendSpans(), order));
  const stats = createMemo(() => (many() ? undefined : metricStats(ownPoints())));

  const metricRows = createMemo(() => metricHistory(points(), many() ? undefined : (ownSeries() ?? "")).filter((r) => !many() || instances().includes(r.instance)));
  const propRows = createMemo(() => propertyHistory(spans(), many() ? undefined : (ownSeries() ?? ""), from()).filter((r) => !many() || instances().includes(r.instance)));
  const total = () => (metric() ? metricRows().length : propRows().length);
  const fmt = (v: unknown) => valueWords(v, row().unit);
  const dimRow = (instance: string) => !!hl() && hl() !== instance;

  const title = () => (focus()?.instance ? `${row().label}, ${instanceLabel(focus()!)}` : row().label);

  return (
    <Drawer
      open={p.open}
      onClose={p.onClose}
      wide
      title={
        <span class="inline-flex items-center gap-2">
          {/* A plain glyph, not the list's focusable kind icon: the dialog
              focuses its first focusable on open. */}
          <span class="inline-flex text-faint" aria-hidden="true">{metric() ? <ActivityIcon size={13} /> : <ToggleIcon size={13} />}</span>
          <span data-testid="value-drawer-title">{title()}</span>
          <Show when={displayUnit(row().unit)}>{(u) => <span data-testid="value-drawer-unit" class="text-xs font-normal text-faint">{u()}</span>}</Show>
        </span>
      }
    >
      <div data-testid="value-drawer" class="flex flex-col text-sm">
        {/* What it is now, where it came from, and what to do with it. */}
        <section class="flex flex-col gap-2">
          <div class="flex flex-wrap items-center gap-x-4 gap-y-1">
            <Show when={focus()} fallback={<span data-testid="drawer-count" class="text-xs text-muted">{row().instances.length} {row().instances.length === 1 ? noun().one : noun().many}</span>}>
              {(f) => (
                <>
                  <span data-testid="drawer-value"><ValueCell item={f()} /></span>
                  <span class="inline-flex items-center gap-1.5 text-xs text-muted">
                    Last observed <Observed item={f()} now={p.now} />
                  </span>
                </>
              )}
            </Show>
            <span class="ml-auto"><TimeRangePicker range={range()} onChange={setRange} /></span>
          </div>
          <Show when={focus()?.origin}>{(o) => <p data-testid="drawer-source" class="text-xs text-base-content/80">{o().summary}</p>}</Show>
          <div class="flex flex-wrap items-center gap-2">
            <Show when={focus()?.instance && row().instances.length > 0}>
              <Button size="xs" intent="quiet" onClick={() => p.onFocus(undefined)}>All {noun().many}</Button>
            </Show>
            <Show when={p.canAlarm && p.componentId}>
              <Button size="xs" intent="quiet" onClick={() => navigate(alarmOnThisHref(row().key, p.componentId))}>Alarm on this</Button>
            </Show>
            <Show when={p.onTimeline}>
              {(go) => <Button size="xs" intent="quiet" onClick={go()}>Show on Timeline</Button>}
            </Show>
            <Show when={many() && metric()}>
              <SegmentedControl
                data-testid="drawer-each"
                class="ml-auto inline-flex items-center gap-2"
                size="xs"
                label="Show"
                value={each() ? "each" : "range"}
                onChange={(v) => setEach(v === "each")}
                options={[
                  { value: "range", label: "Range" },
                  { value: "each", label: "Each" },
                ]}
              />
            </Show>
          </div>
        </section>

        {/* The chart: 20px under the actions, its legend 12px under its axis. */}
        <section data-testid="drawer-chart" class="mt-5 flex flex-col">
          <Show when={!unreadable()} fallback={<p data-testid="drawer-no-views" class="text-xs text-muted">A property's changes read through the views read, which needs view:read; its value now is above.</p>}>
          <Show when={!q.isError} fallback={
            <div role="alert" class="alert alert-error alert-soft flex items-center justify-between gap-2 py-1 text-xs">
              <span>The history did not load.</span>
              <Button size="xs" intent="quiet" onClick={() => { reload = true; void q.refetch(); }}>Retry</Button>
            </div>
          }>
            <Show when={metric()}>
              <Show when={q.isPending || (many() ? lines().length > 0 : ownPoints().length > 0)} fallback={<p data-testid="drawer-empty" class="text-xs text-faint">No samples in this range.</p>}>
                <DrawerPlot
                  mode="lines"
                  label={title()}
                  from={from()}
                  to={to()}
                  cursor={cursor}
                  unit={row().unit}
                  lines={many() ? (each() ? lines() : []) : [{ id: ownSeries() ?? "", label: title(), points: ownPoints() }]}
                  envelope={many() && !each() ? env() : undefined}
                  highlight={hl()}
                  onHighlight={setHl}
                />
                <Show when={stats()}>
                  {(st) => <p data-testid="drawer-stats" class="mt-3 text-xs text-muted">min {fmt(st().min)} · avg {fmt(st().avg)} · max {fmt(st().max)} · {fmtCount(st().n)} samples</p>}
                </Show>
                <Show when={many()}>
                  <p data-testid="drawer-mode" class="mt-3 text-xs text-muted">{each() ? `Each ${noun().one}'s line` : `The median, over the lowest to the highest ${noun().one}`}</p>
                </Show>
              </Show>
            </Show>
            <Show when={!metric()}>
              <DrawerPlot
                mode={many() ? "lanes" : "strip"}
                label={title()}
                from={from()}
                to={to()}
                cursor={cursor}
                colorKey={row().key}
                colorOf={p.colorOf}
                lanes={many() ? lanes() : [{ id: ownSeries() ?? "", label: title(), spans: ownSpans() }]}
                highlight={hl()}
                onHighlight={setHl}
              />
              <ul data-testid="drawer-legend" class="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-xs">
                <For each={legend()} fallback={<li class="text-faint">{q.isPending ? "Loading…" : "Nothing recorded in this range."}</li>}>
                  {([v, ms]) => (
                    <li class="inline-flex items-center gap-1.5">
                      <span aria-hidden="true" class="inline-block size-2 rounded-sm" style={{ background: stateFill(order(v)) }} />
                      <span class="font-data">{v}</span>
                      <span class="text-faint">{spanWords(ms)}{many() ? " in all" : ""}</span>
                    </li>
                  )}
                </For>
              </ul>
            </Show>
          </Show>
          </Show>
        </section>

        {/* A key with instances: its instances first; choosing one focuses the drawer on it. */}
        <Show when={many()}>
          <section class="mt-4 flex flex-col gap-1">
            <h3 class="eyebrow">{noun().titleMany}</h3>
            <table data-testid="drawer-instances" class="table table-sm">
              <thead>
                <tr class="text-[11px] text-faint">
                  <th class="font-normal">{noun().title}</th>
                  <th class="font-normal">Value</th>
                  <th class="font-normal">Last observed</th>
                  <Show when={metric()}><th class="w-1/3 font-normal">Trend</th></Show>
                </tr>
              </thead>
              <tbody>
                <CursorProvider cursor={cursor}>
                  <For each={row().instances}>
                    {(x) => <InstanceRow item={x} metric={metric()} points={points().get(x.instance) ?? []} window={{ from: from(), to: to(), stepMs: STEP_MS }} now={p.now} colorOf={p.colorOf} hl={hl()} onHighlight={setHl} onFocus={() => p.onFocus(x.instance)} />}
                  </For>
                </CursorProvider>
              </tbody>
            </table>
          </section>
        </Show>

        {/* History, newest first, fifty a page. */}
        <Show when={!unreadable()}>
        <section class="mt-4 flex flex-col gap-1">
          <h3 class="eyebrow">History</h3>
          <table data-testid="drawer-history" class="table table-sm">
            <thead>
              <tr class="text-[11px] text-faint">
                <th class="font-normal">Time</th>
                <Show when={many()}><th class="font-normal">{noun().title}</th></Show>
                <Show when={metric()} fallback={<><th class="font-normal">From</th><th class="font-normal">To</th><th class="font-normal">Held for</th></>}>
                  <th class="font-normal">Value</th>
                  <th class="font-normal">Change</th>
                </Show>
              </tr>
            </thead>
            <tbody>
              <Show when={metric()} fallback={
                <For each={propRows().slice(0, shown())} fallback={<EmptyRow cols={many() ? 5 : 4} pending={q.isPending} />}>
                  {(r) => (
                    <tr data-testid="history-row" class={["transition-opacity", { "opacity-40": dimRow(r.instance) }]}>
                      {/* A stretch carried in from before the range is no change. */}
                      <td class="text-xs text-muted">{r.carried ? <span class="text-faint">range start</span> : historyTime(r.t, p.now)}</td>
                      <Show when={many()}><td class="font-data text-xs">{instanceName(r.instance)}</td></Show>
                      <td class="font-data text-xs text-muted">{r.from ?? "-"}</td>
                      <td class="font-data text-xs">{r.to}</td>
                      <td class="text-xs text-muted">{spanWords(r.heldMs)}</td>
                    </tr>
                  )}
                </For>
              }>
                <For each={metricRows().slice(0, shown())} fallback={<EmptyRow cols={many() ? 4 : 3} pending={q.isPending} />}>
                  {(r) => (
                    <tr data-testid="history-row" class={["transition-opacity", { "opacity-40": dimRow(r.instance) }]}>
                      <td class="text-xs text-muted">{historyTime(r.t, p.now)}</td>
                      <Show when={many()}><td class="font-data text-xs">{instanceName(r.instance)}</td></Show>
                      <td class="font-data text-xs">{fmt(r.value)}</td>
                      <td class="font-data text-xs text-muted">{changeWords(r.value, r.prev, row().unit)}</td>
                    </tr>
                  )}
                </For>
              </Show>
            </tbody>
          </table>
          <Show when={total() > shown()}>
            <span>
              <Button size="xs" intent="quiet" onClick={() => setShown(shown() + HISTORY_PAGE)}>
                Show {Math.min(HISTORY_PAGE, total() - shown())} more of {fmtCount(total())}
              </Button>
            </span>
          </Show>
        </section>
        </Show>
      </div>
    </Drawer>
  );
}

function EmptyRow(p: { cols: number; pending: boolean }): JSX.Element {
  return (
    <tr>
      <td colspan={p.cols} class="py-3 text-center text-xs text-faint">{p.pending ? "Loading…" : "Nothing recorded in this range."}</td>
    </tr>
  );
}

// An instance in the drawer's instance table: its name (a button that
// focuses the drawer on it), its value, when it was last observed, and for a
// metric its line on the drawer's cursor. Pointing at it highlights it.
function InstanceRow(p: {
  item: TelemetryItem;
  metric: boolean;
  points: Pt[];
  window: { from: number; to: number; stepMs: number };
  now: number;
  colorOf: ColorOf;
  hl?: string;
  onHighlight: (id: string | undefined) => void;
  onFocus: () => void;
}): JSX.Element {
  const trend = () => (p.points.length ? { kind: "spark" as const, buckets: samplesAsBuckets(p.points), unit: p.item.unit } : undefined);
  return (
    <tr
      data-testid={`drawer-instance-${p.item.instance}`}
      data-dim={p.hl && p.hl !== p.item.instance ? "true" : "false"}
      class={["transition-opacity", { "bg-base-200/60": p.hl === p.item.instance, "opacity-40": !!p.hl && p.hl !== p.item.instance }]}
     
      onMouseEnter={() => p.onHighlight(p.item.instance)}
      onMouseLeave={() => p.onHighlight(undefined)}
      onFocusIn={() => p.onHighlight(p.item.instance)}
      onFocusOut={() => p.onHighlight(undefined)}
    >
      <td>
        <button type="button" class="cursor-pointer font-data text-xs hover:underline focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60" aria-label={`Open ${instanceLabel(p.item)}`} onClick={p.onFocus}>
          {instanceName(p.item.instance)}
        </button>
      </td>
      <td><ValueCell item={p.item} /></td>
      <td class="text-xs text-muted"><Observed item={p.item} now={p.now} /></td>
      <Show when={p.metric}>
        <td class="py-1">
          <TrendCell trend={trend()} window={p.window} label={instanceLabel(p.item)} colorOf={p.colorOf} readout={(t) => (trend() ? trendReadout(trend()!, t, p.window.stepMs) : "")} />
        </td>
      </Show>
    </tr>
  );
}

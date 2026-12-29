// The timeline widget (#1832): metric lines, property bands and event markers
// on one time axis. It draws its own binding, then the overlays its options
// name, over the same entities and range. Each layer is the same widget shell
// and fold the other widgets use, drawn with the overlay timeline's marks
// (#2425), and all of them share one cursor. Behind a marker are the events'
// own rows.
import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import KeyedFor from "../KeyedFor";
import OccurrenceRow from "../OccurrenceRow";
import { LaneMarkers, LaneSpans } from "../TimelineLanes";
import type { ViewBinding, ViewHub } from "../../lib/binding";
import { nearestByTime } from "../../lib/chart";
import { CursorProvider, useCursor } from "../../lib/cursor";
import { fmtClock, fmtDay, fmtTime } from "../../lib/format";
import type { Occurrence } from "../../lib/occurrence";
import { feedView, foldFeed, initFeed, type FeedState, type FeedViewModel } from "../../lib/occurrence_feed";
import type { MetricViewModel } from "../../lib/metric_series";
import type { PropertyViewModel } from "../../lib/property_series";
import { createSizeWatch } from "../../lib/size_watch";
import { stateFill } from "../../lib/state_palette";
import { rangeMs, sampleReach, timelineLayers } from "../../lib/timeline_layers";
import { clusterMarkers, cursorStep, markersInRange, metricLine, spanAt, valueSpanTip, xOf, type TimeWindow } from "../../lib/timeline_lanes";
import type { TimelineOptions } from "../../lib/widget_options";
import MetricWidget, { type MetricWords } from "./MetricWidget";
import PropertyWidget, { type PropertyWords } from "./PropertyWidget";
import ViewWidget, { type WidgetProps } from "./ViewWidget";

const WIDTH = 640;
const METRIC_H = 36;
const CLUSTER_GAP_PX = 18;

type Axis = { win: () => TimeWindow; reached: (now: number) => void };

export default function TimelineWidget(props: WidgetProps<TimelineOptions>): JSX.Element {
  const layers = createMemo(() => timelineLayers(props.binding, props.options.overlays, Date.now()));
  // The one axis ends at the latest instant any layer has reached.
  const [now, setNow] = createSignal(0);
  const axis: Axis = {
    win: () => {
      const end = now() || Date.now();
      return { from: end - rangeMs(props.binding, end), to: end };
    },
    reached: (t) => setNow((p) => Math.max(p, t)),
  };
  return (
    <CursorProvider>
      <div class="flex h-full min-h-0 w-full min-w-0 flex-col gap-2 overflow-auto">
        {/* Above the lanes: a list opened under one would split the axis from them. */}
        <Show when={now()}>
          <Ticks win={axis.win()} />
        </Show>
        <For each={layers()}>{(layer) => <Layer binding={layer} hub={props.hub} axis={axis} />}</For>
      </div>
    </CursorProvider>
  );
}

function Layer(props: { binding: ViewBinding; hub?: ViewHub; axis: Axis }): JSX.Element {
  const kind = props.binding.primitive;
  if (kind === "metric") {
    return (
      <MetricWidget binding={props.binding} hub={props.hub} stacked>
        {(view, words) => <MetricLanes view={view()} words={words} axis={props.axis} />}
      </MetricWidget>
    );
  }
  if (kind === "property") {
    return (
      <PropertyWidget binding={props.binding} hub={props.hub} stacked>
        {(view, words) => <PropertyLanes view={view()} words={words} axis={props.axis} />}
      </PropertyWidget>
    );
  }
  return (
    <ViewWidget<FeedState, FeedViewModel>
      primitive="event"
      binding={props.binding}
      hub={props.hub}
      stacked
      init={(r, at) => initFeed(props.binding, r, at)}
      fold={(s, t, clock) => foldFeed(props.binding, s, t, clock)}
      view={(s, clock) => feedView(props.binding, s, clock)}
    >
      {(view) => <EventLane view={view()} axis={props.axis} />}
    </ViewWidget>
  );
}

function reach(view: () => { now: number }, axis: Axis) {
  createEffect(
    () => view().now,
    (t) => {
      axis.reached(t);
    },
  );
}

// A lane: its name, its value at the cursor (else its latest), and its plot,
// measured so it draws at 1:1.
function Lane(props: {
  primitive: ViewBinding["primitive"];
  name: string;
  value: (at: number | undefined) => string;
  height: number;
  axis: Axis;
  children: (x: (t: number) => number, width: () => number) => JSX.Element;
}): JSX.Element {
  const cursor = useCursor();
  const [width, setWidth] = createSignal(WIDTH);
  const measure = createSizeWatch((e) => setWidth(Math.max(Math.round(e.contentRect.width), 120)));
  const x = (t: number) => xOf(t, props.axis.win(), { width: width(), padLeft: 0, padRight: 0 });
  const at = () => {
    const t = cursor.at();
    const w = props.axis.win();
    return t === undefined || t < w.from || t > w.to ? undefined : t;
  };
  const onMove = (e: MouseEvent & { currentTarget: Element }) => {
    const r = e.currentTarget.getBoundingClientRect();
    if (r.width <= 0) return;
    const w = props.axis.win();
    cursor.set(w.from + Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1) * (w.to - w.from));
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") return cursor.set(undefined);
    const dir = e.key === "ArrowLeft" ? -1 : e.key === "ArrowRight" ? 1 : 0;
    if (!dir) return;
    e.preventDefault();
    cursor.set(cursorStep(cursor.at(), props.axis.win(), dir));
  };
  return (
    <div
      data-testid="timeline-lane"
      data-primitive={props.primitive}
      role="group"
      aria-label={props.name}
      tabindex="0"
      class="flex min-w-0 flex-col rounded-field focus:outline-none focus-visible:ring-2 focus-visible:ring-primary/50"
      onKeyDown={onKey}
      onMouseLeave={() => cursor.set(undefined)}
    >
      <div class="flex justify-between gap-2 text-[11px]">
        <span class="min-w-0 truncate text-base-content/70">{props.name}</span>
        <span data-testid="timeline-value" class="shrink-0 font-data">{props.value(at())}</span>
      </div>
      <div class="min-w-0" ref={measure}>
        <svg class="block w-full overflow-visible" height={props.height} viewBox={`0 0 ${width()} ${props.height}`} preserveAspectRatio="none" onMouseMove={onMove}>
          {props.children(x, width)}
          <Show when={at() !== undefined}>
            <line x1={x(at()!)} x2={x(at()!)} y1="0" y2={props.height} class="stroke-base-content/45" stroke-width="1" stroke-dasharray="3 2" pointer-events="none" />
          </Show>
        </svg>
      </div>
    </div>
  );
}

function MetricLanes(props: { view: MetricViewModel; words: MetricWords; axis: Axis }): JSX.Element {
  reach(() => props.view, props.axis);
  return (
    <KeyedFor each={props.view.series} by={(s) => s.id}>
      {(s) => (
        <Lane
          primitive="metric"
          name={`${s().label} · ${props.words.label(s().key)}`}
          height={METRIC_H}
          axis={props.axis}
          value={(at) => {
            const step = props.view.stepMs ?? 0;
            const points = (s().buckets ?? []).filter((b) => b.count > 0).map((b) => ({ t: Date.parse(b.ts) + step / 2, value: b.avg! }));
            return props.words.value(s().key, at === undefined ? s().last : nearestByTime(points, at, sampleReach(points.map((p) => p.t), step))?.value);
          }}
        >
          {(_x, width) => {
            const line = () => metricLine(s().buckets ?? [], props.axis.win(), { width: width(), padLeft: 0, padRight: 0, height: METRIC_H, padY: 4 }, props.view.stepMs ?? 1000);
            return (
              <>
                <path d={line().bandPath} class="fill-primary/20" />
                <path d={line().linePath} class="stroke-primary" stroke-width="1.5" fill="none" stroke-linejoin="round" />
                <Show when={line().linePath === ""}>
                  <text x={4} y={METRIC_H / 2 + 3} font-size="10" class="fill-base-content/45">No data</text>
                </Show>
              </>
            );
          }}
        </Lane>
      )}
    </KeyedFor>
  );
}

function PropertyLanes(props: { view: PropertyViewModel; words: PropertyWords; axis: Axis }): JSX.Element {
  reach(() => props.view, props.axis);
  return (
    <KeyedFor each={props.view.rows} by={(r) => r.id}>
      {(row) => (
        <Lane
          primitive="property"
          name={props.words.full(row())}
          height={16}
          axis={props.axis}
          value={(at) => (at === undefined ? row().last : spanAt(row().spans, at)?.value) ?? "-"}
        >
          {(x) => (
            <LaneSpans
              spans={row().spans}
              height={16}
              labels
              x={x}
              fill={(v) => stateFill(props.words.color(row().key, v))}
              tip={(s) => valueSpanTip(s, (iso) => fmtTime(iso), props.view.until)}
              onHover={() => {}}
            />
          )}
        </Lane>
      )}
    </KeyedFor>
  );
}

function EventLane(props: { view: FeedViewModel; axis: Axis }): JSX.Element {
  reach(() => props.view, props.axis);
  const cursor = useCursor();
  const [picked, setPicked] = createSignal<ReadonlySet<string>>(new Set());
  const rows = () => props.view.rows.filter((r) => picked().has(r.id));
  const tip = (c: { items: Occurrence[] }) =>
    c.items.length === 1 ? `${c.items[0].badge} · ${c.items[0].message || "event"} · ${fmtTime(c.items[0].ts)}` : `${c.items.length} events`;
  return (
    <>
      <Lane primitive="event" name="Events" height={20} axis={props.axis} value={() => `${props.view.more ? "newest " : ""}${props.view.rows.length}`}>
        {(_x, width) => (
          <LaneMarkers
            clusters={clusterMarkers(markersInRange(props.view.rows, (r) => r.ts, props.axis.win()), props.axis.win(), { width: width(), padLeft: 0, padRight: 0 }, CLUSTER_GAP_PX)}
            height={20}
            shape="diamond"
            fill={() => "var(--color-info)"}
            tip={tip}
            onPick={(c) => setPicked(new Set(c.items.map((r) => r.id)))}
            onHover={() => {}}
            onFocusAt={cursor.set}
          />
        )}
      </Lane>
      <Show when={rows().length}>
        <ul class="max-h-64 min-w-0 flex-none divide-y divide-base-300 overflow-auto rounded-box border border-base-300">
          <For each={rows()}>{(o) => <OccurrenceRow o={o} showSource={o.owner !== undefined} wraps />}</For>
        </ul>
      </Show>
    </>
  );
}

function Ticks(props: { win: TimeWindow }): JSX.Element {
  const days = () => props.win.to - props.win.from > 2 * 86400_000;
  const label = (t: number) => (days() ? fmtDay(new Date(t).toISOString(), { local: true }) : fmtClock(new Date(t).toISOString()));
  return (
    <div data-testid="timeline-axis" class="flex justify-between border-b border-base-content/15 pb-0.5 text-[10px] tabular-nums text-faint">
      <For each={[0, 0.5, 1]}>{(f) => <span>{label(props.win.from + f * (props.win.to - props.win.from))}</span>}</For>
    </div>
  );
}

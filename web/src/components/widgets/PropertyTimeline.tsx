// The property timeline widget (#1832): a row per entity (and key and
// instance) with its value bands over the window and its latest value. In a
// narrow box the bands go under the other two. The rows share one time axis:
// every column but the name and the bar has one width, and no row is indented.
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import StateStrip from "../StateStrip";
import { fmtTime } from "../../lib/format";
import type { NoOptions } from "../../lib/widget_options";
import type { PropertyRow, PropertyViewModel } from "../../lib/property_series";
import { BUSY_TONE, stateTone } from "../../lib/state_palette";
import { valueSpanTip } from "../../lib/timeline_lanes";
import { busyLimit } from "../../lib/trends";
import { useWidth } from "../TelemetryTrend";
import PropertyRows, { type RowExtras } from "./PropertyRows";
import PropertyWidget, { type PropertyWords } from "./PropertyWidget";
import type { WidgetProps } from "./ViewWidget";

// One template for every row and for the axis labels under the bars.
const COLUMNS = "@lg:grid-cols-[minmax(6rem,1fr)_minmax(0,3fr)_6.5rem_3.5rem_1.5rem]";

const BUSY = "\u0000busy";
// Time with no value. A value may be the empty string, so this is not one.
const GAP = "\u0000gap";

export default function PropertyTimeline(props: WidgetProps<NoOptions>): JSX.Element {
  return (
    <PropertyWidget binding={props.binding} hub={props.hub}>
      {(view, words) => (
        <div class="flex min-w-0 flex-col gap-1">
          <PropertyRows
            rows={view().rows}
            kind={props.binding.kind as "component" | "system"}
            words={words}
            now={view().until}
            flush
            class="flex min-w-0 flex-col gap-1"
            row={(row, extras) => <Row row={row()} view={view()} words={words} extras={extras} />}
          />
          <div data-testid="property-axis" class={`grid grid-cols-1 gap-x-3 text-[10px] text-faint ${COLUMNS}`}>
            <div class="flex justify-between @lg:col-start-2">
              <span>{fmtTime(new Date(view().now - view().windowMs).toISOString())}</span>
              <span>{props.binding.to ? fmtTime(new Date(view().now).toISOString()) : "now"}</span>
            </div>
          </div>
        </div>
      )}
    </PropertyWidget>
  );
}

function Row(props: { row: PropertyRow; view: PropertyViewModel; words: PropertyWords; extras: RowExtras }): JSX.Element {
  const from = () => props.view.now - props.view.windowMs;
  const [width, ref] = useWidth();
  // More changes than the bar can show would be all hairline: one band says how
  // many, as the Telemetry list's strip does.
  const changes = () => Math.max(props.row.spans.length - 1, 0);
  const segments = () => {
    const spans = props.row.spans;
    // The stretches before the first known value, and after now in a range
    // that ends later, are left blank.
    const gap = spans.length && spans[0].from > from() ? [{ value: GAP, weight: (spans[0].from - from()) / props.view.windowMs }] : [];
    const ahead = spans.length ? props.view.now - spans.at(-1)!.to : 0;
    return [
      ...gap,
      ...(changes() > busyLimit(width())
        ? [{ value: BUSY, weight: (spans.at(-1)!.to - spans[0].from) / props.view.windowMs, tip: `${changes()} changes in range` }]
        : spans.map((s) => ({
            value: s.value,
            weight: (s.to - s.from) / props.view.windowMs,
            tip: valueSpanTip(s, (iso) => fmtTime(iso), props.view.until),
          }))),
      ...(ahead > 1000 ? [{ value: GAP, weight: ahead / props.view.windowMs }] : []),
    ];
  };
  return (
    <li data-testid="property-row" class={`grid grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 py-1.5 text-sm ${COLUMNS}`}>
      {props.extras.name}
      <div ref={ref} class="order-last col-span-3 min-w-0 @lg:order-none @lg:col-span-1">
        <Show when={props.row.spans.length} fallback={<span class="text-xs text-faint">No values</span>}>
          <StateStrip
            segments={segments()}
            tone={(v) => (v === GAP ? "bg-transparent" : v === BUSY ? BUSY_TONE : stateTone(props.words.color(props.row.key, v)))}
            track="gap-px rounded-sm bg-base-content/10"
            height="h-3"
          />
        </Show>
      </div>
      <span class="max-w-40 justify-self-end text-right font-data [overflow-wrap:anywhere]">{props.row.last ?? "-"}</span>
      <span class="order-last col-span-2 text-left @lg:order-none @lg:col-span-1 @lg:text-right">{props.extras.seen}</span>
      {props.extras.menu}
    </li>
  );
}

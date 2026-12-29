// The property timeline widget (#1832): a row per entity (and key and
// instance) with its value bands over the window and its latest value. In a
// narrow box the bands go under the other two. The rows share one time axis.
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import StateStrip from "../StateStrip";
import { fmtTime } from "../../lib/format";
import type { NoOptions } from "../../lib/widget_options";
import type { PropertyRow, PropertyViewModel } from "../../lib/property_series";
import { STEADY_TONE, stateTone } from "../../lib/state_palette";
import { valueSpanTip } from "../../lib/timeline_lanes";
import PropertyWidget, { type PropertyWords } from "./PropertyWidget";
import type { WidgetProps } from "./ViewWidget";

export default function PropertyTimeline(props: WidgetProps<NoOptions>): JSX.Element {
  return (
    <PropertyWidget binding={props.binding} hub={props.hub}>
      {(view, words) => (
        <div class="flex min-w-0 flex-col gap-1">
          <ul class="flex min-w-0 flex-col divide-y divide-base-content/10">
            <KeyedFor each={view().rows} by={(r) => r.id}>
              {(row) => <Row row={row()} view={view()} words={words} />}
            </KeyedFor>
          </ul>
          <div class="flex justify-between text-[10px] text-faint">
            <span>{fmtTime(new Date(view().now - view().windowMs).toISOString())}</span>
            <span>{props.binding.to ? fmtTime(new Date(view().now).toISOString()) : "now"}</span>
          </div>
        </div>
      )}
    </PropertyWidget>
  );
}

function Row(props: { row: PropertyRow; view: PropertyViewModel; words: PropertyWords }): JSX.Element {
  const from = () => props.view.now - props.view.windowMs;
  // A value that held the whole window is quiet grey, whatever it is.
  const steady = () => props.row.spans.length === 1 && props.row.spans[0].from <= from();
  const segments = () => {
    const spans = props.row.spans;
    // The stretches before the first known value, and after now in a range
    // that ends later, are left blank.
    const gap = spans.length && spans[0].from > from() ? [{ value: "", weight: (spans[0].from - from()) / props.view.windowMs }] : [];
    const ahead = spans.length ? props.view.now - spans.at(-1)!.to : 0;
    return [
      ...gap,
      ...spans.map((s) => ({
        value: s.value,
        weight: (s.to - s.from) / props.view.windowMs,
        tip: valueSpanTip(s, (iso) => fmtTime(iso), props.view.until),
      })),
      ...(ahead > 1000 ? [{ value: "", weight: ahead / props.view.windowMs }] : []),
    ];
  };
  return (
    <li data-testid="property-row" class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 py-1.5 text-sm @md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)_minmax(4rem,auto)]">
      <span class="min-w-0 [overflow-wrap:anywhere]">{props.words.name(props.row)}</span>
      <div class="order-last col-span-2 min-w-0 @md:order-none @md:col-span-1">
        <Show when={props.row.spans.length} fallback={<span class="text-xs text-faint">No values</span>}>
          <StateStrip
            segments={segments()}
            tone={(v) => (v === "" ? "bg-transparent" : steady() ? STEADY_TONE : stateTone(props.words.color(props.row.key, v)))}
            track="gap-px rounded-sm bg-base-content/10"
            height="h-3"
          />
        </Show>
      </div>
      <span class="max-w-40 text-right font-data [overflow-wrap:anywhere]">{props.row.last ?? "-"}</span>
    </li>
  );
}

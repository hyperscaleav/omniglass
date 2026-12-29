// The property distribution widget (#1832): for each entity (and key and
// instance), every value it held over the window, with its share of the time
// and how many times it took that value.
import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import { distribution, type PropertyRow } from "../../lib/property_series";
import { stateTone } from "../../lib/state_palette";
import type { NoOptions } from "../../lib/widget_options";
import PropertyWidget, { type PropertyWords } from "./PropertyWidget";
import type { WidgetProps } from "./ViewWidget";

export default function PropertyDistribution(props: WidgetProps<NoOptions>): JSX.Element {
  return (
    <PropertyWidget binding={props.binding} hub={props.hub}>
      {(view, words) => (
        <ul class="flex min-w-0 flex-col gap-3">
          <KeyedFor each={view().rows} by={(r) => r.id}>
            {(row) => <Row row={row()} words={words} />}
          </KeyedFor>
        </ul>
      )}
    </PropertyWidget>
  );
}

const percent = (share: number) => (share > 0 && share < 0.01 ? "<1%" : `${Math.round(share * 100)}%`);

function Row(props: { row: PropertyRow; words: PropertyWords }): JSX.Element {
  const shares = () => distribution(props.row.spans);
  return (
    <li data-testid="property-row" class="flex min-w-0 flex-col gap-1">
      <span class="text-sm [overflow-wrap:anywhere]">{props.words.name(props.row)}</span>
      <Show when={shares().length} fallback={<span class="text-xs text-faint">No values</span>}>
        <ul class="flex min-w-0 flex-col gap-0.5 text-xs">
          <For each={shares()}>
            {(s) => (
              <li data-testid="share-entry" class="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_3rem_2.5rem] items-center gap-x-2">
                <span class="min-w-0 font-data [overflow-wrap:anywhere]">{s.value}</span>
                <span class="h-2 min-w-0 overflow-hidden rounded-full bg-base-300" aria-hidden="true">
                  <span class={`block h-full ${stateTone(props.words.color(props.row.key, s.value))}`} style={{ width: `${s.share * 100}%` }} />
                </span>
                <span class="tnum text-right font-data">{percent(s.share)}</span>
                <span class="tnum text-right font-data text-faint">{s.times}×</span>
              </li>
            )}
          </For>
        </ul>
      </Show>
    </li>
  );
}

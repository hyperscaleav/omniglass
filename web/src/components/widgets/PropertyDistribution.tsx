// The property distribution widget (#1832): for each entity (and key and
// instance), one bar stacked by the share of the window each value held, and
// under it each value and its share. How many times it was taken and when it
// was last held are on the value's hover, and said to a screen reader. A value
// held under 1% of the time is not listed: its slice is kept wide enough to
// see, and the bar names every value on its hover, focus and tap. More than a
// few such values share one hatched slice, so the others keep their room.
import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import StateStrip from "../StateStrip";
import Tooltip from "../ui/Tooltip";
import { rel } from "../../lib/format";
import { distribution, type PropertyRow, type PropertyViewModel, type Share } from "../../lib/property_series";
import { BUSY_TONE, stateTone } from "../../lib/state_palette";
import type { NoOptions } from "../../lib/widget_options";
import PropertyRows, { type RowExtras } from "./PropertyRows";
import PropertyWidget, { type PropertyWords } from "./PropertyWidget";
import type { WidgetProps } from "./ViewWidget";

export default function PropertyDistribution(props: WidgetProps<NoOptions>): JSX.Element {
  return (
    <PropertyWidget binding={props.binding} hub={props.hub}>
      {(view, words) => (
        <PropertyRows
          rows={view().rows}
          kind={props.binding.kind as "component" | "system"}
          words={words}
          now={view().until}
          class="flex min-w-0 flex-col gap-3"
          row={(row, extras) => <Row row={row()} view={view()} words={words} extras={extras} />}
        />
      )}
    </PropertyWidget>
  );
}

const brief = (share: number) => share < 0.01;
const BRIEF_SLICES = 8;
// The shared slice. A value may be the empty string, so this is not one.
const REST = "\u0000rest";
// Never 100% beside another value, nor 0% for one that was held.
const percent = (share: number) => (brief(share) ? "under 1%" : share < 1 && share >= 0.995 ? ">99%" : `${Math.round(share * 100)}%`);
// The words of a hover, kept in the text too for a screen reader, which hears
// them without opening anything.
function Hover(props: { words: string; children: JSX.Element }): JSX.Element {
  return (
    <Tooltip as="span" tabIndex={0} class="flex min-w-0 items-center gap-1.5" content={props.words}>
      {props.children}
      <span class="sr-only">, {props.words}</span>
    </Tooltip>
  );
}
const times = (n: number) => (n === 1 ? "1 time" : `${n} times`);

function Row(props: { row: PropertyRow; view: PropertyViewModel; words: PropertyWords; extras: RowExtras }): JSX.Element {
  const shares = createMemo(() => distribution(props.row.spans));
  const tone = (v: string) => stateTone(props.words.color(props.row.key, v));
  // Held up to the present, not merely to the end of a range that is over.
  const last = (s: Share) =>
    s.last >= props.view.until ? "now" : `last ${rel(new Date(s.last).toISOString(), props.view.until)}`;
  const said = () => shares().map((s) => `${s.value} ${percent(s.share)}, ${times(s.times)}, ${last(s)}`);
  const slice = (s: Share) => ({ value: s.value, weight: s.share, tone: brief(s.share) ? `${tone(s.value)} min-w-2` : tone(s.value) });
  const bar = createMemo(() => {
    const all = shares();
    const short = all.filter((s) => brief(s.share));
    if (short.length <= BRIEF_SLICES) return all.map(slice);
    const rest = { value: REST, weight: short.reduce((n, s) => n + s.share, 0), tone: `${BUSY_TONE} min-w-2` };
    return [...all.filter((s) => !brief(s.share)).map(slice), rest];
  });
  const tones = createMemo(() => new Map(bar().map((s) => [s.value, s.tone])));
  return (
    <li data-testid="property-row" class="flex min-w-0 flex-col gap-1 py-1.5 text-sm">
      <div class="flex items-center gap-x-3">
        <span class="min-w-0 flex-1">{props.extras.name}</span>
        {props.extras.seen}
        {props.extras.menu}
      </div>
      <Show when={shares().length} fallback={<span class="text-xs text-faint">No values</span>}>
        <Tooltip as="div" tabIndex={0} role="img" aria-label={said().join("; ")} content={<For each={said()}>{(line) => <span class="block">{line}</span>}</For>}>
          <StateStrip segments={bar()} tone={(v) => tones().get(v) ?? ""} track="gap-px rounded-sm bg-base-content/10" height="h-3" />
        </Tooltip>
        <ul class="flex min-w-0 flex-wrap items-center gap-x-4 gap-y-0.5 text-xs">
          <KeyedFor each={shares().filter((s) => !brief(s.share))} by={(s) => s.value}>
            {(s) => (
              <li data-testid="share-entry" class="flex min-w-0">
                <Hover words={`${times(s().times)}, ${last(s())}`}>
                  <span aria-hidden="true" class={`inline-block size-2 shrink-0 rounded-full ${tone(s().value)}`} />
                  <span class="min-w-0 font-data [overflow-wrap:anywhere]">{s().value}</span>
                  <span class="tnum font-data">{percent(s().share)}</span>
                </Hover>
              </li>
            )}
          </KeyedFor>
        </ul>
      </Show>
    </li>
  );
}

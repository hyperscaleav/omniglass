import { For, Show } from "solid-js";
import { withBase } from "../lib/base";
import { placeHref, placesText, type Place } from "../lib/places";
import Tooltip from "./ui/Tooltip";

// PlacePath draws where a thing is (#4029): every location above it, outermost
// first and the one it sits at last (lib/places). One the reader may open is a
// link; one they may not is its name as plain text. It is the one drawing of a
// place outside the top bar, whose path is the same run as crumbs.
//
// It wraps in a card or a side panel. oneLine is for a list row: the locations
// above give way first, the last keeps its name, and the tip has it all.
export default function PlacePath(props: {
  places: Place[];
  oneLine?: boolean;
  // The class of a link, for a row that takes its links' taps when narrow.
  linkClass?: string;
  class?: string;
  "data-testid"?: string;
}) {
  const label = (p: Place) => (
    <Show when={placeHref(p)} fallback={p.label}>
      {(href) => <a href={withBase(href())} class={`hover:underline ${props.linkClass ?? ""}`} onClick={(e) => e.stopPropagation()}>{p.label}</a>}
    </Show>
  );
  const above = () => props.places.slice(0, -1);
  const last = () => props.places.at(-1);
  const run = () => <For each={above()}>{(p) => <><span class="text-muted">{label(p)}</span><span class="text-faint">{" / "}</span></>}</For>;
  return (
    <Show when={last()}>
      {(end) => (
        <Show
          when={props.oneLine}
          fallback={<span data-testid={props["data-testid"]} class={`min-w-0 break-words ${props.class ?? ""}`}>{run()}<span data-place-last>{label(end())}</span></span>}
        >
          <Tooltip as="span" data-testid={props["data-testid"]} class={`flex min-w-0 whitespace-pre ${props.class ?? ""}`} content={placesText(props.places)}>
            <Show when={above().length > 0}><span class="min-w-0 truncate">{run()}</span></Show>
            <span data-place-last class="max-w-full flex-none truncate">{label(end())}</span>
          </Tooltip>
        </Show>
      )}
    </Show>
  );
}

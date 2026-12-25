import { For, Show } from "solid-js";
import { withBase } from "../lib/base";
import { stepHref, pathText, type PathStep } from "../lib/location_path";
import Tooltip from "./ui/Tooltip";

// LocationPath draws where a thing is (#4029): every location above it, outermost
// first and the one it sits at last (lib/location_path). One the reader may open is a
// link; one they may not is its name as plain text. It is the one drawing of a
// location outside the top bar, whose path is the same run as crumbs.
//
// It wraps in a card or a side panel. oneLine is for a list row: the locations
// above give way first, the last keeps its name, and the tip has it all.
export default function LocationPath(props: {
  steps: PathStep[];
  oneLine?: boolean;
  // The class of a link, for a row that takes its links' taps when narrow.
  linkClass?: string;
  class?: string;
  "data-testid"?: string;
}) {
  const label = (p: PathStep) => (
    <Show when={stepHref(p)} fallback={p.label}>
      {(href) => <a href={withBase(href())} class={`hover:underline ${props.linkClass ?? ""}`} onClick={(e) => e.stopPropagation()}>{p.label}</a>}
    </Show>
  );
  const above = () => props.steps.slice(0, -1);
  const last = () => props.steps.at(-1);
  const slash = () => <span class="flex-none text-faint">{" / "}</span>;
  const run = () => <For each={above()}>{(p, i) => <>{i() > 0 && slash()}<span class="text-muted">{label(p)}</span></>}</For>;
  return (
    <Show when={last()}>
      {(end) => (
        <Show
          when={props.oneLine}
          fallback={<span data-testid={props["data-testid"]} class={`min-w-0 break-words ${props.class ?? ""}`}>{run()}<Show when={above().length > 0}>{slash()}</Show><span data-last>{label(end())}</span></span>}
        >
          <Tooltip as="span" data-testid={props["data-testid"]} class={`flex min-w-0 whitespace-pre ${props.class ?? ""}`} content={pathText(props.steps)}>
            <Show when={above().length > 0}><span class="min-w-0 truncate">{run()}</span>{slash()}</Show>
            <span data-last class="max-w-full flex-none truncate">{label(end())}</span>
          </Tooltip>
        </Show>
      )}
    </Show>
  );
}

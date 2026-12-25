import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import { Search } from "./icons";

// The two pieces a card with a long list in it shares (#4036): its search, at
// the right of its heading, and the button that shows more of the list.

// How many rows a list shows at first, and how many each press adds.
export const PAGE = 25;

// A shorter list is read whole, so it has no search box.
export const SEARCH_FROM = 6;

export function CardSearch(props: { label: string; placeholder: string; value: string; onInput: (v: string) => void }): JSX.Element {
  return (
    <label class="flex h-8 w-40 items-center sm:w-72 gap-1.5 rounded-field border border-[color-mix(in_oklch,var(--color-base-content)_14%,transparent)] bg-base-200 px-2.5 focus-within:border-primary/60">
      <span class="inline-flex text-faint" aria-hidden="true"><Search size={14} /></span>
      <input
        type="search"
        class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint"
        aria-label={props.label}
        placeholder={props.placeholder}
        value={props.value}
        onInput={(e) => props.onInput(e.currentTarget.value)}
      />
    </label>
  );
}

// It says how many it shows, and of how many when that is not all of them.
const moreWords = (left: number) => (left > PAGE ? `Show ${PAGE} more of ${left}` : `Show ${left} more`);

export function ShowMore(props: { left: number; onClick: () => void }): JSX.Element {
  return (
    <Show when={props.left > 0}>
      <div class="mt-1.5">
        <Button size="xs" onClick={() => props.onClick()}>{moreWords(props.left)}</Button>
      </div>
    </Show>
  );
}

import type { JSX } from "@solidjs/web";
import { ChevronRight } from "./icons";

// The one tree a page folds rows in (#867, #4036): Explore's locations and a
// Relationships tab's systems are drawn, folded and walked by the same parts. A tree
// brings its own columns and its own rows; what they share is here: the row's height
// and look, the header's, the indent and its guides, the chevron, and the keys
// (lib/tree_keys).

const PADX = 16;
export const CHEV = 16;
// One level of nesting, as a custom property the narrowest tier halves, so a
// deep row keeps room for its name beside an open sidebar.
export const INDENT_VARS = "[--og-indent:22px] @max-[28rem]:[--og-indent:12px]";
export const TREE_HEAD = "h-8 items-center border-b border-base-300 px-4 text-xs font-medium text-faint";
export const TREE_ROW = "cursor-pointer items-center px-4 outline-none hover:bg-base-content/[0.03] focus-visible:bg-base-content/[0.05] focus-visible:shadow-[inset_0_0_0_1px_var(--color-primary)]";
export const TREE_SELECTED = "bg-primary/[0.07] shadow-[inset_2px_0_0_var(--color-primary)]";

export const indentOf = (depth: number): JSX.CSSProperties => ({ "padding-left": `calc(${depth} * var(--og-indent))` });

// A line down from each parent's chevron.
export const guides = (depth: number): JSX.CSSProperties => ({
  "background-image": `repeating-linear-gradient(to right, color-mix(in oklch, var(--color-base-content) 9%, transparent) 0 1px, transparent 1px var(--og-indent))`,
  "background-size": `calc(${depth} * var(--og-indent)) 100%`,
  "background-repeat": "no-repeat",
  "background-position": `${PADX + CHEV / 2}px 0`,
});

// The keys fold a row too, so the chevron is not a tab stop of its own.
export function TreeChevron(props: { open: boolean; label: string; onToggle: (e: MouseEvent) => void }): JSX.Element {
  return (
    <button
      type="button"
      tabindex={-1}
      class="og-tap grid h-4 w-4 flex-none cursor-pointer place-items-center rounded text-faint hover:text-base-content"
      aria-label={props.label}
      onClick={(e) => { e.stopPropagation(); props.onToggle(e); }}
    >
      <span class={["transition-transform", { "rotate-90": props.open }]}><ChevronRight size={12} /></span>
    </button>
  );
}

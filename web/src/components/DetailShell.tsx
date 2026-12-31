import { changing } from "../lib/read_only";
import { bindSelectValue } from "../lib/selectvalue";
import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { ChevronRight, Plus, Trash } from "./icons";
import Button from "./Button";
import InfoTip from "./InfoTip";
import LoadFailed from "./LoadFailed";

// DetailShell: the shared body chrome every entity detail wears, so a user, a
// group, a role, and a location all read the same. One piece here:
//   RelatedList   a list of related entities (members, groups, children): one row
//                 idiom, an optional drill (onOpen -> a blade), an optional remove,
//                 an optional add-picker. Group members and a user's groups both
//                 render through this, so "related users" looks identical
//                 wherever it appears.
// The labelled facts grid renders through the shared KVStacked primitive (its old
// local `Fact` was a byte-identical copy of that markup). The footer action bar
// (Edit / Delete / secondary) is not here: it is chrome the BladeStack owns,
// driven by what the body registers (see lib/blades).

export type RelatedItem = { id: string; kind: string; name: string; sub?: string; badge?: string };

export function RelatedList(props: {
  label: string;
  // What the list's label cannot say, behind an (i) beside it.
  hint?: string;
  items: RelatedItem[];
  empty: string;
  // The read's error: with no rows loaded it shows in their place (#4398).
  failed?: unknown;
  // Asks for a list that could not load again, and whether it is asking.
  onRetry?: () => void;
  retrying?: boolean;
  // Still on its way: the list does not say it is empty.
  loading?: boolean;
  // Present -> the row is a button that drills (opens item.kind's blade).
  onOpen?: (item: RelatedItem) => void;
  // Present -> each row carries a remove (Trash) button.
  onRemove?: (item: RelatedItem) => void;
  // Present -> an add picker under the list: a select over options, or, with
  // no options, a free-text entry (a value typed, not picked: an identity
  // provider's group name).
  add?: { placeholder: string; options?: { id: string; label: string }[]; onAdd: (id: string) => void; canAdd: boolean };
}): JSX.Element {
  const [toAdd, setToAdd] = createSignal("");
  const rowBase = "flex items-center justify-between gap-2 rounded-field border border-base-300 bg-base-100 px-2.5 py-1.5";

  const Body = (p: { item: RelatedItem }) => (
    <>
      <span class="min-w-0 truncate">
        <span class="font-data text-sm">{p.item.name}</span>
        <Show when={p.item.badge}><span class="ml-1.5 badge badge-ghost badge-xs">{p.item.badge}</span></Show>
        <Show when={p.item.sub}><span class="ml-1.5 text-xs text-faint">{p.item.sub}</span></Show>
      </span>
      <span class="flex flex-none items-center gap-1">
        <Show when={props.onRemove}>
          <Button
            square
            size="xs"
            icon={Trash}
            title="Remove"
            label="Remove"
            class="text-faint"
            onClick={(e) => { e.stopPropagation(); props.onRemove!(p.item); }}
          />
        </Show>
        <Show when={props.onOpen}><ChevronRight size={14} /></Show>
      </span>
    </>
  );

  return (
    <div class="flex flex-col gap-1.5">
      <div class="flex items-center gap-1">
        <div class="eyebrow">{props.label}</div>
        <Show when={props.hint}>{(hint) => <InfoTip label={props.label} text={hint()} />}</Show>
      </div>
      <div class="flex flex-col gap-1.5">
        <For each={props.items} fallback={<Show when={props.failed} fallback={<p class="text-sm text-faint">{props.loading ? "Loading…" : props.empty}</p>}><LoadFailed what="the list" error={props.failed} retrying={props.retrying} onRetry={props.onRetry} /></Show>}>
          {(item) => (
            <Show
              when={props.onOpen}
              fallback={<div class={rowBase}><Body item={item} /></div>}
            >
              <button class={`${rowBase} cursor-pointer text-left hover:bg-base-content/5`} onClick={() => props.onOpen!(item)}>
                <Body item={item} />
              </button>
            </Show>
          )}
        </For>
      </div>
      <Show when={props.add?.canAdd}>
        <div class="mt-1 flex items-center gap-2">
          <Show
            when={props.add!.options}
            fallback={
              <input
                class="input input-bordered input-sm min-w-0 flex-1 font-data"
                aria-label={props.add!.placeholder}
                placeholder={props.add!.placeholder}
                value={toAdd()}
                onInput={(e) => setToAdd(e.currentTarget.value)}
                onKeyDown={(e) => { if (e.key === "Enter" && toAdd().trim()) { e.preventDefault(); changing(props.add!.onAdd)(toAdd().trim()); setToAdd(""); } }}
              />
            }
          >
            <select class="select select-bordered select-sm min-w-0 flex-1 font-data" ref={bindSelectValue(toAdd, () => props.add?.options)} onChange={(e) => setToAdd(e.currentTarget.value)}>
              <option value="">{props.add!.placeholder}</option>
              <For each={props.add!.options}>{(o) => <option value={o.id}>{o.label}</option>}</For>
            </select>
          </Show>
          <Button intent="action" icon={Plus} disabled={!toAdd().trim()} onClick={() => { props.add!.onAdd(toAdd().trim()); setToAdd(""); }}>Add</Button>
        </div>
      </Show>
    </div>
  );
}


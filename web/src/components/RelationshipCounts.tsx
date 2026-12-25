import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { RefreshCw } from "./icons";
import { waitingCount } from "../lib/approvals";
import { describeError } from "../lib/format";
import type { GridFilterValue } from "../lib/grid_filter";

// RelationshipCounts is what a managing component's Overview says of its
// Relationships tab (#4036): the systems and components it is linked to, and how many
// rows still need a person. A count opens the tab's grid on the rows it counts, by the
// same words as the grid's filters. A count of none is left out, and with none at all
// nothing is drawn.

const HINT = "How many systems and components it is linked to, how many links wait for someone to approve them, and how many of its records are linked to nothing. A number opens them.";

export default function RelationshipCounts(props: { counts: { systems: number; components: number; pending: number; unmatched: number }; error?: unknown; onRetry: () => void; onOpen: (f: GridFilterValue) => void }): JSX.Element {
  const counts = () =>
    [
      { place: "systems", n: props.counts.systems, label: props.counts.systems === 1 ? "System" : "Systems", todo: false, opens: { state: "linked", kind: "system" } },
      { place: "components", n: props.counts.components, label: props.counts.components === 1 ? "Component" : "Components", todo: false, opens: { state: "linked", kind: "component" } },
      { place: "pending", n: props.counts.pending, label: "Pending", todo: true, opens: { state: "pending" } },
      { place: "unmatched", n: props.counts.unmatched, label: "Unmatched", todo: true, opens: { state: "unmatched" } },
    ].filter((c) => c.n > 0);
  return (
    <Show when={counts().length > 0 || props.error}>
      <section data-testid="relationship-counts" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow label="Relationships" hint={HINT} />
        <Show when={props.error}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its relationships: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => props.onRetry()}>Retry</Button>
            </div>
          )}
        </Show>
        <div class="mt-2 grid grid-cols-2 gap-x-4 gap-y-3 @xl:grid-cols-4">
          <For each={counts()} keyed={(c) => c.place}>
            {(c) => (
              <button
                type="button"
                data-testid={`count-${c().place}`}
                aria-label={`${waitingCount(c().n)} ${c().label.toLowerCase()}`}
                class="group flex cursor-pointer flex-col items-start rounded-field text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
                onClick={() => props.onOpen(c().opens)}
              >
                <span class={["font-data text-xl tabular-nums", { "text-warning": c().todo }]}>{waitingCount(c().n)}</span>
                <span class="text-xs text-muted group-hover:underline">{c().label}</span>
              </button>
            )}
          </For>
        </div>
      </section>
    </Show>
  );
}

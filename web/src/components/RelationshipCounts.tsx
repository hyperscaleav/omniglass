import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Eyebrow from "./Eyebrow";
import { waitingCount } from "../lib/approvals";

// RelationshipCounts is what a managing component's Overview says of its
// Relationships tab (#4036): how many systems and components it manages or
// schedules, and how many of its records still need a person. A count opens its
// place on the tab. A count of none is left out, and with none at all nothing is
// drawn.

// The places on the tab a count opens.
export type RelationshipPlace = "systems" | "components" | "waiting" | "unmatched";

const HINT =
  "How many systems and components this one manages or schedules, how many of its records wait for approval, and how many match nothing yet. A number opens its list.";

export default function RelationshipCounts(props: { systems: number; components: number; waiting: number; unmatched: number; onOpen: (place: RelationshipPlace) => void }): JSX.Element {
  const counts = () =>
    (
      [
        { place: "systems", n: props.systems, text: `${props.systems}`, label: props.systems === 1 ? "System" : "Systems", todo: false },
        { place: "components", n: props.components, text: `${props.components}`, label: props.components === 1 ? "Component" : "Components", todo: false },
        { place: "waiting", n: props.waiting, text: waitingCount(props.waiting), label: "Waiting for approval", todo: true },
        { place: "unmatched", n: props.unmatched, text: `${props.unmatched}`, label: "Unmatched", todo: true },
      ] as const
    ).filter((c) => c.n > 0);
  return (
    <Show when={counts().length > 0}>
      <section data-testid="relationship-counts" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow label="Relationships" hint={HINT} />
        <div class="mt-2 grid grid-cols-2 gap-x-4 gap-y-3 @xl:grid-cols-4">
          <For each={counts()} keyed={(c) => c.place}>
            {(c) => (
              <button
                type="button"
                data-testid={`count-${c().place}`}
                aria-label={`${c().text} ${c().label.toLowerCase()}`}
                class="group flex cursor-pointer flex-col items-start rounded-field text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
                onClick={() => props.onOpen(c().place)}
              >
                <span class={["font-data text-xl tabular-nums", { "text-warning": c().todo }]}>{c().text}</span>
                <span class="text-xs text-muted group-hover:underline">{c().label}</span>
              </button>
            )}
          </For>
        </div>
      </section>
    </Show>
  );
}

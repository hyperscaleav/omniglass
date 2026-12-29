import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { canFleet, useMe } from "../lib/auth";
import { RefreshCw } from "./icons";
import { countText } from "../lib/approvals";
import { describeError } from "../lib/format";
import type { Chip } from "../lib/predicate";
import { COUNTS, type countRows } from "../lib/relationship_tree";

// RelationshipCounts is what a managing component's Overview says of its Relationships
// tab (#4036): the systems and components it is linked to, and how many rows still need a
// person. A number opens the tab with the chips that leave just the rows it counts. A
// count of none is left out, and with none at all nothing is drawn.

const HINT = "How many systems and components it is linked to, how many links are pending approval, and how many of its records are linked to nothing. A number opens them.";

export default function RelationshipCounts(props: { counts: ReturnType<typeof countRows>; error?: unknown; onRetry: () => void; onOpen: (chips: Chip[]) => void }): JSX.Element {
  const me = useMe();
  // The rows counted are only those the reader may read, so for one who may not
  // read them all each is named with no number (#4100).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const counts = () =>
    COUNTS.map((c) => ({ ...c, n: props.counts[c.place], label: counted() && props.counts[c.place] === 1 ? c.one : c.many, todo: c.place === "pending" || c.place === "unmatched" })).filter((c) => c.n > 0);
  return (
    <Show when={counts().length > 0 || props.error}>
      <section data-testid="relationship-counts" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow label="Relationships" hint={HINT} />
        <Show when={props.error}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its relationships: {describeError(err())}</span>
              <Button reads size="xs" icon={RefreshCw} onClick={() => props.onRetry()}>Retry</Button>
            </div>
          )}
        </Show>
        <div class="mt-2 grid grid-cols-2 gap-x-4 gap-y-3 @xl:grid-cols-4">
          <For each={counts()} keyed={(c) => c.place}>
            {(c) => (
              <button
                type="button"
                data-testid={`count-${c().place}`}
                aria-label={counted() ? `${countText(c().n)} ${c().label.toLowerCase()}` : c().label.toLowerCase()}
                class="group flex cursor-pointer flex-col items-start rounded-field text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
                onClick={() => props.onOpen([...c().chips])}
              >
                <Show when={counted()}>
                  <span class={["font-data text-xl tabular-nums", { "text-warning": c().todo }]}>{countText(c().n)}</span>
                </Show>
                {/* With no number, the name itself has to look like something to press. */}
                <span class={counted() ? "text-xs text-muted group-hover:underline" : ["text-sm underline-offset-2 group-hover:underline", c().todo ? "text-warning" : "text-primary"]}>{c().label}</span>
              </button>
            )}
          </For>
        </div>
      </section>
    </Show>
  );
}

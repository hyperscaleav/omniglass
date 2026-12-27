import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { relationshipsHref, upstreamOf, type UpstreamRefs } from "../lib/relationships";

// UpstreamLink (#3739) says which component a log line or an event came
// through, in the words of the relationship it came through: "managed by UCC
// Platform", "scheduled by Booking Calendar". The component's label (its name when
// it has none) links to its page when the reader may view it (the id is
// there), and is plain text when not. It draws nothing for a line the
// component reported itself.
export default function UpstreamLink(props: { of?: UpstreamRefs | null; class?: string }): JSX.Element {
  return (
    <Show when={upstreamOf(props.of)}>
      {(up) => {
        const shown = () => entityLabel({ label: up().by.label, name: up().by.name });
        return (
          <span data-testid="upstream-link" class={`shrink-0 text-[11px] text-faint ${props.class ?? ""}`}>
            {up().verb}{" "}
            <Show when={up().by.id} fallback={<span>{shown()}</span>}>
              {(id) => <a href={withBase(relationshipsHref("component", id()))} class="underline decoration-base-content/40 underline-offset-2 hover:decoration-current focus-visible:ring-1 focus-visible:ring-primary/60">{shown()}</a>}
            </Show>
          </span>
        );
      }}
    </Show>
  );
}

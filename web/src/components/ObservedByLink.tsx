import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { ObservedByBody } from "../api/api.gen";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { endHref } from "../lib/relationships";

// ObservedByLink (#3739) says which service a log line came through: "observed
// by UCC Platform", the service's label (its name when it has none) a link to
// that service when the reader may view it (the id is there), plain text when
// not. It draws nothing for a line the component reported itself.
export default function ObservedByLink(props: { by?: ObservedByBody | null; class?: string }): JSX.Element {
  return (
    <Show when={props.by}>
      {(by) => {
        const shown = () => entityLabel({ label: by().label, name: by().name });
        return (
          <span data-testid="observed-by" class={`shrink-0 text-[11px] text-faint ${props.class ?? ""}`}>
            observed by{" "}
            <Show when={by().id} fallback={<span>{shown()}</span>}>
              {(id) => <a href={withBase(endHref("component", id()))} class="underline decoration-base-content/40 underline-offset-2 hover:decoration-current focus-visible:ring-1 focus-visible:ring-primary/60">{shown()}</a>}
            </Show>
          </span>
        );
      }}
    </Show>
  );
}

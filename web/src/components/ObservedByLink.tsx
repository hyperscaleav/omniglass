import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { ObservedByBody } from "../api/api.gen";
import { withBase } from "../lib/base";
import { endHref } from "../lib/relationships";

// ObservedByLink (#3739) says which service a log line came through: "through
// UCC Platform", the name a link to that service when the reader may view it
// (the id is there), plain text when not. It draws nothing for a line the
// component reported itself.
export default function ObservedByLink(props: { by?: ObservedByBody | null; class?: string }): JSX.Element {
  return (
    <Show when={props.by}>
      {(by) => (
        <span data-testid="observed-by" class={`shrink-0 text-[11px] text-faint ${props.class ?? ""}`}>
          through{" "}
          <Show when={by().id} fallback={<span class="font-data">{by().name}</span>}>
            {(id) => <a href={withBase(endHref("component", id()))} class="font-data underline decoration-base-content/40 underline-offset-2 hover:decoration-current focus-visible:ring-1 focus-visible:ring-primary/60">{by().name}</a>}
          </Show>
        </span>
      )}
    </Show>
  );
}

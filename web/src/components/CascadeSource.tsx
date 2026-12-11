import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";
import { useNavigate } from "../lib/base";
import { sourceHref, sourceParts, type ResolvedSource } from "../lib/cascade";

// CascadeSource: a value that came from the cascade, shown as the value alone.
// Hover or keyboard focus says where it was set ("Set at Campus A"), and the
// owner's name links to its page, and Enter on the focused value goes there too,
// so a keyboard user can follow it (focus cannot enter the portaled tip). With no
// source it is a plain span.
export default function CascadeSource(props: { source?: ResolvedSource; children: JSX.Element; class?: string; "data-testid"?: string }) {
  const parts = () => (props.source ? sourceParts(props.source) : undefined);
  const navigate = useNavigate();
  const href = () => (props.source ? sourceHref(props.source) : undefined);
  return (
    <Show when={parts()} fallback={<span class={props.class} data-testid={props["data-testid"]}>{props.children}</span>}>
      {(p) => (
        <Tooltip
          as="span"
          tabIndex={0}
          class={`cursor-help ${props.class ?? ""}`}
          data-testid={props["data-testid"]}
          onKeyDown={(e: KeyboardEvent) => {
            const to = href();
            if (e.key === "Enter" && to) navigate(to);
          }}
          content={
            <>
              {p().before}
              <Show when={p().name}>
                <Show when={href()} fallback={p().name}>
                  <a href={href()} class="link">{p().name}</a>
                </Show>
              </Show>
            </>
          }
        >
          {props.children}
        </Tooltip>
      )}
    </Show>
  );
}

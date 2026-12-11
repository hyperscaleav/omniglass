import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";

// PlacedName (#3514): who collects, as a name alone. Where that was set is the
// tooltip, on hover and on keyboard focus, so the line stays short.
export default function PlacedName(props: { children: JSX.Element; tip?: string; class?: string; "data-testid"?: string }) {
  return (
    <Show when={props.tip} fallback={<span class={props.class} data-testid={props["data-testid"]}>{props.children}</span>}>
      <Tooltip as="span" tabIndex={0} content={props.tip} class={`cursor-help ${props.class ?? ""}`} data-testid={props["data-testid"]}>
        {props.children}
      </Tooltip>
    </Show>
  );
}

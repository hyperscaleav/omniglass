import { Show } from "solid-js";
import { canFleet, useMe } from "../lib/auth";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";

// The mark on a component that is in other systems too (Explore, a system's members and
// a platform's Relationships tab). The chip gives way first, so the name stays readable
// beside it: it shrinks before the name does, and in a narrow list it is a bare count
// (a bare + for a reader who may not read every system, #4100) whose tip carries the systems.
export default function AlsoIn(props: { systems: string[]; focusable?: boolean }): JSX.Element {
  const me = useMe();
  return (
    <Show when={props.systems.length > 0}>
      <Tooltip
        as="span"
        tabIndex={props.focusable ? 0 : undefined}
        data-also-in
        content={`Also in ${props.systems.join(", ")}`}
        class="shrink-[999] truncate rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted @max-[56rem]:px-1"
      >
        <span class="@max-[56rem]:hidden">also in {props.systems.join(", ")}</span>
        <span class="hidden @max-[56rem]:inline">+{canFleet(me.data, "system", "read") ? props.systems.length : ""}</span>
      </Tooltip>
    </Show>
  );
}

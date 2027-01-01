import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import type { HealthMemberBody } from "../api/api.gen";
import { withBase } from "../lib/base";

// OutsideSlotNotice (#2459): the members of a system that fill no slot, said
// plainly with what that means for health and the way to change it. Nothing
// covers for a component in no slot, so an alarm on it that means outage or
// degraded counts against the system's health through the shipped rules (a
// Warning does not). The action opens the system's Configure tab, where a slot
// is declared and filled. placeHref is omitted for a caller who may not
// configure the system.
// `counted` is false for a reader who may not see every component: the members
// are only the ones they may read, so no number is given (#4100).
export default function OutsideSlotNotice(props: { members?: HealthMemberBody[]; placeHref?: string; counted?: boolean }): JSX.Element {
  const counted = () => props.counted ?? true;
  // Components only: a system in no slot never affects this one's health (#4569).
  const outside = () => (props.members ?? []).filter((m) => m.outside_slot && m.kind !== "system");
  const alarmed = () => outside().filter((m) => (m.alarms ?? []).length > 0).length;
  return (
    <Show when={outside().length > 0}>
      <div data-testid="outside-slot-notice" class="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-box border border-base-300 bg-base-100 px-3 py-2 text-sm">
        <span class="text-base-content/80">
          {!counted() ? "Components" : outside().length === 1 ? "1 component is" : `${outside().length} components are`} not in a slot:{" "}
          <For each={outside()}>
            {(m, i) => (
              <>
                <span class="font-mono text-xs">{m.name}</span>
                {i() < outside().length - 1 ? ", " : ""}
              </>
            )}
          </For>
          .
        </span>
        <span class="text-muted">
          {counted() && outside().length === 1
            ? "Nothing covers for it, so an alarm on it that means outage or degraded counts against this system's health."
            : "Nothing covers for them, so an alarm on one that means outage or degraded counts against this system's health."}
          <Show when={alarmed() > 0}> {!counted() ? "Some have" : alarmed() === 1 ? (outside().length === 1 ? "It has" : "1 of them has") : `${alarmed()} of them have`} an open alarm now.</Show>
        </span>
        <Show when={props.placeHref}>
          {(href) => (
            <a href={withBase(href())} data-testid="place-in-slot" class="btn btn-quiet btn-xs ml-auto">
              Place in a slot
            </a>
          )}
        </Show>
      </div>
    </Show>
  );
}

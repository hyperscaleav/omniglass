import { Show } from "solid-js";
import Button from "./Button";
import AddComponentLink from "./AddComponentLink";
import { can, canFleet, useMe } from "../lib/auth";

// What a system with no components says (#2464): not an empty table but the
// idea (a system is what Omniglass monitors; a slot is a role in it a
// component fills) and the two ways to start. Add component opens the
// guided add-a-component flow (#2460) with this system filled in. Start from a standard is offered only
// while the system has none: the standard is what declares its slots.
// A component the reader may not read, in no slot, is listed nowhere, so only a
// reader of every component is told there are none (#4086).
export default function SystemEmpty(props: { systemId: string; hasStandard: boolean; onStandard: () => void }) {
  const me = useMe();
  const mayAdd = () => can(me.data, "component", "create") && can(me.data, "endpoint", "create");
  return (
    <div data-testid="system-empty" class="flex flex-col gap-3 rounded-box border border-dashed border-base-300 bg-base-100 p-5">
      <Show when={canFleet(me.data, "component", "read")}>
        <h3 class="text-sm font-semibold">No components yet</h3>
      </Show>
      <p class="max-w-prose text-[13px] text-base-content/70">
        A system is the thing Omniglass monitors: a conference setup, a signage wall. Each component fills a <strong>slot</strong>, a
        role the system needs (a main display, a codec). When too little of what fills a slot is working, an alarm opens on the system and sets its health.
      </p>
      <Show when={mayAdd()} fallback={<p class="text-xs text-muted">Adding a component needs <code>component:create</code> and <code>endpoint:create</code>.</p>}>
        <div class="flex flex-wrap gap-2">
          <AddComponentLink system={props.systemId} intent="action" label="Add component" />
          <Show when={!props.hasStandard}>
            <Button onClick={props.onStandard}>Start from a standard</Button>
          </Show>
        </div>
      </Show>
    </div>
  );
}

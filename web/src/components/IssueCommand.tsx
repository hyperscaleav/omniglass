import { entityLabel } from "../lib/entities";
import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Drawer from "./Drawer";
import IssueCommandForm from "./IssueCommandForm";
import { Plus, Zap } from "./icons";
import { createBoundCommands } from "../lib/bound_commands";
import { commandGap } from "../lib/command_form";

// What a component's commands lane offers beyond reading them (#1155, #2466):
// the Issue a command action, for a caller who may issue on a component a driver
// can reach, and, where nothing can reach it, the empty lane's answer to "why".
// Both ask the one reach (createBoundCommands), so they cannot disagree. The
// lane that draws them is the Timeline's; this file owns no list.
export type CommandTarget = {
  // The address the reads take (the uuid the view is addressed by) and what the
  // operator reads.
  component: string;
  name: string;
  // What a person reads it as: its label, else its name (the drawer's title).
  label?: string;
  componentId?: string;
  // The driver its product names, and the add-endpoint action (a caller who may
  // create one): the empty lane names the fix with them (#2466).
  productDriver?: string;
  onAddEndpoint?: () => void;
};

export function createCommandReach(target: () => CommandTarget | undefined) {
  const reach = createBoundCommands(() => target()?.componentId);
  const gap = createMemo(() => {
    const t = target();
    return t?.componentId ? commandGap(t.componentId, reach.endpoints(), reach.drivers(), t.productDriver) : undefined;
  });
  // Nothing can reach it: a caller who may issue, both reads landed, no command bound.
  const unreachable = () => reach.canIssue() && reach.ready() && reach.bound().length === 0 && reach.derived().length === 0;
  return { ...reach, gap, unreachable };
}

// IssueCommand is the lane header's action and its drawer.
export default function IssueCommand(props: { target: CommandTarget; reach: ReturnType<typeof createCommandReach> }): JSX.Element {
  const [issuing, setIssuing] = createSignal(false);
  return (
    <>
      <Show when={props.reach.canIssue() && (props.reach.bound().length > 0 || props.reach.derived().length > 0)}>
        <Button size="xs" intent="action" icon={Zap} onClick={() => setIssuing(true)}>Issue a command</Button>
      </Show>
      <Drawer open={issuing()} onClose={() => setIssuing(false)} title={`Issue a command to ${entityLabel(props.target)}`}>
        <IssueCommandForm component={props.target.component} name={props.target.name} componentId={props.target.componentId} types={props.reach.bound()} derived={props.reach.derived()} close={() => setIssuing(false)} />
      </Drawer>
    </>
  );
}

// NoReach is the empty lane's answer to "why can nothing be sent": the drivers
// its endpoints use that bind no command, which drivers do (its product's own
// first), and the way to add that endpoint.
const SHOWN_DRIVERS = 4;
export function NoReach(props: { gap?: ReturnType<typeof commandGap>; onAdd?: () => void }): JSX.Element {
  const g = () => props.gap;
  const offers = () => (g()?.offering ?? []).slice(0, SHOWN_DRIVERS);
  const more = () => Math.max(0, (g()?.offering.length ?? 0) - SHOWN_DRIVERS);
  return (
    <div class="flex flex-col gap-1.5" data-testid="commands-no-reach">
      <p>
        No commands issued to this component yet, and none can reach it:{" "}
        <Show when={g()?.attachedWithout.length} fallback={<>no driver is attached to its endpoints.</>}>
          its only driver{g()!.attachedWithout.length > 1 ? "s" : ""} (<span class="font-data">{g()!.attachedWithout.join(", ")}</span>) bind{g()!.attachedWithout.length > 1 ? "" : "s"} no command.
        </Show>
      </p>
      <Show when={offers().length > 0}>
        <p>
          <Show when={g()?.productDriver} fallback={<>An endpoint with one of these drivers would let it take commands: </>}>
            {(pd) => (
              <>
                Its product names <span class="font-data">{pd().driver}</span>, which offers {pd().commands.join(", ")}; an endpoint attached with it would let it take commands. Others:{" "}
              </>
            )}
          </Show>
          <For each={offers().filter((o) => o.driver !== g()?.productDriver?.driver)}>
            {(o, i) => (
              <>
                <Show when={i() > 0}>; </Show>
                <span class="font-data">{o.driver}</span> ({o.commands.join(", ")})
              </>
            )}
          </For>
          <Show when={more() > 0}>{` and ${more()} more`}</Show>.
        </p>
      </Show>
      <Show when={props.onAdd}>
        <div>
          <Button size="xs" intent="action" icon={Plus} onClick={() => props.onAdd!()}>Add an endpoint</Button>
        </div>
      </Show>
    </div>
  );
}

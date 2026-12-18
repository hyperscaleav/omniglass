import { Show, createSignal, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Drawer from "./Drawer";
import IssueCommandForm from "./IssueCommandForm";
import { Zap } from "./icons";
import { createBoundCommands } from "../lib/bound_commands";
import type { DerivedCommand } from "../lib/commands";

// Send command (#2466): the step that resolves the alarm the operator is
// reading. It opens the same IssueCommandForm the component's Timeline tab
// offers, with the component filled in, and is drawn only when the caller may
// issue a command AND a driver on one of the component's endpoints binds one
// (createBoundCommands, the same answer the panel's Issue button gives).
//
// The form lives in ONE host at the app shell, not in the row: a row can
// be rebuilt (a filter change, a new page), which would drop a form opened inside
// one (and what was typed in it). The row's button only asks the host to open.
type Request = { componentId: string; name: string; types: string[]; derived: DerivedCommand[] };
// Written from the host's cleanup, so the write is allowed in an owned scope.
const [request, setRequest] = createSignal<Request | undefined>(undefined, { ownedWrite: true });

export function useSendCommand(componentId: () => string) {
  const b = createBoundCommands(componentId);
  return { available: () => b.canIssue() && (b.bound().length > 0 || b.derived().length > 0), bound: b.bound, derived: b.derived };
}

export default function SendCommandButton(props: { componentId: string; name?: string; bound: string[]; derived?: DerivedCommand[]; words?: boolean }): JSX.Element {
  const name = () => props.name ?? props.componentId;
  return (
    <Button
      square={!props.words}
      size="xs"
      icon={Zap}
      label="Send command"
      title={`Send a command to ${name()}`}
      onClick={() => setRequest({ componentId: props.componentId, name: name(), types: props.bound, derived: props.derived ?? [] })}
    >
      Send command
    </Button>
  );
}

// SendCommandHost is the one drawer every Send command opens, mounted once in
// the shell. It rises above a blade's stack, since an alarm row often sits in one.
// The request lives outside the host so a row can set it, so the host clears it
// when it unmounts: a shell that ends with the session must not hand its open
// form to whoever signs in next.
export function SendCommandHost(): JSX.Element {
  onCleanup(() => setRequest(undefined));
  return (
    <Drawer open={!!request()} above onClose={() => setRequest(undefined)} title={`Issue a command to ${request()?.name ?? ""}`}>
      <Show when={request()} keyed>
        {(r) => <IssueCommandForm component={r.componentId} name={r.name} componentId={r.componentId} types={r.types} derived={r.derived} close={() => setRequest(undefined)} />}
      </Show>
    </Drawer>
  );
}

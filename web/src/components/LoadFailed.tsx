import { Show } from "solid-js";
import { isDenied } from "../api/client";
import { describeError } from "../lib/format";
import Button from "./Button";

// LoadFailed stands where a list's rows or "none" line would, on a list that
// could not load (#4398). A list the person may not see says that instead, with
// no Retry, since asking again cannot work (#4490).
export default function LoadFailed(props: { what: string; error: unknown; onRetry?: () => void; retrying?: boolean }) {
  const denied = () => isDenied(props.error);
  return (
    <div role="alert" class={["alert alert-soft py-1.5 text-xs", { "alert-error": !denied(), "alert-warning": denied() }]}>
      <span class="flex-1">
        <Show when={!denied()} fallback={<>You may not see {props.what}.</>}>
          Could not load {props.what}: {describeError(props.error)}
        </Show>
      </span>
      <Show when={props.onRetry && !denied()}>
        <Button reads size="xs" loading={props.retrying} onClick={() => props.onRetry!()}>Retry</Button>
      </Show>
    </div>
  );
}

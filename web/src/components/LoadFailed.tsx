import { Show } from "solid-js";
import { describeError } from "../lib/format";
import Button from "./Button";

// LoadFailed stands where a list's rows or "none" line would, on a list that
// could not load (#4398).
export default function LoadFailed(props: { what: string; error: unknown; onRetry?: () => void; retrying?: boolean }) {
  return (
    <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs">
      <span class="flex-1">Could not load {props.what}: {describeError(props.error)}</span>
      <Show when={props.onRetry}>
        <Button reads size="xs" loading={props.retrying} onClick={() => props.onRetry!()}>Retry</Button>
      </Show>
    </div>
  );
}

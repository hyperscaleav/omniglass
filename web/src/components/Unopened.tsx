import { Show } from "solid-js";
import LoadFailed from "./LoadFailed";

// Unopened stands where one record's panel would: still being read, could not
// be read, or, only on the server's word, not there (#4398).
export default function Unopened(props: { noun: string; pending: boolean; error: unknown; retrying?: boolean; onRetry: () => void }) {
  const lost = () => !!props.error && (props.error as { status?: number }).status !== 404;
  return (
    <Show when={!props.pending} fallback={<p class="py-8 text-center text-sm text-faint">Loading…</p>}>
      <Show when={lost()} fallback={<p class="py-8 text-center text-sm text-faint">This {props.noun} is no longer available.</p>}>
        <LoadFailed what={`this ${props.noun}`} error={props.error} retrying={props.retrying} onRetry={props.onRetry} />
      </Show>
    </Show>
  );
}

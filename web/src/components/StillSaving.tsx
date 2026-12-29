import { Show } from "solid-js";

// What a panel says once its save has gone unanswered (#4180): the person may
// leave it, and is told how it ends (lib/leave_guard).
export default function StillSaving(props: { when: boolean; class?: string; note?: string }) {
  return (
    <Show when={props.when}>
      <p role="status" class={["text-sm text-soft", props.class]}>
        {props.note ?? "Still saving. The server has not answered yet. You can leave, and you will be told how it ends."}
      </p>
    </Show>
  );
}

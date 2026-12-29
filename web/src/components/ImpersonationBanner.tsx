import { Show } from "solid-js";
import { actingAs, dismissEnded, endedAs, stopImpersonating } from "../lib/impersonation";
import { toast } from "../lib/toast";
import Button from "./Button";

// A persistent banner shown while impersonating another user, so the operator
// always knows whose eyes they are seeing through and can stop. The server
// enforces the actual read-only (view-as) and audit; this is the visible cue.
// When the session ends by itself, the same strip says so on the operator's own
// page, until dismissed.
export default function ImpersonationBanner() {
  const stop = async () => {
    const r = await stopImpersonating();
    if (!r.ok) toast.error("Could not stop", { body: () => r.message });
  };
  return (
    <>
      <Show when={actingAs()}>
        {(a) => (
          <div class="flex h-6 flex-none items-center gap-2 border-b border-warning/40 bg-warning/15 px-4 text-xs leading-none" role="status" data-testid="impersonation-banner">
            <span class="badge badge-warning badge-xs font-semibold uppercase tracking-wide">
              {a().mode === "view_as" ? "Viewing as" : "Acting as"}
            </span>
            <span class="font-medium">{a().target}</span>
            <span class="text-muted">
              {a().mode === "view_as" ? "read-only" : "changes are attributed to both you and them"}
            </span>
            <span class="flex-1" />
            <Button reads intent="warn" size="xs" class="h-5 min-h-0" onClick={() => void stop()}>Stop</Button>
          </div>
        )}
      </Show>
      <Show when={!actingAs() && endedAs()}>
        {(e) => (
          <div class="flex min-h-6 flex-none items-center gap-2 border-b border-info/40 bg-info/15 px-4 py-0.5 text-xs" role="status" data-testid="impersonation-ended">
            <span>
              {e().mode === "view_as" ? "Viewing as" : "Acting as"} <span class="font-medium">{e().target}</span> has ended. You are back in your own view.
              {e().mode === "act_as" ? " Anything you had not saved was not sent." : ""}
            </span>
            <span class="flex-1" />
            <Button reads intent="quiet" size="xs" class="h-5 min-h-0" onClick={dismissEnded}>Dismiss</Button>
          </div>
        )}
      </Show>
    </>
  );
}

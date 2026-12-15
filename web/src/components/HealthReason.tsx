import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

// HealthReason (#2459): why a system reads as it does, "alarm on slot display: A
// slot has fewer working members than it needs". It always sits beside the
// health badge, so it does not repeat the state the badge says (#3645). The
// server words it (health.SystemReason, from the same inputs as the health), so
// the console only says what the health read says. Nothing for a healthy system (a calm
// fleet stays calm, ADR-0154: the badge already says it), nor when the read
// carries no reason (a location's report, or an older server).
export default function HealthReason(props: { health?: string; reason?: string }): JSX.Element {
  return (
    <Show when={props.health && props.health !== "healthy" && props.reason}>
      <span data-testid="health-reason" class="text-base-content/70">
        {props.reason}
      </span>
    </Show>
  );
}

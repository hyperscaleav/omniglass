import { Show } from "solid-js";

import Tooltip from "./ui/Tooltip";
import { impactedWords, type AlarmRoot } from "../lib/consequence";
import { withBase } from "../lib/base";

// ImpactedBy is what a health header adds beside the badge when the owner is
// impacted (#3102, ADR-2895): every alarm pulling it down is a consequence of
// an upstream's outage, so it reads "Outage · impacted by <root>", the root's
// component linked. The server names the root only to a reader who may open
// it; otherwise it reads "impacted by an upstream outage".
export default function ImpactedBy(props: { health?: { health?: string; cause?: string; root_alarm?: AlarmRoot } | null }) {
  return (
    <Show when={impactedWords(props.health)}>
      <Tooltip
        as="span"
        tabIndex={0}
        data-testid="impacted-by"
        class="text-sm text-base-content/80"
        content="Not its own fault: every alarm pulling this down is a consequence of an upstream outage. It recovers when the root does; the root alarm pages for it."
      >
        <span class="text-faint">· </span>impacted by{" "}
        <Show when={props.health?.root_alarm} fallback="an upstream outage">
          {(r) => <a href={withBase(`/components/${r().component_id}`)} class="font-data font-semibold hover:underline">{r().component}</a>}
        </Show>
      </Tooltip>
    </Show>
  );
}

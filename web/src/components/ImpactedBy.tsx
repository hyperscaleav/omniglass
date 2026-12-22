import { Show } from "solid-js";

import Tooltip from "./ui/Tooltip";
import { healthRoot } from "../lib/caused";
import { withBase } from "../lib/base";

// ImpactedBy is the root a health header names beside the badge. Impacted
// (#3102, ADR-2895): every alarm pulling the owner down is caused by an
// upstream's outage, so it reads "impacted by <root>". A system's own outage
// reads "caused by <root>" (#3645). The root's page is linked, a component's or
// a child system's. A root the reader may not open is named as plain text, its
// component's name with no link (ADR-3633); with no root named it reads
// "impacted by an upstream outage".
const HINT = {
  "impacted by": "Not its own fault: an upstream outage caused every alarm pulling this down. It recovers when the upstream does, and the upstream's alarm pages for it.",
  "caused by": "Where it starts: the alarm on this one explains the alarm that sets the system's health.",
} as const;

export default function ImpactedBy(props: { health?: Parameters<typeof healthRoot>[0] }) {
  return (
    <Show when={healthRoot(props.health)}>
      {(r) => {
        const href = () => {
          const root = r();
          return root.kind === "words" ? undefined : withBase(`/${root.kind === "system" ? "systems" : "components"}/${root.id}`);
        };
        return (
          <Tooltip as="span" tabIndex={0} data-testid="impacted-by" class="text-sm text-base-content/80" content={HINT[r().lead]}>
            <span class="text-faint">· </span>{r().lead}{" "}
            <Show when={href()} fallback={r().name}>
              {(to) => <a href={to()} class="font-data font-semibold hover:underline">{r().name}</a>}
            </Show>
          </Tooltip>
        );
      }}
    </Show>
  );
}

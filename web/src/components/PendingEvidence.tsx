import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";
import { disagreeing, evidenceWords, type Proposal } from "../lib/dependencies";

// PendingEvidence is what a proposed dependency rests on (#2875): the tables of the
// network switch that say what is plugged into its port, each once, with every entry
// on its tip, and the other ports its tables name when they disagree.
export default function PendingEvidence(props: { proposal: Proposal }): JSX.Element {
  const words = () => (props.proposal.evidence ?? []).map(evidenceWords);
  const sources = () => [...new Set(words().map((w) => w.source))];
  const ports = () => disagreeing(props.proposal).map((e) => e.port).join(", ");
  return (
    <>
      <Show when={sources().length > 0}>
        <Tooltip as="span" tabIndex={0} class="underline decoration-dotted" content={<span class="flex flex-col gap-0.5"><For each={words()}>{(w) => <span>{w.source}: {w.words}</span>}</For></span>}>
          {sources().join(", ")}
        </Tooltip>
      </Show>
      <Show when={ports()}>
        <span data-testid="dep-proposal-disagrees" class="text-warning">also seen on {ports()}</span>
      </Show>
    </>
  );
}

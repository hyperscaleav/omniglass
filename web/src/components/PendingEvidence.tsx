import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";
import { disagreeing, evidenceWords, type ProposedConnection } from "../lib/approvals";

// PendingEvidence is what a proposed connection rests on (#2875): the network switch's
// table entries that say what is plugged into its port, and the other ports its tables
// name when they disagree.
export default function PendingEvidence(props: { connection: ProposedConnection }): JSX.Element {
  const p = () => props.connection;
  return (
    <section data-testid="proposal-evidence" class="flex flex-col gap-1.5 text-xs">
      <ul class="flex flex-col gap-1">
        <For each={p().evidence ?? []} keyed={(e) => `${e.table}:${e.row}:${e.field}`}>
          {(e) => {
            const w = evidenceWords(e());
            return (
              <li class="flex items-baseline gap-1.5">
                <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-xs flex-none font-data" content={`${e().table} row ${e().row}, ${e().field}`}>{w.source}</Tooltip>
                <span>{w.words}</span>
              </li>
            );
          }}
        </For>
      </ul>
      <Show when={disagreeing(p()).length > 0}>
        <p data-testid="proposal-disagrees" class="text-warning">
          The tables disagree: an entry puts it on {disagreeing(p()).map((e) => e.port).join(", ")}. LLDP, the neighbor's own word, names port {p().upstream_port}.
        </p>
      </Show>
    </section>
  );
}

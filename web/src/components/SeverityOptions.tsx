import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { entityLabel } from "../lib/entities";
import { useSeverity } from "../lib/severity";
import { NO_SEVERITY_WORDS } from "../lib/rule_words";

// SeverityOptions are the options of every rule's severity choice, either
// tier (#3329, one model): the levels most severe first, a level that puts its
// owner in outage saying so, then the informational choice where the field
// may have none. selected marks the chosen one, for a select that reads its
// value from its options.
export default function SeverityOptions(p: { selected?: string; informational?: boolean }): JSX.Element {
  const scale = useSeverity();
  return (
    <>
      <For each={[...scale().levels].reverse()}>
        {(l) => <option value={l.name} selected={p.selected === undefined ? undefined : l.name === p.selected}>{entityLabel(l)}{l.outage ? " (outage)" : ""}</option>}
      </For>
      <Show when={p.informational !== false}>
        <option value="" selected={p.selected === undefined ? undefined : !p.selected}>{NO_SEVERITY_WORDS}</option>
      </Show>
    </>
  );
}

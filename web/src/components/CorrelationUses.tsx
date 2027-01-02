import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Eyebrow from "./Eyebrow";
import EntityLink from "./EntityLink";
import { useRead } from "../lib/read";
import { correlationRulesQuery, type CorrelationRule } from "../lib/correlation_rules";
import { catalogAddress } from "../lib/catalog_key";
import { entityLabel } from "../lib/entities";
import { PILL_NEUTRAL } from "../lib/subscriptions";

// The correlation rules that can apply to an event rule's alarm (#3759): those
// that explain it, those that name it as a cause, and those that only relate it. Rules match on the value
// an event rule reads, so this is a match on that value. Nothing is drawn where
// there are none.
const HINT = "Rules that match the value this rule reads. Caused by: they can group its alarm under another. Can cause: they can group another under it. Related to: they show another event beside it.";

export default function CorrelationUses(p: { sampleKey: string }): JSX.Element {
  const rules = useRead(correlationRulesQuery);
  const reads = (side: CorrelationRule["event"]) => side.some((e) => e.sample_key === p.sampleKey);
  const named = () => (rules.data ?? []).filter((r) => reads(r.event) || reads(r.related_event));
  const side = (r: CorrelationRule) =>
    r.type === "related_to" ? "Related to" : !reads(r.event) ? "Can cause" : !reads(r.related_event) ? "Caused by" : "Both";
  const word = (r: CorrelationRule) => (r.enabled ? <span class="badge badge-soft badge-success badge-sm">on</span> : <span class={PILL_NEUTRAL}>off</span>);
  return (
    <Show when={named().length > 0}>
      <section class="flex flex-col gap-2" aria-label="Correlation rules">
        <Eyebrow label="Correlation rules" hint={HINT} />
        <ul class="flex flex-col gap-1">
          <For each={named()} keyed={(r) => r.id}>
            {(r) => (
              <li class="flex items-center gap-2 text-sm">
                <span class="w-20 shrink-0 text-faint">{side(r())}</span>
                <span class="min-w-0 flex-1 truncate"><EntityLink kind="correlation_rule" entity={{ name: catalogAddress(r()), label: entityLabel(r()) }} /></span>
                {word(r())}
              </li>
            )}
          </For>
        </ul>
      </section>
    </Show>
  );
}

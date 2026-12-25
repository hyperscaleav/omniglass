import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Tooltip from "./ui/Tooltip";
import { Check, X } from "./icons";
import { withBase } from "../lib/base";
import { useRead, revalidated } from "../lib/read";
import { componentsQuery } from "../lib/components";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { entityLabel } from "../lib/entities";
import { DEPENDENCY_WORDS, joinedOn } from "../lib/joined";
import { relationshipsHref } from "../lib/relationships";
import { acceptProposal, dependenciesQuery, disagreeing, dismissProposal, evidenceWords, proposalsQuery, refusalWords, type Proposal } from "../lib/dependencies";

// ProposedRelationships is what discovery found evidence for and nobody has
// decided yet (#2875): a component plugged into a network switch's port, with the
// table entries that say so. Accept makes it a relationship; Dismiss turns it down,
// and it is not proposed again. A switch lists every proposal on its ports, a
// component its own. A decision needs update on the component plugged in; the
// server is the authority on each one. It draws nothing while there is none.
const HINT =
  "What a network switch's tables say is plugged into its ports: the neighbor's own name and MAC address, and the addresses learned on each port. Nothing is recorded until someone accepts one, and a dismissed one is not proposed again.";

export default function ProposedRelationships(props: { component: string; canDecide: boolean }): JSX.Element {
  const proposalsQ = useRead(proposalsQuery, () => [props.component] as const, { refetchInterval: LEAF_POLL_MS });
  const proposals = createMemo(() => proposalsQ.data ?? []);
  const components = useRead(componentsQuery, () => proposals().length > 0 && ([] as const));
  const labelOf = (id: string, name: string) => entityLabel((components.data ?? []).find((c) => c.id === id) ?? { name });

  // The proposal a decision is in flight for, and a refusal keyed by the proposal it
  // answers, shown beside that proposal's buttons.
  const [deciding, setDeciding] = createSignal<string | null>(null);
  const [refusal, setRefusal] = createSignal<{ id: string; words: string } | null>(null);

  async function decide(p: Proposal, accept: boolean) {
    setDeciding(p.id);
    setRefusal(null);
    try {
      if (accept) await acceptProposal(p.id);
      else await dismissProposal(p.id);
      await revalidated([proposalsQuery.keyFor(props.component), dependenciesQuery.keyFor(props.component)]);
    } catch (e) {
      setRefusal({ id: p.id, words: refusalWords(e) });
      const status = (e as { status?: number } | null)?.status;
      if (status === 404 || status === 409) void revalidated(proposalsQuery.keyFor(props.component));
    } finally {
      setDeciding(null);
    }
  }

  return (
    <Show when={proposals().length > 0}>
      <section data-testid="proposed" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow label={`Proposed (${proposals().length})`} hint={HINT} />
        <ul data-testid="dep-proposals" class="mt-2 divide-y divide-base-300 rounded-field border border-dashed border-base-300">
          <For each={proposals()} keyed={(p) => p.id}>
            {(p) => {
              const who = () => labelOf(p().component_id, p().component);
              const on = () => labelOf(p().upstream_id, p().upstream);
              const at = () => joinedOn(p());
              const words = () => DEPENDENCY_WORDS[p().kind].up.verb;
              const whole = () => `${who()} ${words()} ${on()}${at() ? `, ${at()}` : ""}`;
              return (
                <li data-testid={`dep-proposal-${p().id}`} class="flex flex-col gap-1 px-3 py-2">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="min-w-40 flex-1 break-words">
                      <a href={withBase(relationshipsHref("component", p().component_id))} class="hover:underline">{who()}</a>
                      <span class="text-muted"> {words()} </span>
                      <a href={withBase(relationshipsHref("component", p().upstream_id))} class="hover:underline">{on()}</a>
                      <Show when={at()}><span class="text-muted">, {at()}</span></Show>
                    </span>
                    <Show when={props.canDecide}>
                      <Button size="xs" intent="action" icon={Check} label={`Accept ${whole()}`} loading={deciding() === p().id} disabled={!!deciding()} onClick={() => void decide(p(), true)}>Accept</Button>
                      <Button size="xs" icon={X} label={`Dismiss ${whole()}`} disabled={!!deciding()} onClick={() => void decide(p(), false)}>Dismiss</Button>
                    </Show>
                  </div>
                  <ul class="flex flex-col gap-0.5 pl-1 text-xs text-base-content/70">
                    <For each={p().evidence ?? []} keyed={(e) => `${e.table}:${e.row}:${e.field}`}>
                      {(e) => {
                        const w = evidenceWords(e());
                        return (
                          <li class="flex items-baseline gap-1.5">
                            <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-xs font-data" content={`${e().table} row ${e().row}, ${e().field}`}>{w.source}</Tooltip>
                            <span>{w.words}</span>
                          </li>
                        );
                      }}
                    </For>
                  </ul>
                  <Show when={disagreeing(p()).length > 0}>
                    <p data-testid="dep-proposal-disagrees" class="text-xs text-warning">
                      The tables disagree: an entry puts it on {disagreeing(p()).map((e) => e.port).join(", ")}. LLDP, the neighbor's own word, names port {p().port}.
                    </p>
                  </Show>
                  <Show when={refusal()?.id === p().id}>
                    <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-1.5 text-xs text-error">{refusal()!.words}</div>
                  </Show>
                </li>
              );
            }}
          </For>
        </ul>
      </section>
    </Show>
  );
}

import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { DecisionSaid, ItemNotes, LinkedNow, ThingLink, linkedNow } from "./ApprovalPieces";
import Button from "./Button";
import Drawer from "./Drawer";
import InfoTip from "./InfoTip";
import PendingEvidence from "./PendingEvidence";
import Time from "./Time";
import { Check, X } from "./icons";
import { mayApprove } from "../lib/approvals";
import type { Decisions } from "../lib/decisions";
import { entityLabel } from "../lib/entities";
import { joinedWords } from "../lib/joined";
import type { ShownRow } from "../lib/relationship_tree";

// PendingPanel is the side panel of a pending row (#4036): what approving it links, what
// the match compared, since when, what would come through, what it is linked to now, and
// the decision. An ambiguous match has its choice here too, with room for where each
// candidate is.
export default function PendingPanel(props: { row: ShownRow; ofOne: boolean; d: Decisions<ShownRow>; decidable: boolean; wheres: ReadonlyMap<string, string>; iconOf: (thing: { kind?: string; id?: string }) => JSX.Element; now: number; closing: boolean; onClose: () => void }): JSX.Element {
  const r = () => props.row;
  const a = () => r().approval;
  const choices = () => a()?.choices ?? [];
  // On its service's page an ambiguous match has a choice to make; on a candidate's own
  // page it is settled, as that candidate.
  const picks = () => !r().other && choices().length > 0;
  const chosen = () => r().choice ?? props.d.chosen(r());
  const target = () => (picks() ? choices().find((c) => c.id === props.d.chosen(r())) : r().other);
  const Row = (p: { k: string; hint?: string; children: JSX.Element }) => (<><dt class="flex items-center gap-1 self-start text-faint">{p.k}<Show when={p.hint}>{(h) => <InfoTip text={h()} label={p.k} />}</Show></dt><dd class="min-w-0">{p.children}</dd></>);
  const ready = () => !a() || mayApprove(a()!, chosen());
  // One that went through closes the panel; a refusal is said here, with the row still
  // open. The values a system's link brings have no commands with them.
  const decide = async (which: "approve" | "reject") => {
    await props.d.decide(which, [r()]);
    if (props.d.said()?.tone === "ok") props.onClose();
  };
  const toSystem = () => (a()?.permissions ?? []).some((p) => p.permission === "system:update") || target()?.kind === "system";
  return (
    <Drawer
      open={!props.closing}
      onClose={props.onClose}
      title={<span class="flex min-w-0 items-center gap-2">{props.iconOf({ kind: target()?.kind ?? r().kind, id: target()?.id })}<span class="truncate">{picks() && target() ? entityLabel(target()!) : r().label}</span></span>}
      footer={
        <Show when={props.decidable}>
          <div class="flex justify-end gap-2">
            <Button size="sm" icon={X} disabled={!!props.d.busy()} onClick={() => void decide("reject")}>Reject</Button>
            <Button size="sm" intent="action" icon={Check} loading={props.d.busy() === "approve"} disabled={!!props.d.busy() || !ready()} onClick={() => void decide("approve")}>Approve</Button>
          </div>
        </Show>
      }
    >
      <div data-testid="pending-panel" class="flex flex-col gap-4 text-sm">
        <Show when={props.d.said()?.tone !== "ok"}><DecisionSaid of={props.d} class="py-2" /></Show>
        <span class="badge badge-sm badge-soft badge-warning self-start">pending</span>
        <Show when={picks()}>
          <fieldset class="flex flex-col gap-1">
            <legend class="mb-1 text-xs text-faint">Link it to</legend>
            <For each={choices()}>
              {(c) => (
                <label class={["flex cursor-pointer items-start gap-2.5 rounded-box border px-3 py-2 hover:border-base-content/30", { "border-primary/60 bg-primary/[0.07]": props.d.chosen(r()) === c.id, "border-base-300": props.d.chosen(r()) !== c.id }]}>
                  <input type="radio" name="link-to" class="radio radio-xs mt-0.5" checked={props.d.chosen(r()) === c.id} disabled={!props.decidable} onChange={() => props.d.choose(r(), c.id)} />
                  <span class="flex min-w-0 flex-col"><span class="flex items-center gap-2">{props.iconOf(c)}{entityLabel(c)}</span><Show when={props.wheres.get(c.id)}>{(w) => <span class="text-xs text-muted">{w()}</span>}</Show></span>
                </label>
              )}
            </For>
          </fieldset>
        </Show>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1.5 text-xs">
          <Row k="Relationship">{joinedWords(r())}</Row>
          <Show when={r().cable}><Row k="Connection">{r().cable}</Row></Show>
          <Show when={!picks() && r().where}><Row k="Location">{r().where}</Row></Show>
          <Show when={choices().find((c) => c.id === chosen())?.slot}>{(slot) => <Row k="Slot" hint="Approving also puts the service in this slot of the system. It does not make it one of the system's components.">{entityLabel(slot())}</Row>}</Show>
          <Show when={a() && linkedNow(a()!)}><Row k="Linked now"><LinkedNow item={a()!} wheres={props.wheres} /></Row></Show>
          <Show when={r().record}><Row k="Record"><span class="break-all font-data">{r().record}</span></Row></Show>
          <Show when={r().what}>{(w) => <Row k="Reported as">{w()}</Row>}</Show>
          <Show when={a()}>
            {(x) => (
              <Row k="Matched on">
                {x().matched_on.field} <span class="font-data">{x().matched_on.value}</span>
                <Show when={(x().matched_on.components ?? []).length > 0}><span class="text-muted">, on <For each={x().matched_on.components ?? []}>{(c, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...c} /></>}</For></span></Show>
              </Row>
            )}
          </Show>
          <Show when={a()?.kind === "ambiguous_match" && !picks()}>
            <Row k="Matches" hint="Approving links it to this one, and rejecting turns it down for all of them.">{a()!.more ? `more than ${a()!.found - 1}` : a()!.found} things</Row>
          </Show>
          <Show when={a()?.proposed_at ?? r().proposal?.proposed_at}>{(at) => <Row k="Pending since"><Time iso={at()} now={props.now} /></Row>}</Show>
          <Show when={a()}><Row k="Comes through">{toSystem() ? "Values" : "Values and commands"}</Row></Show>
        </dl>
        <Show when={r().proposal}>{(p) => <PendingEvidence proposal={p()} />}</Show>
        <Show when={a()}>{(x) => <div class="flex flex-col text-xs"><ItemNotes item={x()} chosen={chosen()} ofOne={props.ofOne} /></div>}</Show>
      </div>
    </Drawer>
  );
}

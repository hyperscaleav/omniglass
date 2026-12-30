import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import Button from "./Button";
import Picker, { type PickerOption } from "./ui/Picker";
import Truncate from "./ui/Truncate";
import { Check, X } from "./icons";
import { withBase } from "../lib/base";
import { missingLines, type Approval, type MissingLine } from "../lib/approvals";
import type { Decisions } from "../lib/decisions";
import { entityLabel } from "../lib/entities";
import { joinedBy, joinedWords } from "../lib/joined";
import { endHref, relationshipsHref } from "../lib/relationships";

// The pieces of a pending item (#3761), shared by the Approvals
// page and a Relationships tab's grid (#4036): what it may link to, what the reader
// is missing, and the buttons that decide the picked ones.

// A link to a component or system, by what it reads as. The service whose records
// these are opens where its links are listed.
export const ThingLink = (p: { kind: string; id: string; name: string; label?: string; service?: boolean; class?: string }) => (
  <a href={withBase(p.service ? relationshipsHref(p.kind, p.id) : endHref(p.kind, p.id))} class={p.class ?? "link link-hover"} onClick={(e: MouseEvent) => e.stopPropagation()}>
    {entityLabel(p)}
  </a>
);

export type Choice = NonNullable<Approval["choices"]>[number];

// Fills is the slot of the system that approving fills with the service (#3756),
// nothing for one that only links.
export const Fills = (p: { choice: Choice | undefined }) => (
  <Show when={p.choice?.slot}>
    {(s) => <span class="text-muted" data-testid="approval-slot">{`Slot: ${entityLabel(s())}`}</span>}
  </Show>
);

// movesFrom is what a link move would take the link off. A re-point links to what
// its other record is linked to already, so it moves from nothing else.
export const movesFrom = (a: Approval) => (a.kind === "re_point" ? undefined : a.current);

// The server says when the match found more than it names: found then counts one
// past the things it names, some of which the caller may not see.
const named = (a: Approval) => (a.more ? a.found - 1 : a.found);

// ChoicePicker is the choice an ambiguous match needs: its candidates by name, each
// with its whole path under it, so two of one name are told apart by where they are
// (#3835). A candidate whose place the reader cannot read has no path. The value is
// the uuid, the only thing a choice is sent as.
export function ChoicePicker(props: { item: Approval; wheres: ReadonlyMap<string, string>; chosen: string; onChoose: (id: string) => void }): JSX.Element {
  const options = (): PickerOption[] => (props.item.choices ?? []).map((c) => ({ value: c.id, label: entityLabel(c), detail: props.wheres.get(c.id) || undefined }));
  return (
    <div class="flex min-w-0 flex-col gap-0.5" data-testid="approval-choice">
      <Picker
        options={options()}
        value={props.chosen || null}
        onChange={(v) => props.onChoose(v ?? "")}
        aria-label={`What ${props.item.subject.name} links to`}
        placeholder={`Choose one of ${props.item.more ? `more than ${named(props.item)}` : props.item.found}…`}
        emptyText="None of them"
      />
      <Show when={props.chosen && props.wheres.get(props.chosen)}>
        {(w) => (
          <span class="min-w-0 text-xs" data-testid="approval-chosen-where">
            <Truncate start class="text-muted" text={w()} />
          </span>
        )}
      </Show>
      <Fills choice={(props.item.choices ?? []).find((c) => c.id === props.chosen)} />
    </div>
  );
}

// LinkedNow is what a pending item's record is linked to today: its name and where it
// is, or that the reader cannot see it.
export const linkedNow = (a: Approval): boolean => !!movesFrom(a) || (a.kind !== "re_point" && !!a.current_hidden);
export const LinkedNow = (p: { item: Approval; wheres: ReadonlyMap<string, string> }): JSX.Element => (
  <Show when={movesFrom(p.item)} fallback="something you cannot see">
    {(cur) => <><ThingLink {...cur()} /><Show when={p.wheres.get(cur().id)}>{(w) => <>, {w()}</>}</Show></>}
  </Show>
);

// ItemNotes is what else approving an item means: choices the reader cannot see, the
// connection it ends, what else is proposed on the port, and what they are missing to
// approve it.
export function ItemNotes(props: { item: Approval; chosen: string; ofOne?: boolean }): JSX.Element {
  const a = () => props.item;
  const choices = () => a().choices ?? [];
  const hidden = () => Math.max(0, named(a()) - choices().length);
  return (
    <>
      <Show when={hidden() > 0}>
        <span class="text-faint">{`${choices().length > 0 || a().kind === "ambiguous_match" ? "and " : ""}${hidden()} you cannot see`}</span>
      </Show>
      <Show when={a().more}>
        <span class="text-faint">and more besides</span>
      </Show>
      <For each={a().connection?.ends ?? []} keyed={(e) => e.relationship_id}>
        {(e) => <span data-testid="approval-ends">{`Ends: ${joinedWords(joinedBy(e().kind, "down", e().upstream_port))}`}</span>}
      </For>
      <Show when={(a().connection?.also_proposed ?? []).length > 0}>
        <span class="text-warning" data-testid="approval-also-proposed">
          One device on this port, also proposed: <For each={a().connection?.also_proposed ?? []}>{(c, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...c} /></>}</For>
        </span>
      </Show>
      <For each={missingLines(a(), props.chosen || undefined, props.ofOne)}>
        {(m) => (
          <span data-testid="approval-missing">
            <Missing line={m} />
          </span>
        )}
      </For>
    </>
  );
}

// Missing names the permissions the reader lacks, and what they are missing on.
export const Missing = (p: { line: MissingLine }) => (
  <span class="text-warning">
    Missing <span class="font-data">{p.line.permissions}</span> on{" "}
    <For each={p.line.on}>{(t, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...t} /></>}</For>
  </span>
);

// DecisionSaid is what became of the last batch.
export function DecisionSaid<T>(props: { of: Decisions<T>; class?: string }): JSX.Element {
  return (
    <Show when={props.of.said()}>
      {(s) => (
        <div
          role="status"
          class={["alert alert-soft text-sm", props.class ?? "", { "alert-success": s().tone === "ok", "alert-warning": s().tone === "warn", "alert-error": s().tone === "error" }]}
          data-testid="approvals-said"
        >
          <span class="flex-1">{s().text}</span>
          <Button reads square size="xs" icon={X} label="Dismiss" onClick={() => props.of.dismiss()} />
        </div>
      )}
    </Show>
  );
}

// DecisionButtons approve or reject what is picked.
export function DecisionButtons<T>(props: { of: Decisions<T>; size?: "xs" }): JSX.Element {
  const d = () => props.of;
  const leftOut = () => d().selected().length - d().approvable().length;
  return (
    <>
      <Button
        intent="action"
        size={props.size}
        icon={Check}
        title={leftOut() > 0 ? `${leftOut()} picked with no choice you may approve` : "Approve the picked items"}
        loading={d().busy() === "approve"}
        disabled={d().approvable().length === 0 || d().busy() !== null}
        onClick={() => void d().decide("approve")}
      >
        {d().approvable().length > 0 ? `Approve ${d().approvable().length}` : "Approve"}
      </Button>
      <Button
        icon={X}
        size={props.size}
        title="Reject the picked items"
        loading={d().busy() === "reject"}
        disabled={d().selected().length === 0 || d().busy() !== null}
        onClick={() => void d().decide("reject")}
      >
        {d().selected().length > 0 ? `Reject ${d().selected().length}` : "Reject"}
      </Button>
    </>
  );
}

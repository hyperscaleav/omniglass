import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";

import { ChoicePicker, DecisionButtons, DecisionSaid, Fills, ItemNotes, LinkedNow, ThingLink, linkedNow, movesFrom, type Choice } from "./ApprovalPieces";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import MatchedOn from "./MatchedOn";
import Time from "./Time";
import FlatTable, { type FlatColumn } from "./FlatTable";
import Tooltip from "./ui/Tooltip";
import Truncate from "./ui/Truncate";
import { entityLabel } from "../lib/entities";
import { revalidated, useRead } from "../lib/read";
import { wherePaths } from "../lib/relationships";
import { wherePath } from "../lib/system_name";
import { componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { createDecisions } from "../lib/decisions";
import { APPROVALS_PREFIX, KIND_HINTS, choiceOf, decideApprovals, kindWord, mayApprove, countText, type Approval } from "../lib/approvals";

// ApprovalList is what is pending, to pick and approve or reject
// together (#3761, #3889), on the Approvals page. An item with several choices is
// approved once one is chosen in its row. A component's or a system's own page has
// what is pending on it in its Relationships tab, by the same rules (#4036).
//
// The server holds each item to what a link takes on both ends (#3889): the list
// only greys out what the reader may not approve and names what is missing, and after a batch it says what went
// through and what was refused. It draws nothing when nothing is pending, but for
// what became of the last batch.

const KIND_PILL: Record<string, string> = {
  first_match: "badge badge-sm badge-soft badge-success",
  ambiguous_match: "badge badge-sm badge-soft badge-warning",
  link_move: "badge badge-sm badge-soft badge-info",
  re_point: "badge badge-sm badge-soft badge-accent",
};

export default function ApprovalList(props: { rows: Approval[] }): JSX.Element {
  // Where each choice is, read from the lists the Relationships card reads: a
  // platform's list holds many things of one name, told apart by their place.
  const need = () => props.rows.length > 0 && ([] as const);
  const components = useRead(componentsQuery, need);
  const systems = useRead(systemsQuery, need);
  const locations = useRead(locationsQuery, need);
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const componentById = createMemo(() => byId(components.data));
  const systemById = createMemo(() => byId(systems.data));
  const locationById = createMemo(() => byId(locations.data));
  const pathOf = (c: Choice): string[] => {
    const kind = c.kind === "system" ? "system" : "component";
    const hit = (kind === "system" ? systemById() : componentById()).get(c.id);
    return hit ? wherePath(hit, kind, systemById(), locationById()) : [];
  };
  // An item's candidates by uuid, each with its whole path, as the
  // Relationships card's Location column reads it (#3835).
  const wheresOf = (a: Approval) =>
    wherePaths([...(a.choices ?? []), ...(movesFrom(a) ? [movesFrom(a)!] : [])].map((c) => ({ key: c.id, label: entityLabel(c), name: c.name, path: pathOf(c) })));

  // Only what the reader may approve can be picked: a row they cannot says what
  // they are missing, and how many of its choices they cannot see.
  const d = createDecisions<Approval>({
    items: () => props.rows,
    id: (a) => a.id,
    mayPick: (a) => a.can_approve,
    mayApprove,
    choiceOf,
    send: decideApprovals,
    decided: () => revalidated(APPROVALS_PREFIX),
  });

  const columns = createMemo((): FlatColumn<Approval>[] => [
    {
      key: "pick",
      label: "Pick",
      headClass: "w-8",
      head: () => (
        <input type="checkbox" class="checkbox checkbox-sm" aria-label="Pick every item" checked={d.allPicked()} onChange={d.toggleAll} />
      ),
      cell: (a) => (
        <input
          type="checkbox"
          class="checkbox checkbox-sm"
          aria-label={`Pick ${a.subject.name}`}
          checked={d.picked(a)}
          disabled={!a.can_approve}
          onChange={() => d.toggle(a)}
          data-testid="approval-pick"
        />
      ),
    },
    {
      key: "kind",
      label: "Kind",
      headClass: "whitespace-nowrap",
      cellClass: "whitespace-nowrap",
      cell: (a) => (
        <InfoTip text={KIND_HINTS[a.kind] ?? kindWord(a.kind)} label={kindWord(a.kind)} class={`${KIND_PILL[a.kind] ?? "badge badge-sm badge-ghost"} cursor-help`}>
          {kindWord(a.kind)}
        </InfoTip>
      ),
    },
    {
      key: "subject",
      label: "Record",
      headClass: "min-w-36",
      cell: (a) => (
        <div class="flex min-w-0 flex-col">
          <Tooltip as="span" tabIndex={0} content={a.subject.name} class="block max-w-52 truncate whitespace-nowrap font-data text-sm">
            {a.subject.name}
          </Tooltip>
          <Show when={a.subject.label}>{(l) => <span class="text-xs text-muted">{l()}</span>}</Show>
          <Show when={a.replaces}>
            {(r) => (
              <span class="text-xs text-muted">
                replaces <span class="whitespace-nowrap font-data">{r()}</span>
              </span>
            )}
          </Show>
          <Show when={a.upstream}>
            {(u) => (
              <span class="text-xs text-faint">
                on <ThingLink {...u()} service />
              </span>
            )}
          </Show>
        </div>
      ),
    },
    {
      key: "matched",
      label: "Matched on",
      headClass: "min-w-52",
      cellClass: "text-xs",
      cell: (a) => (
        <MatchedOn on={a.matched_on}>
          <Show when={(a.matched_on.components ?? []).length > 0}>
            <span class="text-muted">
              on <For each={a.matched_on.components ?? []}>{(c, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...c} /></>}</For>
            </span>
          </Show>
        </MatchedOn>
      ),
    },
    {
      key: "links",
      label: "Links to",
      // Wide enough for a typical path; a longer one is cut at the front, whole in its tip.
      cellClass: "max-w-0 min-w-72 w-1/4",
      cellAt: (a) => <LinksTo item={a()} wheres={wheresOf(a())} chosen={d.chosen(a())} onChoose={(c) => d.choose(a(), c)} />,
    },
    {
      key: "proposed",
      label: "Proposed",
      headClass: "whitespace-nowrap",
      cellClass: "whitespace-nowrap text-xs text-muted",
      cell: (a) => <Time iso={a.proposed_at} />,
    },
  ]);

  return (
    <>
      <DecisionSaid of={d} />

      <Show when={props.rows.length > 0}>
        <section class="card overflow-hidden border border-base-300 bg-base-200 p-0" data-testid="approvals-list">
          <div class="flex flex-wrap items-center gap-2 border-b border-base-300 px-4 py-2.5 text-xs text-muted">
            <Eyebrow label="Pending" />
            <span class="font-data tnum" data-testid="approvals-count">
              {d.selected().length > 0 ? `${d.selected().length} of ${countText(props.rows.length)} picked` : countText(props.rows.length)}
            </span>
            <span class="flex-1" />
            <DecisionButtons of={d} />
          </div>
          <div class="overflow-x-auto">
            <FlatTable
              label="Approvals"
              class="w-full"
              columns={columns()}
              rows={props.rows}
              rowKey={(a) => a.id}
              rowProps={(a) => ({ "data-testid": `approval-${a.kind}-${a.subject.name}`, "data-picked": d.picked(a) ? "true" : "false" })}
            />
          </div>
        </section>
      </Show>
    </>
  );
}

// LinksTo is what approving an item links its subject to: a choice to make
// for an ambiguous match, the one thing for the rest, with what it is linked
// to now and what the reader is missing to approve it.
function LinksTo(props: { item: Approval; wheres: ReadonlyMap<string, string>; chosen: string; onChoose: (id: string) => void }): JSX.Element {
  const a = () => props.item;
  return (
    <div class="flex min-w-0 flex-col gap-1 text-xs" data-testid="approval-links">
      <Show
        when={a().kind === "ambiguous_match" && a().can_approve}
        fallback={
          <For each={a().choices ?? []}>
            {(c) => (
              <span class="flex min-w-0 flex-col">
                <span>
                  <ThingLink {...c} />
                </span>
                <Show when={props.wheres.get(c.id)}>{(w) => <Truncate start class="text-muted" text={w()} />}</Show>
                <Fills choice={c} />
              </span>
            )}
          </For>
        }
      >
        <ChoicePicker item={a()} wheres={props.wheres} chosen={props.chosen} onChoose={props.onChoose} />
      </Show>
      <Show when={linkedNow(a())}><span class="text-faint">Linked now: <LinkedNow item={a()} wheres={props.wheres} /></span></Show>
      <ItemNotes item={a()} chosen={props.chosen} />
    </div>
  );
}

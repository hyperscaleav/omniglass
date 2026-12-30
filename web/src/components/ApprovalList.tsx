import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import { ChoicePicker, DecisionButtons, DecisionSaid, Fills, ItemNotes, LinkedNow, ThingLink, linkedNow, movesFrom, type Choice } from "./ApprovalPieces";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import MatchedOn from "./MatchedOn";
import Time from "./Time";
import KeyedFor from "./KeyedFor";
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
import { createSizeWatch } from "../lib/size_watch";
import { APPROVALS_PREFIX, KIND_HINTS, choiceOf, decideApprovals, disagreeing, evidenceWords, kindWord, mayApprove, countText, type Approval } from "../lib/approvals";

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
  proposed_connection: "badge badge-sm badge-soft badge-primary",
};

// The table needs about this much width: below it, each item is stacked so that what
// it links to is in view without scrolling sideways. It is the list's own width that
// counts, not the window's, so a side panel on a wide screen stacks too (#4049).
export const TABLE_MIN_WIDTH = 860;

export default function ApprovalList(props: { rows: Approval[] }): JSX.Element {
  // Where each choice is, read from the lists the Relationships tab reads: a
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
  // Relationships tab's Location column reads it (#3835).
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

  const [narrow, setNarrow] = createSignal(false);
  const watch = createSizeWatch((entry) => setNarrow(entry.contentRect.width < TABLE_MIN_WIDTH));

  const kindCell = (a: Approval) => (
    <InfoTip text={KIND_HINTS[a.kind] ?? kindWord(a.kind)} label={kindWord(a.kind)} class={`${KIND_PILL[a.kind] ?? "badge badge-sm badge-ghost"} cursor-help`}>
      {kindWord(a.kind)}
    </InfoTip>
  );
  const matchedCell = (a: Approval) => (
    <Show when={a.matched_on} fallback={<Evidence item={a} />}>
      {(on) => (
        <MatchedOn on={on()}>
          <Show when={(on().components ?? []).length > 0}>
            <span class="text-muted">
              on <For each={on().components ?? []}>{(c, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...c} /></>}</For>
            </span>
          </Show>
        </MatchedOn>
      )}
    </Show>
  );
  // What an item is about, for its checkbox: many switches have a port of one name.
  const about = (a: Approval) => (a.connection ? `${a.subject.name} on ${entityLabel(a.upstream!)}` : a.subject.name);
  const subjectCell = (a: Approval, nameClass: string) => (
    <div class="flex min-w-0 flex-col">
      <Tooltip as="span" tabIndex={0} content={a.subject.name} class={`block truncate whitespace-nowrap font-data text-sm ${nameClass}`}>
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
  );
  const pickBox = (a: Approval) => (
    <input
      type="checkbox"
      class="checkbox checkbox-sm"
      aria-label={`Pick ${about(a)}`}
      checked={d.picked(a)}
      disabled={!a.can_approve}
      onChange={() => d.toggle(a)}
      data-testid="approval-pick"
    />
  );

  const columns = createMemo((): FlatColumn<Approval>[] => [
    {
      key: "pick",
      label: "Pick",
      headClass: "w-8",
      head: () => (
        <input type="checkbox" class="checkbox checkbox-sm" aria-label="Pick every item" checked={d.allPicked()} onChange={d.toggleAll} />
      ),
      cell: pickBox,
    },
    {
      key: "kind",
      label: "Kind",
      headClass: "whitespace-nowrap",
      cellClass: "whitespace-nowrap",
      cell: kindCell,
    },
    {
      key: "subject",
      label: "Record or port",
      headClass: "min-w-36",
      cell: (a) => subjectCell(a, "max-w-52"),
    },
    {
      key: "matched",
      label: "Matched on",
      headClass: "min-w-52",
      cellClass: "text-xs",
      cell: matchedCell,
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
        <section class="@container card overflow-hidden border border-base-300 bg-base-200 p-0" data-testid="approvals-list">
          <div class="flex flex-wrap items-center gap-2 border-b border-base-300 px-4 py-2.5 text-xs text-muted">
            <Show when={narrow()}>
              <input type="checkbox" class="checkbox checkbox-sm" aria-label="Pick every item" checked={d.allPicked()} onChange={d.toggleAll} />
            </Show>
            <Eyebrow label="Pending" />
            <span class="font-data tnum" data-testid="approvals-count">
              {d.selected().length > 0 ? `${d.selected().length} of ${countText(props.rows.length)} picked` : countText(props.rows.length)}
            </span>
            {/* On a line of their own on a phone, always, so that a tick moves nothing below them. */}
            <div class="ml-auto flex gap-2 @max-[30rem]:w-full @max-[30rem]:*:flex-1" data-testid="approvals-decide">
              <DecisionButtons of={d} />
            </div>
          </div>
          <div ref={watch} data-testid="approvals-body">
            <Show
              when={narrow()}
              fallback={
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
              }
            >
              <ul class="divide-y divide-base-300" aria-label="Approvals">
                <KeyedFor each={props.rows} by={(a) => a.id}>
                  {(row) => {
                    const a = row;
                    return (
                      <li
                        class="grid grid-cols-[auto_minmax(0,1fr)] items-start gap-x-3 gap-y-2 px-4 py-3"
                        data-testid={`approval-${a().kind}-${a().subject.name}`}
                        data-picked={d.picked(a()) ? "true" : "false"}
                      >
                        {pickBox(a())}
                        <div class="flex min-w-0 flex-col gap-2">
                          <div class="flex items-center justify-between gap-2">
                            {kindCell(a())}
                            <span class="whitespace-nowrap text-xs text-muted"><Time iso={a().proposed_at} /></span>
                          </div>
                          {subjectCell(a(), "max-w-full")}
                          <div class="flex min-w-0 flex-col gap-0.5">
                            <span class="text-[11px] font-semibold uppercase tracking-wide text-faint">Links to</span>
                            <LinksTo item={a()} wheres={wheresOf(a())} chosen={d.chosen(a())} onChoose={(c) => d.choose(a(), c)} />
                          </div>
                          <div class="flex min-w-0 flex-col gap-0.5 text-xs">
                            <span class="text-[11px] font-semibold uppercase tracking-wide text-faint">Matched on</span>
                            {matchedCell(a())}
                          </div>
                        </div>
                      </li>
                    );
                  }}
                </KeyedFor>
              </ul>
            </Show>
          </div>
        </section>
      </Show>
    </>
  );
}

// Evidence is what the switch's tables say of a proposed connection, a line for each
// table, with the port of an entry that names another one.
function Evidence(props: { item: Approval }): JSX.Element {
  const c = () => props.item.connection;
  return (
    <div class="flex min-w-0 flex-col" data-testid="approval-evidence">
      <For each={c()?.evidence ?? []} keyed={(e) => `${e.table}:${e.row}:${e.field}`}>
        {(e) => (
          <MatchedOn on={{ field: evidenceWords(e()).source, value: e().value }}>
            <Show when={disagreeing(c()!).some((x) => x.port === e().port)}><span class="text-warning">on port {e().port}</span></Show>
          </MatchedOn>
        )}
      </For>
    </div>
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

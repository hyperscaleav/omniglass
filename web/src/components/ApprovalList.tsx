import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import Button from "./Button";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import MatchedOn from "./MatchedOn";
import Time from "./Time";
import FlatTable, { type FlatColumn } from "./FlatTable";
import Tooltip from "./ui/Tooltip";
import Truncate from "./ui/Truncate";
import Picker, { type PickerOption } from "./ui/Picker";
import { Check, X } from "./icons";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import { endHref, wherePaths } from "../lib/relationships";
import { wherePath } from "../lib/system_name";
import { componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import {
  APPROVALS_PREFIX,
  DECIDE_MOST,
  KIND_HINTS,
  LIST_MOST,
  approve,
  choiceOf,
  kindWord,
  mayApprove,
  missingLines,
  missingOnService,
  reject,
  resultWords,
  type Approval,
  type ApprovalResult,
  type MissingLine,
} from "../lib/approvals";

// ApprovalList is what waits for an approver, to pick and approve or reject
// together (#3761, #3889). The Approvals page draws everything that waits, and a
// service's own page draws what waits on its records: one list, with the same
// rules. An item with several choices is approved once one is chosen in its row.
//
// The server holds each item to what a link takes on both ends (#3889): the list
// only greys out what the reader may not approve and names what is missing, and after a batch it says what went
// through and what was refused. It draws nothing when nothing waits, but for
// what became of the last batch.

const KIND_PILL: Record<string, string> = {
  first_match: "badge badge-sm badge-soft badge-success",
  ambiguous_match: "badge badge-sm badge-soft badge-warning",
  link_move: "badge badge-sm badge-soft badge-info",
  re_point: "badge badge-sm badge-soft badge-accent",
};

// A service's own page shows this many rows at first; picking every item still
// picks them all.
const SHOWN_STEP = 25;

// A link to a component or system, by what it reads as.
const ThingLink = (p: { kind: string; id: string; name: string; label?: string }) => (
  <a href={withBase(endHref(p.kind, p.id))} class="link link-hover" onClick={(e: MouseEvent) => e.stopPropagation()}>
    {entityLabel(p)}
  </a>
);

export default function ApprovalList(props: {
  rows: Approval[];
  title?: string;
  hint?: string;
  // The list of one service, on its own page: no row repeats its name or what the
  // reader is missing on it, and a long list opens a part at a time.
  ofOne?: boolean;
  // What else the page shows that a decision changes.
  onDecided?: () => Promise<unknown> | void;
}): JSX.Element {
  const [limit, setLimit] = createSignal(SHOWN_STEP);
  const shown = () => (props.ofOne ? props.rows.slice(0, limit()) : props.rows);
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

  // What is picked, by item id, and each ambiguous item's chosen candidate.
  const [picked, setPicked] = createSignal<ReadonlySet<string>>(new Set());
  const [chosen, setChosen] = createSignal<Record<string, string>>({});
  const live = createMemo(() => new Set(props.rows.map((a) => a.id)));
  const selected = createMemo(() => props.rows.filter((a) => picked().has(a.id) && live().has(a.id)));
  const approvable = createMemo(() => selected().filter((a) => mayApprove(a, chosen()[a.id])));
  // Only what the reader may approve can be picked: a row they cannot says what
  // they are missing, and how many of its choices they cannot see.
  const pickable = () => props.rows.filter((a) => a.can_approve);
  const allPicked = () => pickable().length > 0 && pickable().every((a) => picked().has(a.id));
  const toggle = (id: string) =>
    setPicked((cur) => {
      const next = new Set(cur);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  const toggleAll = () => setPicked(allPicked() ? new Set<string>() : new Set(pickable().map((a) => a.id)));
  const choose = (id: string, choice: string) => {
    setChosen((cur) => ({ ...cur, [id]: choice }));
    if (choice) setPicked((cur) => new Set(cur).add(id));
  };

  const [busy, setBusy] = createSignal<"approve" | "reject" | null>(null);
  const [said, setSaid] = createSignal<{ tone: "ok" | "warn" | "error"; text: string } | null>(null);
  async function decide(which: "approve" | "reject") {
    const approving = which === "approve";
    const all = approving ? approvable() : selected();
    const items = all.map((a) => ({ id: a.id, choice: approving ? choiceOf(a, chosen()[a.id]) : undefined }));
    setBusy(which);
    setSaid(null);
    const results: ApprovalResult[] = [];
    let failed = "";
    try {
      // A long list goes in calls of a few hundred, and the page says how far
      // it got: what went through before a failure stays through.
      for (let at = 0; at < items.length; at += DECIDE_MOST) {
        if (items.length > DECIDE_MOST) setSaid({ tone: "ok", text: `${approving ? "Approving" : "Rejecting"} ${items.length}: ${at} done so far.` });
        const batch = items.slice(at, at + DECIDE_MOST);
        results.push(...(await (approving ? approve(batch) : reject(batch.map((x) => x.id)))));
      }
    } catch (err) {
      failed = describeError(err);
    }
    const words = resultWords(results, approving ? "approved" : "rejected");
    const head = `${words.done} ${approving ? "approved" : "rejected"}`;
    if (failed) setSaid({ tone: "error", text: results.length > 0 ? `${head} of ${items.length}, then it stopped: ${failed}` : `Could not ${which}: ${failed}` });
    else setSaid(words.refused.length > 0 ? { tone: "warn", text: `${head}. Refused: ${words.refused.join("; ")}` } : { tone: "ok", text: `${head}.` });
    if (results.length > 0) {
      setPicked(new Set<string>());
      await revalidated(APPROVALS_PREFIX);
      await props.onDecided?.();
    }
    setBusy(null);
  }

  const leftOut = () => selected().length - approvable().length;
  const approveTip = () =>
    leftOut() > 0
      ? `${leftOut()} picked with no choice you may approve`
      : "Approve the picked items";

  const columns = createMemo((): FlatColumn<Approval>[] => [
    {
      key: "pick",
      label: "Pick",
      headClass: "w-8",
      head: () => (
        <input type="checkbox" class="checkbox checkbox-sm" aria-label="Pick every item" checked={allPicked()} onChange={toggleAll} />
      ),
      cell: (a) => (
        <input
          type="checkbox"
          class="checkbox checkbox-sm"
          aria-label={`Pick ${a.subject.name}`}
          checked={picked().has(a.id)}
          disabled={!a.can_approve}
          onChange={() => toggle(a.id)}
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
          <Show when={!props.ofOne && a.upstream}>
            {(u) => (
              <span class="text-xs text-faint">
                on <ThingLink {...u()} />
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
      cellAt: (a) => <LinksTo item={a()} wheres={wheresOf(a())} chosen={chosen()[a().id] ?? ""} ofOne={props.ofOne} onChoose={(c) => choose(a().id, c)} />,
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
      <Show when={said()}>
        {(s) => (
          <div
            role="status"
            class={["alert alert-soft text-sm", { "alert-success": s().tone === "ok", "alert-warning": s().tone === "warn", "alert-error": s().tone === "error" }]}
            data-testid="approvals-said"
          >
            <span class="flex-1">{s().text}</span>
            <Button square size="xs" icon={X} label="Dismiss" onClick={() => setSaid(null)} />
          </div>
        )}
      </Show>

      <Show when={props.rows.length > 0}>
        <section class="card overflow-hidden border border-base-300 bg-base-200 p-0" data-testid="approvals-list">
          <div class="flex flex-wrap items-center gap-2 border-b border-base-300 px-4 py-2.5 text-xs text-muted">
            <Eyebrow label={props.title ?? "Waiting"} hint={props.hint} />
            <span class="font-data tnum" data-testid="approvals-count">
              {(() => {
                const total = props.rows.length >= LIST_MOST ? `${LIST_MOST}+` : `${props.rows.length}`;
                return selected().length > 0 ? `${selected().length} of ${total} picked` : total;
              })()}
            </span>
            <span class="flex-1" />
            <Button
              intent="action"
              icon={Check}
              title={approveTip()}
              loading={busy() === "approve"}
              disabled={approvable().length === 0 || busy() !== null}
              onClick={() => void decide("approve")}
            >
              {approvable().length > 0 ? `Approve ${approvable().length}` : "Approve"}
            </Button>
            <Button
              icon={X}
              title="Reject the picked items"
              loading={busy() === "reject"}
              disabled={selected().length === 0 || busy() !== null}
              onClick={() => void decide("reject")}
            >
              {selected().length > 0 ? `Reject ${selected().length}` : "Reject"}
            </Button>
          </div>
          <Show when={props.ofOne && missingOnService(props.rows)}>
            {(m) => (
              <p class="border-b border-base-300 px-4 py-2 text-xs" data-testid="approvals-missing">
                <Missing line={m()} />
              </p>
            )}
          </Show>
          <div class="overflow-x-auto">
            <FlatTable
              label="Approvals"
              class="w-full"
              columns={columns()}
              rows={shown()}
              rowKey={(a) => a.id}
              rowProps={(a) => ({ "data-testid": `approval-${a.kind}-${a.subject.name}`, "data-picked": picked().has(a.id) ? "true" : "false" })}
            />
          </div>
          <Show when={shown().length < props.rows.length}>
            <div class="border-t border-base-300 px-4 py-2">
              <Button size="xs" onClick={() => setLimit(limit() + SHOWN_STEP)}>{`Show ${Math.min(SHOWN_STEP, props.rows.length - shown().length)} more of ${props.rows.length - shown().length}`}</Button>
            </div>
          </Show>
        </section>
      </Show>
    </>
  );
}

type Choice = NonNullable<Approval["choices"]>[number];

// choiceOptions are an item's candidates as Picker options: the name, and
// under it the whole path, so two of one name are told apart by where they
// are (#3835). A candidate whose place the reader cannot read has no path.
// The value is the uuid, the only thing a choice is sent as.
function choiceOptions(choices: Choice[], wheres: ReadonlyMap<string, string>): PickerOption[] {
  return choices.map((c) => ({ value: c.id, label: entityLabel(c), detail: wheres.get(c.id) || undefined }));
}

// movesFrom is what a link move would take the link off. A re-point links to
// what its other record is linked to already, so it moves from nothing else.
const movesFrom = (a: Approval) => (a.kind === "re_point" ? undefined : a.current);

// Missing names the permissions the reader lacks, and what they are missing on.
const Missing = (p: { line: MissingLine }) => (
  <span class="text-warning">
    Missing <span class="font-data">{p.line.permissions}</span> on{" "}
    <For each={p.line.on}>{(t, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...t} /></>}</For>
  </span>
);

// Fills is the slot of the system that approving fills with the service (#3756),
// nothing for one that only links.
const Fills = (p: { choice: Choice | undefined }) => (
  <Show when={p.choice?.slot}>
    {(s) => <span class="text-muted" data-testid="approval-slot">{`Slot: ${entityLabel(s())}`}</span>}
  </Show>
);

// LinksTo is what approving an item links its subject to: a choice to make
// for an ambiguous match, the one thing for the rest, with what it is linked
// to now and what the reader is missing to approve it.
function LinksTo(props: { item: Approval; wheres: ReadonlyMap<string, string>; chosen: string; ofOne?: boolean; onChoose: (id: string) => void }): JSX.Element {
  const a = () => props.item;
  const choices = () => a().choices ?? [];
  // The server says when the match found more than it names: found then
  // counts one past the things it names, some of which the caller may not see.
  const named = () => (a().more ? a().found - 1 : a().found);
  const hidden = () => Math.max(0, named() - choices().length);
  return (
    <div class="flex min-w-0 flex-col gap-1 text-xs" data-testid="approval-links">
      <Show
        when={a().kind === "ambiguous_match" && a().can_approve}
        fallback={
          <For each={choices()}>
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
        <div class="flex min-w-0 flex-col gap-0.5" data-testid="approval-choice">
          <Picker
            options={choiceOptions(choices(), props.wheres)}
            value={props.chosen || null}
            onChange={(v) => props.onChoose(v ?? "")}
            aria-label={`What ${a().subject.name} links to`}
            placeholder={`Choose one of ${a().more ? `more than ${named()}` : a().found}…`}
            emptyText="None of them"
          />
          <Show when={props.chosen && props.wheres.get(props.chosen)}>
            {(w) => (
              <span class="min-w-0 text-xs" data-testid="approval-chosen-where">
                <Truncate start class="text-muted" text={w()} />
              </span>
            )}
          </Show>
          <Fills choice={choices().find((c) => c.id === props.chosen)} />
        </div>
      </Show>
      <Show when={hidden() > 0}>
        <span class="text-faint">{`${choices().length > 0 || a().kind === "ambiguous_match" ? "and " : ""}${hidden()} you cannot see`}</span>
      </Show>
      <Show when={a().more}>
        <span class="text-faint">and more besides</span>
      </Show>
      <Show when={movesFrom(a())}>
        {(cur) => (
          <span class="text-faint">
            now on <ThingLink {...cur()} />
            <Show when={props.wheres.get(cur().id)}>{(w) => <>, {w()}</>}</Show>
          </span>
        )}
      </Show>
      <Show when={a().kind !== "re_point" && a().current_hidden}>
        <span class="text-faint">now on something you cannot see</span>
      </Show>
      <For each={missingLines(a(), props.chosen || undefined, props.ofOne)}>
        {(m) => (
          <span data-testid="approval-missing">
            <Missing line={m} />
          </span>
        )}
      </For>
    </div>
  );
}

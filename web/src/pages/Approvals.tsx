import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useSearchParams } from "@solidjs/router";

import Page from "../components/Page";
import Button from "../components/Button";
import InfoTip from "../components/InfoTip";
import Time from "../components/Time";
import FlatTable, { type FlatColumn } from "../components/FlatTable";
import LocationSelect from "../components/LocationSelect";
import SegmentedControl from "../components/ui/SegmentedControl";
import Tooltip from "../components/ui/Tooltip";
import { Check, CircleCheck, RotateCcw, X } from "../components/icons";
import { can, useMe } from "../lib/auth";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import { endHref } from "../lib/relationships";
import {
  APPROVALS_PREFIX,
  KIND_HINTS,
  approvalsQuery,
  approve,
  choiceOf,
  kindWord,
  mayApprove,
  reject,
  resultWords,
  type Approval,
} from "../lib/approvals";

// Approvals (#3761): the approvals inbox, every change that waits for an
// admin in one list. Each row says what kind it is, what it is about (a
// record a service reports, and the service), why it waits, what approving it
// links to, and the permission that approves it. Rows are picked with their
// boxes and approved or rejected together; an item with several choices is
// approved once one is chosen in its row. The filters are the address
// (?kind=&location=), as the alarm queue's are.
//
// The server holds each item to its permission: the page only greys out what
// the reader may not approve and says why, and after a batch it says what
// went through and what was refused.

const HINTS = {
  page: "Changes that wait for an admin. The driver's match never guesses: a record it finds several things for, a link it now says belongs elsewhere, and a record that came back under a new ID all wait here. Approving one links it; rejecting one changes nothing, and it stays gone until the match finds something else.",
  empty: "When the driver's match cannot decide on its own, the record waits here: two or more things it could be, a link it now says belongs elsewhere, or a record that came back under a new ID.",
};

const KIND_OPTIONS = [
  { value: "", label: "All" },
  { value: "ambiguous_match", label: "Ambiguous matches" },
  { value: "link_move", label: "Link moves" },
  { value: "re_point", label: "Re-points" },
];

const KIND_PILL: Record<string, string> = {
  ambiguous_match: "badge badge-sm badge-soft badge-warning",
  link_move: "badge badge-sm badge-soft badge-info",
  re_point: "badge badge-sm badge-soft badge-accent",
};

// A link to a component or system, by what it reads as.
const ThingLink = (p: { kind: string; id: string; name: string; label?: string }) => (
  <a href={withBase(endHref(p.kind, p.id))} class="link link-hover" onClick={(e: MouseEvent) => e.stopPropagation()}>
    {entityLabel(p)}
  </a>
);

export default function Approvals(): JSX.Element {
  const me = useMe();
  const may = () => can(me.data, "component", "update");
  const [params, setParams] = useSearchParams();
  const kind = () => (typeof params.kind === "string" ? params.kind : "");
  const location = () => (typeof params.location === "string" ? params.location : "");
  const items = useRead(approvalsQuery, () => may() && ([kind(), location()] as const), { retry: false });
  const rows = () => items.data ?? [];

  // What is picked, by item id, and each ambiguous item's chosen candidate.
  const [picked, setPicked] = createSignal<ReadonlySet<string>>(new Set());
  const [chosen, setChosen] = createSignal<Record<string, string>>({});
  const live = createMemo(() => new Set(rows().map((a) => a.id)));
  const selected = createMemo(() => rows().filter((a) => picked().has(a.id) && live().has(a.id)));
  const approvable = createMemo(() => selected().filter((a) => mayApprove(a, chosen()[a.id])));
  // Only what the reader may approve can be picked: a row they cannot says
  // what it needs instead.
  const pickable = () => rows().filter((a) => a.can_approve);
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
    setBusy(which);
    setSaid(null);
    try {
      const results =
        which === "approve"
          ? await approve(approvable().map((a) => ({ id: a.id, choice: choiceOf(a, chosen()[a.id]) })))
          : await reject(selected().map((a) => a.id));
      const words = resultWords(results, which === "approve" ? "approved" : "rejected");
      const head = `${words.done} ${which === "approve" ? "approved" : "rejected"}`;
      setSaid(words.refused.length > 0 ? { tone: "warn", text: `${head}. Refused: ${words.refused.join("; ")}` } : { tone: "ok", text: `${head}.` });
      setPicked(new Set<string>());
      await revalidated(APPROVALS_PREFIX);
    } catch (err) {
      setSaid({ tone: "error", text: `Could not ${which}: ${describeError(err)}` });
    }
    setBusy(null);
  }

  const leftOut = () => selected().length - approvable().length;
  const approveTip = () =>
    leftOut() > 0
      ? `${leftOut()} of those picked cannot be approved yet: choose what an ambiguous match links to, or ask for the permission it needs.`
      : "Approve the picked items: each links as it says.";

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
          <Show when={a.upstream}>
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
      key: "reason",
      label: "Why it waits",
      headClass: "min-w-52",
      cellClass: "text-xs text-base-content/80",
      cell: (a) => a.reason,
    },
    {
      key: "links",
      label: "Links to",
      headClass: "min-w-44",
      cellAt: (a) => <LinksTo item={a()} chosen={chosen()[a().id] ?? ""} onChoose={(c) => choose(a().id, c)} />,
    },
    {
      key: "waiting",
      label: "Waiting",
      headClass: "whitespace-nowrap",
      cellClass: "whitespace-nowrap text-xs text-muted",
      cell: (a) => <Time iso={a.waiting_since} />,
    },
  ]);

  const title = (
    <span class="flex items-center gap-2">
      Approvals
      <InfoTip text={HINTS.page} label="Approvals" />
    </span>
  );

  return (
    <Page
      title={title}
      actions={
        <Show when={may()}>
          <div class="flex flex-wrap items-center gap-2">
            <SegmentedControl
              label="Kind"
              size="sm"
              options={KIND_OPTIONS}
              value={kind()}
              onChange={(v) => setParams({ kind: v || undefined }, { replace: true })}
              data-testid="approvals-kind"
            />
            <LocationSelect
              class="select select-bordered select-sm w-56 text-left"
              value={location()}
              rootLabel="Every location"
              addressOf={(l) => l.name}
              onChange={(v) => setParams({ location: v || undefined }, { replace: true })}
            />
          </div>
        </Show>
      }
    >
      <Show when={me.data && !may()}>
        <div role="alert" class="alert alert-warning alert-soft text-sm" data-testid="approvals-denied">
          <span>
            Your role does not include <span class="font-data">component:update</span>, so nothing here waits for you. An administrator grants it.
          </span>
        </div>
      </Show>

      <Show when={may()}>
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

        <Show when={items.isPending}>
          <div class="card border border-base-300 bg-base-200 p-4" aria-busy="true" data-testid="approvals-loading">
            <For each={[0, 1, 2, 3]}>{() => <div class="skeleton mb-2 h-12 w-full" />}</For>
          </div>
        </Show>

        <Show when={items.error && !items.data}>
          <div role="alert" class="alert alert-error alert-soft flex items-center justify-between" data-testid="approvals-error">
            <span>Could not read what waits: {describeError(items.error)}</span>
            <Button icon={RotateCcw} loading={items.isFetching} onClick={() => void items.refetch()}>Retry</Button>
          </div>
        </Show>

        <Show when={items.data && rows().length === 0}>
          <section class="card border border-base-300 bg-base-200" data-testid="approvals-empty">
            <div class="card-body items-center gap-3 p-10 text-center">
              <span class="text-faint"><CircleCheck size={32} /></span>
              <div class="flex items-center gap-1.5">
                <h2 class="text-base font-semibold">{kind() || location() ? "Nothing waits here" : "Nothing waits for you"}</h2>
                <InfoTip text={HINTS.empty} label="What waits here" />
              </div>
              <Show when={kind() || location()}>
                <Button onClick={() => setParams({ kind: undefined, location: undefined }, { replace: true })}>Show everything</Button>
              </Show>
            </div>
          </section>
        </Show>

        <Show when={rows().length > 0}>
          <section class="card overflow-hidden border border-base-300 bg-base-200 p-0" data-testid="approvals-list">
            <div class="flex flex-wrap items-center gap-2 border-b border-base-300 px-4 py-2.5 text-xs text-muted">
              <span class="eyebrow">Waiting</span>
              <span class="font-data tnum" data-testid="approvals-count">{rows().length}</span>
              <Show when={selected().length > 0}>
                <span class="text-faint">/</span>
                <span class="font-data tnum">{selected().length}</span>
                <span>picked</span>
              </Show>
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
                title="Reject the picked items: nothing changes, and each stays gone until the match finds something else."
                loading={busy() === "reject"}
                disabled={selected().length === 0 || busy() !== null}
                onClick={() => void decide("reject")}
              >
                {selected().length > 0 ? `Reject ${selected().length}` : "Reject"}
              </Button>
            </div>
            <div class="overflow-x-auto">
              <FlatTable
                label="Approvals"
                class="w-full"
                columns={columns()}
                rows={rows()}
                rowKey={(a) => a.id}
                rowProps={(a) => ({ "data-testid": `approval-${a.kind}-${a.subject.name}`, "data-picked": picked().has(a.id) ? "true" : "false" })}
              />
            </div>
          </section>
        </Show>
      </Show>
    </Page>
  );
}

// choiceText is how a choice reads in the picker: its label, then where it
// is when the reader may see that, so two of one name can be told apart
// (#3835). The picker sends its uuid either way.
function choiceText(c: NonNullable<Approval["choices"]>[number]): string {
  const at = c.location;
  return at ? `${entityLabel(c)}, ${entityLabel(at)}` : entityLabel(c);
}

// LinksTo is what approving an item links its subject to: a choice to make
// for an ambiguous match, the one thing for the rest, with what it is linked
// to now.
// needsLine says, for an item the reader cannot approve, the update they
// lack and on what: a choice they cannot link to, else the link it ends.
function needsLine(a: Approval): string {
  const blocked = (a.choices ?? []).find((c) => !c.can_choose);
  const thing = blocked ?? a.current;
  if (!thing) return `You need ${a.permission}`;
  return `You need ${blocked ? a.permission : `${thing.kind}:update`} on ${entityLabel(thing)}`;
}

function LinksTo(props: { item: Approval; chosen: string; onChoose: (id: string) => void }): JSX.Element {
  const a = () => props.item;
  const choices = () => a().choices ?? [];
  // The server says when the match found more than it names: found then
  // counts one past the things it names, some of which the caller may not see.
  const named = () => (a().more ? a().found - 1 : a().found);
  const hidden = () => Math.max(0, named() - choices().length);
  return (
    <div class="flex min-w-0 flex-col gap-1 text-xs" data-testid="approval-links">
      <Show
        when={a().kind === "ambiguous_match"}
        fallback={
          <For each={choices()}>
            {(c) => (
              <span>
                <ThingLink {...c} />
              </span>
            )}
          </For>
        }
      >
        <select
          class="select select-bordered select-xs w-full max-w-56"
          aria-label={`What ${a().subject.name} links to`}
          value={props.chosen}
          onChange={(e) => props.onChoose(e.currentTarget.value)}
          data-testid="approval-choice"
        >
          <option value="">{`Choose one of ${a().more ? `more than ${named()}` : a().found}…`}</option>
          <For each={choices()}>
            {(c) => (
              <option value={c.id} disabled={!c.can_choose}>
                {choiceText(c)}
                {c.can_choose ? "" : " (you cannot update it)"}
              </option>
            )}
          </For>
        </select>
      </Show>
      <Show when={hidden() > 0}>
        <span class="text-faint">{`and ${hidden()} you cannot see`}</span>
      </Show>
      <Show when={a().more}>
        <span class="text-faint">and more besides</span>
      </Show>
      <Show
        when={a().replaces}
        fallback={
          <Show when={a().current}>
            {(cur) => (
              <span class="text-faint">
                instead of <ThingLink {...cur()} />
                <Show when={a().current_by === "hand"}> (linked by a person)</Show>
              </span>
            )}
          </Show>
        }
      >
        {(r) => (
          <span class="text-faint">
            in place of record <span class="whitespace-nowrap font-data">{r()}</span>
          </span>
        )}
      </Show>
      <Show when={a().current_hidden}>
        <span class="text-faint">instead of something you cannot see</span>
      </Show>
      <Show when={!a().can_approve}>
        <span class="text-warning">{needsLine(a())}</span>
      </Show>
    </div>
  );
}

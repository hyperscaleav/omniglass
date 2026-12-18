import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "../components/Button";
import Page from "../components/Page";
import { Check, X } from "../components/icons";
import Select from "../components/ui/Select";
import SegmentedControl from "../components/ui/SegmentedControl";
import Tooltip from "../components/ui/Tooltip";
import { withBase } from "../lib/base";
import { describeError, fmtTime, rel } from "../lib/format";
import { useRead } from "../lib/read";
import { entityLabel } from "../lib/entities";
import LocationSelect from "../components/LocationSelect";
import { evidenceWords } from "../lib/relationship_proposals";
import {
  APPROVALS_PAGE,
  KIND_OPTIONS,
  approvalsQuery,
  canTick,
  decide,
  decisionWords,
  kindLabel,
  needsWords,
  refusals,
  type Approval,
  type Decision,
} from "../lib/approvals";

// Approvals (#3754): everything that waits for a person to decide, in one list.
// Today that is a connection Omniglass found evidence for, such as a component
// plugged into a switch port. Each row says in one sentence what approving it
// would do, where it is, when it was proposed and the evidence behind it. The
// server says whether the reader may decide a row (can_approve): a row they may
// not decide has no tick box and says what they lack. Approve and Reject act on
// every ticked row at once; each one is decided on its own, and the answer says
// how many were done and why each refusal was refused.

const STATES = [
  { value: "waiting", label: "Waiting" },
  { value: "approved", label: "Approved" },
  { value: "rejected", label: "Rejected" },
  { value: "", label: "All" },
];

const EMPTY: Record<string, string> = {
  waiting: "Nothing is waiting. When Omniglass finds a connection it is not sure of, it asks here before it records it.",
  approved: "Nothing has been approved yet.",
  rejected: "Nothing has been rejected.",
  "": "Nothing has been proposed yet. When Omniglass finds a connection it is not sure of, it asks here before it records it.",
};

export default function Approvals(): JSX.Element {
  const [state, setState] = createSignal("waiting");
  const [kind, setKind] = createSignal("");
  const [location, setLocation] = createSignal("");
  const [offset, setOffset] = createSignal(0);
  const [ticked, setTicked] = createSignal<string[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [failure, setFailure] = createSignal("");
  const [outcome, setOutcome] = createSignal<{ verb: string; decision: Decision; names: Record<string, string> } | null>(null);

  const list = useRead(approvalsQuery, () => [state(), kind(), location(), offset()] as const);
  const items = createMemo(() => list.data?.items ?? []);
  const tickable = createMemo(() => items().filter(canTick));
  const allTicked = () => tickable().length > 0 && tickable().every((a) => ticked().includes(a.id));

  // A page past the first that comes back empty (every item on it was decided)
  // steps back, so the reader lands on items that still wait.
  createEffect(
    () => ({ data: list.data, loading: list.isLoading, at: offset() }),
    ({ data, loading, at }) => {
      if (data && !loading && at > 0 && data.items.length === 0) setOffset(Math.max(0, at - APPROVALS_PAGE));
    },
  );
  // Moving to another page drops the ticks, so a decision holds only the rows
  // on screen.
  const goto = (n: number) => {
    setOffset(n);
    setTicked([]);
  };

  const change = (set: (v: string) => void) => (v: string) => {
    set(v);
    setOffset(0);
    setTicked([]);
    setOutcome(null);
    setFailure("");
  };
  const toggle = (id: string) => setTicked((t) => (t.includes(id) ? t.filter((x) => x !== id) : [...t, id]));
  const toggleAll = () => setTicked(allTicked() ? [] : tickable().map((a) => a.id));

  async function run(verb: "approve" | "reject") {
    const ids = ticked();
    if (ids.length === 0) return;
    const names = Object.fromEntries(items().map((a) => [a.id, a.summary]));
    setBusy(true);
    setFailure("");
    try {
      const decision = await decide(verb, ids);
      setOutcome({ verb, decision, names });
      setTicked([]);
    } catch (e) {
      setFailure(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Page route="/approvals">
      <div class="flex flex-col gap-3">
        <div class="flex flex-wrap items-center gap-3">
          <SegmentedControl label="State" options={STATES} value={state()} onChange={change(setState)} size="sm" data-testid="approvals-state" />
          <div role="group" aria-label="Kind" data-testid="approvals-kind">
            <Select
              options={KIND_OPTIONS}
              placeholder="All kinds"
              value={KIND_OPTIONS.find((o) => o.value === kind())}
              onChange={(o) => change(setKind)(o.value)}
              optionValue="value"
              optionLabel="label"
            />
          </div>
          <div role="group" aria-label="Location" data-testid="approvals-location">
            <LocationSelect value={location()} onChange={change(setLocation)} addressOf={(l) => l.name} rootLabel="All locations" />
          </div>
          <div class="ml-auto flex items-center gap-2">
            <Show when={ticked().length > 0}>
              <span class="text-sm text-muted" data-testid="approvals-ticked">{ticked().length} ticked</span>
            </Show>
            <Show when={tickable().length > 0}>
              <Button size="sm" intent="action" icon={Check} loading={busy()} disabled={busy() || ticked().length === 0} onClick={() => void run("approve")}>Approve</Button>
              <Button size="sm" icon={X} disabled={busy() || ticked().length === 0} onClick={() => void run("reject")}>Reject</Button>
            </Show>
          </div>
        </div>

        <Show when={failure()}>
          <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-sm text-error">{failure()}</div>
        </Show>
        <Show when={outcome()}>
          {(o) => (
            <div role="status" data-testid="approvals-outcome" class="rounded-box border border-base-300 bg-base-200 px-3 py-2 text-sm">
              <p class="font-semibold">{decisionWords(o().decision)}.</p>
              <Show when={refusals(o().decision).length > 0}>
                <ul class="mt-1 flex flex-col gap-0.5">
                  <For each={refusals(o().decision)} keyed={(r) => r.id}>
                    {(r) => (
                      <li data-testid="approvals-refusal">
                        <span>{o().names[r().id] ?? r().id}</span>
                        <span class="text-error">: {r().reason}</span>
                      </li>
                    )}
                  </For>
                </ul>
              </Show>
            </div>
          )}
        </Show>

        <Show when={list.error}>
          <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-sm text-error">{describeError(list.error)}</div>
        </Show>

        <Show
          when={items().length > 0}
          fallback={
            <Show when={!list.isLoading && !list.error}>
              <p data-testid="approvals-empty" class="rounded-box border border-dashed border-base-300 px-4 py-8 text-center text-sm text-muted">{EMPTY[state()]}</p>
            </Show>
          }
        >
          <ul data-testid="approvals-list" class="divide-y divide-base-300 rounded-field border border-base-300">
            <li class="flex items-center gap-3 bg-base-200 px-3 py-1.5 text-xs text-muted">
              <Show when={tickable().length > 0} fallback={<span class="w-4 flex-none" aria-hidden="true" />}>
                <input type="checkbox" class="checkbox checkbox-xs" aria-label="Tick every row you may decide" checked={allTicked()} onChange={toggleAll} />
              </Show>
              <span>{items().length} shown{list.data?.hidden ? `, ${list.data.hidden} you cannot see` : ""}</span>
            </li>
            <For each={items()} keyed={(a) => a.id}>{(a) => <Row item={a()} ticked={ticked().includes(a().id)} onToggle={() => toggle(a().id)} />}</For>
          </ul>
        </Show>
          <Show when={offset() > 0 || list.data?.more}>
            <div class="flex items-center justify-between text-sm">
              <Button size="xs" disabled={offset() === 0} onClick={() => goto(Math.max(0, offset() - APPROVALS_PAGE))}>Previous</Button>
              <Button size="xs" disabled={!list.data?.more} onClick={() => goto(offset() + APPROVALS_PAGE)}>Next</Button>
            </div>
          </Show>
      </div>
    </Page>
  );
}

function Row(props: { item: Approval; ticked: boolean; onToggle: () => void }): JSX.Element {
  const a = () => props.item;
  const needs = () => (canTick(a()) || a().state !== "waiting" ? "" : needsWords(a()));
  return (
    <li data-testid={`approval-${a().id}`} class="flex gap-3 px-3 py-2">
      <Show when={canTick(a())} fallback={<span class="w-4 flex-none" aria-hidden="true" />}>
        <input type="checkbox" class="checkbox checkbox-xs mt-1" aria-label={`Tick: ${a().summary}`} checked={props.ticked} onChange={props.onToggle} />
      </Show>
      <div class="flex min-w-0 flex-1 flex-col gap-1">
        <div class="flex flex-wrap items-baseline gap-2">
          <span class="badge badge-ghost badge-sm">{kindLabel(a().kind)}</span>
          <span class="min-w-0 flex-1">{a().summary}</span>
          <Show when={a().state !== "waiting"}>
            <span class={["badge badge-sm", a().state === "approved" ? "badge-success" : "badge-ghost"]}>{a().state === "approved" ? "Approved" : "Rejected"}</span>
          </Show>
        </div>
        <div class="flex flex-wrap items-center gap-x-3 text-xs text-muted">
          <Show when={a().location}>
            {(l) => <span data-testid="approval-location">{entityLabel(l())}</span>}
          </Show>
          <Tooltip as="span" tabIndex={0} content={fmtTime(a().proposed_at)}>
            <span>Proposed {rel(a().proposed_at)}</span>
          </Tooltip>
          <For each={a().subjects ?? []} keyed={(s) => s.id}>
            {(s) => <a class="hover:underline" href={withBase(`/${s().kind === "system" ? "systems" : "components"}/${s().id}`)}>{entityLabel(s())}</a>}
          </For>
        </div>
        <Show when={needs()}>
          <p data-testid="approval-needs" class="text-xs text-warning">{needs()}</p>
        </Show>
        <ul class="flex flex-col gap-0.5 pl-1 text-xs text-base-content/70">
          <For each={a().evidence ?? []} keyed={(e) => `${e.table}:${e.row}:${e.field}`}>
            {(e) => {
              const w = () => evidenceWords(e());
              return (
                <li class="flex items-baseline gap-1.5">
                  <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-xs font-data" content={`${e().table} row ${e().row}, ${e().field}`}>{w().source}</Tooltip>
                  <span>{w().words}</span>
                </li>
              );
            }}
          </For>
        </ul>
      </div>
    </li>
  );
}

import { Errored, For, Loading, Reveal, Show, createDeferred, createMemo, createProjection, createSignal, isPending } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import { ChevronRight, Search } from "./icons";
import { createClock } from "../lib/clock";
import { describeError, rel } from "../lib/format";
import {
  ENDPOINT_STATES,
  attentionGroups,
  endpointLabel,
  endpointState,
  groupEndpoints,
  heardAt,
  matchesSearch,
  outpostEndpointsLive,
  stateCounts,
  type EndpointGroup,
  type EndpointState,
  type GroupBy,
  type OutpostEndpoint,
} from "../lib/outpost_endpoints";

// An outpost's endpoints (#3579): what is wrong with what the outpost collects,
// first, and then everything it collects, grouped and searchable. It answers
// "is anything down here?" at a glance on an outpost with 2,500 endpoints.
//
// It is the first page of the console's move to Solid 2's own async tools,
// and the pattern the rest of that move follows (docs: Developer Guide, UI):
//
// - The read is the router's live query (liveRead) behind an async memo. It
//   reads again when the outpost's topic says something changed, and never
//   on a timer.
// - Each section sits in its own <Loading> boundary, and <Reveal> shows them
//   together, so the outpost's own facts around this component render at once
//   and only these sections wait for the endpoint read.
// - The rows a row draws are a projection keyed by endpoint id: an answer
//   after a notice reconciles into the rows already on screen, so only a row
//   whose fields changed updates, and a group's open state and "Show more"
//   survive it. The counts and groups derive from the plain answer, so each
//   tracks one read rather than every field of 2,500 rows.
// - The search term is deferred: typing stays instant, the list follows a
//   beat behind, and while it catches up the old results dim (isPending)
//   instead of flashing empty.
//
// Staleness is worked out here, on a ticking clock against the freshness
// window the read carries: time passing is not something the server tells us.

// STATE_TICK_MS is how often the states are worked out again: a stale
// endpoint turns stale within this of its window passing, with no request.
const STATE_TICK_MS = 5_000;

// PAGE_ROWS is how many rows an open group shows before "Show more".
export const PAGE_ROWS = 50;

const STATE_LABEL: Record<EndpointState, string> = {
  responding: "responding",
  down: "down",
  stale: "stale",
  unknown: "unknown",
  disabled: "disabled",
};

// The pill each state wears. Down is an error; stale a warning (it may be
// fine, we just have not heard); unknown and disabled are quiet.
const QUIET = "bg-base-content/10 text-base-content/70 border-transparent";
const STATE_BADGE: Record<EndpointState, string> = {
  responding: "badge-soft badge-success",
  down: "badge-soft badge-error",
  stale: "badge-soft badge-warning",
  unknown: QUIET,
  disabled: QUIET,
};

const STATE_HINT: Record<EndpointState, string> = {
  responding: "Up, and heard from within the freshness window.",
  down: "Down: the outpost's last probe could not reach it.",
  stale: "Not heard from within the freshness window, so what it last said may no longer be true.",
  unknown: "No probe result yet.",
  disabled: "No enabled task collects it, so the outpost does not probe it.",
};

const GROUP_BY: { value: GroupBy; label: string }[] = [
  { value: "system", label: "System" },
  { value: "location", label: "Location" },
  { value: "transport", label: "Transport" },
];

export default function OutpostEndpoints(props: {
  name: string;
  onOpen?: (e: OutpostEndpoint) => void;
  // tickMs overrides how often the states are worked out again (a test's).
  tickMs?: number;
}): JSX.Element {
  // The async memo over the live read: pending until its first answer, which
  // is what each <Loading> below waits on.
  const read = createMemo(() => outpostEndpointsLive(props.name));
  // The plain answer feeds the derivations (states, counts, groups): each
  // tracks the one read, not thousands of row fields.
  const rows = () => read().endpoints ?? [];
  const freshMs = () => read().fresh_for_seconds * 1000;
  // The rows a row draws: a projection keyed by endpoint id. Each answer
  // reconciles into it, so a row whose fields did not change does not update,
  // and only the field that changed in one that did.
  const byId = createProjection<Record<string, OutpostEndpoint>>(() => Object.fromEntries(rows().map((e) => [e.id, e])), null);
  const now = createClock(props.tickMs ?? STATE_TICK_MS);
  const states = createMemo(() => {
    const t = now();
    const fresh = freshMs();
    const m = new Map<string, EndpointState>();
    for (const e of rows()) m.set(e.id, endpointState(e, fresh, t));
    return m;
  });
  const stateOf = (e: OutpostEndpoint): EndpointState => states().get(e.id) ?? "unknown";
  const counts = createMemo(() => stateCounts(rows(), stateOf));
  const attention = createMemo(() => attentionGroups(rows(), stateOf));

  // The list's filters: a state from the strip, the search (deferred), and
  // the grouping.
  const [only, setOnly] = createSignal<EndpointState | null>(null);
  const [term, setTerm] = createSignal("");
  const searched = createDeferred(() => term());
  const [groupBy, setGroupBy] = createSignal<GroupBy>("system");
  const visible = createMemo(() => {
    const s = only();
    const q = searched();
    return rows().filter((e) => (!s || stateOf(e) === s) && matchesSearch(e, q));
  });
  const groups = createMemo(() => groupEndpoints(visible(), groupBy(), stateOf));
  // The full list starts with every group closed, and a group you open stays
  // open. A filter or a search opens every group it leaves, so what you asked
  // for is in view; a group you close while narrowed stays closed until the
  // search or the filter changes. The two are kept apart, so a search never
  // closes a group you had opened, and clearing it puts back the groups you
  // had open.
  const narrowed = () => !!only() || !!searched().trim();
  const [opened, setOpened] = createSignal<ReadonlySet<string>>(new Set());
  const [closed, setClosed] = createSignal<ReadonlySet<string>>(new Set());
  const isOpen = (key: string) => (narrowed() ? !closed().has(key) : opened().has(key));
  const flip = (t: ReadonlySet<string>, key: string) => {
    const next = new Set(t);
    if (!next.delete(key)) next.add(key);
    return next;
  };
  const toggle = (key: string) => (narrowed() ? setClosed((t) => flip(t, key)) : setOpened((t) => flip(t, key)));
  // A new search or filter is a new ask: it opens every group it leaves.
  const narrow = (s: EndpointState | null) => {
    setClosed(new Set<string>());
    setOnly(s);
  };
  const search = (q: string) => {
    setClosed(new Set<string>());
    setTerm(q);
  };
  const [shown, setShown] = createSignal<Record<string, number>>({});
  const shownIn = (key: string) => shown()[key] ?? PAGE_ROWS;

  const since = (iso: string | undefined) => (iso ? rel(iso, now()) : "never");
  const changedNote = (e: OutpostEndpoint) =>
    stateOf(e) === "down" ? `down ${since(e.reach?.changed_at)}` : `last heard ${since(heardAt(e))}`;

  const loadingLine = (what: string) => <p class="text-xs text-faint">Loading {what}…</p>;

  return (
    <section class="flex flex-col gap-4" data-testid="outpost-endpoints" aria-label="Endpoints">
      <Errored fallback={(err) => <div role="alert" class="alert alert-error alert-soft text-sm"><span>Could not read this outpost's endpoints: {describeError(err())}</span></div>}>
        <Reveal order="together">
          {/* The summary strip: the total and each state, each a filter. */}
          <Loading fallback={loadingLine("endpoints")}>
            <div class="flex flex-col gap-1.5">
              <span class="eyebrow">Endpoints</span>
              <div class="flex flex-wrap gap-1.5" role="group" aria-label="Filter endpoints by state" data-testid="endpoint-summary">
                <Button reads size="xs" intent={only() === null ? "action" : "quiet"} pressed={only() === null} onClick={() => narrow(null)}>
                  <span class="tnum font-semibold">{counts().total}</span> total
                </Button>
                <For each={ENDPOINT_STATES}>
                  {(s) => (
                    <Button reads size="xs" intent={only() === s ? "action" : "quiet"} pressed={only() === s} title={STATE_HINT[s]} onClick={() => narrow(only() === s ? null : s)}>
                      <span class={`badge badge-xs ${STATE_BADGE[s]}`}><span class="tnum">{counts()[s]}</span></span>
                      {STATE_LABEL[s]}
                    </Button>
                  )}
                </For>
              </div>
              <p class="text-xs text-faint">
                Stale means not heard from in {Math.round(freshMs() / 1000)} seconds. It turns stale on its own as time passes; nothing has to tell the page.
              </p>
            </div>
          </Loading>

          {/* Needs attention: the down and the stale, by system. */}
          <Loading fallback={loadingLine("what needs attention")}>
            <div class="flex flex-col gap-1.5" data-testid="needs-attention">
              <span class="eyebrow">Needs attention</span>
              <Show
                when={attention().length}
                fallback={
                  <p class="text-sm text-muted">
                    {counts().responding === counts().total
                      ? `All ${counts().total} endpoints responding`
                      : `Nothing down or stale. ${counts().responding} of ${counts().total} endpoints responding.`}
                  </p>
                }
              >
                <div class="overflow-hidden rounded-box border border-base-300">
                  <For each={attention()} keyed={(g) => g.key}>
                    {(g, i) => (
                      <div class={{ "border-t border-base-300": i() > 0 }}>
                        <div class="flex items-baseline gap-2 bg-base-200/50 px-3 py-1">
                          <span class="text-xs font-medium">{g().label}</span>
                          <span class="text-xs text-faint">{g().kind === "system" ? "system" : g().kind === "component" ? "component" : ""}</span>
                        </div>
                        <For each={g().rows} keyed={(e) => e.id}>
                          {(e) => <EndpointRow e={byId[e().id] ?? e()} state={stateOf(e())} note={changedNote(e())} onOpen={props.onOpen} />}
                        </For>
                      </div>
                    )}
                  </For>
                </div>
              </Show>
            </div>
          </Loading>

          {/* All endpoints: search, group, open a group to see its rows. */}
          <Loading fallback={loadingLine("the endpoint list")}>
            <div class="flex flex-col gap-1.5" data-testid="all-endpoints">
              <div class="flex flex-wrap items-center gap-2">
                <span class="eyebrow">All endpoints</span>
                <Show when={only()}>
                  {(s) => (
                    <button type="button" class="badge badge-sm gap-1" onClick={() => narrow(null)} aria-label={`Clear the ${STATE_LABEL[s()]} filter`}>
                      {STATE_LABEL[s()]} only ✕
                    </button>
                  )}
                </Show>
                <span class="flex-1" />
                <label class="input input-sm input-bordered flex w-56 items-center gap-1.5">
                  <Search size={13} />
                  <input
                    type="search"
                    class="grow"
                    placeholder="Search endpoints"
                    aria-label="Search endpoints"
                    value={term()}
                    onInput={(ev) => search(ev.currentTarget.value)}
                  />
                </label>
                <label class="flex items-center gap-1.5 whitespace-nowrap text-xs text-faint">
                  Group by
                  <select class="select select-sm select-bordered" value={groupBy()} onChange={(ev) => setGroupBy(ev.currentTarget.value as GroupBy)} aria-label="Group by">
                    <For each={GROUP_BY}>{(o) => <option value={o.value}>{o.label}</option>}</For>
                  </select>
                </label>
              </div>
              <div class={["flex flex-col transition-opacity", { "opacity-50": isPending(() => searched()) }]} data-testid="endpoint-groups" aria-busy={isPending(() => searched()) ? "true" : "false"}>
                <Show when={groups().length} fallback={<p class="text-xs text-faint">{rows().length ? "No endpoint matches." : "No endpoints yet. An endpoint shows here once one is placed on this outpost."}</p>}>
                  <div class="overflow-hidden rounded-box border border-base-300">
                    <For each={groups()} keyed={(g) => g.key}>
                      {(g, i) => (
                        <GroupBlock
                          group={g()}
                          first={i() === 0}
                          open={isOpen(g().key)}
                          onToggle={() => toggle(g().key)}
                          limit={shownIn(g().key)}
                          onMore={() => setShown((m) => ({ ...m, [g().key]: shownIn(g().key) + PAGE_ROWS }))}
                          stateOf={stateOf}
                          noteOf={changedNote}
                          rowOf={(e) => byId[e.id] ?? e}
                          onOpen={props.onOpen}
                        />
                      )}
                    </For>
                  </div>
                </Show>
              </div>
            </div>
          </Loading>
        </Reveal>
      </Errored>
    </section>
  );
}

function GroupBlock(props: {
  group: EndpointGroup;
  first: boolean;
  open: boolean;
  onToggle: () => void;
  limit: number;
  onMore: () => void;
  stateOf: (e: OutpostEndpoint) => EndpointState;
  noteOf: (e: OutpostEndpoint) => string;
  rowOf: (e: OutpostEndpoint) => OutpostEndpoint;
  onOpen?: (e: OutpostEndpoint) => void;
}): JSX.Element {
  return (
    <div class={{ "border-t border-base-300": !props.first }} data-testid="endpoint-group">
      <button type="button" class="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm hover:bg-base-200/60" aria-expanded={props.open ? "true" : "false"} onClick={() => props.onToggle()}>
        <span class={["text-faint transition-transform", { "rotate-90": props.open }]}><ChevronRight size={14} /></span>
        <span class="font-medium">{props.group.label}</span>
        <span class="tnum text-xs text-faint">{props.group.rows.length}</span>
        <Show when={props.group.down}>
          <span class="badge badge-xs badge-soft badge-error"><span class="tnum">{props.group.down}</span> down</span>
        </Show>
      </button>
      <Show when={props.open}>
        <For each={props.group.rows.slice(0, props.limit)} keyed={(e) => e.id}>
          {(e) => <EndpointRow e={props.rowOf(e())} state={props.stateOf(e())} note={props.noteOf(e())} onOpen={props.onOpen} />}
        </For>
        <Show when={props.group.rows.length > props.limit}>
          <Button reads size="xs" intent="quiet" class="m-1 self-start" onClick={() => props.onMore()}>
            Show more ({props.group.rows.length - props.limit} left)
          </Button>
        </Show>
      </Show>
    </div>
  );
}

// EndpointRow is one endpoint: its state, its label, its component and location,
// and how long since it changed. A row opens its component's blade.
function EndpointRow(props: { e: OutpostEndpoint; state: EndpointState; note: string; onOpen?: (e: OutpostEndpoint) => void }): JSX.Element {
  const where = () => [props.e.component_label, props.e.location_label].filter(Boolean).join(" · ");
  const body = () => (
    <>
      <span class={`badge badge-xs w-20 shrink-0 justify-center ${STATE_BADGE[props.state]}`}>{STATE_LABEL[props.state]}</span>
      <span class="min-w-0 flex-1 truncate">
        <span class="text-base-content/90">{endpointLabel(props.e)}</span>
        <Show when={where()}>
          <span class="ml-2 text-xs text-faint">{where()}</span>
        </Show>
      </span>
      <span class="shrink-0 text-xs text-faint">{props.e.transport}</span>
      <Show when={props.state === "down" || props.state === "stale"}>
        <span class="tnum w-36 shrink-0 text-right text-xs text-muted">{props.note}</span>
      </Show>
    </>
  );
  const row = "flex w-full items-center gap-2 border-t border-base-300 px-3 py-1.5 text-left text-sm";
  return (
    <Show when={props.onOpen && props.e.component_id} fallback={<div class={row} data-testid="endpoint-row">{body()}</div>}>
      <button type="button" class={`${row} hover:bg-base-200/60`} data-testid="endpoint-row" onClick={() => props.onOpen!(props.e)}>
        {body()}
      </button>
    </Show>
  );
}

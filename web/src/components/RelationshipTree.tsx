import { For, Show, createEffect, createMemo, createSignal, type Accessor } from "solid-js";
import { canFleet, useMe } from "../lib/auth";
import type { JSX } from "@solidjs/web";

import AlsoIn from "./AlsoIn";
import FilterBar from "./FilterBar";
import HealthBadge from "./HealthBadge";
import InfoTip from "./InfoTip";
import SubjectIcon from "./SubjectIcon";
import { DecisionButtons } from "./ApprovalPieces";
import { INDENT_VARS, TREE_HEAD, TREE_ROW, TREE_SELECTED, TreeChevron, guides, indentOf } from "./TreeRow";
import Menu from "./ui/Menu";
import Tooltip from "./ui/Tooltip";
import Truncate from "./ui/Truncate";
import { ChevronDown, CircleCheck, Info } from "./icons";
import { ALSO_PROPOSED, KIND_HINTS, endsWords, evidenceWords } from "../lib/approvals";
import type { Decisions } from "../lib/decisions";
import { entityLabel } from "../lib/entities";
import { fmtCount, rel } from "../lib/format";
import { joinedWords } from "../lib/joined";
import type { Chip } from "../lib/predicate";
import { FILTER_KEYS, childLineKey, orderShown, relationshipTree, type ShownRow, type TreeNode, type TreeSystem } from "../lib/relationship_tree";
import { matchOutcome } from "../lib/service_records";
import { createTreeKeys } from "../lib/tree_keys";

// RelationshipTree draws what a Relationships tab lists (#4036), as Explore draws the
// fleet and by the same parts (TreeRow): one line for each thing, every line the same
// height, and on a platform the systems with what of each is linked here folded under
// them. Only a system says where it is, since what is under it is there too.
//
// Status is one column: how a linked thing is, or that it is pending or unmatched. What a
// match compared, since when it waits and what comes through are on the status's tip and
// in the side panel a row opens. Only what needs a person is filled in, so sixty healthy
// rows stay quiet. A thing whose health the reader may not read has no status.
//
// The words for how things are joined are a column only where rows differ in them; where
// every row is managed, the header says so once. Chips narrow the list as they do
// Explore's, which then is flat, each row with its place.

// How many top rows show at first, and how many more each press adds.
export const TOP_ROWS = 50;

export type RelationshipTreeProps = {
  rows: ShownRow[];
  // Those the chips and what is being typed leave.
  view: ShownRow[];
  // What narrows the list, as text; empty when nothing does.
  filter: string;
  chips: Chip[];
  onChips: (chips: Chip[]) => void;
  onDraft: (draft: Chip | null) => void;
  d: Decisions<ShownRow>;
  decidable: (r: ShownRow) => boolean;
  onOpen: (r: ShownRow) => void;
  iconOf: (thing: { kind?: string; id?: string }) => JSX.Element;
  // What is wrong with a link, beside its name.
  marks: (r: ShownRow) => JSX.Element;
  systemsOf: (componentId: string) => TreeSystem[];
  wheres: ReadonlyMap<string, string>;
  hint: string;
  // The button that adds a relationship, for someone who may.
  add?: JSX.Element;
  now: number;
};

// What a connection is and what it carries, in one cell: "Network link: Network, PoE".
const connectionWords = (r: Pick<ShownRow, "cable" | "carries">): string => (r.carries ? `${r.cable}: ${r.carries}` : r.cable);
const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

type Cols = { name: string; location: boolean; relationship: boolean; connection: boolean; record: boolean; pick: boolean; fold: boolean };

// Three widths of one grid: a page, a side panel (which drops the record and what a
// connection is, both in the row's own panel) and a phone (the name and the status, the rest on a second line).
function gridStyle(k: Cols): JSX.CSSProperties {
  const tracks = (...xs: (string | false)[]) => xs.filter(Boolean).join(" ");
  return {
    "--wide": tracks("minmax(0,1fr)", k.location && (k.relationship ? "17rem" : "15rem"), k.relationship && "12rem", k.connection && "13rem", k.record && "12.5rem", "7rem"),
    "--panel": tracks("minmax(0,1fr)", k.location && "10rem", k.relationship && "12rem", "7rem"),
    "--phone": "minmax(0,1fr) 6rem",
  } as JSX.CSSProperties;
}
const GRID = "grid grid-cols-[var(--wide)] @max-[56rem]:grid-cols-[var(--panel)] @max-[40rem]:grid-cols-[var(--phone)]";
const ON_PAGE = "@max-[56rem]:hidden";
const NOT_PHONE = "@max-[40rem]:hidden";
const CHIP = "flex-none rounded border border-warning/40 px-1.5 text-[11px] leading-4 text-warning";

// A line of the tree: a row, or a system that is here for the components under it.
// A component in two systems is two lines of one row: the line's key is its own, and
// also names the other systems.
type Line = { key: string; depth: number; node?: TreeNode; row?: ShownRow; parent?: string; also?: string[] };

export default function RelationshipTree(props: RelationshipTreeProps): JSX.Element {
  const nodes = createMemo(() => relationshipTree(props.rows, props.systemsOf));
  const folds = createMemo(() => nodes().some((n) => n.children.length > 0));
  const [open, setOpen] = createSignal<ReadonlySet<string>>(new Set());
  const [limit, setLimit] = createSignal(TOP_ROWS);
  // A new filter starts from the top again; a poll under one does not.
  createEffect(() => props.filter, () => { setLimit(TOP_ROWS); }, { defer: true });
  const toggle = (key: string) =>
    setOpen((cur) => {
      const next = new Set(cur);
      if (!next.delete(key)) next.add(key);
      return next;
    });

  const top = createMemo((): Line[] =>
    props.filter
      ? orderShown(props.view).map((row) => ({ key: row.key, depth: 0, row }))
      : nodes().map((node) => ({ key: node.key, depth: 0, node, row: node.row })),
  );
  const lines = createMemo((): Line[] =>
    top()
      .slice(0, limit())
      .flatMap((l) => [l, ...(l.node && open().has(l.key) ? l.node.children.map((row): Line => ({ key: childLineKey(l.key, row), depth: 1, row, parent: l.key, also: l.node!.also[row.key] })) : [])]),
  );
  // The lines are made again on every read, so <For> runs over their keys: a row, its
  // focus and its open menu all survive a poll.
  const keys = createMemo(() => lines().map((l) => l.key), { equals: (a, b) => a.length === b.length && a.every((k, i) => k === b[i]) });
  const byKey = createMemo(() => new Map(lines().map((l) => [l.key, l] as const)));

  const cols = createMemo((): Cols => {
    const joined = props.rows.filter((r) => r.verb).map(joinedWords);
    const same = joined.length > 1 && new Set(joined).size === 1;
    return {
      name: same ? capital(joined[0]!) : "Name",
      location: props.rows.some((r) => r.where),
      relationship: joined.length > 0 && !same,
      connection: props.rows.some((r) => r.cable),
      // The record is in the row's own panel, so it gives its room to the connections.
      record: props.rows.some((r) => r.record) && !props.rows.some((r) => r.cable),
      pick: props.rows.some(props.decidable),
      fold: folds() && !props.filter,
    };
  });

  let host!: HTMLDivElement;
  const activate = (l: Line) => (l.row ? props.onOpen(l.row) : toggle(l.key));
  const nav = createTreeKeys({
    host: () => host,
    role: "row",
    rows: () => lines().map((l) => ({ key: l.key, parent: l.parent, expandable: (l.node?.children.length ?? 0) > 0, expanded: open().has(l.key) })),
    toggle,
    open: (key) => activate(byKey().get(key)!),
    // Space ticks a pending row, which Enter opens.
    extra: (e, key) => {
      const r = byKey().get(key)?.row;
      if (e.key !== " " || !r || r.state !== "pending" || !props.decidable(r)) return false;
      e.preventDefault();
      props.d.toggle(r);
      return true;
    },
  });
  const deciding = () => props.d.selected().length > 0 || !!props.d.busy();

  return (
    <>
      <div class="flex min-h-12 flex-wrap items-center gap-2 border-b border-base-300 px-3 py-1.5">
        <FilterBar
          bare
          keys={FILTER_KEYS}
          rows={props.rows}
          chips={props.chips}
          onChips={props.onChips}
          onDraft={props.onDraft}
          count={props.chips.length > 0 ? { shown: props.view.length, total: props.rows.length } : undefined}
          placeholder="filter by name, status, kind, relationship, location or record"
          trailing={
            <Show when={deciding()} fallback={props.add}>
              <span data-testid="picked-count" class="mr-1 font-data text-xs tabular-nums text-muted">{props.d.selected().length} picked</span>
              <DecisionButtons of={props.d} size="xs" />
            </Show>
          }
        />
      </div>
      <div ref={host} role="treegrid" aria-label="Relationships" data-testid="relationship-tree" class="@container pb-2" style={gridStyle(cols())}>
        <div role="row" class={`${GRID} ${TREE_HEAD}`}>
          <span role="columnheader" class="flex items-center gap-2">
            <Show when={cols().fold}><span class="w-4 flex-none" /></Show>
            <Show when={cols().pick}>
              <span class="grid w-4 flex-none place-items-center">
                <Show when={props.d.anyPickable()}>
                  <input type="checkbox" class="checkbox checkbox-xs" aria-label="Pick every pending row" checked={props.d.allPicked()} onChange={props.d.toggleAll} />
                </Show>
              </span>
            </Show>
            <span class="w-4 flex-none" />
            {cols().name}
            <InfoTip text={props.hint} label="Relationships" />
          </span>
          <Show when={cols().location}><span role="columnheader" class={NOT_PHONE}>Location</span></Show>
          <Show when={cols().relationship}><span role="columnheader" class={NOT_PHONE}>Relationship</span></Show>
          <Show when={cols().connection}><span role="columnheader" class={ON_PAGE}>Connection</span></Show>
          <Show when={cols().record}><span role="columnheader" class={ON_PAGE}>Record</span></Show>
          <span role="columnheader">Status</span>
        </div>
        <Show when={lines().length > 0} fallback={<p class="px-4 py-8 text-center text-sm text-muted">Nothing matches the filter.</p>}>
          <For each={keys()}>
            {(key) => {
              // A key is removed before its line is, so hold the last line seen.
              let last!: Line;
              const line = () => (last = byKey().get(key) ?? last);
              return (
                <TreeLine
                  tree={props}
                  cols={cols()}
                  line={line}
                  open={open().has(key)}
                  tabbable={nav.tabKey() === key}
                  onFocus={() => nav.focused(key)}
                  onKeyDown={(e) => nav.onKeyDown(e, key)}
                  onToggle={() => toggle(key)}
                  onActivate={() => { nav.focused(key); activate(line()); }}
                />
              );
            }}
          </For>
          <Show when={top().length > limit()}>
            <button type="button" class="ml-4 cursor-pointer px-6 py-2 text-xs text-muted hover:text-base-content hover:underline" onClick={() => setLimit(limit() + TOP_ROWS)}>
              {`Show ${Math.min(TOP_ROWS, top().length - limit())} more of ${fmtCount(top().length - limit())}`}
            </button>
          </Show>
        </Show>
      </div>
    </>
  );
}

// rowName is a row's stable handle for a test and a recording.
const rowName = (l: Line): string => `${rowBase(l)}${l.also ? `@${l.parent}` : ""}`;
const rowBase = (l: Line): string => {
  const r = l.row;
  if (!r) return l.key.replace(":", "-");
  if (r.end) return `relationship-${r.end.rows[0]!.rel.id}`;
  if (r.conn) return `${r.relies ? "from" : "to"}-${r.conn.kind}-${r.conn.id}`;
  if (r.edge) return `${r.relies ? "from" : "to"}-host-${r.relies ? r.edge.upstream_id : r.edge.component_id}`;
  if (r.approval) return `approval-${r.approval.kind}-${r.record || r.other?.name}`;
  return `unmatched-${r.unmatched!.key}-${r.unmatched!.value}`;
};

function TreeLine(props: {
  tree: RelationshipTreeProps;
  cols: Cols;
  line: Accessor<Line>;
  open: boolean;
  tabbable: boolean;
  onFocus: () => void;
  onKeyDown: (e: KeyboardEvent) => void;
  onToggle: () => void;
  onActivate: () => void;
}): JSX.Element {
  const l = () => props.line();
  const r = () => l().row;
  const label = () => (r() ?? l().node!).label;
  const under = () => l().node?.children ?? [];
  // In a side panel the name and what needs a look have the room, before the count.
  const marked = () => (l().node?.pending.length ?? 0) + (l().node?.unhealthy.length ?? 0) > 0;
  const pending = () => r()?.state === "pending";
  // What is under a system is where the system is.
  const where = () => (l().depth > 0 ? "" : (r()?.where ?? l().node!.where));
  const how = () => (props.cols.relationship && r()?.verb ? joinedWords(r()!) : "");
  const picked = () => pending() && props.tree.d.picked(r()!);
  return (
    <div
      role="row"
      data-key={l().key}
      data-testid={rowName(l())}
      data-state={r()?.state}
      data-panel-key={r() ? (r()!.end?.key ?? r()!.key) : undefined}
      aria-level={l().depth + 1}
      aria-expanded={under().length > 0 ? (props.open ? "true" : "false") : undefined}
      aria-selected={pending() ? (picked() ? "true" : "false") : undefined}
      tabindex={props.tabbable ? 0 : -1}
      class={[`${GRID} ${INDENT_VARS} h-9 @max-[40rem]:h-auto @max-[40rem]:min-h-12 @max-[40rem]:py-1.5 ${TREE_ROW}`, { [TREE_SELECTED]: picked() }]}
      style={guides(l().depth)}
      onFocus={props.onFocus}
      onKeyDown={props.onKeyDown}
      onClick={props.onActivate}
    >
      <span role="gridcell" class="flex min-w-0 items-center gap-2 pr-4" style={indentOf(l().depth)}>
        <Show when={props.cols.fold}>
          <Show when={under().length > 0} fallback={<span class="w-4 flex-none" aria-hidden="true" />}>
            <TreeChevron open={props.open} label={`${props.open ? "Collapse" : "Expand"} ${label()}`} onToggle={props.onToggle} />
          </Show>
        </Show>
        <Show when={props.cols.pick}>
          <span class="grid w-4 flex-none place-items-center" onClick={(e) => pending() && e.stopPropagation()}>
            <Show when={pending()}>
              <input
                type="checkbox"
                class="checkbox checkbox-xs"
                data-testid="approval-pick"
                aria-label={`Pick ${r()!.record || label()}`}
                checked={picked()}
                disabled={!props.tree.decidable(r()!)}
                onChange={() => props.tree.d.toggle(r()!)}
              />
            </Show>
          </span>
        </Show>
        <span class="grid w-4 flex-none place-items-center">
          <Show when={r()} fallback={<SubjectIcon kind="system" size={16} />}>{(row) => <>{props.tree.iconOf({ kind: row().kind, id: row().other?.id })}</>}</Show>
        </span>
        <span class="flex min-w-0 flex-col">
          <span class={["flex min-w-0 items-center gap-2 @max-[40rem]:flex-wrap @max-[40rem]:gap-y-0.5", { "@max-[40rem]:flex-col @max-[40rem]:items-start @max-[40rem]:gap-0.5": choosing(r()) }]}>
            <Show when={choosing(r())} fallback={<span class={["truncate text-sm", { "font-semibold": under().length > 0 && !!r(), "text-muted": !r() }]}>{label()}</span>}>
              <Choice tree={props.tree} row={r()!} />
            </Show>
            <AlsoIn systems={l().also ?? (l().depth === 0 ? r()?.also : undefined) ?? []} />
            <Show when={r()}>{(row) => <>{props.tree.marks(row())}</>}</Show>
            <Show when={under().length > 0}><span class={`flex-none text-xs text-faint ${marked() ? ON_PAGE : NOT_PHONE}`}>{under().length} {under().length === 1 ? "component" : "components"}</span></Show>
            <Inside of={l().node?.pending} word="pending" />
            <Show when={!props.open}><Inside of={l().node?.unhealthy} word="not healthy" /></Show>
          </span>
          <Show when={how() || where()}>
            <span data-testid="under" class="hidden min-w-0 items-center text-xs text-muted @max-[40rem]:flex">
              <Show when={how()}><span class="flex-none whitespace-pre">{how()}{where() ? " · " : ""}</span></Show>
              <Show when={where()}><Truncate through start class="min-w-0" text={where()} /></Show>
            </span>
          </Show>
        </span>
      </span>
      <Show when={props.cols.location}>
        <span role="gridcell" class={`flex min-w-0 items-center pr-4 text-[13px] text-muted ${NOT_PHONE}`}><Show when={where()}><Truncate through start class="min-w-0 leading-5" text={where()} /></Show></span>
      </Show>
      <Show when={props.cols.relationship}>
        <span role="gridcell" class={`flex min-w-0 items-center pr-4 text-[13px] text-base-content/75 ${NOT_PHONE}`}><Show when={r()?.verb}><Truncate through class="min-w-0 leading-5" text={joinedWords(r()!)} /></Show></span>
      </Show>
      <Show when={props.cols.connection}>
        <span role="gridcell" class={`flex min-w-0 items-center pr-4 text-[13px] text-base-content/75 ${ON_PAGE}`}><Show when={r()?.cable}><Truncate through class="min-w-0 leading-5" text={connectionWords(r()!)} /></Show></span>
      </Show>
      <Show when={props.cols.record}>
        <span role="gridcell" class={`min-w-0 pr-4 ${ON_PAGE}`}><Truncate through class="font-data text-xs text-faint" text={r()?.record} /></span>
      </Show>
      <span role="gridcell" class="flex min-w-0 items-center"><Show when={r()}>{(row) => <Status row={row()} now={props.tree.now} />}</Show></span>
    </div>
  );
}

// A few words on a system for what in it needs a look, with the names on the tip.
const NAMED = 8;
// Without a number for a reader who may not read every end of a link (#4100).
function Inside(p: { of: string[] | undefined; word: string }): JSX.Element {
  const me = useMe();
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  return (
  <Show when={(p.of?.length ?? 0) > 0 && p.of}>
    {(names) => (
      <Tooltip through as="span" class={CHIP} content={`${names().slice(0, NAMED).join(", ")}${names().length > NAMED ? ` and ${names().length - NAMED} more` : ""}`}>
        {counted() ? `${names().length} ` : ""}{p.word}
      </Tooltip>
    )}
  </Show>
  );
}

// An ambiguous match on its service's page: what it links to is still a choice.
const choosing = (r: ShownRow | undefined): boolean => !!r?.approval && !r.other && r.approval.kind === "ambiguous_match";

// The choice is a small menu on the row, and is in the side panel too, with more room.
// The name reads what the record says it is until one is chosen, then what it links to.
function Choice(props: { tree: RelationshipTreeProps; row: ShownRow }): JSX.Element {
  const a = () => props.row.approval!;
  const chosen = () => (a().choices ?? []).find((c) => c.id === props.tree.d.chosen(props.row));
  const near = (id: string) => props.tree.wheres.get(id)?.split(" / ").at(-1);
  const found = () => (a().more ? `more than ${a().found - 1}` : `${a().found}`);
  return (
    <>
      <span class="max-w-full truncate text-sm">{chosen() ? entityLabel(chosen()!) : props.row.label}</span>
      <Show when={props.tree.decidable(props.row)} fallback={<span class="flex-none text-xs text-faint">{found()} matches</span>}>
        <Menu
          label={`${found()} matches for ${props.row.record}`}
          placement="bottom-start"
          class="inline-flex flex-none cursor-pointer items-center gap-0.5 rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted hover:text-base-content"
          groups={[{ label: "Link it to", items: (a().choices ?? []).map((c) => ({ label: [entityLabel(c), near(c.id)].filter(Boolean).join(", "), reads: true, onSelect: () => props.tree.d.choose(props.row, c.id) })) }]}
        >
          {chosen() ? `1 of ${found()}` : `${found()} matches`}
          <ChevronDown size={11} />
        </Menu>
      </Show>
    </>
  );
}

const Quiet = (p: { icon: typeof CircleCheck; class: string; tip: string; children: string }): JSX.Element => (
  <Tooltip through as="span" class={`flex items-center gap-1.5 text-xs leading-none ${p.class}`} content={p.tip}>
    <p.icon size={14} />
    {p.children}
  </Tooltip>
);

// The facts behind a row that needs a person, a line each, for its status's tip.
export function statusFacts(r: ShownRow, now: number): string[] {
  const a = r.approval;
  const m = r.unmatched?.match;
  const on = (a?.matched_on?.components ?? []).map(entityLabel).join(", ");
  const since = a?.proposed_at;
  return [
    a && (KIND_HINTS[a.kind] ?? ""),
    a?.matched_on?.field && `${a.matched_on.field} ${a.matched_on.value}${on ? `, on ${on}` : ""}`,
    ...(a?.connection?.evidence ?? []).map((e) => { const w = evidenceWords(e); return `${w.source}: ${w.words}`; }),
    ...(a?.connection?.ends ?? []).map(endsWords),
    a?.connection?.also_proposed?.length && `${ALSO_PROPOSED}: ${a.connection.also_proposed.map(entityLabel).join(", ")}`,
    m?.matched_on.field && [`${m.matched_on.field} ${m.matched_on.value}`.trim(), m.rejected ? "rejected" : matchOutcome(m)].filter(Boolean).join(": "),
    since && `Pending since ${rel(since, now)}`,
  ].filter((x): x is string => !!x);
}

export function Status(props: { row: ShownRow; now: number }): JSX.Element {
  const r = () => props.row;
  const facts = () => statusFacts(r(), props.now);
  return (
    <Show
      when={r().state === "linked"}
      fallback={
        <Tooltip
          through
          as="span"
          class={r().state === "pending" ? "badge badge-sm badge-soft badge-warning" : "badge badge-sm badge-ghost"}
          content={facts().length > 0 ? <span class="flex flex-col gap-0.5"><For each={facts()}>{(f) => <span>{f}</span>}</For></span> : undefined}
        >
          {r().state}
        </Tooltip>
      }
    >
      <Show when={r().health}>
        {(h) => (
          <Show when={h() !== "healthy"} fallback={<Quiet icon={CircleCheck} class="text-healthy" tip="Nothing open here affects health.">healthy</Quiet>}>
            <Show when={h() !== "unknown"} fallback={<Quiet icon={Info} class="text-faint" tip="Nothing has observed this yet.">unknown</Quiet>}>
              <HealthBadge health={h()} size="sm" />
            </Show>
          </Show>
        )}
      </Show>
    </Show>
  );
}

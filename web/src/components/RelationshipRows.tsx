import { For, Show, createMemo, createSignal, type Accessor } from "solid-js";
import { Dynamic, type JSX } from "@solidjs/web";

import Button from "./Button";
import FilterBar from "./FilterBar";
import HealthBadge from "./HealthBadge";
import { PAGE } from "./CardList";
import SegmentedControl from "./ui/SegmentedControl";
import Menu from "./ui/Menu";
import Tooltip from "./ui/Tooltip";
import Truncate from "./ui/Truncate";
import { Check, ChevronDown, ChevronRight, CircleCheck, Info, LayoutDashboard, Search, X, resolveIcon } from "./icons";
import { withBase } from "../lib/base";
import { KIND_HINTS, waitingCount } from "../lib/approvals";
import type { Decisions } from "../lib/decisions";
import { evidenceWords } from "../lib/dependencies";
import { entityLabel } from "../lib/entities";
import { rel } from "../lib/format";
import { joinedWords } from "../lib/joined";
import type { Chip, FilterKey } from "../lib/predicate";
import type { GridState, ShownRow } from "../lib/relationship_grid";
import { relationshipsHref } from "../lib/relationships";
import { whatItIs } from "../lib/service_records";

// PROTOTYPE (#4036). The rows of a Relationships tab in the outline's idiom (Explore,
// a system's Components): 36 px, one line, one header, no box inside a box.

export type ListCtx = {
  rows: Accessor<ShownRow[]>;
  view: Accessor<ShownRow[]>;
  chips: Accessor<Chip[]>;
  setChips: (c: Chip[]) => void;
  setDraft: (c: Chip | null) => void;
  filtering: Accessor<boolean>;
  text: Accessor<string>;
  setText: (t: string) => void;
  kind: Accessor<string>;
  setKind: (k: string) => void;
  d: Decisions<ShownRow>;
  decidable: (r: ShownRow) => boolean;
  icon: (r: ShownRow) => string;
  open: (r: ShownRow) => void;
  opens: (r: ShownRow) => boolean;
  joined: (r: Accessor<ShownRow>) => JSX.Element;
  mark: (r: ShownRow) => JSX.Element;
  add: Accessor<JSX.Element>;
  mayRemove: (r: ShownRow) => boolean;
  onRemove: (r: ShownRow) => void;
  wheres: Accessor<ReadonlyMap<string, string>>;
  // The system a component is in, for the tree.
  systemOf: (r: ShownRow) => { id: string; label: string; where: string } | undefined;
  now: Accessor<number>;
};

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);
const INDENT = 24;

// The words for how the rows are joined say something only where they differ. Where
// every row is joined the same way, the name's header says it once: "Manages".
export const verbsOf = (rows: ShownRow[]) => [...new Set(rows.filter((r) => r.verb).map(joinedWords))];

export type Cols = { name: string; location: boolean; relationship: boolean; record: boolean; remove: boolean; lead: boolean };
export function colsOf(c: ListCtx, o: { location?: boolean; lead?: boolean } = {}): Cols {
  const all = c.rows();
  const verbs = verbsOf(all);
  return {
    name: verbs.length === 1 && all.length > 1 ? capital(verbs[0]!) : "Name",
    location: (o.location ?? true) && all.some((r) => r.where),
    relationship: verbs.length > 1,
    record: all.some((r) => r.record),
    remove: all.some(c.mayRemove),
    lead: !!o.lead || all.some(c.decidable),
  };
}
// Three widths of one grid: a page, a side panel (no record) and a phone (name and
// status, the rest on a second line).
export function gridStyle(k: Cols): JSX.CSSProperties {
  const f = (...xs: (string | false)[]) => xs.filter(Boolean).join(" ");
  const end = f("7.5rem", k.remove && "2rem");
  return {
    "--wide": f("minmax(0,1fr)", k.location && (k.relationship ? "17rem" : "15rem"), k.relationship && "11rem", k.record && "12.5rem", end),
    "--mid": f("minmax(0,1fr)", k.location && "11rem", k.relationship && "10rem", end),
    "--slim": f("minmax(0,1fr)", "6rem", k.remove && "2rem"),
  } as JSX.CSSProperties;
}
const GRID = "grid grid-cols-[var(--wide)] @max-[56rem]:grid-cols-[var(--mid)] @max-[40rem]:grid-cols-[var(--slim)] items-center px-4";
const RECORD = "@max-[56rem]:hidden";
const ROOMY = "@max-[40rem]:hidden";

export function Frame(props: { cols: Cols; children: JSX.Element }): JSX.Element {
  return <div data-testid="relationship-list" class="@container pb-2" style={gridStyle(props.cols)}>{props.children}</div>;
}

export function Head(props: { ctx: ListCtx; cols: Cols; pick?: boolean; boxed?: boolean }): JSX.Element {
  const d = () => props.ctx.d;
  const All = () => (
    <Show when={props.pick && d().anyPickable()}>
      <input type="checkbox" class="checkbox checkbox-xs" aria-label="Pick every pending row" checked={d().allPicked()} onChange={d().toggleAll} />
    </Show>
  );
  return (
    <div class={`${GRID} h-8 border-b border-base-300 text-xs font-medium text-faint`}>
      <span class="flex items-center gap-2">
        <Show when={props.cols.lead}>
          <span class="grid w-4 flex-none place-items-center"><Show when={!props.boxed}><All /></Show></span>
        </Show>
        <span class="grid w-4 flex-none place-items-center"><Show when={props.boxed}><All /></Show></span>
        {props.cols.name}
      </span>
      <Show when={props.cols.location}><span class={ROOMY}>Location</span></Show>
      <Show when={props.cols.relationship}><span class={ROOMY}>Relationship</span></Show>
      <Show when={props.cols.record}><span class={RECORD}>Record</span></Show>
      <span>Status</span>
      <Show when={props.cols.remove}><span /></Show>
    </div>
  );
}

const Quiet = (p: { icon: typeof CircleCheck; class: string; tip: string; children: string }) => (
  <Tooltip as="span" tabIndex={0} class={`flex items-center gap-1.5 text-xs leading-none ${p.class}`} content={p.tip}>
    <Dynamic component={p.icon} size={14} />
    {p.children}
  </Tooltip>
);

// One status for every row: what it waits for, or how it is. Only what needs a person
// is filled in, so sixty healthy rows stay quiet and the pending one does not.
export function Status(props: { ctx: ListCtx; row: ShownRow }): JSX.Element {
  const r = () => props.row;
  const facts = (): string[] => {
    const a = r().approval;
    const p = r().proposal;
    const m = r().unmatched?.match;
    const age = a?.proposed_at ?? p?.proposed_at;
    return [
      ...(a ? [KIND_HINTS[a.kind] ?? "", `${a.matched_on.field} ${a.matched_on.value}${(a.matched_on.components ?? []).length > 0 ? `, on ${(a.matched_on.components ?? []).map(entityLabel).join(", ")}` : ""}`] : []),
      ...(p ? (p.evidence ?? []).map((e) => { const w = evidenceWords(e); return `${w.source}: ${w.words}`; }) : []),
      ...(m?.matched_on.field ? [`${m.matched_on.field} ${m.matched_on.value}: ${m.outcome === "none" ? "nothing has it" : m.rejected ? "rejected" : "no match"}`] : []),
      ...(age ? [`Pending since ${rel(age, props.ctx.now())}`] : []),
    ].filter(Boolean);
  };
  const tip = () => <span class="flex flex-col gap-0.5"><For each={facts()}>{(f) => <span>{f}</span>}</For></span>;
  return (
    <Show
      when={r().state === "linked"}
      fallback={<Tooltip as="span" tabIndex={0} class={r().state === "pending" ? "badge badge-sm badge-soft badge-warning" : "badge badge-sm badge-ghost"} content={tip()}>{r().state}</Tooltip>}
    >
      <Show when={r().health} fallback={<Quiet icon={Info} class="text-faint" tip="No health has been read for this yet.">unknown</Quiet>}>
        {(h) => (
          <Show when={h() === "healthy"} fallback={<HealthBadge health={h()} size="sm" />}>
            <Quiet icon={CircleCheck} class="text-healthy" tip="Nothing open here affects health.">healthy</Quiet>
          </Show>
        )}
      </Show>
    </Show>
  );
}

// The choice an ambiguous match needs, as a small menu on its row: the name reads what
// the record says it is until one is chosen, then what it links to.
function Choice(props: { ctx: ListCtx; row: ShownRow }): JSX.Element {
  const a = () => props.row.approval!;
  const chosen = () => (a().choices ?? []).find((c) => c.id === props.ctx.d.chosen(props.row));
  const where = (id: string) => props.ctx.wheres().get(id);
  return (
    <>
      <span class="max-w-full truncate text-sm">{chosen() ? entityLabel(chosen()!) : props.row.what || props.row.record}</span>
      <Show when={props.ctx.decidable(props.row)}>
        <Menu
          label={`${a().found} matches for ${props.row.record}`}
          placement="bottom-start"
          class="inline-flex flex-none cursor-pointer items-center gap-0.5 rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted hover:text-base-content"
          groups={[{ label: "Link it to", items: (a().choices ?? []).map((c) => ({ label: `${entityLabel(c)}${where(c.id) ? `, ${where(c.id)!.split(" / ").at(-1)}` : ""}`, onSelect: () => props.ctx.d.choose(props.row, c.id) })) }]}
        >
          {chosen() ? `1 of ${a().found}` : `${a().found} matches`}
          <ChevronDown size={11} />
        </Menu>
      </Show>
    </>
  );
}

export function Line(props: {
  ctx: ListCtx;
  cols: Cols;
  row: Accessor<ShownRow>;
  depth?: number;
  // Folding, for a row with rows under it.
  fold?: { open: boolean; toggle: () => void };
  // A few words after the name: how many rows are under it, and what they need.
  after?: JSX.Element;
  // The tree's first slot is its chevron's, so the box takes the icon's place.
  boxed?: boolean;
  // The tree puts the location on the system alone.
  hideWhere?: boolean;
}): JSX.Element {
  const c = () => props.ctx;
  const r = () => props.row();
  const Icon = () => resolveIcon(c().icon(r()));
  const where = () => (props.hideWhere ? "" : r().where);
  const second = () => [props.cols.relationship ? joinedWords(r()) : "", where()].filter(Boolean).join(" · ");
  const NAME = "min-w-0 truncate rounded-field text-left text-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60";
  return (
    <div
      data-row
      data-state={r().state}
      data-panel-key={r().end?.key ?? r().key}
      class={[`group/row ${GRID} h-9 @max-[40rem]:h-auto @max-[40rem]:min-h-12 @max-[40rem]:py-1.5 hover:bg-base-content/[0.03]`, { "cursor-pointer": c().opens(r()), "bg-primary/[0.07]": r().state === "pending" && c().d.picked(r()) }]}
      onClick={() => c().opens(r()) && c().open(r())}
    >
      <span class="flex min-w-0 items-center gap-2 pr-4" style={{ "padding-left": `${(props.depth ?? 0) * INDENT}px` }}>
        <Show when={props.cols.lead}>
          <span class="grid w-4 flex-none place-items-center" onClick={(e) => e.stopPropagation()}>
            <Show
              when={r().state === "pending" && !props.boxed}
              fallback={
                <Show when={props.fold}>
                  {(f) => <FoldButton open={f().open} label={r().label} onClick={f().toggle} />}
                </Show>
              }
            >
              <Pick ctx={c()} row={r()} />
            </Show>
          </span>
        </Show>
        <Show when={props.boxed && r().state === "pending"} fallback={<span class="flex-none text-faint"><Dynamic component={r().kind === "system" ? LayoutDashboard : Icon()} size={16} /></span>}>
          <span class="grid w-4 flex-none place-items-center" onClick={(e) => e.stopPropagation()}><Pick ctx={c()} row={r()} /></span>
        </Show>
        <span class="flex min-w-0 flex-col">
          <span class={["flex min-w-0 items-center gap-2", { "@max-[40rem]:flex-col @max-[40rem]:items-start @max-[40rem]:gap-0.5": !!r().approval && !r().other }]}>
            <Show
              when={r().approval && !r().other}
              fallback={
                <Show when={c().opens(r())} fallback={<Show when={r().other}>{(o) => <a href={withBase(relationshipsHref(o().kind, o().id))} class={`${NAME} hover:underline`}>{r().label}</a>}</Show>}>
                  <button type="button" class={[NAME, { "font-semibold": r().kind === "system" && !!props.fold }]} aria-haspopup="dialog" onClick={(e) => { e.stopPropagation(); c().open(r()); }}>{r().label}</button>
                </Show>
              }
            >
              <Choice ctx={c()} row={r()} />
            </Show>
            {c().mark(r())}
            {props.after}
          </span>
          <Show when={second()}><span class="hidden min-w-0 @max-[40rem]:block"><Truncate start class="text-xs text-muted" text={second()} /></span></Show>
        </span>
      </span>
      <Show when={props.cols.location}><span class={`flex min-w-0 items-center pr-4 text-[13px] leading-none text-muted ${ROOMY}`}><Show when={where()}><Truncate start class="min-w-0 leading-5" text={where()} /></Show></span></Show>
      <Show when={props.cols.relationship}><span class={`flex min-w-0 items-center pr-4 text-[13px] leading-5 text-base-content/75 [&_*]:flex-none ${ROOMY}`}>{c().joined(r)}</span></Show>
      <Show when={props.cols.record}><Truncate class={`pr-4 font-data text-xs text-faint ${RECORD}`} text={r().record} /></Show>
      <span class="flex min-w-0 items-center"><Status ctx={c()} row={r()} /></span>
      <Show when={props.cols.remove}>
        <span class="grid place-items-center">
          <Show when={c().mayRemove(r())}>
            <button type="button" class="og-tap grid h-6 w-6 cursor-pointer place-items-center rounded-md text-faint opacity-0 group-hover/row:opacity-100 group-focus-within/row:opacity-100 hover:text-base-content [@media(hover:none)]:opacity-100" aria-label={`Remove ${r().label}`} onClick={(e) => { e.stopPropagation(); c().onRemove(r()); }}>
              <X size={14} />
            </button>
          </Show>
        </span>
      </Show>
    </div>
  );
}

const Pick = (p: { ctx: ListCtx; row: ShownRow }) => (
  <input type="checkbox" class="checkbox checkbox-xs" data-testid="approval-pick" aria-label={`Pick ${p.row.record || p.row.label}`} checked={p.ctx.d.picked(p.row)} disabled={!p.ctx.decidable(p.row)} onChange={() => p.ctx.d.toggle(p.row)} />
);

function FoldButton(props: { open: boolean; label: string; onClick: () => void }): JSX.Element {
  return (
    <button type="button" class="og-tap grid h-4 w-4 cursor-pointer place-items-center rounded text-faint hover:text-base-content" aria-expanded={props.open ? "true" : "false"} aria-label={`${props.open ? "Collapse" : "Expand"} ${props.label}`} onClick={props.onClick}>
      <span class={["transition-transform", { "rotate-90": props.open }]}><ChevronRight size={12} /></span>
    </button>
  );
}

const More = (p: { left: number; onClick: () => void }) => (
  <Show when={p.left > 0}><button type="button" class="ml-4 cursor-pointer px-6 py-2 text-xs text-muted hover:text-base-content hover:underline" onClick={p.onClick}>Show {Math.min(PAGE, p.left)} more of {p.left}</button></Show>
);
const None = () => <p class="px-4 py-8 text-center text-sm text-muted">Nothing matches the filter.</p>;

function Decide(props: { ctx: ListCtx }): JSX.Element {
  const d = () => props.ctx.d;
  return (
    <span class="flex items-center gap-1.5">
      <span class="mr-1 font-data text-xs tabular-nums text-muted">{d().selected().length} picked</span>
      <Button size="xs" intent="action" icon={Check} loading={d().busy() === "approve"} disabled={d().approvable().length === 0 || !!d().busy()} title={d().approvable().length < d().selected().length ? "One picked still needs its match chosen" : "Approve the picked rows"} onClick={() => void d().decide("approve")}>
        {d().approvable().length > 0 ? `Approve ${d().approvable().length}` : "Approve"}
      </Button>
      <Button size="xs" icon={X} loading={d().busy() === "reject"} disabled={!!d().busy()} onClick={() => void d().decide("reject")}>Reject {d().selected().length}</Button>
    </span>
  );
}
const deciding = (c: ListCtx) => c.d.selected().length > 0 || !!c.d.busy();

export const FILTER_KEYS: FilterKey<ShownRow>[] = [
  { key: "name", type: "string", hint: "substring", get: (r) => [r.label, r.other?.name, r.what, r.record, r.approval?.matched_on.value, ...(r.approval?.choices ?? []).map(entityLabel), ...(r.unmatched ? whatItIs(r.unmatched) : [])].filter(Boolean) },
  { key: "status", type: "string", hint: "exact", get: (r) => (r.state === "linked" ? ["linked", r.health || "unknown"] : r.state), values: (rows) => [...new Set(rows.flatMap((r) => (r.state === "linked" ? ["linked", r.health || "unknown"] : [r.state as string])))].sort() },
  { key: "kind", type: "string", hint: "exact", get: (r) => r.kind ?? "", values: (rows) => [...new Set(rows.map((r) => r.kind as string).filter(Boolean))].sort() },
  { key: "relationship", type: "string", hint: "exact", get: (r) => r.verb, values: (rows) => [...new Set(rows.map((r) => r.verb).filter(Boolean))].sort() },
  { key: "location", type: "string", hint: "substring", get: (r) => r.where },
  { key: "record", type: "string", hint: "substring", get: (r) => r.record },
];

const Bar = (p: { children: JSX.Element }) => <div class="flex min-h-12 flex-wrap items-center gap-2 border-b border-base-300 px-3 py-1.5">{p.children}</div>;

function ChipBar(props: { ctx: ListCtx; decide?: boolean }): JSX.Element {
  const c = () => props.ctx;
  return (
    <Bar>
      <FilterBar
        bare
        keys={FILTER_KEYS}
        rows={c().rows()}
        chips={c().chips()}
        onChips={c().setChips}
        onDraft={c().setDraft}
        count={c().chips().length > 0 ? { shown: c().view().length, total: c().rows().length } : undefined}
        placeholder="filter by name, status, kind, relationship, location or record"
        trailing={<Show when={props.decide && deciding(c())} fallback={c().add()}><Decide ctx={c()} /></Show>}
      />
    </Bar>
  );
}

// Systems first, then components, so a room and what is in it do not share one alphabet.
const RANK: Record<GridState, number> = { pending: 0, linked: 1, unmatched: 2 };
export const flatOrder = (rows: ShownRow[]) => rows.map((r, i) => ({ r, i })).sort((a, b) => RANK[a.r.state] - RANK[b.r.state] || Number(b.r.relies) - Number(a.r.relies) || (a.r.state === "linked" ? Number(b.r.kind === "system") - Number(a.r.kind === "system") : 0) || a.i - b.i).map((x) => x.r);

function Lines(props: { ctx: ListCtx; cols: Cols; rows: ShownRow[]; depth?: number; boxed?: boolean }): JSX.Element {
  const [limit, setLimit] = createSignal(PAGE);
  return (
    <>
      <For each={props.rows.slice(0, limit())} keyed={(r) => r.key}>{(r) => <Line ctx={props.ctx} cols={props.cols} row={r} depth={props.depth} boxed={props.boxed} />}</For>
      <More left={props.rows.length - limit()} onClick={() => setLimit(limit() + PAGE)} />
    </>
  );
}

// A. One flat list, the console's own chips over it.
export function FlatLayout(props: { ctx: ListCtx }): JSX.Element {
  const c = () => props.ctx;
  const cols = createMemo(() => colsOf(c()));
  return (
    <>
      <ChipBar ctx={c()} decide />
      <Frame cols={cols()}>
        <Head ctx={c()} cols={cols()} pick />
        <Show when={c().view().length > 0} fallback={<None />}><Lines ctx={c()} cols={cols()} rows={flatOrder(c().view())} /></Show>
      </Frame>
    </>
  );
}

const GROUPS: { state: GridState; label: string }[] = [
  { state: "pending", label: "Pending" },
  { state: "linked", label: "Linked" },
  { state: "unmatched", label: "Unmatched" },
];

// B. One list in three groups that fold, with the decision on the group it is about.
export function GroupedLayout(props: { ctx: ListCtx }): JSX.Element {
  const c = () => props.ctx;
  const groups = createMemo(() => GROUPS.map((g) => ({ ...g, rows: flatOrder(c().view().filter((r) => r.state === g.state)) })).filter((g) => g.rows.length > 0));
  const many = () => new Set(c().rows().map((r) => r.state)).size > 1;
  const cols = createMemo(() => colsOf(c(), { lead: many() }));
  const [folded, setFolded] = createSignal<ReadonlySet<string>>(new Set());
  const toggle = (k: string) => setFolded((s) => { const n = new Set(s); if (!n.delete(k)) n.add(k); return n; });
  const kinds = () => new Set(c().rows().map((r) => r.kind).filter(Boolean)).size > 1;
  return (
    <>
      <Bar>
        <label class="flex min-h-8 min-w-40 flex-1 items-center gap-1.5">
          <span class="ml-1 mr-0.5 inline-flex text-faint"><Search size={15} /></span>
          <input type="search" class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint" aria-label="Search relationships" placeholder="search by name, location, relationship or record" value={c().text()} onInput={(e) => c().setText(e.currentTarget.value)} />
        </label>
        <Show when={kinds()}>
          <SegmentedControl label="Kind" size="xs" options={[{ value: "", label: "All" }, { value: "system", label: "Systems" }, { value: "component", label: "Components" }]} value={c().kind()} onChange={c().setKind} />
        </Show>
        {c().add()}
      </Bar>
      <Frame cols={cols()}>
        <Head ctx={c()} cols={cols()} />
        <Show when={groups().length > 0} fallback={<None />}>
          <For each={groups()} keyed={(g) => g.state}>
            {(g) => {
              const open = () => !folded().has(g().state);
              return (
                <Show when={many()} fallback={<Lines ctx={c()} cols={cols()} rows={g().rows} />}>
                  <div role="group" aria-label={g().label}>
                    <div data-row data-group={g().state} class="flex h-9 cursor-pointer items-center gap-2 px-4 hover:bg-base-content/[0.03]" onClick={() => toggle(g().state)}>
                      <span class="grid w-4 flex-none place-items-center" onClick={(e) => e.stopPropagation()}><FoldButton open={open()} label={g().label} onClick={() => toggle(g().state)} /></span>
                      <span class="grid w-4 flex-none place-items-center" onClick={(e) => e.stopPropagation()}><Show when={g().state === "pending" && c().d.anyPickable()}><input type="checkbox" class="checkbox checkbox-xs" aria-label="Pick every pending row" checked={c().d.allPicked()} onChange={c().d.toggleAll} /></Show></span>
                      <span class="flex items-baseline gap-2 text-[13px] font-medium leading-5 text-base-content/70">{g().label}<span class="font-data text-xs font-normal tabular-nums text-faint">{waitingCount(g().rows.length)}</span></span>
                      <span class="flex-1" />
                      <Show when={g().state === "pending" && deciding(c())}><span onClick={(e) => e.stopPropagation()}><Decide ctx={c()} /></span></Show>
                    </div>
                    <Show when={open()}><Lines ctx={c()} cols={cols()} rows={g().rows} depth={1} /></Show>
                  </div>
                </Show>
              );
            }}
          </For>
        </Show>
      </Frame>
    </>
  );
}

type Node = { key: string; row?: ShownRow; label: string; where: string; children: ShownRow[]; pending: number };

// C. The systems, with what of each is joined here folded under it, as Explore draws
// them. Only a system says where it is.
export function TreeLayout(props: { ctx: ListCtx }): JSX.Element {
  const c = () => props.ctx;
  const nodes = createMemo((): Node[] => {
    const rows = flatOrder(c().rows());
    const systems = new Map<string, Node>();
    for (const r of rows) if (r.kind === "system" && r.other) systems.set(r.other.id, { key: r.key, row: r, label: r.label, where: r.where, children: [], pending: 0 });
    const loose: Node[] = [];
    const top: Node[] = [];
    const last: Node[] = [];
    const leaf = (r: ShownRow): Node => ({ key: r.key, row: r, label: r.label, where: r.where, children: [], pending: 0 });
    for (const r of rows) {
      if (r.kind === "system" && r.other) continue;
      const s = r.other?.kind !== "system" ? c().systemOf(r) : undefined;
      if (r.state === "pending") {
        top.push(leaf(r));
        if (s && systems.has(s.id)) systems.get(s.id)!.pending++;
      } else if (r.state === "unmatched") last.push(leaf(r));
      else if (s && r.end?.side === "upstream") {
        if (!systems.has(s.id)) systems.set(s.id, { key: `system:${s.id}`, label: s.label, where: s.where, children: [], pending: 0 });
        systems.get(s.id)!.children.push(r);
      } else loose.push(leaf(r));
    }
    const all = [...systems.values()].sort((a, b) => a.label.localeCompare(b.label, undefined, { numeric: true }) || a.where.localeCompare(b.where, undefined, { numeric: true }));
    const waits = (n: Node) => n.row?.state === "pending";
    return [...all.filter(waits), ...top, ...last, ...all.filter((n) => !waits(n)), ...loose];
  });
  const tree = () => nodes().some((n) => n.children.length > 0);
  const flat = () => c().filtering() || !tree();
  const cols = createMemo(() => colsOf(c(), { lead: tree() }));
  const [open, setOpen] = createSignal<ReadonlySet<string>>(new Set());
  const [limit, setLimit] = createSignal(PAGE);
  const toggle = (k: string) => setOpen((s) => { const n = new Set(s); if (!n.delete(k)) n.add(k); return n; });
  const troubled = (n: Node) => n.children.filter((r) => r.health && r.health !== "healthy").length;
  const CHIP = "flex-none rounded border px-1.5 text-[11px] leading-4";
  const after = (n: Node) => (
    <>
      <Show when={n.children.length > 0}><span class="flex-none text-xs text-faint @max-[40rem]:hidden">{n.children.length} {n.children.length === 1 ? "component" : "components"}</span></Show>
      <Show when={troubled(n) > 0 && !open().has(n.key)}><span class={`${CHIP} border-warning/40 text-warning`}>{troubled(n)} not healthy</span></Show>
      <Show when={n.pending > 0}><span class={`${CHIP} border-warning/40 text-warning`}>{n.pending} pending</span></Show>
    </>
  );
  return (
    <>
      <ChipBar ctx={c()} decide />
      <Frame cols={cols()}>
        <Head ctx={c()} cols={cols()} pick boxed={tree()} />
        <Show when={!flat()} fallback={<Show when={c().view().length > 0} fallback={<None />}><Lines ctx={c()} cols={cols()} rows={flatOrder(c().view())} boxed={tree()} /></Show>}>
          <For each={nodes().slice(0, limit())} keyed={(n) => n.key}>
            {(n) => (
              <>
                <Show when={n().row} fallback={
                  <div data-row class={`${GRID} h-9 cursor-pointer hover:bg-base-content/[0.03]`} onClick={() => toggle(n().key)}>
                    <span class="flex min-w-0 items-center gap-2 pr-4">
                      <span class="grid w-4 flex-none place-items-center" onClick={(e) => e.stopPropagation()}><FoldButton open={open().has(n().key)} label={n().label} onClick={() => toggle(n().key)} /></span>
                      <span class="flex-none text-faint"><LayoutDashboard size={16} /></span>
                      <span class="truncate text-sm text-muted">{n().label}</span>
                      {after(n())}
                    </span>
                    <Show when={cols().location}><span class={`min-w-0 pr-4 text-[13px] text-muted ${ROOMY}`}><Truncate start text={n().where} /></span></Show>
                    <Show when={cols().relationship}><span class={ROOMY} /></Show>
                    <Show when={cols().record}><span class={RECORD} /></Show>
                    <Tooltip as="span" tabIndex={0} class="text-xs text-faint" content="The system itself is not linked, only components in it.">not linked</Tooltip>
                  </div>
                }>
                  {(r) => <Line ctx={c()} cols={cols()} row={r} boxed fold={n().children.length > 0 ? { open: open().has(n().key), toggle: () => toggle(n().key) } : undefined} after={after(n())} />}
                </Show>
                <Show when={open().has(n().key)}>
                  <For each={n().children} keyed={(r) => r.key}>{(r) => <Line ctx={c()} cols={cols()} row={r} depth={1} hideWhere />}</For>
                </Show>
              </>
            )}
          </For>
          <More left={nodes().length - limit()} onClick={() => setLimit(limit() + PAGE)} />
        </Show>
      </Frame>
    </>
  );
}

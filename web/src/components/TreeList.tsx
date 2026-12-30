import { type Accessor, type Component, For, Show, createEffect, createMemo, createSignal, createTrackedEffect } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Dynamic } from "@solidjs/web";
import { useMe, can } from "../lib/auth";
import { revalidated } from "../lib/read";
import { describeError } from "../lib/format";
import { resolveFilterKeys, type Chip, type FilterKeys } from "../lib/predicate";
import {
  buildIndex, flattenRows, treeRows, parsePref, toggleItem, moveItem, allExpanded as allExpandedModel,
  type Row, type SortState,
} from "../lib/listmodel";
import ListShell from "./ListShell";
import Drawer from "./Drawer";
import { hasLabel, labelIsName, type Labelled } from "../lib/entities";
import ColumnMenu from "./ColumnMenu";
import {
  ChevronDown, ChevronRight, ChevronsDownUp, ChevronsUpDown, ListTree, Rows, Maximize, Plus, Pencil, Trash,
} from "./icons";
import BladeStack from "./BladeStack";
import Button from "./Button";
import { useDrawerAddress } from "../lib/drawer_address";
import { type BladeDef, BladesContext, createBladeController, useBladeEdit } from "../lib/blades";
import Tooltip from "./ui/Tooltip";
import { unread } from "../lib/unread";

// TreeList: the one config-driven tree-list body (composing ListShell), which
// Files is a config over. It owns the filter header (the faceted chip search),
// the action rail (view toggle, expand/collapse, column visibility, the primary
// create), the table in both tree and flattened modes, and the stacked blades.
// The fleet kinds wore it as Explore's table face until the outline replaced
// them (#861).
// Filtering or list mode flattens the tree (with each row's ancestor path
// shown); sort is active only when flattened. Authorization is read off the
// caller's grants by the entity's resource name, a UI hint over the server's
// authority.
//
// The blade stack is the Azure model: a row opens an ephemeral right-hand blade,
// drilling into a child pushes another blade offset behind it, and Maximize
// promotes the blade to the addressable full-page URL. Blades carry no URL of
// their own (the full page is the shareable deep link); they stay live across a
// refetch by re-resolving their node id against the fresh index.
//
// The full-page detail and the form Drawer below serve Files, which opens a
// row in place.

export interface ListNode {
  id: string;
  // addr is the entity's name where id is a uuid: the row's key sub-line and
  // the identity pairing below read it. Not guaranteed unique the way id is
  // (#627), which is why nothing is ever looked up by it; omit it on a page
  // where id already IS the name.
  addr?: string;
  // The server's own dash render of this node's dotted path (#627 Task 15:
  // component/system/location renders.dash), fed straight onto the row
  // label's ancestor sub-line in list mode. Not derived here: the page's own
  // pathOf walk covers only THIS page's tree, and cannot cross the
  // component-tree-to-location-tree boundary a parentless node in a scoped
  // placement (#627 Task 10) sits across.
  pathRender?: string;
  display: string;
  // Whether the platform rendered `display` from a label rule rather than an
  // operator typing it (#682's pen, on the wire since #683). Optional because
  // only component, system and location carry one; absent reads as the
  // operator's, which is right for every other page.
  generated?: boolean;
  // The scope-aware actions the server says the caller may perform on THIS row
  // (create a child, update, delete), from the read-side `actions` field. When
  // present, the row gates its affordances on this rather than the coarse
  // capability, so a scoped operator sees only the buttons the server would allow.
  actions?: string[];
  // polymorphic so a concrete node's children carry its own type (a CompNode's
  // children are CompNode[]), letting pages drill without casting.
  children: this[];
}

// identityOf adapts a list node to the shape lib/entities reads. A node has
// already resolved its label (`display`) and carries its address separately, so
// the adapter is the one place that pairing is stated rather than a fourth copy
// of the rule inside the row.
export const identityOf = (n: ListNode): Labelled => ({
  name: n.addr ?? n.id,
  label: n.display,
  label_generated: n.generated,
});

export type FormState<N> = { mode: "create"; parent: N | null } | { mode: "edit"; node: N };

export type ListCtx<N extends ListNode> = {
  // true in the full-page detail, false in a blade: lets a shared detail body carry
  // the actions the blade's footer rail would otherwise hold.
  full: boolean;
  openEdit: (n: N) => void;
  openCreate: (parent: N | null) => void;
  parentOf: (n: N) => N | undefined;
  byId: (id: string) => N | undefined;
};

export interface ListConfig<N extends ListNode> {
  // entity.name doubles as the authorization resource (component, system, location).
  entity: { name: string; plural: string };
  storageKey: string;
  flat?: boolean;
  nodes: Accessor<N[]>;
  focus?: Accessor<string | undefined>;
  loading?: Accessor<boolean>;
  error?: Accessor<unknown>;
  filterPlaceholder?: string;
  // Draw the open chevron at the end of every row, as a flat list does (the row
  // click opens the node). Opt-in so a page's rows change only when it asks.
  rowChevron?: boolean;
  columns: Record<string, { label: string; width: number }>;
  columnKeys: string[];
  defaultCols: string[];
  cellFor: (key: string, n: N, ctx: ListCtx<N>) => JSX.Element;
  filterKeys: FilterKeys<N>;
  sortVal: (n: N, key: string) => string | number;
  // The detail body a row opens in place (the blade and the full page).
  renderDetail?: (n: N, ctx: ListCtx<N>) => JSX.Element;
  // The create/edit Drawer body; without one the Drawer never opens.
  FormBody?: Component<{ form: FormState<N>; close: () => void; ctx: ListCtx<N> }>;
  onOpenNode?: (n: N) => void;
  onBack?: () => void;
  onDelete?: (n: N, ctx: ListCtx<N>) => void;
}

// The static, page-agnostic part of an inventory page's config: the parts a matrix
// contract test can check without rendering. Each page exports one and spreads it
// into its ListConfig.
export type PageDescriptor = {
  entity: { name: string; plural: string };
  storageKey: string;
  columns: Record<string, { label: string; width: number }>;
  columnKeys: string[];
  defaultCols: string[];
};

// NAME_MIN_W is the floor under the Name column, and ACTION_W the row-action
// column every list ends with.
//
// The Name column declares no width of its own, which is what lets it grow into
// a wide screen: under `table-fixed` a widthless column takes whatever the
// declared ones leave. That also makes it the FIRST to give up space on a narrow
// one, and it gave up all of it (#690). Measured in the console at a 1280
// viewport, where the list card offers 973px: Components declares 890px of
// columns plus 150px of actions, so Name measured **0px** and the identifier an
// operator scans was gone while Tags kept all 340 of its pixels; Systems
// declares 960 and measured the same 0; Locations declares 650, so it had 173px
// left over and looked fine. Same markup, three outcomes, decided by the widths
// each page happens to declare.
// 191px is MEASURED rather than chosen, and it is a RE-measurement: the floor
// was 260 while the identity cell still carried the label pen's "Generated"
// chip, and the chip left in #693.
//
// How both numbers were arrived at, so the next one can be too. Each row's name
// cell is cloned into an absolutely positioned `width: max-content` holder
// appended inside its own <td>, so the browser answers "how wide does this want
// to be" with the real font, the tree indent, the chevron slot and the longer of
// the two stacked lines all accounted for by layout rather than by arithmetic;
// the cell's own horizontal padding is added, because that is part of the
// column. Driven against the dev fleet at a 1280 viewport, the same run
// measures each row twice, once with the chip's exact markup injected back into
// the clone, so the difference is the chip and nothing else.
//
// What it said. The chip cost a UNIFORM 69px on all 20 rows of the three pages,
// which stands to reason: it is one fixed word. The widest cell in the fleet
// (a depth-3 location, "Auditorium") wanted 256px with its chip and wants 187px
// without it, and the old floor of 260 was the fleet's widest row plus four
// pixels. "Boardroom 2" measured 203px with its chip, reproducing the 200px this
// comment used to record, which is how the method was checked before the number
// was moved.
//
// So the new floor is the old one minus the chip: 260 - 69 = 191. That is not a
// rounding of anything, and it deliberately is not the "about 200" this was
// estimated at. The point of deriving it this way rather than from the fleet's
// widest row is that the LABELS did not change, only the thing beside them, so
// the floor should carry exactly the labels it carried before and no more.
//
// It is a FLOOR and not a width: on a wide screen Name still takes everything
// the declared columns leave (523px on Locations at a 1680 viewport). The cost
// is stated rather than hidden: Systems, whose declared columns exceed the list
// card even at 1680, still scrolls sideways there, and Locations still scrolls at
// 1280. Components stops scrolling at 1680, which the chip's 69px was buying
// nothing but. Hiding one column (Tags is the widest and the least identifying)
// removes the rest, and that lever is already in the columns menu.
export const NAME_MIN_W = 191;
export const ACTION_W = 150;

// minTableWidth is the fix, and it is a floor on the TABLE rather than a width
// on the column. The table asks for at least the declared columns plus
// NAME_MIN_W, so the browser gives Name that much and the card (already
// `overflow-x-auto`) scrolls sideways when even that does not fit, instead of
// squeezing the identifier out of existence. Wide screens are untouched:
// `width: 100%` beats a smaller min-width, so Name still absorbs the surplus.
//
// It lives here rather than in each page's descriptor because the three pages
// differ only in the widths they declare, and the defect was that one shared
// rule produced three different behaviours. The remedy has to be the same shared
// rule, not three sets of numbers kept in step by hand.
export function minTableWidth(columns: Record<string, { width: number }>, visible: string[]): number {
  return visible.reduce((sum, k) => sum + (columns[k]?.width ?? 0), NAME_MIN_W + ACTION_W);
}

export default function TreeList<N extends ListNode>(props: { config: ListConfig<N> }) {
  const cfg = props.config;
  const me = useMe();
  const allow = (action: string) => can(me.data, cfg.entity.name, action);
  // Per-row gating: when the server annotated the row with scope-aware `actions`,
  // honor it (a scoped operator sees only what it may do to THIS row); otherwise
  // fall back to the coarse capability. The server is always the authority.
  const rowAllow = (n: N, action: string) => (n.actions ? n.actions.includes(action) : allow(action));

  // The stored value is the visible columns IN ORDER (visibility + reorder in one
  // client preference; the eventual home is a per-user user-preferences
  // endpoint, a straight read/write swap, not the cascade). parsePref keeps valid
  // keys in stored order, de-dupes, and honors an explicit empty array.
  const readCols = (): string[] => parsePref(localStorage.getItem(`${cfg.storageKey}-cols`), cfg.columnKeys) ?? cfg.defaultCols;
  const initialView = (): "tree" | "list" =>
    cfg.flat ? "list" : localStorage.getItem(`${cfg.storageKey}-view`) === "list" ? "list" : "tree";

  const [chips, setChips] = createSignal<Chip[]>([]);
  const [expanded, setExpanded] = createSignal<Set<string>>(new Set());
  const [cols, setCols] = createSignal<string[]>(readCols());
  const [viewMode, setViewMode] = createSignal<"tree" | "list">(initialView());
  const [sort, setSort] = createSignal<SortState>(null);
  const [fullPage, setFullPage] = createSignal<N | null>(null);
  const [form, setForm] = createSignal<FormState<N> | null>(null);
  // The cross-entity blade stack (shared primitive). Holds { kind, id } refs; this
  // page only ever pushes its own entity kind, and the blade body re-resolves the
  // node from the fresh index by id so a surviving blade stays live across a
  // refetch. See lib/blades and components/BladeStack.
  const blades = createBladeController();

  createEffect(() => [cfg.storageKey, cols()] as const, ([key, c]) => { localStorage.setItem(`${key}-cols`, JSON.stringify(c)); });
  createEffect(() => [cfg.storageKey, viewMode()] as const, ([key, v]) => { localStorage.setItem(`${key}-view`, v); });

  // The signal setter treats a function arg as an updater; N is an object but TS
  // cannot prove it is not callable, so set the focused node through a thunk.
  const showFull = (n: N | null) => setFullPage(() => n);

  // The flattened index (id -> node, child -> parent, the in-order node list, the
  // container ids): pure, in lib/listmodel.
  const index = createMemo(() => buildIndex(cfg.nodes()));

  // focusMiss is true when the route's focus id names no row here: an honest
  // "no such row", never a silent fall-through to the unfiltered list. False
  // the rest of the time, including while resolved (fullPage is set).
  const [focusMiss, setFocusMiss] = createSignal(false);

  // After a refetch, drop any open blade whose node no longer exists (e.g. it was
  // deleted), and re-resolve the full-page node by id so it shows fresh data. The
  // blade bodies re-resolve themselves from index() by id, so surviving ids stay
  // put. fullPage is read untracked so this effect depends only on index().
  createEffect(index, (idx) => {
    blades.filter((r) => idx.byId.has(r.id));
    const fp = fullPage();
    if (fp) {
      const fresh = idx.byId.get(fp.id) ?? null;
      if (fresh !== fp) showFull(fresh);
    }
  });

  // Deep link: when the route carries a focus id, open that node full-page and
  // close any ephemeral blades (the full page is the addressable surface). A
  // focus that matches no id is a miss, judged only once the first fetch has
  // settled.
  createTrackedEffect(() => {
    const f = cfg.focus?.();
    if (!f) {
      showFull(null);
      setFocusMiss(false);
      return;
    }
    const byId = index().byId.get(f);
    if (byId) {
      showFull(byId);
      setFocusMiss(false);
      blades.close();
      return;
    }
    // Not a live id. Wait for the list's first fetch to settle before
    // judging a miss, so a fresh page load never flashes "not found" while
    // the query is still in flight.
    showFull(null);
    setFocusMiss(!cfg.loading?.() && !failed());
  });

  // Nothing to show because the read failed (#4398).
  const failed = () => unread(cfg.error?.(), index().all.length);
  const filtering = createMemo(() => chips().length > 0);
  const flatten = createMemo(() => !!cfg.flat || filtering() || viewMode() === "list");
  // cols() IS the ordered visible list (so reorder persists); render in that order.
  const visible = createMemo(() => cols());

  // Flatten mode (filtering or list mode) compresses the tree to a flat list (tree
  // order by default, the chosen column sort otherwise); tree mode walks the
  // forest descending into expanded containers. Both derivations are pure.
  const rows = createMemo<Row<N>[]>(() =>
    flatten()
      ? flattenRows(index(), resolveFilterKeys(cfg.filterKeys), chips(), sort(), cfg.sortVal)
      : treeRows(cfg.nodes(), expanded()),
  );

  const toggleSort = (key: string) =>
    setSort((s) => (s?.key !== key ? { key, dir: 1 } : s.dir === 1 ? { key, dir: -1 } : null));
  const toggleNode = (id: string) =>
    setExpanded((s) => {
      const next = new Set(s);
      next.has(id) ? next.delete(id) : next.add(id);
      return next;
    });
  const allExpanded = createMemo(() => allExpandedModel(index().containerIds, expanded()));
  const toggleAll = () => setExpanded(allExpanded() ? new Set<string>() : new Set(index().containerIds));
  const toggleCol = (k: string) => setCols((c) => toggleItem(c, k));
  // Reorder a visible column from one position to another (drag in the menu).
  const moveCol = (from: number, to: number) => setCols((c) => moveItem(c, from, to));

  // The open row is the URL's `?open=<node id>` address (lib/drawer_address): a
  // row click writes it, and the address opens the root blade (and back). Nested
  // blades stay the stack's own. A node id is the row's API address here.
  const addr = useDrawerAddress({
    exists: (id) => (index().byId.has(id) ? true : cfg.loading?.() || failed() ? undefined : false),
    blades,
    rootRef: (id) => ({ kind: cfg.entity.name, id }),
  });
  // Blade ops delegate to the shared controller; a node maps to a { kind, id } ref
  // under this page's entity kind. push truncates-to-existing (breadcrumb collapse).
  const pushBlade = (n: N) => addr.open(n.id);
  const closeBlades = () => blades.close();

  const openFull = (n: N) => (cfg.onOpenNode ? cfg.onOpenNode(n) : showFull(n));
  // A row opens a blade; Maximize promotes it to the addressable full page.
  const openNode = (n: N) => pushBlade(n);
  const back = () => (cfg.onBack ? cfg.onBack() : showFull(null));

  const baseCtx = {
    // Close any open blade before the form Drawer opens (the Drawer would
    // otherwise render behind the higher-z blade and be unreachable).
    openEdit: (n: N) => { closeBlades(); setForm({ mode: "edit", node: n }); },
    openCreate: (parent: N | null) => { closeBlades(); setForm({ mode: "create", parent }); },
    parentOf: (n: N) => index().parentOf.get(n.id),
    byId: (id: string) => index().byId.get(id),
  };
  // Two views over the shared context: the full page navigates by URL, a blade
  // drills by pushing another blade.
  const ctxFull: ListCtx<N> = { ...baseCtx, full: true };
  const ctxBlade: ListCtx<N> = { ...baseCtx, full: false };

  // The entity blade body: renderDetail in blade context, plus the footer action
  // rail. Delete and Edit register on the shared BladeStack footer (pinned to the
  // blade bottom, like the identity blades) rather than an inline bar that scrolls
  // with the body; the page's detail() renders its inline bar only on the full
  // page (ctx.full). Gated per row by the server's scope-aware actions, and Edit
  // opens the form Drawer (the inventory edit flow, not the inline-pencil model).
  const EntityBladeBody = (p: { id: string }) => {
    const edit = useBladeEdit();
    const node = () => index().byId.get(p.id);
    edit.bind({
      destructive: () => {
        const n = node();
        return n && cfg.onDelete && rowAllow(n, "delete")
          ? { label: "Delete", tone: "danger" as const, onClick: () => cfg.onDelete!(n, ctxBlade) }
          : undefined;
      },
      primary: () => {
        const n = node();
        return n && rowAllow(n, "update")
          ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ctxBlade.openEdit(n) }
          : undefined;
      },
    });
    return <Show when={node()}>{(n) => cfg.renderDetail?.(n(), ctxBlade)}</Show>;
  };

  // Single-kind registry for the shared BladeStack: this page's own entity. The
  // title is the node display; the body is renderDetail in blade context (drills by
  // pushing a child blade); Maximize promotes the blade to the addressable full page.
  const bladeRegistry: Record<string, BladeDef> = {
    [cfg.entity.name]: {
      Title: (p) => <>{index().byId.get(p.id)?.display}</>,
      Body: (p) => <EntityBladeBody id={p.id} />,
      headerExtra: (p) => (
        <Show when={index().byId.get(p.id)}>
          {(n) => (
            <Button reads square icon={Maximize} title="Open full page" label="Open full page" onClick={() => { blades.close(); openFull(n()); }} />
          )}
        </Show>
      ),
    },
  };

  const actions = (
    <>
      <Show when={!cfg.flat}>
        <Button reads
          square
          icon={viewMode() === "list" ? ListTree : Rows}
          title={viewMode() === "list" ? "Switch to tree view" : "Switch to list view"}
          onClick={() => setViewMode(viewMode() === "list" ? "tree" : "list")}
        />
      </Show>
      <Show when={!flatten()}>
        <Button reads square icon={allExpanded() ? ChevronsDownUp : ChevronsUpDown} title={allExpanded() ? "Collapse all" : "Expand all"} onClick={toggleAll} />
      </Show>
      <ColumnMenu columns={cfg.columns} columnKeys={cfg.columnKeys} cols={cols} onToggle={toggleCol} onMove={moveCol} />
      <span class="mx-1 h-5 w-px flex-none bg-base-300" />
      <Show when={allow("create")}>
        <Button intent="action" icon={Plus} onClick={() => ctxFull.openCreate(null)}>New {cfg.entity.name}</Button>
      </Show>
    </>
  );

  const Th = (p: { col: string; label: string }) => {
    const sortable = () => flatten();
    const active = () => sort()?.key === p.col;
    return (
      <th
        class={["sticky top-0 z-5 select-none bg-base-200 text-left", { "cursor-pointer": sortable() }]}
        onClick={() => sortable() && toggleSort(p.col)}
      >
        <span class="inline-flex items-center gap-1">
          {p.label}
          <Show when={sortable() && active()}>
            <span class="text-[10px] text-primary">{sort()!.dir > 0 ? "▲" : "▼"}</span>
          </Show>
        </span>
      </th>
    );
  };

  const RowEl = (p: { row: Row<N> }) => {
    const n = p.row.n;
    const isTree = () => !flatten();
    const kids = () => (n.children as N[]) ?? [];
    const canExpand = () => isTree() && kids().length > 0;
    const open = () => expanded().has(n.id);
    return (
      <tr
        class="group cursor-pointer hover:bg-base-content/5 focus-within:bg-base-content/5"
        onClick={() => openNode(n)}
      >
        <td class="min-w-52">
          <span class="inline-flex w-full items-center gap-1.5" style={{ "padding-left": isTree() ? `${p.row.depth * 20}px` : "0" }}>
            <Show when={isTree()}>
              <span class="inline-flex w-4 flex-none justify-center text-faint">
                <Show when={canExpand()} fallback={<span class="font-data text-[11px]">{"·"}</span>}>
                  <Tooltip
                    class="og-tap inline-flex"
                    content={open() ? "Collapse" : "Expand"}
                    style={{ transform: open() ? "none" : "rotate(-90deg)", transition: "transform .15s" }}
                    onClick={(e) => {
                      e.stopPropagation();
                      toggleNode(n.id);
                    }}
                  >
                    <ChevronDown size={14} />
                  </Tooltip>
                </Show>
              </span>
            </Show>
            {/* The row is not a button; the name cell is (axe nested-interactive:
                a role="button" row cannot hold the expand and action controls).
                Pointer users still click anywhere on the row (the tr onClick);
                keyboard users tab to this one primary control, then the actions. */}
            <button
              type="button"
              class="flex min-w-0 cursor-pointer flex-col items-start gap-0.5 py-0.5 text-left focus-visible:outline-2 focus-visible:outline-primary"
              onClick={(e) => {
                e.stopPropagation();
                openNode(n);
              }}
            >
              {/* The list-mode ancestor sub-line. pathRender (the server's own
                  dotted-path dash render, #627 Task 15) wins when present: pathOf's
                  tree-local walk (p.row.path) cannot cross the component-tree-to-
                  location-tree boundary, so a component with no component parent
                  sitting directly in a room has no LOCAL ancestor to show even
                  though it plainly sits under that room. p.row.path is still the
                  fallback for a node the server has not (yet) annotated. */}
              <Show when={p.row.pathRender || (p.row.path && p.row.path.length)}>
                <span class="truncate text-[11px] text-faint">
                  {p.row.pathRender ?? p.row.path!.map((x) => x.display).join(" › ")}
                </span>
              </Show>
              {/* The label, then the key beneath it. A row's key (n.addr when
                  set, else n.id) is what the API and CLI address it by, so an
                  operator can read what to type without opening the row. It
                  is always shown rather than revealed on hover: hover does
                  not exist on touch, is not discoverable, and cannot be
                  selected to copy, and copying it into a CLI invocation is
                  the point. n.addr, not n.id, because on a page where two
                  rows can share a name (#627) n.id is the uuid identity, not
                  the operator-typed address; a page where every id is
                  already unique and addressable (addr unset) reads the same
                  as before.

                  When the entity has no label the label IS the key, so
                  it is rendered once, in the data face, which marks it as an
                  identifier rather than a friendly string somebody chose.

                  The three questions (which face, is there a key to show, whose
                  words are these) go through lib/entities and not a comparison
                  written out here (#683). This block used to compare n.display to
                  the key by hand, which was the same answer as the flat list's
                  IdentityCell right up until a label became something a RULE could
                  render: a generated label differs from the key exactly as an
                  operator's does, so the hand-written copy would have repeated the
                  key under every platform-labelled row in the fleet. */}
              {/* No pen chip here since #693: see IdentityCell's own comment for
                  why the label pen's badge left every list and became the lock on
                  the label field of the edit blade. hasLabel below
                  still reads the pen, which is the half that stayed. */}
              <span class="flex min-w-0 items-baseline">
                <span
                  class={["truncate font-medium", { "font-data text-[13px]": labelIsName(identityOf(n)) }]}
                >
                  {n.display}
                </span>
              </span>
              <Show when={hasLabel(identityOf(n))}>
                <span class="truncate font-data text-[11px] text-faint">{n.addr ?? n.id}</span>
              </Show>
            </button>
          </span>
        </td>
        <For each={visible()}>
          {(k) => <td class="overflow-hidden text-ellipsis whitespace-nowrap text-sm">{cfg.cellFor(k, n, ctxFull)}</td>}
        </For>
        <td>
          <div class="flex items-center justify-end gap-0.5">
            <div class="flex gap-0.5 opacity-0 transition group-hover:opacity-100 group-focus-within:opacity-100">
            <Button reads square size="xs" icon={Maximize} title="Open full page" onClick={(e) => { e.stopPropagation(); openFull(n); }} />
            <Show when={rowAllow(n, "update")}>
              <Button square size="xs" icon={Pencil} title="Edit" onClick={(e) => { e.stopPropagation(); ctxFull.openEdit(n); }} />
            </Show>
            <Show when={rowAllow(n, "delete") && cfg.onDelete}>
              <Button square size="xs" intent="danger" icon={Trash} title="Delete" onClick={(e) => { e.stopPropagation(); cfg.onDelete!(n, ctxFull); }} />
            </Show>
            </div>
            <Show when={cfg.rowChevron}>
              <span class="ml-1 text-faint" data-testid="row-chevron"><ChevronRight size={15} /></span>
            </Show>
          </div>
        </td>
      </tr>
    );
  };

  const ListBody = () => (
    <section class="fade-in flex flex-col gap-3.5">
      {/* The chrome (FilterBar, card, action rail) is the shared ListShell; the
          tree body owns its own chips (controlled), since it filters tree-aware
          via flattenRows rather than the shell's flat predicate. */}
      <ListShell
        filterKeys={resolveFilterKeys(cfg.filterKeys)}
        rows={index().all}
        chips={chips}
        onChips={setChips}
        trailing={actions}
        placeholder={cfg.filterPlaceholder}
        missing={addr.miss() ? { noun: cfg.entity.name, address: addr.miss()!, onDismiss: addr.close } : undefined}
      >
        {() => (
          <div class="overflow-x-auto">
            <table class="og-rows table table-fixed table-sm" style={{ "min-width": `${minTableWidth(cfg.columns, visible())}px` }}>
            <colgroup>
              <col />
              <For each={visible()}>{(k) => <col style={{ width: `${cfg.columns[k].width}px` }} />}</For>
              <col style={{ width: `${ACTION_W}px` }} />
            </colgroup>
            <thead>
              <tr>
                <Th col="name" label="Name" />
                <For each={visible()}>{(k) => <Th col={k} label={cfg.columns[k].label} />}</For>
                <th class="sticky top-0 z-5 bg-base-200" />
              </tr>
            </thead>
            <tbody>
              <Show
                when={rows().length}
                fallback={
                  <Show when={!failed()}>
                    <tr>
                      <td colspan={visible().length + 2} class="py-8 text-center text-faint">
                        {cfg.loading?.() ? "Loading…" : `No ${cfg.entity.plural.toLowerCase()} match the filter.`}
                      </td>
                    </tr>
                  </Show>
                }
              >
                <For each={rows()}>{(r) => <RowEl row={r} />}</For>
              </Show>
            </tbody>
          </table>
          </div>
        )}
      </ListShell>
    </section>
  );

  const FullPage = (props2: { node: N }) => {
    return (
    <section class="fade-in flex max-w-3xl flex-col gap-4">
      <Button reads class="flex-none self-start" onClick={back}>{"←"} {cfg.entity.plural}</Button>
      <div class="flex flex-col gap-2">
        <h1 class="text-2xl font-semibold tracking-tight">{props2.node.display}</h1>
      </div>
      <div class="card border border-base-300 bg-base-200 og-pad">
        {/* Wrap in a Show so the detail body mounts once per full-page visit and is not
            re-executed (which would discard unsaved edit-mode input state) when a
            background list refetch swaps props2.node for a fresh object; Show dedupes on
            truthiness, so the callback runs once while the node stays present. The detail
            re-reads live data through ctx.byId. Mirrors the blade path (EntityBladeBody). */}
        <Show when={props2.node}>{(node) => cfg.renderDetail?.(node(), ctxFull)}</Show>
      </div>
    </section>
    );
  };

  // What a route focus id that names no row renders: "no such row", in place
  // of the list it does not belong to.
  const FocusMissView = () => (
    <section class="fade-in flex max-w-3xl flex-col gap-4">
      <Button reads class="flex-none self-start" onClick={back}>{"←"} {cfg.entity.plural}</Button>
      <div role="alert" class="alert alert-error alert-soft text-sm">
        <span>No such {cfg.entity.name}. This link may use an old address.</span>
      </div>
    </section>
  );

  return (
    // The blade controller is shared through context, not just handed to BladeStack:
    // a blade BODY (an interface blade drilling to its component) calls useBlades to
    // push or pop, and without the provider it throws before it renders. FlatList has
    // always done this; TreeList did not, which left both interface blades dead on
    // every TreeList page (#336).
    <BladesContext value={blades}>
      <Show when={cfg.error?.()}>
        <div role="alert" class="alert alert-error alert-soft mb-4 text-sm">
          <span class="flex-1">Could not load {cfg.entity.plural.toLowerCase()}: {describeError(cfg.error?.())}</span>
          <Button reads size="xs" onClick={() => void revalidated()}>Retry</Button>
        </div>
      </Show>
      <Show when={!focusMiss()} fallback={<FocusMissView />}>
        <Show when={fullPage()} fallback={<ListBody />}>
          {(n) => <FullPage node={n()} />}
        </Show>
      </Show>
      <BladeStack controller={blades} registry={bladeRegistry} />
      <Show when={form() && cfg.FormBody}>
        {(FB) => (
          <Drawer open={true} onClose={() => setForm(null)} title={form()!.mode === "edit" ? `Edit ${cfg.entity.name}` : `New ${cfg.entity.name}`}>
            <Dynamic component={FB()} form={form()!} close={() => setForm(null)} ctx={ctxFull} />
          </Drawer>
        )}
      </Show>
    </BladesContext>
  );
}

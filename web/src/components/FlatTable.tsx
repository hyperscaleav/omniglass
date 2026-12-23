import { type Accessor, For, Show, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import KeyedFor from "./KeyedFor";
import { ChevronDown } from "./icons";
import { NAME_MIN_W } from "./TreeList";

// FlatTable (#3093) is the table a flat list draws: aligned columns under one
// header, a row per item, optional heading rows that group them, and a
// trailing cell on every row for its actions (a FlatList row's open chevron,
// a Telemetry row's ⋯ menu). FlatList wraps it in the list shell (filter
// chips, the create rail, the detail drawer); a surface with its own toolbar
// (the Telemetry tab) consumes it bare, so both lists read the same.
//
// The trailing cell is a fixed 40px column: whatever it holds (a quiet
// button revealed on hover or focus) never moves another column. Rows carry
// `group`, so a control in them can reveal itself with group-hover and
// group-focus-within. With rowKey, rows are kept by key, not by object: a
// polled read hands back fresh objects, and a row (its open popover, its
// focused button) survives the poll.

export type FlatColumn<T> = {
  key: string;
  label: string;
  // The header's own content in place of the label (the Telemetry Trend
  // header names the shared cursor's instant, #3094).
  head?: () => JSX.Element;
  // The cell, drawn again with each newest row. cellAt instead draws it once
  // per kept row (rowKey) and hands it the row as an accessor, for a cell
  // with state of its own (an open popover) that a poll must not reset.
  cell?: (r: T) => JSX.Element;
  cellAt?: (r: Accessor<T>) => JSX.Element;
  // When present the column header sorts; absent means the column is not sortable.
  sortVal?: (r: T) => string | number;
  width?: string; // a CSS width for the colgroup, e.g. "180px"
  headClass?: string;
  cellClass?: string;
  // The cell holds text a person or a device wrote (a message, a description,
  // a reason someone typed), so it may be a full sentence. Every other cell is
  // a value: the test build fails a table cell that reads as a sentence
  // ("Words on screen", design-system.md). The marker is drawn in tests only.
  freeText?: boolean;
};

export type SortState = { key: string; dir: 1 | -1 } | null;

export type FlatHeading = { label: JSX.Element; level: 1 | 2 };

export default function FlatTable<T>(props: {
  columns: FlatColumn<T>[];
  rows: readonly T[];
  rowKey?: (r: T) => string;
  // A heading row across every column (a group's header) in place of cells.
  heading?: (r: T) => FlatHeading | undefined;
  trailing?: (r: T) => JSX.Element;
  // The trailing cell drawn once per kept row, as cellAt (an open menu
  // survives the poll).
  trailingAt?: (r: Accessor<T>) => JSX.Element;
  // The trailing column's header, read by a screen reader only.
  trailingLabel?: string;
  // The trailing cell's and its header's classes, for a list whose trailing
  // cell is not an actions cell (FlatList's open chevron).
  trailingClass?: string;
  trailingHeadClass?: string;
  // A click on the row; the event says what was clicked (a row that opens
  // something ignores a click on a control of its own).
  onRowClick?: (r: T, e: MouseEvent) => void;
  rowClass?: (r: T) => string;
  rowProps?: (r: T) => Record<string, string | undefined>;
  sort?: SortState;
  onSort?: (key: string) => void;
  showHead?: boolean;
  fixedLayout?: boolean;
  label?: string;
  class?: string;
  fallback?: JSX.Element;
}) {
  const hasTrailing = () => !!(props.trailing || props.trailingAt);
  // A fixed layout gives Name what the declared widths leave, so it asks the
  // table for those widths plus Name's floor (TreeList's rule, one rule for
  // every list): the card scrolls sideways before Name is squeezed out.
  const fixedMinWidth = () => props.columns.reduce((sum, c) => sum + (c.width?.endsWith("px") ? parseInt(c.width, 10) : 0), NAME_MIN_W + (hasTrailing() ? 40 : 0));
  const span = () => props.columns.length + (hasTrailing() ? 1 : 0);
  const ariaSort = (key: string) => (props.sort?.key !== key ? "none" : props.sort.dir === 1 ? "ascending" : "descending");
  const Th = (p: { col: FlatColumn<T> }) => {
    const label = (
      <span class="inline-flex items-center gap-1">
        {p.col.head ? p.col.head() : p.col.label}
        <Show when={props.sort?.key === p.col.key}>
          <span class="inline-flex text-primary" style={{ transform: props.sort!.dir === -1 ? "rotate(180deg)" : undefined }}>
            <ChevronDown size={13} />
          </span>
        </Show>
      </span>
    );
    return (
      <th class={p.col.headClass ?? ""} aria-sort={p.col.sortVal ? ariaSort(p.col.key) : undefined}>
        <Show when={p.col.sortVal} fallback={label}>
          <button type="button" class="cursor-pointer select-none [font:inherit] [letter-spacing:inherit] [text-transform:inherit]" onClick={() => props.onSort?.(p.col.key)}>
            {label}
          </button>
        </Show>
      </th>
    );
  };
  const Row = (p: { row: Accessor<T> }) => (
    <Show
      when={props.heading?.(p.row())}
      fallback={
        <tr
          {...(props.rowProps?.(p.row()) ?? {})}
          class={`group border-base-200 ${props.rowClass?.(p.row()) ?? ""}`}
          onClick={props.onRowClick ? (e) => props.onRowClick!(p.row(), e) : undefined}
        >
          <For each={props.columns}>{(c) => <td class={c.cellClass} {...(import.meta.env.MODE === "test" && c.freeText ? { "data-free-text": "" } : {})}>{c.cellAt ? untrack(() => c.cellAt!(p.row)) : c.cell?.(p.row())}</td>}</For>
          <Show when={hasTrailing()}>
            <td class={props.trailingClass ?? "w-10 min-w-10 px-1 text-right"} data-testid="row-actions">
              {props.trailingAt ? untrack(() => props.trailingAt!(p.row)) : props.trailing!(p.row())}
            </td>
          </Show>
        </tr>
      }
    >
      {(h) => (
        <tr {...(props.rowProps?.(p.row()) ?? {})} data-level={h().level} class={h().level === 1 ? "bg-base-200/50" : ""}>
          <td colspan={span()} class={h().level === 1 ? "py-1 text-[11px] font-semibold uppercase tracking-wide text-base-content/80" : "py-0.5 pl-10 text-[11px] text-faint"}>
            {h().label}
          </td>
        </tr>
      )}
    </Show>
  );
  return (
    <table class={`table table-sm ${props.fixedLayout ? "table-fixed w-full" : ""} ${props.class ?? ""}`} aria-label={props.label}
      style={props.fixedLayout ? { "min-width": `${fixedMinWidth()}px` } : undefined}>
      <Show when={props.columns.some((c) => c.width)}>
        <colgroup>
          <For each={props.columns}>{(c) => <col style={c.width ? { width: c.width } : undefined} />}</For>
          <Show when={hasTrailing()}><col style={{ width: "40px" }} /></Show>
        </colgroup>
      </Show>
      <Show when={props.showHead ?? true}>
        <thead>
          <tr>
            <For each={props.columns}>{(c) => <Th col={c} />}</For>
            <Show when={hasTrailing()}>
              <th class={props.trailingHeadClass ?? "w-10 min-w-10"}><Show when={props.trailingLabel}><span class="sr-only">{props.trailingLabel}</span></Show></th>
            </Show>
          </tr>
        </thead>
      </Show>
      <tbody>
        <Show when={props.rowKey} fallback={<For each={props.rows} fallback={props.fallback}>{(r) => <Row row={() => r} />}</For>}>
          <KeyedFor each={props.rows as unknown as object[]} by={(r) => props.rowKey!(r as T)} fallback={props.fallback}>
            {(r) => <Row row={r as unknown as Accessor<T>} />}
          </KeyedFor>
        </Show>
      </tbody>
    </table>
  );
}

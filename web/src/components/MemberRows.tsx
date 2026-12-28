import { For, Show } from "solid-js";
import { Dynamic } from "@solidjs/web";
import { HealthGlyph, NARROW_HIDDEN, OUTLINE_FRAME, ROOMY_ONLY, WIDE_ONLY } from "./Outline";
import { LayoutDashboard, resolveIcon } from "./icons";
import SubjectIcon from "./SubjectIcon";
import type { MemberGroup, MemberRow } from "../lib/detail";
import Tooltip from "./ui/Tooltip";
import Freshness from "./Freshness";

// MemberRows (#872): a system's components in the outline's row idiom, on the
// outline's own grid, so the room's hardware reads the way Explore drew it:
// name, slot, product, the alarm behind a red light, health. A slot earns a
// header only where it says something a column cannot (lib/detail's
// memberModel); its gap is drawn as empty slots beneath it.

// The outline's grid, re-measured for members: a slot reads in words a
// type label rarely needs ("Confidence Display"), and a member's health is one
// glyph, never four counted slots. The same container tiers give way in the
// same order: product, then slot, then detail.
const MEMBER_COLS =
  "grid-cols-[minmax(0,1fr)_12rem_11rem_12rem_3rem] @max-[56rem]:grid-cols-[minmax(0,1fr)_12rem_10rem_3rem] @max-[40rem]:grid-cols-[minmax(0,1fr)_9rem_3rem] @max-[28rem]:grid-cols-[minmax(0,1fr)_3rem]";

const TONE: Record<NonNullable<MemberGroup["tone"]>, string> = {
  degraded: "text-warning",
  outage: "text-error",
};

function Row(props: { row: MemberRow; depth: number; onOpen: (id: string, kind: MemberRow["kind"]) => void }) {
  const r = () => props.row;
  const grid = `grid w-full ${MEMBER_COLS} h-9 items-center px-4 text-left text-[13px]`;
  // A service the reader may not open is a line of text (#3756): what it is
  // called, with no health and nothing to press.
  return (
    <Show when={r().id} fallback={<div data-testid={`member-${r().name}`} class={grid}><Cells {...props} /></div>}>
      <button
        type="button"
        data-testid={`member-${r().id}`}
        class={`${grid} cursor-pointer outline-none hover:bg-base-content/[0.03] focus-visible:shadow-[inset_0_0_0_1px_var(--color-primary)]`}
        onClick={() => props.onOpen(r().id, r().kind)}
      >
        <Cells {...props} />
      </button>
    </Show>
  );
}

function Cells(props: { row: MemberRow; depth: number }) {
  const r = () => props.row;
  return (
    <>
      <span class="flex min-w-0 items-center gap-2 pr-4" style={{ "padding-left": `${props.depth * 22}px` }}>
        <span class="flex flex-none">{r().kind === "system" ? <SubjectIcon kind="system" size={16} /> : <span class="text-faint"><Dynamic component={resolveIcon(r().icon)} size={16} /></span>}</span>
        <span data-label class="min-w-[4rem] truncate font-data">{r().label}</span>
        {/* The chip gives way first, so the name stays readable beside it: it
            shrinks before the name does (a flex-none chip once squeezed the name
            to nothing), and in a narrow table it is a bare count whose tooltip
            carries the systems, as the outline's is. */}
        <Show when={r().also.length > 0}>
          <Tooltip as="span" tabIndex={0} data-also-in content={`Also in ${r().also.join(", ")}`} class="shrink-[999] truncate rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted @max-[56rem]:px-1">
            <span class="@max-[56rem]:hidden">also in {r().also.join(", ")}</span>
            <span class="hidden @max-[56rem]:inline">+{r().also.length}</span>
          </Tooltip>
        </Show>
      </span>
      <span class={`truncate pr-4 text-muted ${ROOMY_ONLY}`}>{r().noSlot ? "not in a slot" : r().slot}</span>
      <span class={`truncate pr-4 text-base-content/75 ${WIDE_ONLY}`}>{r().product}</span>
      <Tooltip as="span" class={[`truncate pr-4 ${NARROW_HIDDEN}`, { "text-error": !!r().alarm, "text-muted": !r().alarm }]} content={r().alarm}>
        <Show when={r().alarm} fallback={<Show when={r().record}>{(record) => <Freshness state={record()} />}</Show>}>{r().alarm}</Show>
      </Tooltip>
      <span><HealthGlyph health={r().health} /></span>
    </>
  );
}

// hasSystems is whether a child system sits in one of the slots (#3645): the
// list is then of components and systems, and is named so.
export const hasSystems = (m: { rows: MemberRow[]; groups: MemberGroup[] }): boolean =>
  [...m.rows, ...m.groups.flatMap((g) => g.members)].some((r) => r.kind === "system");

export default function MemberRows(props: { rows: MemberRow[]; groups: MemberGroup[]; onOpen: (id: string, kind: MemberRow["kind"]) => void }) {
  return (
    <div data-testid="member-rows" class={`${OUTLINE_FRAME} rounded-box border border-base-300 bg-base-100`}>
      <div class={`grid ${MEMBER_COLS} h-8 items-center border-b border-base-300 px-4 text-xs font-medium text-faint`} aria-hidden="true">
        <span style={{ "padding-left": "24px" }}>{hasSystems(props) ? "Name" : "Component"}</span>
        <span class={ROOMY_ONLY}>Slot</span>
        <span class={WIDE_ONLY}>Product</span>
        <span class={NARROW_HIDDEN}>Detail</span>
        <span>Health</span>
      </div>
      <For each={props.rows}>{(r) => <Row row={r} depth={0} onOpen={props.onOpen} />}</For>
      <For each={props.groups}>
        {(g) => (
          <div data-testid={`slotgroup-${g.key}`} role="group" aria-label={g.label}>
            <div class={`grid ${MEMBER_COLS} h-9 items-center px-4`}>
              <span class="flex min-w-0 items-center gap-2 pr-4">
                <span class="flex-none text-faint"><LayoutDashboard size={16} /></span>
                <span class="truncate text-[13px] font-medium text-base-content/70">{g.label}</span>
                <span class={["flex-none font-data text-xs tabular-nums", { [TONE[g.tone!]]: !!g.tone, "text-faint": !g.tone }]}>{g.arithmetic}</span>
              </span>
              <span class={ROOMY_ONLY} />
              <span class={WIDE_ONLY} />
              <span class={NARROW_HIDDEN} />
              <span />
            </div>
            <For each={g.members}>{(r) => <Row row={r} depth={1} onOpen={props.onOpen} />}</For>
            <Show when={g.hidden > 0}>
              <div data-testid="hidden-occupants" class={`grid ${MEMBER_COLS} h-9 items-center px-4`}>
                <span class="flex items-center gap-2 pr-4" style={{ "padding-left": "22px" }}>
                  <span class="h-4 w-4 flex-none rounded border border-base-content/30 bg-base-200" aria-hidden="true" />
                  <span class="text-[13px] italic text-muted">{g.hidden} not visible to you</span>
                </span>
                <span class={ROOMY_ONLY} />
                <span class={WIDE_ONLY} />
                <span class={NARROW_HIDDEN} />
                <span />
              </div>
            </Show>
            <For each={Array.from({ length: g.empty })}>
              {() => (
                <div data-testid="empty-slot" class={`grid ${MEMBER_COLS} h-9 items-center px-4`}>
                  <span class="flex items-center gap-2 pr-4" style={{ "padding-left": "22px" }}>
                    <span class="h-4 w-4 flex-none rounded border border-dashed border-base-content/30" aria-hidden="true" />
                    <span class="text-[13px] italic text-muted">empty slot</span>
                  </span>
                  <span class={ROOMY_ONLY} />
                  <span class={WIDE_ONLY} />
                  <span class={NARROW_HIDDEN} />
                  <span />
                </div>
              )}
            </For>
          </div>
        )}
      </For>
    </div>
  );
}

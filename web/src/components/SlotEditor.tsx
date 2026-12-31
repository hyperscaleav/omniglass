import { For, Show, createEffect, createMemo, createSignal, onCleanup, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";
import Button from "./Button";
import CatalogRef from "./CatalogRef";
import { Check, Pencil, Plus, Trash, X } from "./icons";
import { componentTypesQuery } from "../lib/component_types";
import { productsQuery } from "../lib/products";
import { standardsQuery } from "../lib/standards";
import SegmentedControl from "./ui/SegmentedControl";
import { updateRead, useRead } from "../lib/read";
import { rowSaving, writeRow } from "../lib/row_write";
import { goneNotice, mayHaveLanded, sentInDoubt } from "../lib/gone_row";
import {
  deleteStandardSlot,
  deleteSystemSlot,
  setStandardSlot,
  setSystemSlot,
  standardSlotsQuery,
  systemSlotsQuery,
  type DeclaredSlot,
  type EffectiveSlot,
  type SlotSpec,
} from "../lib/system_slots";
import { useMe, can } from "../lib/auth";
import { BladeEditContext } from "../lib/blades";
import { describeError } from "../lib/format";
import { changedFields } from "../lib/changes";
import { confirmAction } from "../lib/confirm";
import { TOO_LARGE, isWhole, tooLarge } from "../lib/whole_number";
import LoadFailed from "./LoadFailed";
import ListProblems from "./ListProblems";

// SlotEditor is the standard detail-blade panel for curating the SLOTS a standard
// declares: the slots every conforming system needs filled (a table microphone, a
// main display), each naming the TYPED-SLOT guard a filling component's product
// must clear (#626) and how many the slot wants (its quorum). Systems inherit
// these live, so a slot declared here appears on every conforming system's Slots
// panel at once, and withdrawing one takes every assignment made to it with it.
//
// It is a SIBLING of ContractEditor, not a reuse of it: the two share the shape
// (declare / edit in place / withdraw, immediate writes, no Save of its own, and
// an official classifier read-only) but not the row. A contract line picks an
// existing catalog property by name and carries one typed default plus a required
// flag; a slot's name is operator-invented (no catalog to pick from), and it
// carries a label, an integer quorum, and TWO sets (accepted types,
// pinned products) rather than a single scalar. Parameterizing ContractEditor
// over both would have meant swapping its picker, its draft shape, its
// validation, and its whole row body, which is the component, so the honest
// move is a sibling that reads the same.
//
// The editing pieces are OWNER-GENERIC: a slot is declared either on a standard
// or directly on a system (an ad hoc slot, the only way a one-off system gets
// any), and the two share the declaration, the draft, and the controls; only
// the write calls differ, chosen by the SlotOwner. SlotEditor is the standard's
// whole panel; SlotsPanel mounts SlotDeclareRow and SlotEditForm for a system's
// ad hoc slots, where the list itself is the resolved Slots panel's.
//
// Each slot is addressed by name, so a write is a PATCH (idempotent: an edit
// revises the slot in place, and declaring is the same route) and a withdraw is
// a DELETE. A declare writes every field; an edit writes only what the person
// changed (#4208). Writes are immediate, but the blade's edit slot still gates the
// controls (#621): they render only while the
// hosting blade is in edit mode, and in read mode the declared slots render as
// facts alone. Declaring needs the standard's :update, withdrawing its :delete,
// and an official standard's slots are read-only: the list renders,
// the controls do not.

// What fills a slot (#3645): components, or child systems of the system.
type Holds = DeclaredSlot["holds"];

// The draft a row (or the add row) edits: everything a SlotSpec carries. Every
// field the write body accepts belongs here; a field added to SlotSpec but not
// here is silently cleared on every unrelated edit, which is exactly the bug
// this type used to carry (#626: capacity and position_labels were once
// missing from it).
export type SlotDraft = {
  display: string;
  quorum: string;
  holds: Holds;
  // The guard of a slot that holds systems; the next two guard one that holds
  // components. The draft keeps both, so switching holds and back loses nothing.
  acceptedStandards: string[];
  acceptedTypes: string[];
  pinnedProducts: string[];
  // Blank means unbounded, never zero: buildSpec omits the field rather than
  // sending a coerced number, and the mask it names turns that omission into a
  // clear (#638), so blanking the box is how an operator lifts a cap.
  capacity: string;
  positionLabels: string[];
};

const HOLDS_OPTIONS: { value: Holds; label: string }[] = [
  { value: "components", label: "Components" },
  { value: "systems", label: "Systems" },
];

export const emptyDraft = (): SlotDraft => ({
  display: "",
  quorum: "1",
  holds: "components",
  acceptedStandards: [],
  acceptedTypes: [],
  pinnedProducts: [],
  capacity: "",
  positionLabels: [],
});

// EDITOR_FIELDS is what this editor owns: a declare names all of them in the
// update mask (#666), and an edit names the ones the person changed, never one
// outside this list. Naming a field makes the save say what it means in both
// directions: a field the operator EMPTIED (the last pinned
// product, a capacity, the labels) is written empty rather than read as
// "unchanged", and a field the editor has no control for is left off the mask
// and so cannot be touched at all. alternate is deliberately absent: it has a
// read (#640) but no control here, and naming it would clear a slot's alternate
// on an unrelated edit, which is the #626 defect this list exists to prevent.
const EDITOR_FIELDS = [
  "label",
  "quorum",
  "capacity",
  "position_labels",
  "holds",
  "accepted_standards",
  "accepted_types",
  "pinned_products",
] as const;

// buildSpec coerces the draft into the write body. A blank quorum reads as one
// (the server's own default), a quorum of 0 makes the slot optional, and a
// quorum that is not a whole number of 0 or more, or a capacity that is not a
// positive whole number, is reported rather than sent malformed. A blank capacity is a
// capacity CLEARED, since the mask names the field and the body carries no
// value for it, which is the one thing the old wholesale PUT could not express.
// Only the guard of what the slot holds is sent: the server refuses component
// types and products on a slot that holds systems, and standards on one that
// holds components.
export function buildSpec(draft: SlotDraft): SlotSpec | string {
  const systems = draft.holds === "systems";
  const text = draft.quorum.trim();
  const quorum = text === "" ? 1 : Number(text);
  if (tooLarge(text) || tooLarge(draft.capacity)) return TOO_LARGE;
  if (!isWhole(text) || quorum < 0) return `"${text}" is not a whole number of ${draft.holds}.`;
  const capText = draft.capacity.trim();
  let capacity: number | undefined;
  if (capText !== "") {
    capacity = Number(capText);
    if (!isWhole(capText) || capacity < 1) return `"${capText}" is not a whole number of ${draft.holds}.`;
  }
  return {
    update_mask: [...EDITOR_FIELDS],
    quorum,
    label: draft.display.trim() || undefined,
    holds: draft.holds,
    accepted_standards: systems ? draft.acceptedStandards : [],
    accepted_types: systems ? [] : draft.acceptedTypes,
    pinned_products: systems ? [] : draft.pinnedProducts,
    capacity,
    position_labels: draft.positionLabels,
  };
}

// fieldsOf states a spec with each emptied field written as empty, which is
// what changedFields compares.
const fieldsOf = (s: SlotSpec) => ({
  label: s.label ?? "",
  quorum: s.quorum,
  capacity: s.capacity ?? null,
  position_labels: s.position_labels,
  holds: s.holds,
  accepted_standards: s.accepted_standards,
  accepted_types: s.accepted_types,
  pinned_products: s.pinned_products,
});

// changedSpec is the write an edit makes: the fields that differ from what the
// form opened with, so a field nobody here touched is never written over what
// someone else has saved since (#4208). Null when nothing differs. Two sets of
// fields go together. The accepted types and pinned products are one question,
// what may fill the slot: one person's types beside another's pins could leave
// a slot nothing fits. And a change of what the slot holds carries the whole
// guard. The server refuses a guard that does not fit what the slot holds, so a
// changed guard does not send holds, which would switch it back. It says the
// write may not declare, so a slot withdrawn meanwhile stays withdrawn.
export function changedSpec(opened: SlotSpec, now: SlotSpec): SlotSpec | null {
  const named = new Set<string>(Object.keys(changedFields(fieldsOf(opened), fieldsOf(now))));
  if (named.has("holds")) for (const f of ["accepted_standards", "accepted_types", "pinned_products"]) named.add(f);
  else if (named.has("accepted_types") || named.has("pinned_products")) named.add("accepted_types").add("pinned_products");
  const mask = EDITOR_FIELDS.filter((f) => named.has(f));
  if (!mask.length) return null;
  const values = Object.fromEntries(mask.filter((f) => now[f] !== undefined).map((f) => [f, now[f]]));
  return { ...values, update_mask: mask, allow_missing: false };
}

// The party a slot is declared on: a standard (every conforming system inherits
// it) or a system (the slot is its own).
export type SlotOwner = { kind: "standard"; namespace: string; id: string } | { kind: "system"; name: string };

// writeSlot declares or revises the slot on its owner.
function writeSlot(owner: SlotOwner, slot: string, spec: SlotSpec): Promise<DeclaredSlot> {
  return owner.kind === "standard" ? setStandardSlot({ namespace: owner.namespace, id: owner.id }, slot, spec) : setSystemSlot(owner.name, slot, spec);
}

// withdrawSlot removes the slot from its owner.
export function withdrawSlot(owner: SlotOwner, slot: string): Promise<void> {
  return owner.kind === "standard" ? deleteStandardSlot({ namespace: owner.namespace, id: owner.id }, slot) : deleteSystemSlot(owner.name, slot);
}

// slotReadKey is the key of the read an owner's slots come from.
export const slotReadKey = (owner: SlotOwner): string =>
  owner.kind === "standard" ? standardSlotsQuery.keyFor(owner.id, owner.namespace) : systemSlotsQuery.keyFor(owner.name);

// landSlot puts a save's answer into the read. A system's row is the slot as it
// resolves there, so its counts stay, and so does a quorum an override set.
function landSlot(owner: SlotOwner, written: DeclaredSlot): void {
  if (owner.kind === "standard") {
    updateRead(standardSlotsQuery, [owner.id, owner.namespace], (rows) => rows.map((r) => (r.name === written.name ? written : r)));
    return;
  }
  updateRead(systemSlotsQuery, [owner.name], (rows) =>
    rows.map((r) => {
      if (r.name !== written.name) return r;
      // Field by field: the answer is the declaration, so spreading it would
      // write the declared expected input over an override. It leaves out a
      // capacity that was cleared, so that one is assigned even when absent.
      const { label, capacity, position_labels, holds, accepted_standards, accepted_types, pinned_products } = written;
      const quorum = r.quorum_overridden ? r.quorum : written.quorum;
      return { ...r, label, capacity, position_labels, holds, accepted_standards, accepted_types, pinned_products, quorum, quorum_default: written.quorum };
    }),
  );
}

// EditableSlot is the fields a standard's line and a system's resolved slot
// share, so either can be edited. On a resolved slot, quorum is the value in
// force, which an override may have set; quorum_default is what the declaration
// itself says.
type EditableSlot = Pick<DeclaredSlot, "label" | "quorum" | "capacity" | "holds" | "accepted_standards" | "accepted_types" | "pinned_products" | "position_labels">
  & Partial<Pick<EffectiveSlot, "quorum_default">>;

// draftOf opens a declared slot as a draft of its declaration. An override is
// not part of it: a save writes every field, so a value taken from an override
// would be written into the declaration.
export function draftOf(r: EditableSlot): SlotDraft {
  return {
    display: r.label ?? "",
    quorum: String(r.quorum_default ?? r.quorum),
    holds: r.holds,
    acceptedStandards: [...(r.accepted_standards ?? [])],
    acceptedTypes: [...(r.accepted_types ?? [])],
    pinnedProducts: [...(r.pinned_products ?? [])],
    capacity: r.capacity != null ? String(r.capacity) : "",
    positionLabels: [...(r.position_labels ?? [])],
  };
}

// A generic picked-set editor: the picked names as removable chips, plus a
// picker over what is left in the given catalog. The set replaces the slot's
// accepted-types or pinned-products set wholesale on save, so this is the
// whole set, not a delta.
function TokenSet(p: {
  picked: string[];
  options: { name: string; label: string }[];
  placeholder: string;
  emptyLabel: string;
  removeLabel: (v: string) => string;
  onChange: (next: string[]) => void;
}): JSX.Element {
  // The catalogs arrive in the server's order, so what is left keeps it.
  const left = createMemo(() => p.options.filter((o) => !p.picked.includes(o.name)));
  return (
    <div class="flex flex-col gap-1.5">
      <div class="flex flex-wrap items-center gap-1.5">
        <Show when={p.picked.length} fallback={<span class="text-[11px] italic text-faint">{p.emptyLabel}</span>}>
          <For each={p.picked}>
            {(c) => (
              <span class="badge badge-outline badge-sm gap-1 font-data">
                {c}
                <button
                  type="button"
                  class="ml-0.5 inline-flex opacity-60 hover:opacity-100"
                  aria-label={p.removeLabel(c)}
                  onClick={() => p.onChange(p.picked.filter((x) => x !== c))}
                >
                  <X size={11} />
                </button>
              </span>
            )}
          </For>
        </Show>
      </div>
      <Show when={left().length}>
        <select
          class="select select-bordered select-sm w-full"
          aria-label={p.placeholder}
          value=""
          onChange={(e) => { const v = e.currentTarget.value; if (v) p.onChange([...p.picked, v]); e.currentTarget.value = ""; }}
        >
          <option value="">{p.placeholder}</option>
          <For each={left()}>{(o) => <option value={o.name}>{o.label} ({o.name})</option>}</For>
        </select>
      </Show>
    </div>
  );
}

// A freeform, position-ordered sibling of TokenSet: labels typed rather than
// picked from a catalog, one per position (index 0 is position 1). Replaces
// the set wholesale on save, same as the two catalog-backed sets above.
function LabelSet(p: { labels: string[]; placeholder: string; removeLabel: (v: string) => string; onChange: (next: string[]) => void }): JSX.Element {
  const [text, setText] = createSignal("");
  const add = () => {
    const v = text().trim();
    if (!v) return;
    p.onChange([...p.labels, v]);
    setText("");
  };
  return (
    <div class="flex flex-col gap-1.5">
      <div class="flex flex-wrap items-center gap-1.5">
        <Show when={p.labels.length} fallback={<span class="text-[11px] italic text-faint">unlabeled positions</span>}>
          <For each={p.labels}>
            {(v, i) => (
              <span class="badge badge-outline badge-sm gap-1">
                {i() + 1}. {v}
                <button
                  type="button"
                  class="ml-0.5 inline-flex opacity-60 hover:opacity-100"
                  aria-label={p.removeLabel(v)}
                  onClick={() => p.onChange(p.labels.filter((_, j) => j !== i()))}
                >
                  <X size={11} />
                </button>
              </span>
            )}
          </For>
        </Show>
      </div>
      <div class="flex items-center gap-1.5">
        <input
          class="input input-bordered input-sm min-w-0 flex-1"
          placeholder={p.placeholder}
          aria-label={p.placeholder}
          value={text()}
          onInput={(e) => setText(e.currentTarget.value)}
          onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } }}
        />
        <Button reads square size="xs" icon={Plus} label="Add position label" title="Add" onClick={add} />
      </div>
    </div>
  );
}

// SlotDraftFields is the editable body of a slot: the label, quorum, capacity
// on one line beside the caller's action buttons, then the two
// typed-slot sets and the position labels. Declaring and editing differ only in
// the accessible names and the buttons.
function SlotDraftFields(p: {
  draft: SlotDraft;
  onDraft: (next: SlotDraft) => void;
  names: { display: string; quorum: string; capacity: string; holds: string };
  actions: JSX.Element;
}): JSX.Element {
  const typeCatalog = useRead(componentTypesQuery);
  const productCatalog = useRead(productsQuery);
  const standardCatalog = useRead(standardsQuery);
  return (
    <>
      {/* The name keeps a readable floor: in a drawer the rest goes below it. */}
      <div class="flex flex-wrap items-center gap-2">
        <input
          class="input input-bordered input-sm min-w-40 flex-1"
          placeholder="name, e.g. Table microphone"
          aria-label={p.names.display}
          value={p.draft.display}
          onInput={(e) => p.onDraft({ ...p.draft, display: e.currentTarget.value })}
        />
        <div class="flex flex-wrap items-center gap-2">
          <input
            class="input input-bordered input-sm w-20 shrink-0 tnum"
            type="number"
            aria-label={p.names.quorum}
            value={p.draft.quorum}
            onInput={(e) => p.onDraft({ ...p.draft, quorum: e.currentTarget.value })}
          />
          <input
            class="input input-bordered input-sm w-20 shrink-0 tnum"
            type="number"
            placeholder="cap"
            aria-label={p.names.capacity}
            value={p.draft.capacity}
            onInput={(e) => p.onDraft({ ...p.draft, capacity: e.currentTarget.value })}
          />
          <span class="flex items-center gap-2">{p.actions}</span>
        </div>
      </div>
      <Show when={p.draft.quorum.trim() === "0"}>
        <p class="text-[11px] text-muted" data-testid="slot-optional-hint">Optional: the system does not need this slot. An empty slot, or a fault in it, raises nothing on the system.</p>
      </Show>
      <div class="flex items-center gap-2">
        <span class="text-xs text-muted" aria-hidden="true">Holds</span>
        <SegmentedControl
          size="xs"
          label={p.names.holds}
          options={HOLDS_OPTIONS}
          value={p.draft.holds}
          onChange={(v) => p.onDraft({ ...p.draft, holds: v as Holds })}
        />
      </div>
      <Show
        when={p.draft.holds === "systems"}
        fallback={
          <>
            <ListProblems reads={[["component types", typeCatalog], ["products", productCatalog]]} />
            <TokenSet
              picked={p.draft.acceptedTypes}
              options={typeCatalog.data ?? []}
              placeholder="Accept a component type…"
              emptyLabel="any type"
              removeLabel={(c) => `Stop accepting ${c}`}
              onChange={(next) => p.onDraft({ ...p.draft, acceptedTypes: next })}
            />
            <TokenSet
              picked={p.draft.pinnedProducts}
              options={productCatalog.data ?? []}
              placeholder="Pin a product…"
              emptyLabel="any product of an accepted type"
              removeLabel={(c) => `Stop pinning ${c}`}
              onChange={(next) => p.onDraft({ ...p.draft, pinnedProducts: next })}
            />
          </>
        }
      >
        <ListProblems reads={[["standards", standardCatalog]]} />
        <TokenSet
          picked={p.draft.acceptedStandards}
          options={standardCatalog.data ?? []}
          placeholder="Accept a standard…"
          emptyLabel="any standard"
          removeLabel={(c) => `Stop accepting ${c}`}
          onChange={(next) => p.onDraft({ ...p.draft, acceptedStandards: next })}
        />
      </Show>
      <LabelSet
        labels={p.draft.positionLabels}
        placeholder="Label a position, e.g. Left channel…"
        removeLabel={(v) => `Remove position label ${v}`}
        onChange={(next) => p.onDraft({ ...p.draft, positionLabels: next })}
      />
    </>
  );
}

const ErrorAlert = (p: { message: string | null }): JSX.Element => (
  <Show when={p.message}>
    <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{p.message}</span></div>
  </Show>
);

// SlotEditForm is the open edit of one declared slot: its own draft, its own
// error (the server's refusal, verbatim), saved in place by a PATCH on the
// owner. onWritten refreshes whatever the host reads the slots from; onClose
// closes the form, on Cancel and after a successful save, unless more was typed
// while the save was on its way.
export function SlotEditForm(p: {
  owner: SlotOwner;
  slot: EditableSlot & { name: string };
  onWritten: () => unknown;
  onClose: () => void;
  // The server no longer has the slot: the host closes the row, says so and
  // reads again.
  onGone: (message: string) => void;
  // Hands the host a way to ask whether anything typed here is unsaved, for
  // when a read shows the slot gone.
  watchTyped?: (typed: () => boolean | null) => void;
}): JSX.Element {
  const start = draftOf(p.slot);
  const [draft, setDraft] = createSignal<SlotDraft>(start);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  // What the form opened with, never the newest row the page holds (#4208). A
  // save that lands moves only the fields it sent.
  let opened = buildSpec(start) as SlotSpec;
  // A save can land after Cancel closed this form; it must not close the next.
  let gone = false;
  onCleanup(() => { gone = true; });
  const doubt = sentInDoubt();
  const valuesOf = (spec: SlotSpec, write: SlotSpec) => Object.fromEntries((write.update_mask as (keyof SlotSpec)[]).map((f) => [f, spec[f]]));
  // Null with nothing typed; false when what was typed may be stored.
  p.watchTyped?.(() => {
    const spec = buildSpec(draft());
    if (typeof spec === "string") return true;
    const write = changedSpec(opened, spec);
    return write ? doubt.unsent(valuesOf(spec, write)) : null;
  });

  async function save() {
    setErr(null);
    const spec = buildSpec(draft());
    if (typeof spec === "string") { setErr(spec); return; }
    const write = changedSpec(opened, spec);
    if (!write) { p.onClose(); return; }
    setBusy(true);
    const settled = doubt.add(valuesOf(spec, write));
    try {
      await writeRow(slotReadKey(p.owner), p.slot.name, () => writeSlot(p.owner, p.slot.name, write), (w) => landSlot(p.owner, w));
      settled();
      opened = { ...opened, ...valuesOf(spec, write) };
      await p.onWritten();
      if (gone) return;
      const after = buildSpec(draft());
      if (typeof after !== "string" && !changedSpec(opened, after)) p.onClose();
    } catch (e) {
      if (!mayHaveLanded(e)) settled();
      if ((e as { status?: number }).status === 404) p.onGone(describeError(e));
      else setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="flex flex-col gap-1.5">
      <SlotDraftFields
        draft={draft()}
        onDraft={setDraft}
        names={{
          display: `Name for ${p.slot.name}`,
          quorum: `Quorum for ${p.slot.name}`,
          capacity: `Capacity for ${p.slot.name}`,
          holds: `What ${p.slot.name} holds`,
        }}
        actions={
          <>
            <Button square size="xs" intent="action" icon={Check} label={`Save ${p.slot.name}`} title="Save" disabled={busy()} onClick={save} />
            <Button reads square size="xs" icon={X} label="Cancel slot edit" title="Cancel" onClick={p.onClose} />
          </>
        }
      />
      <ErrorAlert message={err()} />
    </div>
  );
}

// SlotDeclareRow is the dashed add row: name the slot, then the same fields an
// edit carries. The name is operator-invented (no catalog), and a refusal (a
// name the owner's standard already declares is a 409 on a system) reads inline
// here and leaves the draft as typed. Its drafts live as long as it is mounted,
// so a host that unmounts it on leaving edit mode drops them.
export function SlotDeclareRow(p: { owner: SlotOwner; onWritten: () => unknown }): JSX.Element {
  const [name, setName] = createSignal("");
  const [draft, setDraft] = createSignal<SlotDraft>(emptyDraft());
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  function reset() {
    setName("");
    setDraft(emptyDraft());
    setErr(null);
  }

  async function declare() {
    const slot = name().trim();
    if (!slot) return;
    setErr(null);
    const spec = buildSpec(draft());
    if (typeof spec === "string") { setErr(spec); return; }
    setBusy(true);
    try {
      await writeSlot(p.owner, slot, spec);
      await p.onWritten();
      reset();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="flex flex-col gap-1.5 rounded-box border border-dashed border-base-300 p-2.5">
      <input
        class="input input-bordered input-sm w-full font-data"
        placeholder="Declare a slot: name it, e.g. table-mic…"
        aria-label="Slot name"
        value={name()}
        onInput={(e) => setName(e.currentTarget.value)}
      />
      <Show when={name().trim()}>
        <SlotDraftFields
          draft={draft()}
          onDraft={setDraft}
          names={{
            display: "Name for the new slot",
            quorum: "Quorum for the new slot",
            capacity: "Capacity for the new slot",
            holds: "What the new slot holds",
          }}
          actions={
            <>
              <Button square size="xs" intent="action" icon={Plus} label="Declare slot" title="Declare" disabled={busy()} onClick={declare} />
              <Button reads square size="xs" icon={X} label="Cancel slot declaration" title="Cancel" onClick={reset} />
            </>
          }
        />
      </Show>
      <ErrorAlert message={err()} />
    </div>
  );
}

// accepts is what a slot lets in, by what it holds: standards or component types.
export const accepts = (r: Pick<DeclaredSlot, "holds" | "accepted_standards" | "accepted_types">): string[] =>
  (r.holds === "systems" ? r.accepted_standards : r.accepted_types) ?? [];

export default function SlotEditor(props: { namespace: string; id: string; official: boolean }): JSX.Element {
  const me = useMe();
  const owner = (): SlotOwner => ({ kind: "standard", namespace: props.namespace, id: props.id });
  const key = () => standardSlotsQuery.keyFor(props.id, props.namespace);
  // Slots are edited inline; a background window-focus refetch would rebuild the
  // list and discard an in-progress edit.
  const q = useRead(standardSlotsQuery, () => [props.id, props.namespace] as const, { refetchOnFocus: false });

  // In the standard's own declared order, as the API lists them (#3287).
  const rows = createMemo<DeclaredSlot[]>(() => [...(q.data ?? [])]);

  // The hosting blade's edit slot, read from the ambient context: the panel's
  // controls are edit-state affordances, rendered only while the blade is in
  // edit mode (the pencil is the one route to them). Outside any blade context
  // the panel renders read-only, the same rule BladeField follows.
  const blade = useContext(BladeEditContext) ?? undefined;
  const bladeEditing = () => !!blade?.editing();
  // An official standard is release-owned; declaring is its own :update, withdrawing
  // its :delete, as the server gates them.
  const canDeclare = () => bladeEditing() && !props.official && can(me.data, "standard", "update");
  const canWithdraw = () => bladeEditing() && !props.official && can(me.data, "standard", "delete");

  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  // The slot whose row is open for editing (one at a time).
  const [editing, setEditing] = createSignal<string | null>(null);
  const gone = goneNotice();
  let typed: () => boolean | null = () => null;
  // Typing that was never sent.
  const unsent = () => typed() === true;
  // A read without the open slot closes its row, so a slot declared again
  // under that name does not come back already open.
  createEffect(
    () => {
      const open = editing();
      return open && q.data !== undefined && !rows().some((r) => r.name === open) ? open : null;
    },
    (name) => {
      if (!name) return;
      if (typed() !== null) gone.missing(name, "this slot was removed", unsent());
      setEditing(null);
    },
  );

  // Leaving blade edit mode (Save or Cancel alike) discards the open edit and
  // clears any stale error; see ContractEditor for the rationale (a draft
  // surviving Cancel resurrects on the next pencil press). Immediate-apply
  // writes mean an open draft at footer Save is dropped, never flushed. The add
  // row unmounts with canDeclare, taking its own draft with it.
  createEffect(bladeEditing, (now, was) => {
    if (was && !now) {
      setEditing(null);
      setErr(null);
      gone.clear();
    }
  });

  const refresh = () => revalidate(key());

  async function withdraw(slot: string) {
    if (!(await confirmAction({ title: `Withdraw "${slot}" from this standard?`, body: "Every conforming system loses it, and its assignments with it.", confirmLabel: "Withdraw slot", tone: "danger" }))) return;
    setBusy(true);
    setErr(null);
    try {
      await gone.withdraw(slot, "this slot was removed", () => withdrawSlot(owner(), slot), {
        open: () => (editing() === slot ? unsent() : null),
        listed: () => rows().some((r) => r.name === slot),
        close: () => { if (editing() === slot) setEditing(null); },
      });
      refresh();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="flex flex-col gap-2" ref={gone.watch}>
      <div class="flex items-baseline justify-between gap-2">
        <span class="eyebrow">Declared slots</span>
        <span class="shrink-0 text-[10.5px] text-faint">
          {props.official ? "official slots, read-only" : "the standard's slots"}
        </span>
      </div>
      <p class="text-[11px] text-faint">
        Every system built to this standard needs these slots filled. A slot holds components or child systems. A
        component must be an accepted type and, where products are pinned, one of those products. A child system must be
        built to an accepted standard.
      </p>

      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{err()}</span></div>
      </Show>
      <Show when={gone.notice()}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{gone.notice()}</span></div>
      </Show>
      <Show when={q.error}>
        <LoadFailed what="slots" error={q.error} retrying={q.isFetching} onRetry={() => q.refetch()} />
      </Show>

      <Show when={!q.isLoading && !q.error && !rows().length}>
        <p class="text-sm text-faint">This standard declares no slots.</p>
      </Show>

      <Show when={rows().length}>
        <div class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={rows()} keyed={(x) => x.name}>
            {(r) => (
              <div class="flex flex-col gap-1.5 px-3 py-2">
                <div class="flex items-center gap-2">
                  <span class="min-w-0 flex-1 truncate">
                    <span class="font-data text-sm">{r().name}</span>
                    <Show when={r().label && r().label !== r().name}>
                      <span class="ml-2 text-[11px] text-faint">{r().label}</span>
                    </Show>
                  </span>
                  <Show when={canDeclare() && editing() !== r().name}>
                    <Button square size="xs" icon={Pencil} label={`Edit ${r().name}`} title="Edit" disabled={rowSaving(key(), r().name)} onClick={() => { setEditing(r().name); setErr(null); }} />
                  </Show>
                  <Show when={canWithdraw()}>
                    <Button square size="xs" icon={Trash} label={`Withdraw ${r().name}`} title="Withdraw" disabled={busy()} onClick={() => withdraw(r().name)} />
                  </Show>
                </div>

                {/* canDeclare in the condition collapses a slot left open when
                    the blade drops out of edit mode. */}
                <Show
                  when={canDeclare() && editing() === r().name}
                  fallback={
                    <div class="flex flex-col gap-1">
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="badge badge-ghost badge-sm tnum">{r().quorum === 0 ? "Optional" : `Quorum ${r().quorum}`}</span>
                        <Show when={r().holds === "systems"}><span class="badge badge-ghost badge-sm">holds systems</span></Show>
                      </div>
                      <div class="flex flex-wrap items-center gap-1.5">
                        <span class="text-[10.5px] uppercase tracking-wide text-faint">accepts</span>
                        <Show
                          when={accepts(r()).length}
                          fallback={<span class="text-[11px] italic text-faint">{r().holds === "systems" ? "any standard" : "any type"}</span>}
                        >
                          <For each={accepts(r())}>{(c) => <span class="badge badge-ghost badge-sm"><CatalogRef kind={r().holds === "systems" ? "standard" : "component_type"} name={c} /></span>}</For>
                        </Show>
                      </div>
                      <Show when={(r().pinned_products ?? []).length}>
                        <div class="flex flex-wrap items-center gap-1.5">
                          <span class="text-[10.5px] uppercase tracking-wide text-faint">pinned to</span>
                          <For each={r().pinned_products ?? []}>{(c) => <span class="badge badge-ghost badge-sm"><CatalogRef kind="product" name={c} /></span>}</For>
                        </div>
                      </Show>
                    </div>
                  }
                >
                  <SlotEditForm owner={owner()} slot={r()} onWritten={refresh} onClose={() => setEditing(null)} watchTyped={(f) => (typed = f)} onGone={(m) => { gone.say(r().name, m, true); if (editing() === r().name) setEditing(null); refresh(); }} />
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>

      <Show when={canDeclare()}>
        <SlotDeclareRow owner={owner()} onWritten={refresh} />
      </Show>
    </div>
  );
}

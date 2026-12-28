import { Show, createEffect, createMemo, createSignal } from "solid-js";
import { changedFields, hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { Dynamic } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import IdentityFields from "../components/IdentityFields";
import BladeField, { EMPTY_VALUE } from "../components/BladeField";
import InheritedField from "../components/InheritedField";
import InheritedCell from "../components/InheritedCell";
import KVStacked from "../components/KVStacked";
import CatalogRef from "../components/CatalogRef";
import { ComponentTypeUsedBy } from "../components/CatalogUsage";
import { useFormActions } from "../lib/formactions";
import ComponentTypeSelect from "../components/ComponentTypeSelect";
import { Plus, resolveIcon } from "../components/icons";
import {
  type ComponentType,
  componentTypesQuery,
  componentTypeTree,
  flattenComponentTypeTree,
  createComponentType,
  updateComponentType,
  deleteComponentType,
  restoreComponentType,
} from "../lib/component_types";
import { useMe, can } from "../lib/auth";
import { ROOT_STEM_HINT, TYPE_PARENT_HINT, inheritedFact, catalogLock, catalogOrigin } from "../lib/catalog";
import { createIdentity, entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { confirmAction } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";

// Component Types (Catalog > Components: Types): the component type
// catalog (ADR-0085, the component_type catalog's partial reversal of
// ADR-0047). It classifies the PRODUCT (`product.component_type_id`), so a
// component's shape comes through the product it is; this catalog is not a
// second classifier on the component. It nests by parent_id (mic over
// wireless-mic, ceiling-mic, boundary-mic), on the same official/custom
// pattern as Location Types, and every identity fact (stem, icon, abbrev,
// default_tags) inherits down the tree unless a node overrides it. There is
// no reparent leg: a custom type's placement is fixed at create, so the edit
// blade revises a node's own facts only. A ROOT type must state a stem of its
// own, since there is no ancestor to inherit one from, and the create form says
// so in the same words the system catalog's does (#744): one rule refused by
// the gateway on both tiers, one sentence.

// Origin is three-state on this catalog, the first to adopt the fork (#655,
// ADR-0095): a row this release ships, a row the operator made, or a shipped
// row the operator has overridden. The third is the one that has to read
// unambiguously, because it is the only state where what an operator sees is
// not what the release ships.
function originBadge(row: { official: boolean; forked?: boolean }): JSX.Element {
  switch (catalogOrigin(row)) {
    case "yours":
      return <span class="badge badge-outline badge-sm">custom</span>;
    case "overridden":
      return <span class="badge badge-warning badge-sm">overridden</span>;
    default:
      return <span class="badge badge-ghost badge-sm">official</span>;
  }
}

// Depth-indented identity cell: the tree reads without a dedicated tree
// widget, the same non-breaking-space indent ComponentTypeSelect's options
// use, applied to a table cell instead of an <option>.
function NameCell(p: { row: ComponentType & { depth: number } }): JSX.Element {
  return (
    <span class="flex min-w-0 items-center gap-1.5 py-0.5" style={{ "padding-left": `${p.row.depth * 14}px` }}>
      <span class="flex min-w-0 flex-col gap-0.5">
        <span class="truncate" style={{ "font-weight": 500 }}>{p.row.label}</span>
        <span class="truncate font-data text-[11px] text-faint">
          <span>{p.row.namespace}/</span>
          {p.row.name}
        </span>
      </span>
    </span>
  );
}

// The Icon cell resolves through the same InheritedCell the other two inherited
// facts use. It has shown the server's resolved glyph since #695, saying nothing
// about where the glyph came from, and that is the treatment Stem and Abbrev now
// MATCH (#743): a table shows the value, and the blade is where its origin is
// explained.
function IconCell(p: { row: ComponentType; resolvedIcon: string }): JSX.Element {
  return (
    <InheritedCell
      own={p.row.icon}
      resolved={p.resolvedIcon}
      leading={<Dynamic component={resolveIcon(p.resolvedIcon)} size={14} />}
    />
  );
}

export default function ComponentTypes() {
  const me = useMe();
  const types = useRead(componentTypesQuery);

  // Tree order (parent immediately followed by its children, each level
  // alphabetical), not a flat alphabetical list: the catalog's nesting is
  // the point of this page, so the row order teaches it.
  const treeRows = createMemo(() => flattenComponentTypeTree(componentTypeTree(types.data ?? [])));
  const columns: FlatColumn<ComponentType & { depth: number }>[] = [
    // No sortVal: the row order IS the taxonomy (tree order, parent then
    // children), so this column deliberately does not offer to re-sort it
    // away into a flat alphabetical list.
    { key: "name", label: "Name", cell: (r) => <NameCell row={r} /> },
    // Parent is the row's own fact and never inherits: it IS the edge the other
    // three facts inherit along.
    { key: "parent", label: "Parent", width: "140px", cell: (r) => <span class="font-data text-xs text-muted">{r.parent ?? EMPTY_VALUE}</span> },
    // Stem and Abbrev show what the row TAKES when it states nothing, and show
    // it undifferentiated (#743). Before this they showed an em dash on exactly
    // the rows whose blade, two clicks away, showed the value. Where it came
    // from is the blade's answer, not a table's: no provenance mark belongs in
    // a row.
    { key: "stem", label: "Stem", width: "110px", cell: (r) => <InheritedCell own={r.stem} resolved={inheritedFact(r, "stem").value} /> },
    { key: "abbrev", label: "Abbrev", width: "90px", cell: (r) => <InheritedCell own={r.abbrev} resolved={inheritedFact(r, "abbrev").value} /> },
    { key: "icon", label: "Icon", width: "150px", cell: (r) => <IconCell row={r} resolvedIcon={r.resolved_icon || "box"} /> },
    { key: "official", label: "Origin", width: "110px", sortVal: (r) => catalogOrigin(r), cell: (r) => originBadge(r) },
  ];

  const canCreate = () => can(me.data, "component_type", "create");

  return (
    <FlatList<ComponentType & { depth: number }>
      config={{
        entity: { name: "component type", plural: "component types" },
        rows: treeRows,
        loading: () => types.isPending,
        error: () => types.error,
        filterKeys: [
          { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
          { key: "official", type: "string", hint: "exact", get: (r) => catalogOrigin(r), values: () => ["shipped", "yours", "overridden"] },
        ],
        filterPlaceholder: "filter component types by name…",
        columns,
        empty: "No component types.",
        rowId: (r) => catalogAddress(r),
        rowFind: findCatalogRow,
        blades: { registry: { component_type: componentTypeBlade }, rootKind: "component_type" },
        create: canCreate()
          ? {
              label: "New component type",
              can: canCreate,
              // createComponentType returns a flat ComponentType; the create
              // Drawer's select() wants this page's row shape (ComponentType
              // plus its tree depth), so a freshly created row gets a
              // synthetic depth of 0 rather than reflowing the whole tree.
              body: (ctx) => <CreateComponentTypeForm onCreated={(t) => ctx.select({ ...t, depth: 0 })} />,
            }
          : undefined,
      }}
    />
  );
}

// componentTypeBlade renders one catalog row on the shared blade stack. A
// custom row carries Edit + Delete; a shipped row carries Edit too, because an
// edit forks it rather than writing it, and its destructive action is Restore
// (discard the fork), never Delete.
export const componentTypeBlade: BladeDef = {
  Title: (p) => <ComponentTypeBladeTitle id={p.id} />,
  Body: (p) => <ComponentTypeBladeBody id={p.id} />,
};

function useComponentTypeRow(id: string): () => ComponentType | undefined {
  const types = useRead(componentTypesQuery);
  return () => findCatalogRow(types.data, id);
}

function ComponentTypeBladeTitle(p: { id: string }): JSX.Element {
  const row = useComponentTypeRow(p.id);
  return <BladeTitle row={row} fallback={p.id} />;
}

function ComponentTypeBladeBody(p: { id: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useComponentTypeRow(p.id);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [stem, setStem] = createSignal("");
  const [abbrev, setAbbrev] = createSignal("");
  const [icon, setIcon] = createSignal("");

  // Every draft this blade edits, filled from the row. It is bound to the edit
  // slot rather than driven by an effect on `editing`, so the slot runs it on
  // the way into edit AND `restoreType` can ask for it again by name: restore
  // replaces the row underneath an open editor, and drafts seeded once would go
  // on holding the fork the operator just discarded (#741).
  const fieldsOf = (r?: ComponentType) => ({ label: r?.label ?? "", stem: r?.stem ?? "", abbrev: r?.abbrev ?? "", icon: r?.icon ?? "" });
  const trimmed = (f: ReturnType<typeof fieldsOf>) => ({ label: f.label, stem: f.stem.trim(), abbrev: f.abbrev.trim(), icon: f.icon.trim() });
  // The fields as the form opened, which a save compares with (#4182).
  let opened = fieldsOf();
  function seedDrafts() {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setStem(opened.stem);
    setAbbrev(opened.abbrev);
    setIcon(opened.icon);
    setErr(null);
  }

  async function removeType() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "component type", name: r.name }))) return;
    setErr(null);
    try {
      await deleteComponentType(r);
      blades.close();
      await revalidated(componentTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // Restore keeps the blade open: the row survives, it just goes back to the
  // shipped values, so closing would hide the very change the operator asked
  // for.
  // The restored row lands with the next read, so the drafts are filled from
  // it then, not from the fork the editor still holds.
  let reseedOnRead = false;
  createEffect(row, () => {
    if (!reseedOnRead) return;
    reseedOnRead = false;
    edit.reseed();
  });
  async function restoreType() {
    const r = row();
    if (!r) return;
    if (!(await confirmAction({ title: `Discard your changes to "${r.name}"?`, body: "It goes back to the shipped values.", confirmLabel: "Discard changes", tone: "danger" }))) return;
    setErr(null);
    try {
      await restoreComponentType(r);
      reseedOnRead = true;
      await revalidated(componentTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    try {
      // An empty box means "this node declares no fact of its own, inherit the
      // nearest ancestor's", and the wire spells that with the empty string
      // (#716): the patch routes all three through a CASE where "" clears the
      // column to NULL, which is the state resolveTypeFacts's walk reads as
      // inherit. Sending `undefined` instead is what this used to do, and it
      // made the clear inexpressible: the coalescing patch kept the old value
      // and the console silently retained a fact the operator had just deleted.
      //
      // The sentinel, not the update_mask: ADR-0106 scopes mask-with-no-value to
      // nullable OBJECT fields, on the ground that an object has no empty value
      // to overload, and ADR-0091 keeps the sentinel for strings.
      //
      // Emptying a ROOT type's stem is refused (422), since a root has no
      // ancestor to inherit one from; the message lands in the blade's alert.
      const changed = changedFields(trimmed(opened), trimmed({ label: label(), stem: stem(), abbrev: abbrev(), icon: icon() }));
      if (hasChanges(changed)) await updateComponentType(r, changed);
      await revalidated(componentTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!row() && can(me.data, "component_type", "update"),
    save,
    seed: seedDrafts,
    // One destructive slot, two meanings, chosen by what the row IS: a custom
    // row is deleted, a forked shipped row has the fork discarded, and a
    // pristine shipped row offers nothing (there is neither a row to delete
    // nor changes to discard).
    destructive: () => {
      const r = row();
      if (!r) return undefined;
      if (r.official) {
        return r.forked && can(me.data, "component_type", "update")
          ? { label: "Restore default", tone: "danger" as const, onClick: restoreType }
          : undefined;
      }
      return can(me.data, "component_type", "delete")
        ? { label: "Delete", tone: "danger" as const, onClick: removeType }
        : undefined;
    },
    locked: () => catalogLock(row(), me.data, "component_type", { forkable: true }),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Component type not found.</p>}>
      {(r) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="Origin" value={originBadge(r())} />
            <KVStacked label="Id" value={<span class="font-data text-xs text-muted">{r().id}</span>} />
            <KVStacked
              label="Parent"
              value={r().parent ? <CatalogRef kind="component_type" name={r().parent} /> : <span class="text-faint">Root</span>}
            />
          </div>
          <BladeField
            bind="label"
            value={() => r().label ?? ""}
            draft={label}
            onInput={setLabel}
          />
          {/*
            The three inherited facts, each showing what it would inherit rather
            than only announcing that it inherits something (#716). The values
            and the ancestors come off the row the listing served; nothing here
            climbs the type chain, which is what #695 deleted and #702 and #710
            refused to reintroduce.
          */}
          <InheritedField
            label="Stem"
            value={() => r().stem ?? ""}
            draft={stem}
            onInput={setStem}
            inherited={() => inheritedFact(r(), "stem")}
            hint="The auto-generated component name's prefix."
          />
          <InheritedField
            label="Abbrev"
            value={() => r().abbrev ?? ""}
            draft={abbrev}
            onInput={setAbbrev}
            inherited={() => inheritedFact(r(), "abbrev")}
            hint="The compact hostname-render form (fp, cam, dsp)."
          />
          <InheritedField
            label="Icon"
            value={() => r().icon ?? ""}
            draft={icon}
            onInput={setIcon}
            inherited={() => inheritedFact(r(), "icon")}
            hint="A glyph key."
          />
          <ComponentTypeUsedBy name={r().name} />
        </div>
      )}
    </Show>
  );
}

// CreateComponentTypeForm: names a new custom component_type. The display
// name leads and the kebab name derives from it until the operator edits it
// by hand (lib/entities). Parent placement is chosen once, at create: the
// gateway has no reparent leg, so this is the only moment a custom type's
// position in the tree is set. Stem, abbrev, and icon are optional
// overrides; left blank, the type inherits its parent's.
export function CreateComponentTypeForm(p: { onCreated: (t: ComponentType) => void }): JSX.Element {
  const types = useRead(componentTypesQuery);
  const identity = createIdentity();
  const { display, name } = identity;
  const [parentId, setParentId] = createSignal("");
  const [stem, setStem] = createSignal("");
  const [abbrev, setAbbrev] = createSignal("");
  const [icon, setIcon] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create component type",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || !display().trim(),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createComponentType({
        name: name().trim(),
        label: display().trim(),
        parent_id: parentId() || undefined,
        stem: stem().trim() || undefined,
        abbrev: abbrev().trim() || undefined,
        icon: icon().trim() || undefined,
      });
      await revalidated(componentTypesQuery.key);
      p.onCreated(created);
    } catch (er) {
      setFormErr(describeError(er));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>
      <IdentityFields identity={identity} labelPlaceholder="Wireless Microphone" namePlaceholder="wireless-mic" />
      <FieldRow label="Parent" hint={TYPE_PARENT_HINT}>
        <ComponentTypeSelect types={types.data ?? []} value={parentId()} onChange={setParentId} emptyLabel="Root (no parent)" />
      </FieldRow>
      <FieldRow label="Stem" hint={`The auto-generated component name's prefix. ${ROOT_STEM_HINT}`}>
        <input class="input input-bordered w-full font-data" value={stem()} placeholder="inherit" onInput={(e) => setStem(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Abbrev" hint="The compact hostname-render form (fp, cam, dsp). Leave blank to inherit.">
        <input class="input input-bordered w-full font-data" value={abbrev()} placeholder="inherit" onInput={(e) => setAbbrev(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Icon" hint="A glyph key. Leave blank to inherit.">
        <input class="input input-bordered w-full font-data" value={icon()} placeholder="inherit" onInput={(e) => setIcon(e.currentTarget.value)} />
      </FieldRow>
    </form>
  );
}

import { createIdentity, entityLabel } from "../lib/entities";
import { changedFields, hasChanges } from "../lib/changes";
import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import IdentityFields from "../components/IdentityFields";
import BladeField from "../components/BladeField";
import { identityColumn } from "../components/IdentityCell";
import KVStacked from "../components/KVStacked";
import { WriterCell, WriterLine } from "../components/RuleLink";
import { KeyUsedBy } from "../components/CatalogUsage";
import { useFormActions } from "../lib/formactions";
import { Plus } from "../components/icons";
import {
  type PropertyRow,
  type PropertyDataType,
  PROPERTY_DATA_TYPES,
  propertiesQuery,
  createProperty,
  updateProperty,
  deleteProperty,
} from "../lib/properties";
import { useMe, can } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";

// Properties: the categorical lane of the signal catalog (Catalog > Properties),
// the twin of the Metrics page. A property is a typed, registered non-numeric
// signal named by a key that a sample observes and a field declares; a numeric
// signal is a metric type. Official properties are read-only; custom
// properties are operator-created. The catalog is fleet-wide reference data, not
// a scoped resource, and every affordance gates on property_type, the resource
// the API stamps.

function typeBadge(dataType: string): JSX.Element {
  return <span class="badge badge-ghost badge-sm font-data">{dataType}</span>;
}

function originBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

// A property type's `name` is a single kebab token (icmp-rtt-avg) on the same rule
// as every other name, so the header is the one word every list uses. The cell is
// the shared two-line treatment, which is what retires the separate "Label" column.
const columns: FlatColumn<PropertyRow>[] = [
  identityColumn<PropertyRow>(),
  { key: "data_type", label: "Type", width: "90px", sortVal: (r) => r.data_type, cell: (r) => typeBadge(r.data_type) },
  { key: "written_by", label: "Written by", width: "130px", sortVal: (r) => r.written_by?.rule ?? r.writer_class ?? "", cell: (r) => <WriterCell row={r} /> },
  { key: "official", label: "Origin", width: "100px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
];

export default function Properties(): JSX.Element {
  const me = useMe();
  const properties = useRead(propertiesQuery);
  const rows = () => (properties.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const canCreate = () => can(me.data, "property_type", "create");

  return (
    <div class="flex min-h-full flex-col gap-4">
      <FlatList<PropertyRow>
        config={{
          entity: { name: "property", plural: "properties" },
          rows,
          loading: () => properties.isPending,
          error: () => properties.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
            { key: "type", type: "string", hint: "exact", get: (r) => r.data_type, values: () => PROPERTY_DATA_TYPES },
            { key: "official", type: "string", hint: "exact", get: (r) => (r.official ? "official" : "custom"), values: () => ["official", "custom"] },
          ],
          filterPlaceholder: "filter properties by name, label…",
          columns,
          empty: "No properties.",
          rowId: (r) => catalogAddress(r),
          rowFind: findCatalogRow,
          blades: { registry: { property: propertyBlade }, rootKind: "property" },
          create: canCreate()
            ? { label: "New property", can: canCreate, body: (ctx) => <CreatePropertyForm onCreated={ctx.select} /> }
            : undefined,
        }}
      />
    </div>
  );
}

// propertyBlade renders one property on the shared blade stack. The title is what the
// list shows, the label, falling back to the name; official properties are
// read-only (the Edit / Delete pair greys).
export const propertyBlade: BladeDef = {
  Title: (p) => <PropertyBladeTitle name={p.id} />,
  Body: (p) => <PropertyBladeBody name={p.id} />,
};

// The blade heading is the label, falling back to the name, so opening a row
// lands on the same words the row showed. It rendered the bare name before, so
// clicking "ICMP RTT (avg)" opened a panel headed icmp.rtt-avg.
function PropertyBladeTitle(p: { name: string }): JSX.Element {
  const row = usePropertyRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

function usePropertyRow(name: string): () => PropertyRow | undefined {
  const properties = useRead(propertiesQuery);
  return () => findCatalogRow(properties.data, name);
}

function PropertyBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = usePropertyRow(p.name);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [description, setDescription] = createSignal("");

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  const fieldsOf = (r?: PropertyRow) => ({
    label: r?.label ?? "",
    description: r?.description ?? "",
  });
  // The fields as the form opened, which a save compares with (#4182).
  let opened = fieldsOf();
  const seedDrafts = () => {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setDescription(opened.description);
    setErr(null);
  };

  async function removeProperty() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "property", name: r.name }))) return;
    setErr(null);
    try {
      await deleteProperty(r);
      blades.close();
      await revalidated(propertiesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    try {
      const changed = changedFields(opened, { label: label(), description: description() });
      if (hasChanges(changed)) await updateProperty(r, changed);
      await revalidated(propertiesQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!row() && !row()!.official && can(me.data, "property_type", "update"),
    seed: seedDrafts,
    save,
    destructive: () =>
      row() && !row()!.official && can(me.data, "property_type", "delete")
        ? { label: "Delete", tone: "danger", onClick: removeProperty }
        : undefined,
    locked: () => catalogLock(row(), me.data, "property_type"),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Property not found.</p>}>
      {(r) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="Type" value={typeBadge(r().data_type)} />
            <KVStacked label="Origin" value={originBadge(r().official)} />
          </div>
          <WriterLine row={r()} />
          <BladeField
            bind="label"
            value={() => r().label ?? ""}
            draft={label}
            onInput={setLabel}
          />
          <BladeField
            label="Description"
            multiline
            value={() => r().description ?? ""}
            draft={description}
            onInput={setDescription}
          />
          <Show when={r().validation != null}>
            <div class="flex flex-col gap-1.5">
              <span class="eyebrow">Validation (JSON Schema)</span>
              <pre class="overflow-x-auto rounded-box border border-base-300 bg-base-200 p-2.5 font-data text-xs">{JSON.stringify(r().validation, null, 2)}</pre>
              <span class="text-[11px] text-faint">Editing the schema is a follow-up; set it via the API for now.</span>
            </div>
          </Show>
          <KeyUsedBy lane="property" name={r().name} />
        </div>
      )}
    </Show>
  );
}

// CreatePropertyForm: register a custom property. Name and data type are required;
// the data types are the non-numeric lane (a numeric signal is a metric type).
export function CreatePropertyForm(p: { onCreated: (r: PropertyRow) => void }): JSX.Element {
  const identity = createIdentity();
  const { display, name } = identity;
  const [dataType, setDataType] = createSignal<PropertyDataType>("string");
  const [description, setDescription] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create property",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim(),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createProperty({
        name: name().trim(),
        data_type: dataType(),
        label: display().trim() || undefined,
        description: description().trim() || undefined,
      });
      await revalidated(propertiesQuery.key);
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
      <IdentityFields identity={identity} labelPlaceholder="Serial number" namePlaceholder="serial-number" />
      <FieldRow label="Data type">
        <select class="select select-bordered w-full" value={dataType()} onChange={(e) => setDataType(e.currentTarget.value as PropertyDataType)}>
          <For each={PROPERTY_DATA_TYPES}>{(t) => <option value={t}>{t}</option>}</For>
        </select>
      </FieldRow>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={description()} onInput={(e) => setDescription(e.currentTarget.value)} />
      </FieldRow>
    </form>
  );
}

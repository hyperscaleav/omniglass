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
  type MetricRow,
  type MetricDataType,
  METRIC_DATA_TYPES,
  metricTypesQuery,
  createMetricType,
  updateMetricType,
  deleteMetricType,
} from "../lib/metric_types";
import { useMe, can } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import { TOO_LARGE, tooLarge } from "../lib/whole_number";

// Metrics: the numeric lane of the signal catalog (Catalog > Metrics), the twin
// of the Properties page. A metric type is a canonical numeric series a sample
// measures, carrying the facts the property lane never holds: a unit and a
// precision. Official rows are read-only; custom rows are
// operator-created. The catalog is fleet-wide reference data, not a scoped
// resource, and every affordance gates on metric_type, the resource the API
// stamps.

function typeBadge(dataType: string): JSX.Element {
  return <span class="badge badge-ghost badge-sm font-data">{dataType}</span>;
}

function originBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

const columns: FlatColumn<MetricRow>[] = [
  identityColumn<MetricRow>(),
  { key: "data_type", label: "Type", width: "90px", sortVal: (r) => r.data_type, cell: (r) => typeBadge(r.data_type) },
  { key: "unit", label: "Unit", width: "90px", sortVal: (r) => r.unit ?? "", cell: (r) => <span class="font-data">{r.unit ?? ""}</span> },
  { key: "written_by", label: "Written by", width: "130px", sortVal: (r) => r.written_by?.rule ?? r.writer_class ?? "", cell: (r) => <WriterCell row={r} /> },
  { key: "official", label: "Origin", width: "100px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
];

export default function Metrics(): JSX.Element {
  const me = useMe();
  const metrics = useRead(metricTypesQuery);
  const rows = () => (metrics.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const canCreate = () => can(me.data, "metric_type", "create");

  return (
    <div class="flex min-h-full flex-col gap-4">
      <FlatList<MetricRow>
        config={{
          entity: { name: "metric", plural: "metrics" },
          rows,
          loading: () => metrics.isPending,
          error: () => metrics.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
            { key: "type", type: "string", hint: "exact", get: (r) => r.data_type, values: () => METRIC_DATA_TYPES },
            { key: "unit", type: "string", hint: "exact", get: (r) => r.unit ?? "", values: (rs) => [...new Set(rs.map((r) => r.unit ?? "").filter(Boolean))].sort() },
            { key: "official", type: "string", hint: "exact", get: (r) => (r.official ? "official" : "custom"), values: () => ["official", "custom"] },
          ],
          filterPlaceholder: "filter metrics by name, label…",
          columns,
          empty: "No metrics.",
          rowId: (r) => catalogAddress(r),
          rowFind: findCatalogRow,
          blades: { registry: { metric: metricBlade }, rootKind: "metric" },
          create: canCreate()
            ? { label: "New metric", can: canCreate, body: (ctx) => <CreateMetricForm onCreated={ctx.select} /> }
            : undefined,
        }}
      />
    </div>
  );
}

// metricBlade renders one metric type on the shared blade stack. The title is
// what the list shows, the label, falling back to the name; official
// metric types are read-only (the footer says so in place of Edit / Delete).
export const metricBlade: BladeDef = {
  Title: (p) => <MetricBladeTitle name={p.id} />,
  Body: (p) => <MetricBladeBody name={p.id} />,
};

function MetricBladeTitle(p: { name: string }): JSX.Element {
  const row = useMetricRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

function useMetricRow(name: string): () => MetricRow | undefined {
  const metrics = useRead(metricTypesQuery);
  return () => findCatalogRow(metrics.data, name);
}

// parsePrecision reads the precision draft: blank means none, digits mean that many decimal places, anything else is
// the caller's error to surface.
export function parsePrecision(draft: string): { ok: true; value?: number } | { ok: false; error: string } {
  const t = draft.trim();
  if (t === "") return { ok: true, value: undefined };
  if (!/^\d+$/.test(t)) return { ok: false, error: "Precision is a whole number of decimal places." };
  if (tooLarge(t)) return { ok: false, error: TOO_LARGE };
  return { ok: true, value: Number(t) };
}

function MetricBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useMetricRow(p.name);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [description, setDescription] = createSignal("");
  const [unit, setUnit] = createSignal("");
  const [precision, setPrecision] = createSignal("");

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  const fieldsOf = (r?: MetricRow) => ({ label: r?.label ?? "", description: r?.description ?? "", unit: r?.unit ?? "", precision: r?.precision ?? null });
  // The fields as the form opened, which a save compares with (#4182).
  let opened = fieldsOf();
  const seedDrafts = () => {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setDescription(opened.description);
    setUnit(opened.unit);
    setPrecision(opened.precision != null ? String(opened.precision) : "");
    setErr(null);
  };

  async function removeMetric() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "metric", name: r.name }))) return;
    setErr(null);
    try {
      await deleteMetricType(r);
      blades.close();
      await revalidated(metricTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    const prec = parsePrecision(precision());
    if (!prec.ok) {
      // Thrown with the words as its detail: the footer shows them, and the blade stays in edit.
      const words = prec.error;
      throw Object.assign(new Error(words), { detail: words });
    }
    try {
      const { precision: places, ...changed } = changedFields<ReturnType<typeof fieldsOf>>(opened, {
        label: label(),
        description: description(),
        unit: unit().trim(),
        precision: prec.value ?? null,
      });
      // A number has no empty value on the wire: naming it in the update mask
      // with no value is what clears it, and the mask then names every field
      // this write changes.
      if (places === null) await updateMetricType(r, { ...changed, update_mask: [...Object.keys(changed), "precision"] });
      else if (places !== undefined) await updateMetricType(r, { ...changed, precision: places });
      else if (hasChanges(changed)) await updateMetricType(r, changed);
      await revalidated(metricTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!row() && !row()!.official && can(me.data, "metric_type", "update"),
    seed: seedDrafts,
    save,
    destructive: () =>
      row() && !row()!.official && can(me.data, "metric_type", "delete")
        ? { label: "Delete", tone: "danger", onClick: removeMetric }
        : undefined,
    locked: () => catalogLock(row()),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Metric not found.</p>}>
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
          <BladeField
            label="Unit"
            mono
            placeholder="ms"
            hint="The display unit of the series (ms, dB, percent)."
            value={() => r().unit ?? ""}
            draft={unit}
            onInput={setUnit}
          />
          <BladeField
            label="Precision"
            placeholder="1"
            hint="Decimal places a rendered value keeps. Blank leaves it unchanged."
            value={() => (r().precision != null ? String(r().precision) : "")}
            draft={precision}
            onInput={setPrecision}
          />
          <KeyUsedBy lane="metric" name={r().name} />
        </div>
      )}
    </Show>
  );
}

// CreateMetricForm: register a custom metric type. Name and data type are
// required; the data types are the numeric lane (a categorical signal is a
// property).
export function CreateMetricForm(p: { onCreated: (r: MetricRow) => void }): JSX.Element {
  const identity = createIdentity();
  const { display, name } = identity;
  const [dataType, setDataType] = createSignal<MetricDataType>("float");
  const [description, setDescription] = createSignal("");
  const [unit, setUnit] = createSignal("");
  const [precision, setPrecision] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create metric",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim(),
  });

  async function submit() {
    const prec = parsePrecision(precision());
    if (!prec.ok) {
      setFormErr(prec.error);
      return;
    }
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createMetricType({
        name: name().trim(),
        data_type: dataType(),
        label: display().trim() || undefined,
        description: description().trim() || undefined,
        unit: unit().trim() || undefined,
        precision: prec.value,
      });
      await revalidated(metricTypesQuery.key);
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
      <IdentityFields identity={identity} labelPlaceholder="ICMP RTT (avg)" namePlaceholder="icmp-rtt-avg" />
      <FieldRow label="Data type">
        <select class="select select-bordered w-full" value={dataType()} onChange={(e) => setDataType(e.currentTarget.value as MetricDataType)}>
          <For each={METRIC_DATA_TYPES}>{(t) => <option value={t}>{t}</option>}</For>
        </select>
      </FieldRow>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={description()} onInput={(e) => setDescription(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Unit" hint="The display unit of the series (ms, dB, percent).">
        <input class="input input-bordered w-full font-data" value={unit()} placeholder="ms" onInput={(e) => setUnit(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Precision" hint="Decimal places a rendered value keeps.">
        <input class="input input-bordered w-full" inputmode="numeric" value={precision()} placeholder="1" onInput={(e) => setPrecision(e.currentTarget.value)} />
      </FieldRow>
    </form>
  );
}

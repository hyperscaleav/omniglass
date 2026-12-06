import { For, Show, createMemo, createSignal, type JSX } from "solid-js";
import { Dynamic } from "solid-js/web";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import IdentityFields from "../components/IdentityFields";
import BladeField from "../components/BladeField";
import { identityColumn } from "../components/IdentityCell";
import KVStacked from "../components/KVStacked";
import { createIdentity, entityLabel, type Labelled } from "../lib/entities";
import { bindSelectValue } from "../lib/selectvalue";
import { useFormActions } from "../lib/formactions";
import { lifecycleRows } from "../lib/lifecycle";
import { classifierProperties, classifierPropertiesKey } from "../lib/classifier_properties";
import { classifierMetrics, classifierMetricsKey } from "../lib/classifier_metrics";
import ProductContractEditor from "../components/ProductContractEditor";
import CatalogRef from "../components/CatalogRef";
import { CollectedByDriver, ProductUsedBy } from "../components/CatalogUsage";
import ComponentTypeSelect from "../components/ComponentTypeSelect";
import EffectiveRules from "../components/EffectiveRules";
import { Plus, resolveIcon } from "../components/icons";
import {
  type Product,
  type ProductKind,
  PRODUCTS_KEY,
  listProducts,
  createProduct,
  updateProduct,
  deleteProduct,
  resolveProductIcon,
} from "../lib/products";
import { COMPONENT_TYPES_KEY, listComponentTypes, componentTypeByName } from "../lib/component_types";
import { VENDORS_KEY, listVendors } from "../lib/vendors";
import { DRIVERS_KEY, listDrivers } from "../lib/drivers";
import { useMe, can, canFleet } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";

// Products: the product catalog (the model a component is an instance of, e.g.
// "Kestrel VRoom"), on the flat FlatList surface. A product is addressed by
// its kebab name (ADR-0062: the uuid is identity, the name is what an operator
// reads and types); official rows are read-only,
// same as the Types catalog's official rows: the Edit / Delete pair greys. A
// product carries a kind (device/app/service; vm retired, folded into app,
// ADR-0086), a required component_type (the device-class type every product
// is classified under, ADR-0085, picked from the Types tree; also what a
// system slot's typed-slot guard checks, #626), an optional icon override
// (default: the type's icon), and an optional vendor and driver (picked from
// those catalogs).

const PRODUCT_KINDS: ProductKind[] = ["device", "app", "service"];

function officialBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

function kindBadge(kind: string): JSX.Element {
  return <span class="badge badge-ghost badge-sm">{kind}</span>;
}

// refCell prints a reference's name (never the uuid; ADR-0062).
function refCell(handle?: string): JSX.Element {
  return <span class="font-data text-xs text-muted">{handle || "—"}</span>;
}

const columns: FlatColumn<Product>[] = [
  // One identity column, the shared cell: the label leads and the name
  // sits beneath it. A product whose label IS its handle renders it once.
  identityColumn<Product>(),
  { key: "vendor", label: "Vendor", width: "150px", sortVal: (p) => p.vendor ?? "", cell: (p) => refCell(p.vendor) },
  { key: "driver", label: "Driver", width: "150px", sortVal: (p) => p.driver ?? "", cell: (p) => refCell(p.driver) },
  { key: "kind", label: "Kind", width: "110px", sortVal: (p) => p.kind, cell: (p) => kindBadge(p.kind) },
  { key: "official", label: "Origin", width: "100px", sortVal: (p) => String(p.official), cell: (p) => officialBadge(p.official) },
];

export default function Products() {
  const me = useMe();
  const products = useQuery(() => ({ queryKey: PRODUCTS_KEY, queryFn: listProducts }));

  const rows = createMemo(() => products.data ?? []);

  return (
    <FlatList<Product>
      config={{
        entity: { name: "product", plural: "products" },
        rows,
        loading: () => products.isPending,
        error: () => products.error,
        filterKeys: [
          { key: "name", type: "string", hint: "substring", get: (p) => `${entityLabel(p)} ${catalogAddress(p)}`, values: () => [] },
          { key: "kind", type: "string", hint: "exact", get: (p) => p.kind, values: () => PRODUCT_KINDS },
          { key: "vendor", type: "string", hint: "exact", get: (p) => p.vendor ?? "", values: () => [] },
          { key: "official", type: "string", hint: "exact", get: (p) => (p.official ? "official" : "custom"), values: () => ["official", "custom"] },
        ],
        filterPlaceholder: "filter products by name…",
        columns,
        empty: "No products yet.",
        // Address a row by its kebab name: globally unique, and what the API
        // and CLI accept (the write paths resolve either form).
        rowId: (p) => catalogAddress(p),
        rowFind: findCatalogRow,
        blades: { registry: { product: productBlade }, rootKind: "product" },
        create: can(me.data, "product", "create")
          ? { label: "New product", can: () => can(me.data, "product", "create"), body: (ctx) => <CreateProductForm onCreated={ctx.select} /> }
          : undefined,
      }}
    />
  );
}

// productBlade renders an id on the shared blade stack. An official row is
// read-only (the Edit / Delete pair greys); a custom row carries Edit +
// Delete.
export const productBlade: BladeDef = {
  Title: (p) => <ProductBladeTitle id={p.id} />,
  Body: (p) => <ProductBladeBody id={p.id} />,
};

function useProductRow(id: string): () => Product | undefined {
  const products = useQuery(() => ({ queryKey: PRODUCTS_KEY, queryFn: listProducts }));
  return () => findCatalogRow(products.data, id);
}

function ProductBladeTitle(p: { id: string }): JSX.Element {
  const row = useProductRow(p.id);
  return <BladeTitle row={row} fallback={p.id} />;
}

function ProductBladeBody(p: { id: string }): JSX.Element {
  const qc = useQueryClient();
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useProductRow(p.id);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [kind, setKind] = createSignal<ProductKind>("device");
  const [componentType, setComponentType] = createSignal("");
  const [icon, setIcon] = createSignal("");
  const [vendorId, setVendorId] = createSignal("");
  const [driverId, setDriverId] = createSignal("");

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  const seedDrafts = () => {
    const r = row();
    setLabel(r?.label ?? "");
    setKind(r?.kind ?? "device");
    setComponentType(r?.component_type ?? "");
    setIcon(r?.icon ?? "");
    // By uuid, not name (#1434): a vendor or driver the operator's row of the
    // same name shadows stays the one this product names.
    setVendorId(r?.vendor_id ?? "");
    setDriverId(r?.driver_id ?? "");
    setErr(null);
  };

  async function removeProduct() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "product", name: r.name }))) return;
    setErr(null);
    try {
      await deleteProduct(r);
      blades.close();
      await qc.invalidateQueries({ queryKey: PRODUCTS_KEY });
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    try {
      // An emptied picker ("None") and an emptied icon ride as "", the
      // three-state string's clear (#260), never as an omitted field, which the
      // patch reads as "unchanged" and the refetch would revert.
      await updateProduct(r, {
        label: label(),
        kind: kind(),
        // The type rides only when the operator changed it: its picker names a
        // type by name, which a shadowing local type of that name would take
        // over on an unrelated save (#1434).
        component_type: componentType() !== (r.component_type ?? "") ? componentType() : undefined,
        icon: icon(),
        vendor_id: vendorId(),
        driver_id: driverId(),
      });
      await qc.invalidateQueries({ queryKey: PRODUCTS_KEY });
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!row() && !row()!.official && can(me.data, "product", "update"),
    seed: seedDrafts,
    save,
    destructive: () =>
      row() && !row()!.official && can(me.data, "product", "delete")
        ? { label: "Delete", tone: "danger", onClick: removeProduct }
        : undefined,
    locked: () => catalogLock(row(), me.data, "product"),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Product not found.</p>}>
      {(r) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="Origin" value={officialBadge(r().official)} />
            <KVStacked label="Id" value={<span class="font-data text-xs text-muted">{r().id}</span>} />
          </div>
          <BladeField
            bind="label"
            value={() => r().label ?? ""}
            draft={label}
            onInput={setLabel}
          />
          <BladeField label="Kind" read={kindBadge(r().kind)}>
            <select class="select select-bordered w-full" value={kind()} onChange={(e) => setKind(e.currentTarget.value as ProductKind)}>
              <For each={PRODUCT_KINDS}>{(k) => <option value={k}>{k}</option>}</For>
            </select>
          </BladeField>
          <BladeField label="Type" mono value={() => r().component_type} read={<CatalogRef kind="component_type" name={r().component_type} />}>
            <TypeSelect value={componentType()} onChange={setComponentType} />
          </BladeField>
          <BladeField
            label="Icon"
            read={<IconPreview componentType={r().component_type} value={r().icon} />}
          >
            <IconOverrideField componentType={componentType()} value={icon()} onChange={setIcon} />
          </BladeField>
          <BladeField label="Vendor" mono value={() => r().vendor ?? ""} read={r().vendor ? <CatalogRef kind="vendor" name={r().vendor} /> : undefined}>
            <VendorSelect value={vendorId()} onChange={setVendorId} />
          </BladeField>
          <BladeField label="Driver" mono value={() => r().driver ?? ""} read={r().driver ? <CatalogRef kind="driver" name={r().driver} /> : undefined}>
            <DriverSelect value={driverId()} onChange={setDriverId} />
          </BladeField>
          <ProductLifecycle namespace={r().namespace} productId={r().name} />
          <ProductContractEditor namespace={r().namespace} productId={r().name} official={r().official} />
          <ProductContractEditor namespace={r().namespace} productId={r().name} official={r().official} lane="metric" />
          {/* The rules bound to the product (#3257): every component built
              from it evaluates them. A binding here reaches the whole fleet, so
              authoring takes an all-scope product:update. */}
          <EffectiveRules
            entity={{ kind: "product", id: r().name, namespace: r().namespace }}
            names={[r().name, `${r().namespace}/${r().name}`]}
            canEdit={can(me.data, "rule", "read") && canFleet(me.data, "product", "update")}
          />
          <Show when={r().driver}>
            <CollectedByDriver driver={r().driver!} title="Collected by its driver" />
          </Show>
          <ProductUsedBy name={r().name} />
        </div>
      )}
    </Show>
  );
}

// CreateProductForm: the label leads and the kebab name (the
// operator-facing address; the uuid is the database's to mint) derives from it
// until the operator edits it by hand (lib/entities). Kind defaults to device;
// component_type (the device-class type, #614) is required, no default, so
// every product states its class explicitly rather than reading the silent
// default that let a mislabeled cloud service pass as correct forever
// (ADR-0086); vendor, driver, and icon override are optional.
export function CreateProductForm(p: { onCreated: (r: Product) => void }): JSX.Element {
  const qc = useQueryClient();
  const identity = createIdentity();
  const { display, name } = identity;
  const [kind, setKind] = createSignal<ProductKind>("device");
  const [componentType, setComponentType] = createSignal("");
  const [icon, setIcon] = createSignal("");
  const [vendorId, setVendorId] = createSignal("");
  const [driverId, setDriverId] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create product",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || !display().trim() || !componentType(),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createProduct({
        name: name().trim(),
        label: display().trim(),
        kind: kind(),
        component_type: componentType(),
        icon: icon() || undefined,
        vendor_id: vendorId() || undefined,
        driver_id: driverId() || undefined,
      });
      await qc.invalidateQueries({ queryKey: PRODUCTS_KEY });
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
      <IdentityFields identity={identity} labelPlaceholder="Kestrel VRoom" namePlaceholder="kestrel-vroom" />
      <FieldRow label="Kind" hint="What class of thing the product is.">
        <select class="select select-bordered w-full" value={kind()} onChange={(e) => setKind(e.currentTarget.value as ProductKind)}>
          <For each={PRODUCT_KINDS}>{(k) => <option value={k}>{k}</option>}</For>
        </select>
      </FieldRow>
      <FieldRow label="Type" hint="The device-class type this SKU is classified under. Required.">
        <TypeSelect value={componentType()} onChange={setComponentType} />
      </FieldRow>
      <FieldRow label="Icon" hint="A per-SKU override. Leave blank to use the type's icon.">
        <IconOverrideField componentType={componentType()} value={icon()} onChange={setIcon} />
      </FieldRow>
      <FieldRow label="Vendor" hint="Who makes it. Optional.">
        <VendorSelect value={vendorId()} onChange={setVendorId} />
      </FieldRow>
      <FieldRow label="Driver" hint="How its signals are collected. Optional.">
        <DriverSelect value={driverId()} onChange={setDriverId} />
      </FieldRow>
    </form>
  );
}

// VendorSelect: a vendor picker over the vendor catalog, with a "None" option
// (a product need not name a vendor). Stores the vendor's uuid, which names
// exactly one row where builtin and local both hold the name (#1434); the write path
// takes either form.
function VendorSelect(p: { value: string; onChange: (v: string) => void }): JSX.Element {
  const vendors = useQuery(() => ({ queryKey: VENDORS_KEY, queryFn: listVendors }));
  const options = createMemo(() => vendors.data ?? []);
  // The catalog answers on its own schedule and the blade is often on screen
  // first, so the value is bound through the shared binder (lib/selectvalue.ts,
  // #772) rather than a value= prop that would not re-run when the rows land.
  return (
    <select ref={bindSelectValue(() => p.value, options)} class="select select-bordered w-full" onChange={(e) => p.onChange(e.currentTarget.value)}>
      <option value="">None</option>
      <For each={options()}>{(v) => <option value={v.id}>{optionText(v, options())}</option>}</For>
    </select>
  );
}

// optionText is a picker option's words: its label, and its address where
// another row of the catalog shares its name, so builtin/x and local/x read apart.
function optionText(row: Labelled & { namespace: string }, rows: { name: string }[]): string {
  const text = entityLabel(row);
  return rows.filter((r) => r.name === row.name).length > 1 ? `${text} (${row.namespace}/${row.name})` : text;
}

// DriverSelect: a driver picker over the driver catalog, with a "None" option.
// Stores the driver's uuid, as VendorSelect does.
function DriverSelect(p: { value: string; onChange: (v: string) => void }): JSX.Element {
  const drivers = useQuery(() => ({ queryKey: DRIVERS_KEY, queryFn: listDrivers }));
  const options = createMemo(() => drivers.data ?? []);
  return (
    <select ref={bindSelectValue(() => p.value, options)} class="select select-bordered w-full" onChange={(e) => p.onChange(e.currentTarget.value)}>
      <option value="">None</option>
      <For each={options()}>{(d) => <option value={d.id}>{optionText(d, options())}</option>}</For>
    </select>
  );
}

// TypeSelect: the component_type classification picker, over the full seeded
// tree (ComponentTypeSelect), no "None" option since component_type is
// required (#614 makes the classification floor total).
function TypeSelect(p: { value: string; onChange: (v: string) => void }): JSX.Element {
  const types = useQuery(() => ({ queryKey: COMPONENT_TYPES_KEY, queryFn: listComponentTypes }));
  return <ComponentTypeSelect types={types.data ?? []} value={p.value} onChange={p.onChange} />;
}

// IconPreview: the read-mode glyph beside the icon key text, resolved the
// product's way (its own override, else the classified type's icon,
// #614/ADR-0085): "the icon lives on the type, products may override".
function IconPreview(p: { componentType: string; value?: string }): JSX.Element {
  const types = useQuery(() => ({ queryKey: COMPONENT_TYPES_KEY, queryFn: listComponentTypes }));
  const byName = createMemo(() => componentTypeByName(types.data ?? []));
  const resolved = createMemo(() => resolveProductIcon({ icon: p.value, component_type: p.componentType }, byName()));
  return (
    <span class="flex items-center gap-2">
      <span class="flex items-center justify-center rounded-box border border-base-300 p-1.5">
        <Dynamic component={resolveIcon(resolved())} size={14} />
      </span>
      <span class="font-data text-xs text-muted">{p.value || resolved()}</span>
    </span>
  );
}

// IconOverrideField: the edit-mode counterpart, a bare text input (mirrors
// LocationTypes' Icon field). Its placeholder is the classified type's own
// icon, so a blank field visibly reads as "inherit the type's icon", not as
// an unset one; a live glyph preview stays on the read side (IconPreview),
// deliberately not duplicated here, since a wrapping element around the
// input would swallow its own accessible-label association (FieldRow labels
// the FIRST resolved element, and that must be the input itself).
function IconOverrideField(p: { componentType: string; value: string; onChange: (v: string) => void }): JSX.Element {
  const types = useQuery(() => ({ queryKey: COMPONENT_TYPES_KEY, queryFn: listComponentTypes }));
  const byName = createMemo(() => componentTypeByName(types.data ?? []));
  const typeIcon = createMemo(() => resolveProductIcon({ component_type: p.componentType }, byName()));
  return (
    <input
      class="input input-bordered w-full font-data"
      value={p.value}
      placeholder={typeIcon()}
      onInput={(e) => p.onChange(e.currentTarget.value)}
    />
  );
}


// ProductLifecycle is the product's lifecycle group (#2366): the contract defaults
// for the six lifecycle fields, formatted, which every component of the product
// inherits unless it overrides the dates.
function ProductLifecycle(props: { namespace: string; productId: string }): JSX.Element {
  const propsQ = useQuery(() => ({ queryKey: classifierPropertiesKey("product", { namespace: props.namespace, id: props.productId }), queryFn: () => classifierProperties("product", { namespace: props.namespace, id: props.productId }) }));
  const metricsQ = useQuery(() => ({ queryKey: classifierMetricsKey("product", { namespace: props.namespace, id: props.productId }), queryFn: () => classifierMetrics("product", { namespace: props.namespace, id: props.productId }) }));
  const rows = createMemo(() => lifecycleRows(propsQ.data ?? [], metricsQ.data ?? []));
  return (
    <Show when={rows().length > 0}>
      <div data-testid="product-lifecycle" class="rounded-box border border-base-300 p-3 text-sm">
        <div class="mb-1 text-xs font-medium uppercase tracking-wide text-faint">Lifecycle</div>
        <dl class="grid grid-cols-[8rem_1fr] gap-x-3 gap-y-1">
          <For each={rows()}>
            {(row) => (
              <>
                <dt class="text-faint">{row.label}</dt>
                <dd class="font-mono text-xs" data-lifecycle={row.name}>{row.text}</dd>
              </>
            )}
          </For>
        </dl>
      </div>
    </Show>
  );
}

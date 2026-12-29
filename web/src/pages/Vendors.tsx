import { Show, createMemo, createSignal } from "solid-js";
import { changedFields, hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import { identityColumn } from "../components/IdentityCell";
import KVStacked from "../components/KVStacked";
import { VendorUsedBy } from "../components/CatalogUsage";
import BladeField, { EMPTY_VALUE } from "../components/BladeField";
import FieldRow from "../components/FieldRow";
import IdentityFields from "../components/IdentityFields";
import { createIdentity, entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { Plus } from "../components/icons";
import {
  type Vendor,
  type VendorKind,
  vendorsQuery,
  createVendor,
  updateVendor,
  deleteVendor,
} from "../lib/vendors";
import { useMe, can } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";

// Vendors: the vendor catalog (the vendor picker on the product form), on the
// flat FlatList surface. A vendor is addressed by its kebab name (ADR-0062:
// the uuid is identity, the name is what an operator reads and types);
// official rows are read-only, same as the Types catalog's
// official rows: the footer says so in place of Edit / Delete. Each vendor carries a kind
// (manufacturer/integrator/developer).

const VENDOR_KINDS: VendorKind[] = ["manufacturer", "integrator", "developer"];

// safeUrl allows only http(s) hrefs through to a live anchor. Website is
// operator-entered free text; without this check a stored javascript:/data:
// URL would execute on click (stored XSS). A value that fails the check
// still renders, as plain text (see VendorBladeBody), so nothing is silently
// dropped.
const safeUrl = (u?: string): string | undefined => {
  if (!u) return undefined;
  try {
    const p = new URL(u);
    return p.protocol === "http:" || p.protocol === "https:" ? p.toString() : undefined;
  } catch {
    return undefined;
  }
};

function officialBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

function kindBadge(kind: string): JSX.Element {
  return <span class="badge badge-ghost badge-sm">{kind}</span>;
}

const columns: FlatColumn<Vendor>[] = [
  identityColumn<Vendor>(),
  { key: "kind", label: "Kind", width: "130px", sortVal: (m) => m.kind, cell: (m) => kindBadge(m.kind) },
  { key: "icon", label: "Icon", width: "110px", cell: (m) => <span class="font-data text-xs text-muted">{m.icon ?? "—"}</span> },
  { key: "official", label: "Origin", width: "100px", sortVal: (m) => String(m.official), cell: (m) => officialBadge(m.official) },
];

export default function Vendors() {
  const me = useMe();
  const makes = useRead(vendorsQuery);

  const rows = createMemo(() => makes.data ?? []);

  return (
    <FlatList<Vendor>
      config={{
        entity: { name: "vendor", plural: "vendors" },
        rows,
        loading: () => makes.isPending,
        error: () => makes.error,
        filterKeys: [
          { key: "name", type: "string", hint: "substring", get: (m) => `${entityLabel(m)} ${catalogAddress(m)}`, values: () => [] },
          { key: "kind", type: "string", hint: "exact", get: (m) => m.kind, values: () => VENDOR_KINDS },
          { key: "official", type: "string", hint: "exact", get: (m) => (m.official ? "official" : "custom"), values: () => ["official", "custom"] },
        ],
        filterPlaceholder: "filter vendors by name…",
        columns,
        empty: "No vendors yet.",
        // Address a row by its kebab name: globally unique, and what the API
        // and CLI accept (the write paths resolve either form).
        rowId: (m) => catalogAddress(m),
        rowFind: findCatalogRow,
        blades: { registry: { vendor: vendorBlade }, rootKind: "vendor" },
        create: can(me.data, "vendor", "create")
          ? { label: "New vendor", can: () => can(me.data, "vendor", "create"), body: (ctx) => <CreateVendorForm onCreated={ctx.select} /> }
          : undefined,
      }}
    />
  );
}

// vendorBlade renders an id on the shared blade stack. An official row is
// read-only (the footer says so in place of Edit / Delete); a custom row carries Edit +
// Delete.
export const vendorBlade: BladeDef = {
  Title: (p) => <VendorBladeTitle id={p.id} />,
  Body: (p) => <VendorBladeBody id={p.id} />,
};

function useVendorRow(id: string): () => Vendor | undefined {
  const makes = useRead(vendorsQuery);
  return () => findCatalogRow(makes.data, id);
}

function VendorBladeTitle(p: { id: string }): JSX.Element {
  const row = useVendorRow(p.id);
  return <BladeTitle row={row} fallback={p.id} />;
}

function VendorBladeBody(p: { id: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useVendorRow(p.id);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [kind, setKind] = createSignal<VendorKind>("manufacturer");
  const [icon, setIcon] = createSignal("");
  const [supportPhone, setSupportPhone] = createSignal("");
  const [website, setWebsite] = createSignal("");

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  const fieldsOf = (r?: Vendor) => ({
    label: r?.label ?? "",
    kind: r?.kind ?? ("manufacturer" as VendorKind),
    icon: r?.icon ?? "",
    support_phone: r?.support_phone ?? "",
    website: r?.website ?? "",
  });
  // The fields as the form opened, which a save compares with (#4182).
  let opened = fieldsOf();
  const seedDrafts = () => {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setKind(opened.kind);
    setIcon(opened.icon);
    setSupportPhone(opened.support_phone);
    setWebsite(opened.website);
    setErr(null);
  };

  async function removeVendor() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "vendor", name: r.name }))) return;
    setErr(null);
    try {
      await deleteVendor(r);
      blades.close();
      await revalidated(vendorsQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    try {
      const changed = changedFields(opened, {
        label: label(),
        kind: kind(),
        icon: icon(),
        support_phone: supportPhone(),
        website: website(),
      });
      if (hasChanges(changed)) await updateVendor(r, changed);
      await revalidated(vendorsQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!row() && !row()!.official && can(me.data, "vendor", "update"),
    seed: seedDrafts,
    save,
    destructive: () =>
      row() && !row()!.official && can(me.data, "vendor", "delete")
        ? { label: "Delete", tone: "danger", onClick: removeVendor }
        : undefined,
    locked: () => catalogLock(row()),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Vendor not found.</p>}>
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
            <select class="select select-bordered w-full" value={kind()} onChange={(e) => setKind(e.currentTarget.value as VendorKind)}>
              {VENDOR_KINDS.map((k) => <option value={k}>{k}</option>)}
            </select>
          </BladeField>
          <BladeField
            label="Icon"
            mono
            placeholder="boreal-logo"
            value={() => r().icon ?? ""}
            draft={icon}
            onInput={setIcon}
          />
          <BladeField
            label="Support phone"
            placeholder="+1 800 555 0100"
            value={() => r().support_phone ?? ""}
            draft={supportPhone}
            onInput={setSupportPhone}
          />
          <BladeField
            label="Website"
            placeholder="https://example.com"
            value={() => r().website ?? ""}
            draft={website}
            onInput={setWebsite}
            read={
              <Show when={safeUrl(r().website)} fallback={<span>{r().website || EMPTY_VALUE}</span>}>
                {(href) => (
                  <a class="link" href={href()} target="_blank" rel="noreferrer">{r().website}</a>
                )}
              </Show>
            }
          />
          <VendorUsedBy name={r().name} />
        </div>
      )}
    </Show>
  );
}

// CreateVendorForm: type the vendor as it is written on the box and the kebab
// name follows (the uuid is the database's to mint), then set the kind; icon,
// support phone, and website are optional.
export function CreateVendorForm(p: { onCreated: (v: Vendor) => void }): JSX.Element {
  // Label leads and the name follows it, stopping the moment the operator
  // edits the name by hand (lib/entities).
  const identity = createIdentity();
  const { display, name } = identity;
  const [kind, setKind] = createSignal<VendorKind>("manufacturer");
  const [icon, setIcon] = createSignal("");
  const [supportPhone, setSupportPhone] = createSignal("");
  const [website, setWebsite] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create vendor",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || !display().trim(),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createVendor({
        name: name().trim(),
        label: display().trim(),
        kind: kind(),
        icon: icon().trim() || undefined,
        support_phone: supportPhone().trim() || undefined,
        website: website().trim() || undefined,
      });
      await revalidated(vendorsQuery.key);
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
      <IdentityFields identity={identity} labelPlaceholder="Boreal" namePlaceholder="boreal" />
      <FieldRow label="Kind" hint="What role the vendor plays.">
        <select class="select select-bordered w-full" value={kind()} onChange={(e) => setKind(e.currentTarget.value as VendorKind)}>
          {VENDOR_KINDS.map((k) => <option value={k}>{k}</option>)}
        </select>
      </FieldRow>
      <FieldRow label="Icon" hint="A glyph key, e.g. boreal-logo. Optional.">
        <input class="input input-bordered w-full font-data" value={icon()} placeholder="boreal-logo" onInput={(e) => setIcon(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Support phone" hint="Optional.">
        <input class="input input-bordered w-full" value={supportPhone()} placeholder="+1 800 555 0100" onInput={(e) => setSupportPhone(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Website" hint="Optional.">
        <input class="input input-bordered w-full" value={website()} placeholder="https://example.com" onInput={(e) => setWebsite(e.currentTarget.value)} />
      </FieldRow>
    </form>
  );
}

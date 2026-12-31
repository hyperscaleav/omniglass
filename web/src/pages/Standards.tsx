import { For, Show, createMemo, createSignal } from "solid-js";
import { changedFields, hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import { useNavigate } from "../lib/base";
import TemplateNotice from "../components/TemplateNotice";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import ListProblems, { noneWords, type Listed } from "../components/ListProblems";
import IdentityFields from "../components/IdentityFields";
import BladeField from "../components/BladeField";
import { identityColumn } from "../components/IdentityCell";
import KVStacked from "../components/KVStacked";
import CatalogRef from "../components/CatalogRef";
import { StandardUsedBy } from "../components/CatalogUsage";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import ContractEditor from "../components/ContractEditor";
import SlotEditor from "../components/SlotEditor";
import StandardConnections from "../components/StandardConnections";
import StandardRulesPanel from "../components/StandardRulesPanel";
import { Plus } from "../components/icons";
import TemplateCreate, { CreateModeChoice, useTemplateChoice } from "../components/TemplateCreate";
import {
  type Standard,
  standardsQuery,
  createStandard,
  updateStandard,
  deleteStandard,
} from "../lib/standards";
import { useMe, can } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { createIdentity, entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import { whenGone } from "../lib/leave_guard";

// Standards: the catalog of contracts a system is built to ("Meeting room",
// "Huddle space"), on the flat FlatList surface beside Products. A standard is the
// system-side counterpart of a product: it is addressed by its kebab name
// (ADR-0062: the uuid is identity, the name is what an operator reads and
// types), it may be a VARIANT of another standard, and it declares the
// property CONTRACT every conforming system exposes (the ContractEditor on the
// detail). Official rows are read-only, same as the product catalog:
// the footer says so in place of Edit / Delete, and the contract is read-only.
//
// A standard lives here rather than as a Types tab because it is no longer a bare
// classifier catalog row: it carries a contract and its own authorization
// resource (standard:*), exactly like a product.

function officialBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

function refCell(id?: string): JSX.Element {
  return <span class="font-data text-xs text-muted">{id || "—"}</span>;
}

const columns: FlatColumn<Standard>[] = [
  identityColumn<Standard>(),
  { key: "parent", label: "Variant of", width: "180px", sortVal: (s) => s.parent_standard ?? "", cell: (s) => refCell(s.parent_standard) },
  { key: "official", label: "Origin", width: "100px", sortVal: (s) => String(s.official), cell: (s) => officialBadge(s.official) },
];

export default function Standards() {
  const me = useMe();
  const standards = useRead(standardsQuery);

  const rows = createMemo(() => standards.data ?? []);
  // ?open=<name> opens a standard's blade (the list's drawer address): a standard
  // created from a template lands here (#1329), its ?from= carried to the notice.

  return (
    <div class="og-stack flex flex-col">
      <TemplateNotice />
      <FlatList<Standard>
        config={{
          entity: { name: "standard", plural: "standards" },
          rows,
          loading: () => standards.isPending,
          error: () => standards.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (s) => `${entityLabel(s)} ${catalogAddress(s)}`, values: () => [] },
            { key: "parent", type: "string", hint: "exact", get: (s) => s.parent_standard ?? "", values: () => [] },
            { key: "official", type: "string", hint: "exact", get: (s) => (s.official ? "official" : "custom"), values: () => ["official", "custom"] },
          ],
          filterPlaceholder: "filter standards by name…",
          columns,
          empty: "No standards yet.",
          // Address a row by its kebab name: globally unique, and what the API
          // and CLI accept (the write paths resolve either form).
          rowId: (s) => catalogAddress(s),
          rowFind: findCatalogRow,
          blades: { registry: { standard: standardBlade }, rootKind: "standard" },
          create: can(me.data, "standard", "create")
            ? { label: "New standard", can: () => can(me.data, "standard", "create"), body: (ctx) => <CreateStandardBody onCreated={ctx.select} close={ctx.close} /> }
            : undefined,
        }}
      />
    </div>
  );
}

// standardBlade renders an id on the shared blade stack. An official row is
// read-only (the footer says so in place of Edit / Delete); a custom row carries Edit + Delete
// plus a writable contract.
export const standardBlade: BladeDef = {
  Title: (p) => <StandardBladeTitle id={p.id} />,
  Body: (p) => <StandardBladeBody id={p.id} />,
};

function useStandardRow(id: string): () => Standard | undefined {
  const standards = useRead(standardsQuery);
  return () => findCatalogRow(standards.data, id);
}

function StandardBladeTitle(p: { id: string }): JSX.Element {
  const row = useStandardRow(p.id);
  return <BladeTitle row={row} fallback={p.id} />;
}

function StandardBladeBody(p: { id: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useStandardRow(p.id);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [parentId, setParentId] = createSignal("");

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  const fieldsOf = (r?: Standard) => ({ label: r?.label ?? "", parent_standard_id: r?.parent_standard ?? "" });
  // The fields as the form opened, which a save compares with (#4182).
  let opened = fieldsOf();
  const seedDrafts = () => {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setParentId(opened.parent_standard_id);
    setErr(null);
  };

  async function removeStandard() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "standard", name: r.name }))) return;
    setErr(null);
    try {
      await deleteStandard(r);
      blades.close();
      await revalidated(standardsQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    try {
      // "None" is "", which clears the variant on the server (#4183).
      const changed = changedFields(opened, { label: label(), parent_standard_id: parentId() });
      if (hasChanges(changed)) await updateStandard(r, changed);
      await revalidated(standardsQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!row() && !row()!.official && can(me.data, "standard", "update"),
    seed: seedDrafts,
    save,
    destructive: () =>
      row() && !row()!.official && can(me.data, "standard", "delete")
        ? { label: "Delete", tone: "danger", onClick: removeStandard }
        : undefined,
    locked: () => catalogLock(row()),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Standard not found.</p>}>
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
          <BladeField
            label="Variant of"
            mono
            value={() => r().parent_standard ?? ""}
            read={r().parent_standard ? <CatalogRef kind="standard" name={r().parent_standard} /> : undefined}
            hint="A standard this one specializes. Leave empty for a standalone standard."
          >
            <ParentStandardSelect value={parentId()} exclude={r().name} onChange={setParentId} />
          </BladeField>
          <ContractEditor classifier="standard" namespace={r().namespace} id={r().name} official={r().official} />
          <ContractEditor classifier="standard" lane="metric" namespace={r().namespace} id={r().name} official={r().official} />
          <StandardUsedBy name={r().name} label={entityLabel(r())} />
          <SlotEditor namespace={r().namespace} id={r().id} official={r().official} />
          <StandardConnections namespace={r().namespace} id={r().id} official={r().official} />
          <StandardRulesPanel namespace={r().namespace} id={r().name} standardId={r().id} official={r().official} />
        </div>
      )}
    </Show>
  );
}

// CreateStandardBody is the New standard drawer (#1329): from scratch (the form
// below, the default) or from a standard template, the choice offered only to a
// caller who may read templates. Created from a template, the drawer closes and
// the page opens the new standard's blade with the notice (?open=, ?from=).
function CreateStandardBody(p: { onCreated: (s: Standard) => void; close: () => void }): JSX.Element {
  const navigate = useNavigate();
  const choice = useTemplateChoice("template");
  const gone = whenGone();
  return (
    <div class="flex flex-col gap-4">
      <Show when={choice.offered()}>
        <CreateModeChoice mode={choice.mode()} onChange={choice.setMode} />
      </Show>
      <Show when={choice.mode() === "template"} fallback={<CreateStandardForm onCreated={p.onCreated} />}>
        <TemplateCreate onDone={(href) => { if (gone()) return; p.close(); navigate(href); }} />
      </Show>
    </div>
  );
}

// CreateStandardForm: name the standard and let the name (the
// operator-facing address; the uuid is the database's to mint) derive from it;
// the parent standard is optional (a variant of an existing one).
export function CreateStandardForm(p: { onCreated: (s: Standard) => void }): JSX.Element {
  // Label leads and the handle follows it, stopping the moment the
  // operator edits the handle by hand (lib/entities).
  const identity = createIdentity();
  const { display, name } = identity;
  const [parentId, setParentId] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create standard",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || !display().trim(),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createStandard({
        name: name().trim(),
        label: display().trim(),
        parent_standard_id: parentId() || undefined,
      });
      await revalidated(standardsQuery.key);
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
      <IdentityFields identity={identity} labelPlaceholder="Front display" namePlaceholder="front-display" />
      <FieldRow label="Variant of" hint="A standard this one specializes. Optional.">
        <ParentStandardSelect value={parentId()} onChange={setParentId} />
      </FieldRow>
    </form>
  );
}

// ParentStandardSelect: the variant-parent picker over the standard catalog, with
// a "None" option. `exclude` drops the standard being edited, so a row cannot be
// made a variant of itself.
function ParentStandardSelect(p: { value: string; exclude?: string; onChange: (v: string) => void }): JSX.Element {
  const standards = useRead(standardsQuery);
  const options = createMemo(() =>
    (standards.data ?? []).filter((s) => s.name !== p.exclude),
  );
  const lists = (): Listed[] => [["standards", standards]];
  // Bound through the shared binder, not value=: the catalog can answer after
  // the edit face is on screen, and a <select> keeps no value it has no option
  // for (lib/selectvalue.ts, #772).
  return (
    <>
      <select ref={bindSelectValue(() => p.value, options)} class="select select-bordered w-full" aria-label="Variant of" onChange={(e) => p.onChange(e.currentTarget.value)}>
        <option value="">{noneWords(lists(), "None")}</option>
        <For each={options()}>{(s) => <option value={s.name}>{s.label}</option>}</For>
      </select>
      <ListProblems reads={lists()} />
    </>
  );
}

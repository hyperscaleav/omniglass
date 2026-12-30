import { createIdentity, entityLabel } from "../lib/entities";
import { changedFields, hasChanges } from "../lib/changes";
import Page from "../components/Page";
import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeField from "../components/BladeField";
import { identityColumn } from "../components/IdentityCell";
import BladeTitle from "../components/BladeTitle";
import TreeSelect from "../components/TreeSelect";
import LocationSelect from "../components/LocationSelect";
import KVStacked from "../components/KVStacked";
import FieldRow from "../components/FieldRow";
import { useFormActions } from "../lib/formactions";
import { Plus } from "../components/icons";
import { type TreeNode } from "../lib/treeselect";
import {
  type Variable,
  type OwnerKind,
  type ValueType,
  VALUE_TYPES,
  variablesQuery,
  createVariable,
  updateVariable,
  deleteVariable,
  displayValue,
  parseInput,
  valueError,
} from "../lib/variables";
import { systemsQuery } from "../lib/systems";
import { componentsQuery } from "../lib/components";
import { useMe, can, canFleet, canAtPlatform, platformTierGap, platformAuthorityHint } from "../lib/auth";
import { describeError } from "../lib/format";
import { entityNameError } from "../lib/names";
import { createFieldFocus, type FormProblem } from "../lib/form_problems";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";

// Variables: the macro directory on the FlatList surface. A variable is a typed,
// plaintext free value owned at one scope (platform, or a location / system /
// component) and resolved down the cascade; this page lists them
// (create, inspect, edit, delete), holding what the caller may read. A variable reaches a component by being sourced
// into a field; this directory manages the cells themselves.

const OWNER_KINDS: OwnerKind[] = ["platform", "location", "system", "component"];

function ownerLabel(v: Variable): string {
  if (v.owner_kind === "platform") return "Platform";
  const tier = v.owner_kind.charAt(0).toUpperCase() + v.owner_kind.slice(1);
  return v.owner_name ? `${tier}: ${v.owner_name}` : tier;
}

const columns: FlatColumn<Variable>[] = [
  identityColumn<Variable>(),
  { key: "type", label: "Type", width: "120px", sortVal: (v) => v.value_type, cell: (v) => <span class="badge badge-ghost badge-sm">{v.value_type}</span> },
  { key: "owner", label: "Scope", width: "220px", sortVal: (v) => v.owner_kind, cell: (v) => <span class="text-base-content/70">{ownerLabel(v)}</span> },
  { key: "value", label: "Value", cell: (v) => <span class="font-data text-xs text-muted">{displayValue(v.value)}</span> },
];

export default function Variables() {
  const me = useMe();
  const variables = useRead(variablesQuery);

  // Rendered in the order ListVariables serves (`order by label nulls last, name`,
  // #613, #757).
  const rows = createMemo(() => variables.data ?? []);

  return (
    <Page route="/variables">
      <FlatList<Variable>
        config={{
          entity: { name: "variable", plural: "variables" },
          rows,
          loading: () => variables.isPending,
          error: () => variables.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (v) => `${entityLabel(v)} ${v.name} ${v.value_type}`, values: () => [] },
            { key: "scope", type: "string", hint: "exact", get: (v) => v.owner_kind, values: (rs) => [...new Set(rs.map((r) => r.owner_kind))].sort() },
            { key: "type", type: "string", hint: "exact", get: (v) => v.value_type, values: (rs) => [...new Set(rs.map((r) => r.value_type))].sort() },
          ],
          filterPlaceholder: "filter variables by name, type, scope…",
          columns,
          // The list holds only what the caller may read (#4228).
          empty: canFleet(me.data, "variable", "read") ? "No variables yet." : "No variables you can see.",
          rowId: (v) => v.id,
          rowLabel: entityLabel,
          blades: { registry: { variable: variableBlade }, rootKind: "variable" },
          create: can(me.data, "variable", "create")
            ? { label: "New variable", can: () => can(me.data, "variable", "create"), body: (ctx) => <CreateVariableForm onCreated={ctx.select} /> }
            : undefined,
        }}
      />
    </Page>
  );
}

// variableBlade renders a variable on the shared blade stack. The footer carries
// Edit (value edit) for variable:update and Delete for variable:delete.
export const variableBlade: BladeDef = {
  Title: (p) => <VariableBladeTitle id={p.id} />,
  Body: (p) => <VariableBladeBody id={p.id} />,
};

function useVariableById(id: string): () => Variable | undefined {
  const variables = useRead(variablesQuery);
  return () => (variables.data ?? []).find((v) => v.id === id);
}

// The heading is the label, falling back to the name in the data face, through
// the one blade-heading primitive. It was a bare span until the entity gained a
// label (#613), which is the moment #581 said to switch.
function VariableBladeTitle(p: { id: string }): JSX.Element {
  const row = useVariableById(p.id);
  return <BladeTitle row={row} fallback="variable" />;
}

function VariableBladeBody(p: { id: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const variable = useVariableById(p.id);
  const [err, setErr] = createSignal<string | null>(null);
  const [input, setInput] = createSignal("");
  const [label, setLabel] = createSignal("");

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  // The fields as the form opened, which a save compares with (#4182).
  let opened = { value: "", label: "" };
  const seedDrafts = () => {
    // The RAW column, never entityLabel: seeding the editor with the fallback
    // would turn "no label" into a label the operator never typed.
    opened = { value: displayValue(variable()?.value), label: variable()?.label ?? "" };
    setInput(opened.value);
    setLabel(opened.label);
    setErr(null);
  };

  async function removeVariable() {
    const v = variable();
    if (!v) return;
    if (!(await confirmDelete({ kind: "variable", name: `${v.name} (${ownerLabel(v)})` }))) return;
    setErr(null);
    try {
      await deleteVariable(v.id);
      blades.close();
      await revalidated(variablesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const v = variable();
    if (!v) return;
    setErr(null);
    const changed = changedFields(opened, { value: input(), label: label() });
    const body: { value?: unknown; label?: string } = {};
    if (changed.label !== undefined) body.label = changed.label;
    if (changed.value !== undefined) {
      // Thrown with the words as its detail, which the footer shows (#4240).
      const bad = valueError(v.value_type as ValueType, changed.value);
      if (bad) throw Object.assign(new Error(bad), { detail: bad });
      body.value = parseInput(v.value_type as ValueType, changed.value);
    }
    try {
      if (hasChanges(body)) await updateVariable(v.id, body);
      await revalidated(variablesQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  // A variable at the platform tier is install-wide, so the server gates its write
  // on platform:<action> on top of variable:<action>. The footer gates on the same
  // pair, so an operator never earns a 403 from a control the blade offered; below
  // the tier the resource permission alone still decides.
  const mayWrite = (action: string) => {
    const v = variable();
    if (!v) return false;
    return v.owner_kind === "platform" ? canAtPlatform(me.data, "variable", action) : can(me.data, "variable", action);
  };
  // Holding the resource half without the tier half is the one state worth
  // explaining: the actions are gone and nothing else on the blade says why.
  const tierGap = () => (variable()?.owner_kind === "platform" ? platformTierGap(me.data, "variable", ["update", "delete"]) : []);

  edit.bind({
    editable: () => mayWrite("update"),
    seed: seedDrafts,
    save,
    destructive: () => (mayWrite("delete") ? { label: "Delete", tone: "danger", onClick: removeVariable } : undefined),
  });

  return (
    <Show when={variable()} fallback={<p class="text-sm text-faint">Variable not found.</p>}>
      {(v) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <Show when={tierGap().length > 0}>
            <div role="status" class="alert alert-info alert-soft text-sm">
              <span>{platformAuthorityHint("A variable", tierGap())}</span>
            </div>
          </Show>
          <BladeField bind="label" value={() => v().label ?? ""} draft={label} onInput={setLabel} />
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked label="Type" value={<span class="badge badge-ghost badge-sm">{v().value_type}</span>} />
            <KVStacked label="Scope" value={<span>{ownerLabel(v())}</span>} />
          </div>
          <BladeField label="Value" read={<ValueDisplay valueType={v().value_type} value={v().value} />}>
            <ValueInput valueType={v().value_type as ValueType} value={input()} onInput={setInput} />
          </BladeField>
        </div>
      )}
    </Show>
  );
}

// ValueDisplay renders a resolved value read-only: a code block for a json value,
// an inline monospace value otherwise. The plain case is a bare value and not a
// bordered box, because it is rendered as a fact (ADR-0078): a box that refuses
// typing reads as broken rather than as read-only. Json keeps its code block,
// which is a code block and not a control.
export function ValueDisplay(p: { valueType: string; value: unknown }): JSX.Element {
  return (
    <Show
      when={p.valueType === "json"}
      fallback={<span class="font-data wrap-break-word">{displayValue(p.value)}</span>}
    >
      <pre class="overflow-x-auto rounded-box border border-base-300 bg-base-200 p-3 font-data text-xs">{JSON.stringify(p.value, null, 2)}</pre>
    </Show>
  );
}

// ValueInput is the type-aware editor: a checkbox toggle for bool, a textarea for
// json, a number input for int/float, a text input for string. Exported so the
// effective-fields panel reuses the same control. The optional `class` rides on
// the rendered control so a caller
// can enrol it as a daisyUI `join-item` (KVRow does this).
export function ValueInput(p: { valueType: ValueType; value: string; onInput: (v: string) => void; class?: string; placeholder?: string }): JSX.Element {
  return (
    <Show when={p.valueType !== "bool"} fallback={
      <label class={["flex items-center gap-2", p.class].filter(Boolean).join(" ")}>
        <input type="checkbox" class="toggle toggle-sm" checked={p.value === "true"} onChange={(e) => p.onInput(e.currentTarget.checked ? "true" : "false")} />
        <span class="font-data text-sm">{p.value === "true" ? "true" : "false"}</span>
      </label>
    }>
      <Show when={p.valueType === "json"} fallback={
        <input
          class={["input input-bordered w-full font-data", p.class].filter(Boolean).join(" ")}
          type={p.valueType === "int" || p.valueType === "float" ? "number" : "text"}
          value={p.value}
          placeholder={p.placeholder}
          onInput={(e) => p.onInput(e.currentTarget.value)}
        />
      }>
        <textarea class={["textarea textarea-bordered w-full font-data text-sm", p.class].filter(Boolean).join(" ")} rows={4} value={p.value} placeholder={p.placeholder} onInput={(e) => p.onInput(e.currentTarget.value)} />
      </Show>
    </Show>
  );
}

// CreateVariableForm: name the key, pick a value type and an owner scope, then
// enter the value. The value is parsed to its type client-side and validated
// again server-side.
function CreateVariableForm(p: { onCreated: (v: Variable) => void }): JSX.Element {
  const me = useMe();
  const systems = useRead(systemsQuery);
  const components = useRead(componentsQuery);

  // The operator types the label and the cascade name follows it, until they
  // take the name over by hand (createIdentity, the catalog-page affordance).
  const { display, setDisplay, name, setName, nameDerived } = createIdentity();
  const [valueType, setValueType] = createSignal<ValueType>("string");
  const [ownerKind, setOwnerKind] = createSignal<OwnerKind>("platform");
  const [owner, setOwner] = createSignal("");
  const [value, setValue] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  // The Scope select offers only the tiers this user may actually write at.
  // The platform tier is install-wide, gated server-side on platform:create on top
  // of variable:create, so offering it to a caller holding only the resource half
  // would be offering a control the server refuses.
  const tierGap = () => platformTierGap(me.data, "variable", ["create"]);
  const ownerKinds = createMemo(() => (tierGap().length > 0 ? OWNER_KINDS.filter((k) => k !== "platform") : OWNER_KINDS));
  // Keep the choice inside the offered set: /auth/me may resolve after the form
  // mounts, and the default ("platform") is exactly the one that can fall away.
  createEffect(
    () => (ownerKinds().includes(ownerKind()) ? undefined : ownerKinds()[0]),
    (kind) => {
      if (kind !== undefined) setOwnerKind(kind);
    },
  );

  // Keyed on uuid, not name (#627): two same-named owners in different
  // placement buckets are legal, and flattenTree keys its id set and children
  // map on TreeNode.id, so a name-keyed picker rendered duplicates as
  // identical, value-indistinguishable options. The posted owner is a uuid,
  // which resolveVariableOwner accepts (ADR-0062, uuid-or-name dual accept).
  const ownerTree = createMemo<TreeNode[]>(() => {
    switch (ownerKind()) {
      case "system": return (systems.data ?? []).map((s) => ({ id: s.id, value: s.id, label: entityLabel(s), parentId: s.parent_id }));
      case "component": return (components.data ?? []).map((c) => ({ id: c.id, value: c.id, label: entityLabel(c), parentId: c.parent_id }));
      default: return [];
    }
  });

  const actions = useFormActions();
  const focus = createFieldFocus();
  // What the server would refuse, found before anything is sent (#3903).
  const problems = createMemo<FormProblem[]>(() => {
    const out: FormProblem[] = [];
    const badName = entityNameError(name().trim());
    if (badName) out.push({ key: "name", label: "Name", message: badName });
    const badValue = valueError(valueType(), value());
    if (badValue) out.push({ key: "value", label: "Value", message: badValue });
    return out;
  });
  const shown = (key: string) => (actions.attempted() ? problems().find((x) => x.key === key)?.message : undefined);
  actions.bind({
    problems,
    problemsAction: "create the variable",
    focusField: (k) => focus.focus(k),
    submitLabel: "Create variable",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || (ownerKind() !== "platform" && !owner()),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createVariable({
        name: name().trim(),
        label: display().trim(),
        value_type: valueType(),
        owner_kind: ownerKind(),
        owner: ownerKind() === "platform" ? undefined : owner() || undefined,
        value: parseInput(valueType(), value()),
      });
      await revalidated(variablesQuery.key);
      p.onCreated(created);
    } catch (er) {
      setFormErr(describeError(er));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); actions.trigger(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>
      <FieldRow bind="label" hint="What an operator reads in lists. Optional: a variable with none reads as its name.">
        <input class="input input-bordered w-full" value={display()} placeholder="Poll Interval" onInput={(e) => setDisplay(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow bind="name" error={shown("name")} rootRef={focus.register("name")} hint={nameDerived() ? "Derived from the label. Edit to set your own." : "What the cascade resolves by; unique per owner."}>
        <input class="input input-bordered w-full font-data" value={name()} placeholder="poll-interval" onInput={(e) => setName(e.currentTarget.value)} />
      </FieldRow>
      <div class="grid grid-cols-2 gap-3">
        <FieldRow label="Type">
          <select class="select select-bordered w-full" value={valueType()} onChange={(e) => { setValueType(e.currentTarget.value as ValueType); setValue(""); }}>
            <For each={VALUE_TYPES}>{(t) => <option value={t}>{t}</option>}</For>
          </select>
        </FieldRow>
        <FieldRow
          label="Scope"
          info="The fleet scope this variable attaches to. It cascades down onto the components below it: platform, or a location, system, or component."
          docHref="https://docs.omniglass.hyperscaleav.com/concepts/values/variables/"
          hint={tierGap().length > 0 ? platformAuthorityHint("A variable", tierGap()) : undefined}
        >
          <select class="select select-bordered w-full" value={ownerKind()} onChange={(e) => { setOwnerKind(e.currentTarget.value as OwnerKind); setOwner(""); }}>
            <For each={ownerKinds()}>{(k) => <option value={k}>{k.charAt(0).toUpperCase() + k.slice(1)}</option>}</For>
          </select>
        </FieldRow>
      </div>
      {/* One FieldRow per control: FieldRow aims its label at the control it
          mounted with, so swapping the picker inside one row would leave the
          label pointing at a control that left the page. */}
      <Show when={ownerKind() === "location"}>
        <FieldRow label="Location">
          <LocationSelect value={owner()} onChange={setOwner} rootLabel="Choose…" />
        </FieldRow>
      </Show>
      <Show when={ownerKind() !== "platform" && ownerKind() !== "location"}>
        <FieldRow label={ownerKind().charAt(0).toUpperCase() + ownerKind().slice(1)}>
          <TreeSelect items={ownerTree()} value={owner()} onChange={setOwner} rootLabel="Choose…" />
        </FieldRow>
      </Show>
      <FieldRow label="Value" error={shown("value")} rootRef={focus.register("value")} hint={valueType() === "json" ? "A JSON object, array, or scalar." : valueType() === "bool" ? "true or false." : undefined}>
        <ValueInput valueType={valueType()} value={value()} onInput={setValue} />
      </FieldRow>
    </form>
  );
}

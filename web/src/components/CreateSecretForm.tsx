import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import { createIdentity, entityLabel } from "../lib/entities";
import TreeSelect from "./TreeSelect";
import LocationSelect from "./LocationSelect";
import FieldRow from "./FieldRow";
import { useFormActions } from "../lib/formactions";
import { Plus } from "./icons";
import { type TreeNode } from "../lib/treeselect";
import { type Secret, type OwnerKind, secretsQuery, createSecret } from "../lib/secrets";
import { secretTypesQuery } from "../lib/secret_types";
import { componentsQuery } from "../lib/components";
import { useMe, platformTierGap, platformAuthorityHint } from "../lib/auth";
import { describeError } from "../lib/format";
import { entityNameError } from "../lib/names";
import { createFieldFocus, type FormProblem } from "../lib/form_problems";
import { bindSelectValue } from "../lib/selectvalue";

const OWNER_KINDS: OwnerKind[] = ["platform", "location", "component"];

// CreateSecretForm: pick a type and a scope, then fill the type's operator
// fields. Shared by the secrets directory and omnibot's credential field
// (#1167), which hands omnibot only the new secret's name. Secret fields use a password input; the values are sealed server-side.
export default function CreateSecretForm(p: { onCreated: (s: Secret) => void; type?: string; label?: string }): JSX.Element {
  const me = useMe();
  const types = useRead(secretTypesQuery);
  const components = useRead(componentsQuery);

  // The operator types the label and the cascade name follows it, until they
  // take the name over by hand (createIdentity, the catalog-page affordance).
  const { display, setDisplay, name, setName, nameDerived } = createIdentity();
  // A caller that knows the kind it needs (a driver input of the add-a-component
  // flow, #2460) presets the type, and the label the operator typed in its picker.
  if (p.label) setDisplay(p.label);
  const [typeId, setTypeId] = createSignal(p.type ?? "");
  const [ownerKind, setOwnerKind] = createSignal<OwnerKind>("platform");
  const [owner, setOwner] = createSignal("");
  const [fields, setFields] = createSignal<Record<string, string>>({});
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  // The Scope select offers only the tiers this user may actually write at.
  // The platform tier is install-wide, gated server-side on platform:create on top
  // of secret:create, so offering it to a caller holding only the resource half
  // would be offering a control the server refuses.
  const tierGap = () => platformTierGap(me.data, "secret", ["create"]);
  const ownerKinds = createMemo(() => (tierGap().length > 0 ? OWNER_KINDS.filter((k) => k !== "platform") : OWNER_KINDS));
  // Keep the choice inside the offered set: /auth/me may resolve after the form
  // mounts, and the default ("platform") is exactly the one that can fall away.
  createEffect(
    () => (ownerKinds().includes(ownerKind()) ? undefined : ownerKinds()[0]),
    (fallback) => {
      if (fallback !== undefined) setOwnerKind(fallback);
    },
  );

  // typeId holds the name (ADR-0062: the name is the address the API resolves).
  const shape = createMemo(() => (types.data ?? []).find((t) => t.name === typeId()));
  // The fields the operator fills (lifecycle-origin fields are set by the secret's
  // own machinery, never at creation).
  const operatorFields = createMemo(() => (shape()?.fields ?? []).filter((f) => f.origin !== "lifecycle"));
  // The owner picker is a tree: a location owner is picked with LocationSelect,
  // and components nest by parent_id in the shared TreeSelect, so the dropdown
  // indents each candidate to its tier. Keyed on uuid, not name
  // (#627): two same-named owners in different placement buckets are legal,
  // and flattenTree keys its id set and children map on TreeNode.id, so a
  // name-keyed picker rendered duplicates as identical, value-indistinguishable
  // options. The posted owner is a uuid, which resolveSecretOwner accepts
  // (ADR-0062, uuid-or-name dual accept).
  const ownerTree = createMemo<TreeNode[]>(() => {
    switch (ownerKind()) {
      case "component": return (components.data ?? []).map((c) => ({ id: c.id, value: c.id, label: entityLabel(c), parentId: c.parent_id }));
      default: return [];
    }
  });

  const actions = useFormActions();
  const focus = createFieldFocus();
  // What the server would refuse, found before anything is sent (#3903). A field
  // the operator never filled is the server's "missing field".
  const problems = createMemo<FormProblem[]>(() => {
    const out: FormProblem[] = [];
    const badName = entityNameError(name().trim());
    if (badName) out.push({ key: "name", label: "Name", message: badName });
    for (const f of operatorFields()) {
      if (fields()[f.name] === undefined) out.push({ key: `field:${f.name}`, label: f.name, message: `Type the ${f.name.replaceAll("_", " ")}.` });
    }
    return out;
  });
  const shown = (key: string) => (actions.attempted() ? problems().find((x) => x.key === key)?.message : undefined);
  actions.bind({
    problems,
    problemsAction: "create the secret",
    focusField: (k) => focus.focus(k),
    submitLabel: "Create secret",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !typeId() || !name().trim() || (ownerKind() !== "platform" && !owner()),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createSecret({
        name: name().trim(),
        label: display().trim(),
        secret_type: typeId(),
        owner_kind: ownerKind(),
        owner: ownerKind() === "platform" ? undefined : owner() || undefined,
        fields: fields(),
      });
      await revalidated(secretsQuery.key);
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
      <FieldRow bind="label" hint="What an operator reads in lists. Optional: a secret with none reads as its name.">
        <input class="input input-bordered w-full" value={display()} placeholder="Polling community" onInput={(e) => setDisplay(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow bind="name" error={shown("name")} rootRef={focus.register("name")} hint={nameDerived() ? "Derived from the label. Edit to set your own." : "What the cascade resolves by; unique per owner."}>
        <input class="input input-bordered w-full font-data" value={name()} placeholder="poll-community" onInput={(e) => setName(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Type" read={[["secret types", types]]}>
        <select ref={bindSelectValue(typeId, () => types.data)} class="select select-bordered w-full" onChange={(e) => { setTypeId(e.currentTarget.value); setFields({}); }}>
          <option value="" disabled>Choose a type…</option>
          <For each={types.data}>{(t) => <option value={t.name}>{t.label}</option>}</For>
        </select>
        <Show when={typeId()}>
          <span class="font-data text-xs text-faint" data-testid="type-name">{typeId()}</span>
        </Show>
      </FieldRow>
      <div class="grid grid-cols-2 gap-3">
        <FieldRow
          label="Scope"
          info="The fleet scope this secret attaches to. It cascades down onto the components below it: platform, or a location or component (a secret has no system band, ADR-0052)."
          docHref="https://docs.omniglass.hyperscaleav.com/concepts/values/variables/"
          hint={tierGap().length > 0 ? platformAuthorityHint("A secret", tierGap()) : undefined}
        >
          <select class="select select-bordered w-full" value={ownerKind()} onChange={(e) => { setOwnerKind(e.currentTarget.value as OwnerKind); setOwner(""); }}>
            <For each={ownerKinds()}>{(k) => <option value={k}>{k.charAt(0).toUpperCase() + k.slice(1)}</option>}</For>
          </select>
        </FieldRow>
        {/* One FieldRow per control: FieldRow aims its label at the control it
            mounted with, so swapping the picker inside one row would leave the
            label pointing at a control that left the page. */}
        <Show when={ownerKind() === "location"}>
          <FieldRow label="Location">
            <LocationSelect value={owner()} onChange={setOwner} rootLabel="Choose…" />
          </FieldRow>
        </Show>
        <Show when={ownerKind() !== "platform" && ownerKind() !== "location"}>
          <FieldRow label={ownerKind().charAt(0).toUpperCase() + ownerKind().slice(1)} read={[["components", components]]}>
            <TreeSelect items={ownerTree()} value={owner()} onChange={setOwner} rootLabel="Choose…" />
          </FieldRow>
        </Show>
      </div>
      <Show when={shape()}>
        <div class="flex flex-col gap-3 border-t border-base-300 pt-3">
          <span class="eyebrow">Fields</span>
          <For each={operatorFields()}>
            {(f) => (
              <FieldRow label={f.name} error={shown(`field:${f.name}`)} rootRef={focus.register(`field:${f.name}`)} hint={f.secret ? "Encrypted at rest." : undefined}>
                <input
                  class="input input-bordered w-full font-data"
                  type={f.secret ? "password" : "text"}
                  value={fields()[f.name] ?? ""}
                  onInput={(e) => setFields({ ...fields(), [f.name]: e.currentTarget.value })}
                />
              </FieldRow>
            )}
          </For>
        </div>
      </Show>
    </form>
  );
}

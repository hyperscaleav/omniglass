import { For, Show, createEffect, createSignal } from "solid-js";
import { changedFields, hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { useRead, revalidated } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import IdentityFields from "../components/IdentityFields";
import BladeField from "../components/BladeField";
import { identityColumn } from "../components/IdentityCell";
import KVStacked from "../components/KVStacked";
import CatalogRef from "../components/CatalogRef";
import { useFormActions } from "../lib/formactions";
import ContractEditor from "../components/ContractEditor";
import { Plus } from "../components/icons";
import {
  type LocationType,
  type UpdateLocationType,
  locationTypesQuery,
  ROOT_PLACEMENT,
  createLocationType,
  updateLocationType,
  deleteLocationType,
  restoreLocationType,
} from "../lib/location_types";
import { useMe, can } from "../lib/auth";
import { nameStemError } from "../lib/validate";
import { catalogLock, catalogOrigin } from "../lib/catalog";
import { createIdentity, entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { confirmAction } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";

// Location types (Catalog > Locations): the location classifier catalog (campus, building, floor, room,
// and your own) on the FlatList surface. The shipped rows are OFFICIAL and the
// platform owns them (#703), which is what lets a release withdraw a value it
// once shipped; editing one is still allowed and FORKS it (#655, ADR-0095), so
// origin reads three ways here exactly as it does on component types, and the
// blade's destructive slot offers Restore instead of Delete on a forked row. A
// row an operator created is theirs outright (create, edit, delete, gated
// location_type:*). A row's detail carries the location type's declared-property
// contract on the shared ContractEditor.
//
// This page names ONE catalog on purpose. Its former home, the tabbed Types
// page, fetched the secret_type catalog jointly and threw if either fetch
// failed, so a plain viewer (no secret:read) lost this page too (#598). The
// secret catalog now lives on its own read-only page (SecretTypes.tsx).
//
// The other two shape-definers are catalog entities of their own, each with its
// own page and contract editor: a system's shape is the STANDARD it conforms to
// (Standards), and a component's is the product it is an instance of (Products).

// Origin is three-state on a fork-adopting catalog: a row this release ships, a
// row the operator made, or a shipped row the operator has overridden. The third
// is the one that has to read unambiguously, because it is the only state where
// what an operator sees is not what the release ships.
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

// How the platform names locations of this type, in the operator's words. Absent
// is the opt-out and the state every shipped type is in (ADR-0103).
//
// The NAMES in the sentence are the server's `examples`, the first two the rule
// actually mints. Nothing here knows that a counted name is "<stem>-<n>" or that
// a suppressed first carries no number: this composes a sentence around two
// strings it was given. That is the #695 / #702 rule applied to a rule rather
// than to a row, and it is what stops the console promising a name no create
// produces. The fallback covers a rule from a server too old to send them, which
// says less rather than something possibly wrong.
function namingSummary(r: LocationType): string {
  const rule = r.name_rule;
  if (!rule) return "You name every location of this type.";
  const [first, second] = rule.examples ?? [];
  if (!first || !second) return "The platform names locations of this type.";
  return `Named ${first}, then ${second}, within their parent.`;
}

// Identity (the label above the name, ADR-0062: the name is the
// operator-facing address; the uuid stays in the blade), the icon glyph, origin.
const columns: FlatColumn<LocationType>[] = [
  identityColumn<LocationType>(),
  { key: "icon", label: "Icon", width: "110px", cell: (r) => <span class="font-data text-xs text-muted">{r.icon ?? "\u2014"}</span> },
  { key: "official", label: "Origin", width: "110px", sortVal: (r) => catalogOrigin(r), cell: (r) => originBadge(r) },
];

export default function LocationTypes() {
  const me = useMe();
  const types = useRead(locationTypesQuery);

  // The server's order: by label, unlabelled last, then name (ListLocationTypes).
  const rows = () => types.data ?? [];

  const canCreate = () => can(me.data, "location_type", "create");

  return (
    <FlatList<LocationType>
      config={{
        entity: { name: "location type", plural: "location types" },
        rows,
        loading: () => types.isPending,
        error: () => types.error,
        filterKeys: [
          { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
          { key: "official", type: "string", hint: "exact", get: (r) => catalogOrigin(r), values: () => ["shipped", "yours", "overridden"] },
        ],
        filterPlaceholder: "filter location types by name…",
        columns,
        empty: "No location types.",
        rowId: (r) => catalogAddress(r),
        rowFind: findCatalogRow,
        blades: { registry: { location_type: locationTypeBlade }, rootKind: "location_type" },
        create: canCreate()
          ? { label: "New location type", can: canCreate, body: (ctx) => <CreateLocationTypeForm onCreated={ctx.select} /> }
          : undefined,
      }}
    />
  );
}

// locationTypeBlade renders one catalog row on the shared blade stack. A
// shipped row is editable (the edit forks it) and carries Restore once forked; a
// custom row carries Edit + Delete.
export const locationTypeBlade: BladeDef = {
  Title: (p) => <LocationTypeBladeTitle id={p.id} />,
  Body: (p) => <LocationTypeBladeBody id={p.id} />,
};

// The blade id is the name (unique within the catalog); the row is looked up
// from the cached catalog query.
function useLocationTypeRow(id: string): () => LocationType | undefined {
  const types = useRead(locationTypesQuery);
  return () => findCatalogRow(types.data, id);
}

function LocationTypeBladeTitle(p: { id: string }): JSX.Element {
  const row = useLocationTypeRow(p.id);
  return <BladeTitle row={row} fallback={p.id} />;
}

function LocationTypeBladeBody(p: { id: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useLocationTypeRow(p.id);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [icon, setIcon] = createSignal("");
  const allTypes = useRead(locationTypesQuery);
  const typeOptions = () => allTypes.data ?? [];
  // An allowed parent is stored as a type NAME (or the root sentinel), and the
  // badge reads its label. A name with no row behind it (a type deleted out from
  // under the constraint) shows the name itself rather than a blank badge.
  const parentTypeLabel = (name: string) => {
    if (name === ROOT_PLACEMENT) return "Root";
    const row = typeOptions().find((t) => t.name === name);
    return row ? entityLabel(row) : name;
  };
  const [allowedParents, setAllowedParents] = createSignal<string[]>([]);
  // The name rule's three drafts. `naming` is the opt-in itself: a rule's
  // PRESENCE is what says this type generates (ADR-0102 keeps no boolean beside
  // it), so the checkbox is the rule's existence rather than a fourth field.
  const [naming, setNaming] = createSignal(false);
  const [ruleStem, setRuleStem] = createSignal("");
  const [bareFirst, setBareFirst] = createSignal(false);
  const stemErr = () => (naming() ? nameStemError(ruleStem().trim()) : null);

  // Every draft this blade edits, seeded from the row. Entering edit is one
  // caller; RESTORE is the other, because it replaces the row underneath an open
  // editor and the drafts would otherwise still hold the values the operator
  // just discarded. That was invisible while the blade's fields were a display
  // name and an icon, which restore rarely changes; it is not invisible with the
  // naming rule in the same form, where a stale draft means the next Save
  // re-forks the row with the rule Restore had just taken away.
  //
  // Both callers now come through the edit slot (#741): it runs this on the way
  // into edit, and `restoreType` asks for it again with `reseed`, so the two
  // triggers of one concept are named in one place instead of being a local
  // effect here and a remembered call there.
  const fieldsOf = (r?: LocationType) => ({
    label: r?.label ?? "",
    icon: r?.icon ?? "",
    allowed_parent_types: r?.allowed_parent_types ?? [],
    name_rule: r?.name_rule ? { stem: r.name_rule.stem ?? "", bare_first: !!r.name_rule.bare_first } : null,
  });
  // The fields as the form opened, which a save compares with (#4182).
  let opened = fieldsOf();
  function seedDrafts() {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setIcon(opened.icon);
    setAllowedParents(opened.allowed_parent_types);
    setNaming(!!opened.name_rule);
    setRuleStem(opened.name_rule?.stem ?? "");
    setBareFirst(!!opened.name_rule?.bare_first);
    setErr(null);
  }

  async function removeType() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "location type", name: r.name }))) return;
    setErr(null);
    try {
      await deleteLocationType(r);
      blades.close();
      await revalidated(locationTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // Restore keeps the blade open: the row survives, it just goes back to the
  // shipped values, so closing would hide the very change the operator asked for.
  // The restored row lands with the next read, so the drafts are filled from it
  // then, not from the fork the editor still holds.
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
      await restoreLocationType(r);
      reseedOnRead = true;
      await revalidated(locationTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    // An empty stem is a real value (the positional type), not an omission,
    // which is why the rule is an object rather than two loose fields.
    const { name_rule, ...changed } = changedFields<ReturnType<typeof fieldsOf>>(opened, {
      label: label(),
      icon: icon(),
      allowed_parent_types: allowedParents(),
      name_rule: naming() ? { stem: ruleStem().trim(), bare_first: bareFirst() } : null,
    });
    const body: UpdateLocationType = changed;
    if (name_rule) body.name_rule = name_rule;
    else if (name_rule === null) {
      // Clearing is the mask (#692, ADR-0106): an omitted key and an explicit
      // null are the same absent value once a body is decoded, so the mask is
      // what carries the intent for a nullable OBJECT. It names every field this
      // write changes rather than name_rule alone, because a mask governs the
      // WHOLE write and a narrower one would drop the label and icon
      // edited in the same pass.
      body.update_mask = [...Object.keys(changed), "name_rule"];
    }
    try {
      if (hasChanges(body)) await updateLocationType(r, body);
      await revalidated(locationTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    // A shipped row is editable now: the edit forks it rather than writing it.
    editable: () => !!row() && can(me.data, "location_type", "update"),
    save,
    seed: seedDrafts,
    // ADR-0113: the rule is a TypeScript pure function and the footer Save is
    // what refuses, since a blade has no <form> for a native constraint to fire
    // on.
    valid: () => !stemErr(),
    // One destructive slot, two meanings, chosen by what the row IS: a custom
    // row is deleted, a forked shipped row has the fork discarded, and a
    // pristine shipped row offers nothing (there is neither a row to delete nor
    // changes to discard).
    destructive: () => {
      const r = row();
      if (!r) return undefined;
      if (r.official) {
        return r.forked && can(me.data, "location_type", "update")
          ? { label: "Restore default", tone: "danger" as const, onClick: restoreType }
          : undefined;
      }
      return can(me.data, "location_type", "delete")
        ? { label: "Delete", tone: "danger" as const, onClick: removeType }
        : undefined;
    },
    locked: () => catalogLock(row(), me.data, "location_type", { forkable: true }),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Location type not found.</p>}>
      {(r) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="Origin" value={originBadge(r())} />
            <KVStacked label="Id" value={<span class="font-data text-xs text-muted">{r().id}</span>} />
          </div>
          <BladeField
            bind="label"
            value={() => r().label ?? ""}
            draft={label}
            onInput={setLabel}
          />
          <BladeField
            label="Icon"
            mono
            placeholder="map-pin"
            value={() => r().icon ?? "map-pin"}
            draft={icon}
            onInput={setIcon}
          />
          <BladeField
            label="Naming"
            hint="Turning naming on or off leaves every existing name alone: the rule decides how the NEXT one is named."
            read={<span class="text-base-content/70">{namingSummary(r())}</span>}
          >
            <NameRuleEditor
              naming={naming()}
              onNaming={setNaming}
              stem={ruleStem()}
              onStem={setRuleStem}
              stemError={stemErr()}
              bareFirst={bareFirst()}
              onBareFirst={setBareFirst}
            />
          </BladeField>
          <BladeField
            label="Allowed parents"
            hint="Empty allows any parent (or root). A non-empty set is enforced on create and move."
            read={
              <Show
                when={(r().allowed_parent_types?.length ?? 0) > 0}
                fallback={<span class="text-faint">Unconstrained (any parent, or root).</span>}
              >
                <div class="flex flex-wrap gap-1.5">
                  <For each={r().allowed_parent_types}>
                    {(pid) => (
                      <span class="badge badge-outline badge-sm">
                        <Show when={pid !== ROOT_PLACEMENT} fallback={parentTypeLabel(pid)}>
                          <CatalogRef kind="location_type" name={pid} />
                        </Show>
                      </span>
                    )}
                  </For>
                </div>
              </Show>
            }
          >
            <AllowedParentsPicker options={typeOptions()} value={allowedParents()} onChange={setAllowedParents} />
          </BladeField>
          {/* The location type's declared contracts, one panel per catalog lane:
              what every location of this type exposes (properties) and carries
              (metrics). The panels read the blade's edit slot from context, so
              their declare/edit/withdraw controls render only in edit mode;
              writes stay immediate (a PUT per line) once revealed. */}
          {/* Not r().official, deliberately. The panel's flag means "this
              classifier's contract is release-owned", which a location type's is
              not even now that the ROW is: nothing seeds a line here, every one
              is the operator's, and the gateway writes them on a shipped type on
              purpose (#703). A standard's and a product's contracts do ship, so
              those pages still pass their own official flag. */}
          <ContractEditor classifier="location-type" namespace={r().namespace} id={r().name} official={false} />
          <ContractEditor classifier="location-type" lane="metric" namespace={r().namespace} id={r().name} official={false} />
        </div>
      )}
    </Show>
  );
}

// CreateLocationTypeForm: name a new custom location type. The label
// leads and the kebab name (the operator-facing address; the uuid is the
// database's to mint) follows it, stopping the moment the operator edits the
// name by hand (lib/entities). An icon glyph key and the allowed-parents
// constraint round it out.
export function CreateLocationTypeForm(p: { onCreated: (t: LocationType) => void }): JSX.Element {
  const types = useRead(locationTypesQuery);
  const typeOptions = () => types.data ?? [];
  const identity = createIdentity();
  const { display, name } = identity;
  const [icon, setIcon] = createSignal("");
  const [allowedParents, setAllowedParents] = createSignal<string[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  useFormActions().bind({
    submitLabel: "Create location type",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || !display().trim(),
  });

  async function submit() {
    setBusy(true);
    setFormErr(null);
    try {
      const created = await createLocationType({
        name: name().trim(),
        label: display().trim(),
        icon: icon().trim() || "map-pin",
        allowed_parent_types: allowedParents(),
      });
      await revalidated(locationTypesQuery.key);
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
      <IdentityFields identity={identity} labelPlaceholder="Wing" namePlaceholder="wing" />
      <FieldRow label="Icon" hint="A glyph key, e.g. map-pin (the default).">
        <input class="input input-bordered w-full font-data" value={icon()} placeholder="map-pin" onInput={(e) => setIcon(e.currentTarget.value)} />
      </FieldRow>
      {/* Not wrapped in Field: Field's root is a <label>, and a picker of one
          <label> per checkbox nested inside it is invalid HTML that makes a
          for-less outer label forward a click on the heading or hint straight
          to the first checkbox. The heading and hint render as plain text
          instead. */}
      <FieldRow
        label="Allowed parents"
        hint="Where a location of this type may be placed. Leave every box unchecked to allow any parent (unconstrained)."
      >
        <AllowedParentsPicker options={typeOptions()} value={allowedParents()} onChange={setAllowedParents} />
      </FieldRow>
    </form>
  );
}

// NameRuleEditor: the whole of a location type's name rule, which after ADR-0102
// is a DECLARATION rather than a rule string, so it is a checkbox, a stem, and one
// more checkbox. Its presence is the opt-in (there is no boolean beside it in
// the data, so there is none here either): unchecking it is the clear #692 gave
// the wire, which now lives inside the editor instead of as a button beside it.
//
// It deliberately shows NOTHING about what the rule will produce. A rule being
// edited has not been saved, and the only honest source for the names a rule
// mints is the mint itself, which the server answers with once the rule exists
// (`name_rule.examples`, read by namingSummary above). Predicting them here
// would be the TypeScript re-implementation #695 tracked and #702 closed, and
// ADR-0104 already refused the same trade for a create form's name. So the loop
// is: set the rule, save, and read what it produces from the server.
//
// Each option is its own <label> wrapping its control, which gives the control
// its accessible name without a `for` (the pattern AllowedParentsPicker uses);
// the stem input carries an aria-label, since its own text sits under it as a
// hint rather than above it as a label.
function NameRuleEditor(p: {
  naming: boolean;
  onNaming: (v: boolean) => void;
  stem: string;
  onStem: (v: string) => void;
  stemError: string | null;
  bareFirst: boolean;
  onBareFirst: (v: boolean) => void;
}): JSX.Element {
  return (
    <div class="flex flex-col gap-2 rounded-box border border-base-300 p-2.5">
      <label class="flex items-center gap-2 text-sm">
        <input
          type="checkbox"
          class="checkbox checkbox-sm"
          checked={p.naming}
          onChange={(e) => p.onNaming(e.currentTarget.checked)}
        />
        <span>The platform names locations of this type</span>
      </label>
      <Show when={p.naming}>
        <div class="flex flex-col gap-2 pl-6">
          <input
            class={["input input-bordered input-sm w-full font-data", { "input-error": !!p.stemError }]}
            aria-label="Name stem"
            placeholder="wing"
            value={p.stem}
            onInput={(e) => p.onStem(e.currentTarget.value)}
          />
          <Show
            when={p.stemError}
            fallback={
              <p class="text-[11px] text-faint">
                The generated name's prefix. Leave it empty for a positional type, whose number is its
                whole name (a parking deck called 1, then 2).
              </p>
            }
          >
            {(msg) => <p class="text-[11px] text-error">{msg()}</p>}
          </Show>
          <label class="flex items-center gap-2 text-sm">
            <input
              type="checkbox"
              class="checkbox checkbox-sm"
              checked={p.bareFirst}
              onChange={(e) => p.onBareFirst(e.currentTarget.checked)}
            />
            <span>No number on the first one under a parent</span>
          </label>
        </div>
      </Show>
    </div>
  );
}

// AllowedParentsPicker: a checkbox per location type plus a Root option, the set
// of types a location of this kind may be placed under. No box checked means
// unconstrained (any parent, or root). Mirrors Tags.tsx's AppliesToPicker;
// shared by the create form and the edit blade so the markup and toggle logic
// exist once. Each option is its own <label> (not nested inside another one),
// so a click on it only ever toggles that option's own checkbox.
function AllowedParentsPicker(p: { options: LocationType[]; value: string[]; onChange: (v: string[]) => void }): JSX.Element {
  function toggle(id: string) {
    p.onChange(p.value.includes(id) ? p.value.filter((x) => x !== id) : [...p.value, id]);
  }
  return (
    <div class="flex flex-col gap-1.5 rounded-box border border-base-300 p-2.5">
      <label class="flex items-center gap-2 text-sm">
        <input type="checkbox" class="checkbox checkbox-sm" checked={p.value.includes(ROOT_PLACEMENT)} onChange={() => toggle(ROOT_PLACEMENT)} />
        <span>Root (no parent)</span>
      </label>
      <For each={p.options}>
        {(t) => (
          <label class="flex items-center gap-2 text-sm">
            <input type="checkbox" class="checkbox checkbox-sm" checked={p.value.includes(t.name)} onChange={() => toggle(t.name)} />
            <span>{t.label}</span>
            <span class="font-data text-xs text-faint">{t.name}</span>
          </label>
        )}
      </For>
    </div>
  );
}

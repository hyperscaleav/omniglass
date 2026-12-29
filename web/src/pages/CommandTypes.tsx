import { createIdentity, entityLabel } from "../lib/entities";
import { changedFields, hasChanges } from "../lib/changes";
import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import IdentityFields from "../components/IdentityFields";
import BladeField from "../components/BladeField";
import { identityColumn } from "../components/IdentityCell";
import KVStacked from "../components/KVStacked";
import CatalogRef from "../components/CatalogRef";
import { CommandTypeUsedBy } from "../components/CatalogUsage";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { Plus } from "../components/icons";
import {
  type CommandTypeRow,
  commandTypesQuery,
  createCommandType,
  updateCommandType,
  deleteCommandType,
  readSettleWindow,
  type SettleWindowDraft,
} from "../lib/command_types";
import { propertiesQuery, type PropertyRow } from "../lib/properties";
import { metricTypesQuery, type MetricRow } from "../lib/metric_types";
import { useMe, can } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";

// Command Types: the "do" catalog (Catalog > Command Types), the twin of the
// Properties and Event Types catalogs. A command type names what a component can be
// told (set-input, reboot); a settleable one targets a property or a metric (the
// two-armed exclusive arc) and carries a settle window, a fire-and-forget one
// neither. Official types are read-only.

function originBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

// The target is one fact with two forms, so one cell shows whichever arm is set
// with the lane named: a property target and a metric target settle against
// different stores and must be distinguishable at a glance.
type TargetArms = { target_property_type?: string; target_metric_type?: string };

function targetCell(arms: TargetArms, linked = false): JSX.Element {
  const name = arms.target_property_type || arms.target_metric_type;
  if (!name) return <span class="text-faint">fire-and-forget</span>;
  return (
    <span class="inline-flex items-baseline gap-1.5">
      {/* The drawer opens the property or metric the command sets; a list row stays plain text, since a row click already opens this drawer. */}
      {linked
        ? <CatalogRef kind={arms.target_property_type ? "property" : "metric"} name={name} />
        : <span class="font-data text-[12px]">{name}</span>}
      <span class="text-[10px] text-faint">{arms.target_property_type ? "property" : "metric"}</span>
    </span>
  );
}

// joinTarget folds the two wire arms into the picker's lane-qualified value
// ("property:video-input"); the lane prefix keeps the two catalogs apart even
// when a property and a metric share a name.
function joinTarget(arms: TargetArms | undefined): string {
  if (arms?.target_property_type) return `property:${arms.target_property_type}`;
  if (arms?.target_metric_type) return `metric:${arms.target_metric_type}`;
  return "";
}

// splitTarget unpacks a picker value into both wire arms. Sending both keeps a
// PATCH unambiguous: the chosen arm is set and the other explicitly cleared.
function splitTarget(v: string): { target_property_type: string; target_metric_type: string } {
  const sep = v.indexOf(":");
  const lane = sep < 0 ? "" : v.slice(0, sep);
  const name = sep < 0 ? "" : v.slice(sep + 1);
  return {
    target_property_type: lane === "property" ? name : "",
    target_metric_type: lane === "metric" ? name : "",
  };
}

// The settle window is one field on two surfaces (the create drawer and the
// blade's edit mode), so its label, its teaching and its inline verdicts are
// written once here. The field used to seed itself with "0" and fold with
// `Number(settle()) || 0`, which meant a settleable type was created with a window
// judged at the instant of issue that the operator never chose (#718). It is a
// decision now: stated for a settleable type, and left alone for a fire-and-forget
// one, where the window is never consulted and the server's default is the answer.
const SETTLE_LABEL = "Settle window (seconds)";
const SETTLE_HINT =
  "Seconds the device is given to actuate before a mismatch is a failed command. A settleable type states one; a fire-and-forget type has no value to settle.";

// SettleWindowField renders that field with its verdicts: the blocking error
// nearest the control (the same idiom the IAM forms use), then the non-blocking
// note. Both sit as SIBLINGS of the input inside FieldRow rather than wrapped,
// because FieldRow labels the first element it resolves and a wrapper div would
// take the `for` (see FieldRow's own note).
function SettleWindowField(p: {
  value: string;
  onInput: (v: string) => void;
  targeted: boolean;
  draft: SettleWindowDraft;
  eyebrow?: boolean;
}): JSX.Element {
  return (
    <FieldRow label={SETTLE_LABEL} hint={SETTLE_HINT} eyebrow={p.eyebrow}>
      <input
        class={["input input-bordered w-full font-data", { "input-error": !!p.draft.error }]}
        type="number"
        aria-required={p.targeted ? "true" : "false"}
        placeholder={p.targeted ? "e.g. 15" : "0"}
        value={p.value}
        onInput={(e) => p.onInput(e.currentTarget.value)}
      />
      <Show when={p.draft.error}>{(msg) => <p class="text-[11px] text-error">{msg()}</p>}</Show>
      <Show when={p.draft.note}>{(msg) => <p class="text-[11px] text-warning">{msg()}</p>}</Show>
    </FieldRow>
  );
}

// TargetSelect: the target picker over BOTH classifier catalogs in one control,
// grouped by lane; one selection sets one arm, so the exclusive arc cannot be
// violated from this form. Follows Products' VendorSelect idiom.
function TargetSelect(p: { value: string; onChange: (v: string) => void }): JSX.Element {
  const properties = useRead(propertiesQuery);
  const metrics = useRead(metricTypesQuery);
  // The RENDERED label, not the raw column, so this is deliberately NOT
  // lib/entities' byLabel: entityLabel falls back to the name, so an unlabelled
  // catalog row sorts among the labelled ones under its own name rather than at
  // the end of the list. Both rules are defensible on a picker of fleet-wide
  // vocabulary, where nearly every row is labelled; what is not defensible is
  // two different things called byLabel, so this one says which label it means.
  const byRenderedLabel = (a: { label?: string; name: string }, b: { label?: string; name: string }) =>
    entityLabel(a).localeCompare(entityLabel(b));
  const propertyOptions = createMemo(() => [...(properties.data ?? [])].sort(byRenderedLabel) as PropertyRow[]);
  const metricOptions = createMemo(() => [...(metrics.data ?? [])].sort(byRenderedLabel) as MetricRow[]);
  // BOTH catalogs are tracked by the binder: the value can name a row from
  // either, so the control has to re-take it whichever one answers last
  // (lib/selectvalue.ts, #772).
  return (
    <select ref={bindSelectValue(() => p.value, propertyOptions, metricOptions)} class="select select-bordered w-full" onChange={(e) => p.onChange(e.currentTarget.value)}>
      <option value="">None (fire-and-forget)</option>
      <optgroup label="Properties">
        <For each={propertyOptions()} keyed={(r) => r.name}>
          {(r) => <option value={`property:${r().name}`}>{entityLabel(r())}</option>}
        </For>
      </optgroup>
      <optgroup label="Metrics">
        <For each={metricOptions()} keyed={(m) => m.name}>
          {(m) => <option value={`metric:${m().name}`}>{entityLabel(m())}</option>}
        </For>
      </optgroup>
    </select>
  );
}

// A command type's `name` is a single kebab token (set-input, reboot) on the same
// rule as every other name, so the header is the one word every list uses.
const columns: FlatColumn<CommandTypeRow>[] = [
  identityColumn<CommandTypeRow>(),
  { key: "target", label: "Target", cell: (r) => targetCell(r) },
  { key: "settle", label: "Settle (s)", width: "90px", sortVal: (r) => r.settle_window_seconds, cell: (r) => <span class="tabular-nums text-[12px]">{r.settle_window_seconds}</span> },
  { key: "official", label: "Origin", width: "100px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
];

export default function CommandTypes(): JSX.Element {
  const me = useMe();
  const commandTypes = useRead(commandTypesQuery);
  const rows = () => (commandTypes.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const canCreate = () => can(me.data, "command_type", "create");

  return (
    <div class="flex min-h-full flex-col gap-4">
      <FlatList<CommandTypeRow>
        config={{
          entity: { name: "command type", plural: "command types" },
          rows,
          loading: () => commandTypes.isPending,
          error: () => commandTypes.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
            { key: "official", type: "string", hint: "exact", get: (r) => (r.official ? "official" : "custom"), values: () => ["official", "custom"] },
          ],
          filterPlaceholder: "filter command types by name, label…",
          columns,
          empty: "No command types.",
          rowId: (r) => catalogAddress(r),
          rowFind: findCatalogRow,
          blades: { registry: { command_type: commandTypeBlade }, rootKind: "command_type" },
          create: canCreate()
            ? { label: "New command type", can: canCreate, body: (ctx) => <CreateCommandTypeForm onCreated={ctx.select} /> }
            : undefined,
        }}
      />
    </div>
  );
}

export const commandTypeBlade: BladeDef = {
  Title: (p) => <CommandTypeBladeTitle name={p.id} />,
  Body: (p) => <CommandTypeBladeBody name={p.id} />,
};

// The blade heading is the label, falling back to the name, so opening a row
// lands on the same words the row showed. It rendered the bare name before, so
// clicking "ICMP RTT (avg)" opened a panel headed icmp.rtt-avg.
function CommandTypeBladeTitle(p: { name: string }): JSX.Element {
  const row = useCommandTypeRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

function useCommandTypeRow(name: string): () => CommandTypeRow | undefined {
  const commandTypes = useRead(commandTypesQuery);
  return () => findCatalogRow(commandTypes.data, name);
}

function CommandTypeBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const row = useCommandTypeRow(p.name);
  const [err, setErr] = createSignal<string | null>(null);
  const [label, setLabel] = createSignal("");
  const [description, setDescription] = createSignal("");
  const [settle, setSettle] = createSignal("0");
  const [target, setTarget] = createSignal("");
  // Adding a target arm to a fire-and-forget type is what turns an idle 0 into
  // "judge this at issue", so the window is read against the target as it stands
  // in the form, not as it stands on the row.
  const targeted = createMemo(() => target() !== "");
  const settleDraft = createMemo(() => readSettleWindow(settle(), targeted(), true));

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  // The fields as the form opened, which a save compares with (#4182).
  const fieldsOf = (r?: CommandTypeRow) => ({
    label: r?.label ?? "",
    description: r?.description ?? "",
    settle_window_seconds: r?.settle_window_seconds ?? 0,
    target: joinTarget(r),
  });
  let opened = fieldsOf();
  const seedDrafts = () => {
    opened = fieldsOf(row());
    setLabel(opened.label);
    setDescription(opened.description);
    setSettle(String(opened.settle_window_seconds));
    setTarget(opened.target);
    setErr(null);
  };

  async function removeCommandType() {
    const r = row();
    if (!r) return;
    if (!(await confirmDelete({ kind: "command type", name: r.name }))) return;
    setErr(null);
    try {
      await deleteCommandType(r);
      blades.close();
      await revalidated(commandTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const r = row();
    if (!r) return;
    setErr(null);
    // The footer Save is already gated on this (see `valid` below); the check is
    // repeated here so the rule holds on any path that reaches the saver.
    const w = settleDraft();
    if (w.error) {
      setErr(w.error);
      throw new Error("settle window unstated"); // keep the blade in edit mode
    }
    try {
      // A changed target sends the arms that moved: the chosen one set, the one
      // it replaces cleared with "". An unstated window sends no window at all,
      // leaving the row's own.
      const wire = ({ target, ...rest }: { label: string; description: string; settle_window_seconds?: number; target: string }) => ({ ...rest, ...splitTarget(target) });
      const changed = changedFields(wire(opened), wire({ label: label(), description: description(), settle_window_seconds: w.seconds, target: target() }));
      if (hasChanges(changed)) await updateCommandType(r, changed);
      await revalidated(commandTypesQuery.key);
    } catch (e) {
      setErr(describeError(e));
      throw e;
    }
  }

  edit.bind({
    editable: () => !!row() && !row()!.official && can(me.data, "command_type", "update"),
    seed: seedDrafts,
    // Gate the footer Save on the window rule, so a settleable type cannot leave
    // edit mode with a window nobody stated.
    valid: () => !settleDraft().error,
    save,
    destructive: () =>
      row() && !row()!.official && can(me.data, "command_type", "delete")
        ? { label: "Delete", tone: "danger", onClick: removeCommandType }
        : undefined,
    locked: () => catalogLock(row(), me.data, "command_type"),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Command type not found.</p>}>
      {(r) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="Target" value={targetCell(r(), true)} />
            <KVStacked label="Settle window" value={<span class="tabular-nums">{r().settle_window_seconds}s</span>} />
            <KVStacked label="Origin" value={originBadge(r().official)} />
          </div>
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
          <Show when={edit.editing()}>
            <FieldRow label="Target" eyebrow>
              <TargetSelect value={target()} onChange={setTarget} />
            </FieldRow>
            <SettleWindowField value={settle()} onInput={setSettle} targeted={targeted()} draft={settleDraft()} eyebrow />
          </Show>
          <CommandTypeUsedBy name={r().name} />
        </div>
      )}
    </Show>
  );
}

// CreateCommandTypeForm: register a custom command type. Only the name is always
// required; a target (a property or a metric, one arm) makes it settleable, and a
// settleable type owes a settle window, which is the one field the form must not
// answer for the operator (#718). The window starts blank rather than at 0: a
// fire-and-forget type sends none at all and takes the server's default, and a
// settleable one cannot be created until its window is stated.
export function CreateCommandTypeForm(p: { onCreated: (r: CommandTypeRow) => void }): JSX.Element {
  const identity = createIdentity();
  const { display, name } = identity;
  const [description, setDescription] = createSignal("");
  const [target, setTarget] = createSignal("");
  const [settle, setSettle] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);
  const targeted = createMemo(() => target() !== "");
  const settleDraft = createMemo(() => readSettleWindow(settle(), targeted()));

  useFormActions().bind({
    submitLabel: "Create command type",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => !name().trim() || !!settleDraft().error,
  });

  async function submit() {
    // The action bar is already disabled on this; repeated so the rule holds on
    // the form's own submit event too (Enter in a field).
    if (settleDraft().error) return;
    setBusy(true);
    setFormErr(null);
    try {
      const arms = splitTarget(target());
      const created = await createCommandType({
        name: name().trim(),
        label: display().trim() || undefined,
        description: description().trim() || undefined,
        target_property_type: arms.target_property_type || undefined,
        target_metric_type: arms.target_metric_type || undefined,
        settle_window_seconds: settleDraft().seconds,
      });
      await revalidated(commandTypesQuery.key);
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
      <IdentityFields identity={identity} labelPlaceholder="Set input" namePlaceholder="set-input" />
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={description()} onInput={(e) => setDescription(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Target" hint="The value this command sets, for settlement: a property or a metric, never both. None for a fire-and-forget command.">
        <TargetSelect value={target()} onChange={setTarget} />
      </FieldRow>
      <SettleWindowField value={settle()} onInput={setSettle} targeted={targeted()} draft={settleDraft()} />
    </form>
  );
}

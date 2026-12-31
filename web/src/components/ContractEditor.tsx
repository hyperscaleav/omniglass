import { For, Show, createEffect, createMemo, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { catalogAddress, findCatalogRow, type CatalogIdRef, type CatalogNameRef } from "../lib/catalog_key";
import { revalidated, updateRead, useRead } from "../lib/read";
import { rowSaving, writeRow } from "../lib/row_write";
import { goneNotice, mayHaveLanded, sentInDoubt } from "../lib/gone_row";
import Button from "./Button";
import { Check, Pencil, Plus, Trash, X } from "./icons";
import { propertiesQuery } from "../lib/properties";
import { metricTypesQuery } from "../lib/metric_types";
import {
  CLASSIFIER_RESOURCE,
  classifierPropertiesQuery,
  deleteClassifierProperty,
  patchClassifierProperty,
  setClassifierProperty,
  type ClassifierKind,
  type PatchContractLine,
  type SetClassifierProperty,
} from "../lib/classifier_properties";
import {
  classifierMetricsQuery,
  deleteClassifierMetric,
  patchClassifierMetric,
  setClassifierMetric,
} from "../lib/classifier_metrics";
import { displayValue, parseInput, type ValueType } from "../lib/variables";
import { isLifecycleDate } from "../lib/lifecycle";
import { useMe, can } from "../lib/auth";
import { BladeEditContext } from "../lib/blades";
import { describeError } from "../lib/format";
import { changedFields, hasChanges } from "../lib/changes";
import { confirmAction } from "../lib/confirm";
import CatalogKey from "./CatalogKey";
import { TOO_LARGE } from "../lib/whole_number";
import LoadFailed from "./LoadFailed";

// ContractEditor is the classifier detail-blade panel for curating a declared
// contract: which catalog signals every owner of the classifier exposes, and
// what each one defaults to. One editor serves all three arcs, named by the
// classifier it edits:
//
//   product       -> a component of the product
//   standard      -> a system conforming to the standard
//   location-type -> a location of the type
//
// and both catalog lanes (#587), named by the lane prop: the property lane
// (the default), where an owner resolves a declared property to its own
// override or the default here, and the metric lane, where an owner resolves a
// declared metric to its series' latest sample or the default here (a metric's
// values are telemetry, so nothing is "set" on a detail page). The lane picks
// the routes, the catalog the picker offers, and the copy; the row mechanics
// are shared.
//
// Each line is addressed by name. Declaring is a PUT of the whole line, an edit
// is a PATCH of only what the person changed (#4208), and a withdraw is a
// DELETE. Writes are immediate, like
// the tag panel, so the panel has no Save of its own; the blade's edit slot still
// gates it (#621): the controls render only while the hosting blade is in edit
// mode, and in read mode the declared lines render as facts alone. Declaring needs
// the classifier's :update, withdrawing its :delete, and an official
// classifier's contract is read-only: the list renders, the controls do not.

export type ContractLane = "property" | "metric";

// The per-kind language: what the classifier is called and what it declares for.
type ContractCopy = { hint: string; lede: string; empty: string; confirm: (name: string) => string };

const CONTRACT_COPY: Record<ClassifierKind, ContractCopy> = {
  product: {
    hint: "the product contract",
    lede: "A component of this product inherits every property declared here, resolved to the default below unless the component sets its own value.",
    empty: "This product declares no properties.",
    confirm: (property) => `Withdraw "${property}" from this product's contract?`,
  },
  standard: {
    hint: "the standard contract",
    lede: "A system conforming to this standard inherits every property declared here, resolved to the default below unless the system sets its own value.",
    empty: "This standard declares no properties.",
    confirm: (property) => `Withdraw "${property}" from this standard's contract?`,
  },
  "location-type": {
    hint: "the location type contract",
    lede: "A location of this type inherits every property declared here, resolved to the default below unless the location sets its own value.",
    empty: "This location type declares no properties.",
    confirm: (property) => `Withdraw "${property}" from this location type's contract?`,
  },
};

const METRIC_CONTRACT_COPY: Record<ClassifierKind, ContractCopy> = {
  product: {
    hint: "the product contract",
    lede: "A component of this product carries every metric declared here, resolved to its series' latest sample, or to the default below until one arrives.",
    empty: "This product declares no metrics.",
    confirm: (metric) => `Withdraw "${metric}" from this product's contract?`,
  },
  standard: {
    hint: "the standard contract",
    lede: "A system conforming to this standard carries every metric declared here, resolved to its series' latest sample, or to the default below until one arrives.",
    empty: "This standard declares no metrics.",
    confirm: (metric) => `Withdraw "${metric}" from this standard's contract?`,
  },
  "location-type": {
    hint: "the location type contract",
    lede: "A location of this type carries every metric declared here, resolved to its series' latest sample, or to the default below until one arrives.",
    empty: "This location type declares no metrics.",
    confirm: (metric) => `Withdraw "${metric}" from this location type's contract?`,
  },
};

// contractLine is the lane-neutral shape of one wire line: the property lane
// names it property_type_name, the metric lane metric_type_name, so the lane
// carries an accessor rather than the cache re-keying the wire shape.
type contractLine = {
  property_type_name?: string;
  metric_type_name?: string;
  // The catalog row's uuid, so a line reaches the row it binds, in whichever
  // namespace that row lives, never the row a bare name would read.
  property_type_id?: string;
  metric_type_id?: string;
  default_value?: unknown;
  required: boolean;
};

// catalogRow is the lane-neutral shape of one catalog entry; PropertyRow and
// MetricRow both satisfy it.
type catalogRow = { name: string; data_type: string; label?: string };

// laneConfig is everything that differs between the two lanes: the data layer,
// the catalog the picker offers, the copy, and the add-row labels.
type laneConfig = {
  heading: string;
  copy: Record<ClassifierKind, ContractCopy>;
  key: (kind: ClassifierKind, ref: CatalogIdRef) => string;
  set: (kind: ClassifierKind, parent: CatalogIdRef, line: CatalogNameRef, body: SetClassifierProperty) => Promise<unknown>;
  patch: (kind: ClassifierKind, parent: CatalogIdRef, line: CatalogNameRef, body: PatchContractLine) => Promise<unknown>;
  del: (kind: ClassifierKind, parent: CatalogIdRef, line: CatalogNameRef) => Promise<void>;
  nameOf: (line: contractLine) => string;
  pickerLabel: string;
  pickerPrompt: string;
  addDefaultLabel: string;
  declareLabel: string;
  exhausted: string;
};

const LANES: Record<ContractLane, laneConfig> = {
  property: {
    heading: "Declared properties",
    copy: CONTRACT_COPY,
    key: (kind, ref) => classifierPropertiesQuery.keyFor(kind, ref.namespace, ref.id),
    set: setClassifierProperty,
    patch: patchClassifierProperty,
    del: deleteClassifierProperty,
    nameOf: (line) => line.property_type_name ?? "",
    pickerLabel: "Property to declare",
    pickerPrompt: "Declare a property…",
    addDefaultLabel: "Default for the new property",
    declareLabel: "Declare property",
    exhausted: "Every catalog property is already declared.",
  },
  metric: {
    heading: "Declared metrics",
    copy: METRIC_CONTRACT_COPY,
    key: (kind, ref) => classifierMetricsQuery.keyFor(kind, ref.namespace, ref.id),
    set: setClassifierMetric,
    patch: patchClassifierMetric,
    del: deleteClassifierMetric,
    nameOf: (line) => line.metric_type_name ?? "",
    pickerLabel: "Metric to declare",
    pickerPrompt: "Declare a metric…",
    addDefaultLabel: "Default for the new metric",
    declareLabel: "Declare metric",
    exhausted: "Every catalog metric is already declared.",
  },
};

// contractRow is one line of the contract joined to its catalog entry, so the
// row can show the label and data type alongside the declared default.
type ContractRow = { name: string; line: contractLine; key: string; ref: CatalogNameRef; meta?: catalogRow };

// dataTypeOf falls back to string for an entry that is not in the catalog read
// (a race, or one the caller cannot see): a text default still round-trips.
const dataTypeOf = (meta?: catalogRow): ValueType => (meta?.data_type as ValueType) ?? "string";

export default function ContractEditor(props: {
  // The classifier\'s namespace (ADR-0318).
  namespace: string;
  classifier: ClassifierKind;
  id: string;
  official: boolean;
  lane?: ContractLane;
}): JSX.Element {
  const me = useMe();
  const lane = () => LANES[props.lane ?? "property"];
  const copy = () => lane().copy[props.classifier];
  const parentRef = (): CatalogIdRef => ({ namespace: props.namespace, id: props.id });
  const key = () => lane().key(props.classifier, parentRef());
  const isProperty = () => (props.lane ?? "property") === "property";
  const lineArgs = () => [props.classifier, props.namespace, props.id] as const;
  // Lines are edited inline; a background window-focus refetch would rebuild the
  // list and discard an in-progress edit.
  const propertyLines = useRead(classifierPropertiesQuery, () => isProperty() && lineArgs(), { refetchOnFocus: false });
  const metricLines = useRead(classifierMetricsQuery, () => !isProperty() && lineArgs(), { refetchOnFocus: false });
  const q = () => (isProperty() ? propertyLines : metricLines) as { data: contractLine[] | undefined; error: unknown; isLoading: boolean; isFetching: boolean; refetch: () => void };
  const propertyCatalog = useRead(propertiesQuery, () => isProperty() && ([] as const));
  const metricCatalog = useRead(metricTypesQuery, () => !isProperty() && ([] as const));
  const catalog = () => (isProperty() ? propertyCatalog : metricCatalog);
  // A line's key in its namespace (ADR-0318): a declared line binds a catalog
  // row by uuid, so it is read as that row (a shipped builtin row an operator's
  // local row of the same name shadows stays itself); a line not yet declared
  // (the picker's choice) is read as its bare name would be, local before builtin.
  const catalogRows = () => (catalog().data ?? []) as unknown as (catalogRow & { id?: string; namespace: string; name: string })[];
  const lineId = (line: contractLine) => line.property_type_id ?? line.metric_type_id;
  // The catalog row a line binds: by its uuid, else (a line not yet declared,
  // the picker's choice) as its bare name reads, local before builtin.
  const boundRow = (name: string, id?: string) => (id ? catalogRows().find((r) => r.id === id) : undefined) ?? findCatalogRow(catalogRows(), name);
  const lineRef = (name: string, id?: string): CatalogNameRef => ({ namespace: boundRow(name, id)?.namespace ?? "builtin", name });

  // A row is keyed by the catalog row it binds (its uuid), since a contract
  // may declare both builtin/x and local/x: two lines of one name.
  const rows = createMemo<ContractRow[]>(() =>
    (q().data ?? [])
      .map((line) => {
        const name = lane().nameOf(line);
        const id = lineId(line);
        const bound = boundRow(name, id);
        return { name, line, key: id ?? name, ref: lineRef(name, id), meta: bound as catalogRow | undefined };
      })
      .sort((a, b) => a.name.localeCompare(b.name) || a.ref.namespace.localeCompare(b.ref.namespace)),
  );

  // The hosting blade's edit slot, read from the ambient context: the panel's
  // controls are edit-state affordances, rendered only while the blade is in
  // edit mode (the pencil is the one route to them). Outside any blade context
  // the panel renders read-only, the same rule BladeField follows.
  const blade = useContext(BladeEditContext) ?? undefined;
  const bladeEditing = () => !!blade?.editing();
  // A read-only contract: an official classifier is release-owned, and declaring is
  // the classifier's own :update (withdrawing its :delete, as the server gates them).
  const resource = () => CLASSIFIER_RESOURCE[props.classifier];
  const canDeclare = () => bladeEditing() && !props.official && can(me.data, resource(), "update");
  const canWithdraw = () => bladeEditing() && !props.official && can(me.data, resource(), "delete");

  // The catalog minus what the classifier already declares: an entry is declared
  // at most once, so the picker cannot offer a duplicate. A declared line takes
  // the row it binds (by uuid), so builtin/x stays declarable beside a local/x line.
  const declarable = createMemo(() => {
    const lines = q().data ?? [];
    const takenIds = new Set(lines.map(lineId).filter(Boolean));
    const takenNames = new Set(lines.map((r) => lane().nameOf(r)));
    return catalogRows()
      .filter((p) => (p.id ? !takenIds.has(p.id) : !takenNames.has(p.name)))
      .sort((a, b) => a.name.localeCompare(b.name) || a.namespace.localeCompare(b.namespace));
  });
  // A picker option's value: the bare name, or namespace/name where builtin and
  // local both hold it, so the choice names exactly one row (ADR-0318).
  const optionValue = (p: { namespace: string; name: string }) =>
    catalogRows().filter((r) => r.name === p.name).length > 1 ? catalogAddress(p) : p.name;
  const picked = () => findCatalogRow(catalogRows(), addName());

  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  // The line name open for editing (one at a time), and its draft.
  const [editing, setEditing] = createSignal<string | null>(null);
  const [draftDefault, setDraftDefault] = createSignal("");
  const [draftRequired, setDraftRequired] = createSignal(false);
  // What the open line's form opened with, never the newest line the page holds
  // (#4208), and which opening it is: a save that lands after the form was
  // opened again leaves the new one alone.
  let opened = { default_value: "", required: false };
  let opening = 0;
  const gone = goneNotice();
  let openName = "";
  const doubt = sentInDoubt();
  const typing = () => changedFields(opened, { default_value: draftDefault().trim(), required: draftRequired() });
  // A read without the open line closes it, so a line declared again does not
  // come back open with the old typing in it.
  createEffect(
    () => {
      const open = editing();
      return open && q().data !== undefined && !rows().some((r) => r.key === open) ? open : null;
    },
    (open) => {
      if (!open) return;
      if (hasChanges(typing())) gone.missing(openName, "this line was removed", doubt.unsent(typing()), open);
      setEditing(null);
    },
  );
  // The add row's draft: the picked entry, its default, and its required flag.
  const [addName, setAddName] = createSignal("");
  const [addDefault, setAddDefault] = createSignal("");
  const [addRequired, setAddRequired] = createSignal(false);

  // Leaving blade edit mode (Save or Cancel alike) discards the panel's open
  // drafts and clears any stale error. Without this, a draft typed before
  // Cancel resurrects pre-filled on the next pencil press, and a reflexive
  // confirm click would write a line the operator believed discarded. Writes
  // here are immediate-apply, so an open draft at footer Save is dropped, not
  // flushed: the blade's Save concerns the fields it staged, never these.
  createEffect(bladeEditing, (now, was) => {
    if (was && !now) {
      setEditing(null);
      resetAdd();
      setErr(null);
      gone.clear();
    }
  });

  function openEdit(r: ContractRow) {
    setEditing(r.key);
    const text = displayValue(r.line.default_value);
    opened = { default_value: text.trim(), required: r.line.required };
    opening++;
    openName = r.name;
    doubt.reset();
    setDraftDefault(text);
    setDraftRequired(r.line.required);
    setErr(null);
  }

  function resetAdd() {
    setAddName("");
    setAddDefault("");
    setAddRequired(false);
  }

  // buildBody coerces the typed default out of the text draft: blank means no
  // default (the field is omitted), and a value that will not parse is reported
  // instead of being sent malformed.
  function buildBody(dataType: ValueType, text: string, required: boolean, typeName?: string): SetClassifierProperty | null {
    const trimmed = text.trim();
    if (trimmed === "") return { required };
    try {
      return { required, default_value: parseInput(dataType, trimmed, typeName) };
    } catch (e) {
      if ((e as { detail?: string }).detail === TOO_LARGE) setErr(TOO_LARGE);
      else setErr(typeName && isLifecycleDate(typeName) ? `"${trimmed}" is not a date (YYYY-MM-DD).` : `"${trimmed}" is not a valid ${dataType} value.`);
      return null;
    }
  }

  async function write(send: () => Promise<unknown>, after: () => void) {
    setBusy(true);
    setErr(null);
    try {
      await send();
      await revalidated(key());
      after();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  // An edit sends only what differs from what the form opened with, so a field
  // nobody here touched is never written over someone else's change (#4208).
  async function saveEdit(r: ContractRow) {
    setErr(null);
    const mine = opening;
    const now = { default_value: draftDefault().trim(), required: draftRequired() };
    const changes = changedFields(opened, now);
    if (!hasChanges(changes)) return setEditing(null);
    const body: PatchContractLine = { update_mask: Object.keys(changes) };
    if (changes.required !== undefined) body.required = now.required;
    // An emptied default is named with no value, which clears it.
    if (changes.default_value !== undefined) {
      const typed = buildBody(dataTypeOf(r.meta), now.default_value, now.required, r.name);
      if (!typed) return;
      body.default_value = typed.default_value;
    }
    // The line is already in the page's read, so the form does not wait for
    // the list to be read again.
    setBusy(true);
    const settled = doubt.add(changes);
    try {
      const read = key();
      await writeRow(read, r.key, () => lane().patch(props.classifier, parentRef(), r.ref, body) as Promise<contractLine>, landLine);
      settled();
      void revalidated(read);
      if (mine !== opening) return;
      opened = now;
      // Stay open if more was typed while the save was on its way.
      if (!hasChanges(changedFields(opened, { default_value: draftDefault().trim(), required: draftRequired() }))) setEditing(null);
    } catch (e) {
      if (!mayHaveLanded(e)) settled();
      if ((e as { status?: number }).status !== 404) return void setErr(describeError(e));
      // The line is gone: close it, say so above the list, and read again.
      gone.say(r.name, describeError(e), true);
      if (editing() === r.key) setEditing(null);
      void revalidated(key());
    } finally {
      setBusy(false);
    }
  }

  // Puts a save's answer into the lane's read, in the place of the line it was.
  function landLine(written: contractLine) {
    const query = (isProperty() ? classifierPropertiesQuery : classifierMetricsQuery) as typeof classifierPropertiesQuery;
    const at = (line: contractLine) => lineId(line) ?? lane().nameOf(line);
    updateRead(query, [...lineArgs()], (lines) => (lines as contractLine[]).map((l) => (at(l) === at(written) ? written : l)) as typeof lines);
  }

  async function declare() {
    const row = picked();
    if (!row) return;
    setErr(null);
    const body = buildBody(dataTypeOf(row), addDefault(), addRequired(), row.name);
    if (!body) return;
    await write(() => lane().set(props.classifier, parentRef(), { namespace: row.namespace, name: row.name }, body), resetAdd);
  }

  async function withdraw(r: ContractRow) {
    if (!(await confirmAction({ title: copy().confirm(r.name), confirmLabel: "Withdraw", tone: "danger" }))) return;
    setBusy(true);
    setErr(null);
    try {
      // Closed before the re-read, so the person's own withdraw is not reported
      // back to them as the line having been removed.
      await gone.withdraw(r.name, "this line was removed", () => lane().del(props.classifier, parentRef(), r.ref), {
        key: r.key,
        open: () => (editing() === r.key ? doubt.unsent(typing()) : null),
        listed: () => rows().some((x) => x.key === r.key),
        close: () => { if (editing() === r.key) setEditing(null); },
      });
      await revalidated(key());
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="flex flex-col gap-2" ref={gone.watch}>
      <div class="flex items-baseline justify-between gap-2">
        <span class="eyebrow">{lane().heading}</span>
        <span class="shrink-0 text-[10.5px] text-faint">
          {props.official ? "official, read-only" : copy().hint}
        </span>
      </div>
      <p class="text-[11px] text-faint">{copy().lede}</p>

      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{err()}</span></div>
      </Show>
      <Show when={gone.notice()}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{gone.notice()}</span></div>
      </Show>
      <Show when={q().error}>
        <LoadFailed what="the contract" error={q().error} retrying={q().isFetching} onRetry={() => q().refetch()} />
      </Show>

      <Show when={!q().isLoading && !q().error && !rows().length}>
        <p class="text-sm text-faint">{copy().empty}</p>
      </Show>

      <Show when={rows().length}>
        <div class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={rows()}>
            {(r) => (
              <div class="flex flex-col gap-1 px-3 py-2">
                <div class="flex items-center gap-2">
                  <span class="min-w-0 flex-1 truncate">
                    <CatalogKey namespace={r.ref.namespace} name={r.name} class="text-sm" />
                    <Show when={r.meta?.label}>
                      <span class="ml-2 text-[11px] text-faint">{r.meta?.label}</span>
                    </Show>
                  </span>
                  <span class="badge badge-ghost badge-sm shrink-0 font-data">{r.meta?.data_type ?? "string"}</span>
                  <Show when={canDeclare() && editing() !== r.key}>
                    <Button
                      square
                      size="xs"
                      icon={Pencil}
                      label={`Edit ${r.name}`}
                      title="Edit"
                      disabled={rowSaving(key(), r.key)}
                      onClick={() => openEdit(r)}
                    />
                  </Show>
                  <Show when={canWithdraw()}>
                    <Button
                      square
                      size="xs"
                      icon={Trash}
                      label={`Withdraw ${r.name}`}
                      title="Withdraw"
                      disabled={busy()}
                      onClick={() => withdraw(r)}
                    />
                  </Show>
                </div>

                {/* canDeclare in the condition collapses a line left open when
                    the blade drops out of edit mode (Cancel resets nothing
                    here; the fact row is the only read-mode rendering). */}
                <Show
                  when={canDeclare() && editing() === r.key}
                  fallback={
                    <div class="flex items-center gap-2 text-[11px]">
                      <span class="text-faint">default</span>
                      <Show
                        when={r.line.default_value !== null && r.line.default_value !== undefined}
                        fallback={<span class="text-faint italic">no default</span>}
                      >
                        <span class="min-w-0 truncate font-data text-base-content/70">{displayValue(r.line.default_value)}</span>
                      </Show>
                      <span class="flex-1" />
                      <Show
                        when={r.line.required}
                        fallback={<span class="text-faint">optional</span>}
                      >
                        <span class="badge badge-outline badge-sm">required</span>
                      </Show>
                    </div>
                  }
                >
                  <div class="flex items-center gap-2">
                    <input
                      class="input input-bordered input-sm min-w-0 flex-1 font-data"
                      placeholder={isLifecycleDate(r.name) ? "default (YYYY-MM-DD), blank for none" : `default (${dataTypeOf(r.meta)}), blank for none`}
                      aria-label={`Default for ${r.name}`}
                      value={draftDefault()}
                      onInput={(e) => setDraftDefault(e.currentTarget.value)}
                    />
                    <label class="flex shrink-0 items-center gap-1.5 text-[11px] text-muted">
                      <input
                        type="checkbox"
                        class="checkbox checkbox-xs"
                        checked={draftRequired()}
                        onChange={(e) => setDraftRequired(e.currentTarget.checked)}
                      />
                      required
                    </label>
                    <Button square size="xs" intent="action" icon={Check} label={`Save ${r.name}`} title="Save" disabled={busy()} onClick={() => saveEdit(r)} />
                    <Button reads square size="xs" icon={X} label="Cancel" title="Cancel" onClick={() => setEditing(null)} />
                  </div>
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>

      <Show when={canDeclare()}>
        <Show
          when={declarable().length}
          fallback={<span class="text-[11px] text-faint">{lane().exhausted}</span>}
        >
          <div class="flex flex-col gap-1.5 rounded-box border border-dashed border-base-300 p-2.5">
            <select
              class="select select-bordered select-sm w-full"
              aria-label={lane().pickerLabel}
              value={addName()}
              onChange={(e) => setAddName(e.currentTarget.value)}
            >
              <option value="">{lane().pickerPrompt}</option>
              <For each={declarable()}>
                {(p) => <option value={optionValue(p)}>{p.label ? `${optionValue(p)} (${p.label})` : optionValue(p)}</option>}
              </For>
            </select>
            <Show when={addName()}>
              <div class="flex items-center gap-2">
                <input
                  class="input input-bordered input-sm min-w-0 flex-1 font-data"
                  placeholder={`default (${dataTypeOf(picked())}), blank for none`}
                  aria-label={lane().addDefaultLabel}
                  value={addDefault()}
                  onInput={(e) => setAddDefault(e.currentTarget.value)}
                />
                <label class="flex shrink-0 items-center gap-1.5 text-[11px] text-muted">
                  <input
                    type="checkbox"
                    class="checkbox checkbox-xs"
                    checked={addRequired()}
                    onChange={(e) => setAddRequired(e.currentTarget.checked)}
                  />
                  required
                </label>
                <Button square size="xs" intent="action" icon={Plus} label={lane().declareLabel} title="Declare" disabled={busy()} onClick={declare} />
                <Button reads square size="xs" icon={X} label="Cancel declaration" title="Cancel" onClick={resetAdd} />
              </div>
            </Show>
          </div>
        </Show>
      </Show>
    </div>
  );
}

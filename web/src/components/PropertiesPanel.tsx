import { untouched } from "../lib/follow_server";
import { baseline, createUnsure, type FieldMark } from "../lib/changes";
import ValueOrigin, { ValueOriginLine } from "./ValueOrigin";
import { CalcRuleLink } from "./RuleLink";
import { entityLabel } from "../lib/entities";
import { For, Show, createEffect, createMemo, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import { createStore } from "solid-js";
import { revalidated, useRead } from "../lib/read";
import { ownerPropertiesKeys } from "../lib/component_properties";
import {
  clearOwnerProperty,
  ownerProperties,
  ownerPropertiesQuery,
  setOwnerProperty,
  type EffectiveProperty,
  type PropertyOwner,
  type PropertyOwnerKind,
} from "../lib/owner_properties";
import { displayValue, parseInput, type ValueType } from "../lib/variables";
import { useMe, can } from "../lib/auth";
import { type BladeDef, type BladeEdit } from "../lib/blades";
import { describeError } from "../lib/format";
import { NoAnswerError } from "../api/client";
import FieldControl from "./FieldControl";
import BladeTitle from "./BladeTitle";
import { Check } from "./icons";
import type { Step } from "../lib/leave_guard";
import LoadFailed from "./LoadFailed";

// PropertiesPanel lists an owner's effective properties. A property comes from the
// owner's CLASSIFIER: the product a component is an instance of, the standard a
// system conforms to, or a location's location type. The classifier's contract
// declares the property, optionally with a default and a required flag, and the
// owner either inherits that default or overrides it (is_set marks the override). A
// property set directly on the owner that no contract declares is OFF CONTRACT
// (ad-hoc), and an owner with no classifier has only those, which is why the two
// groups render apart: the contract is the shared shape, the off-contract group is
// what this one owner says about itself.
//
// One panel serves all three arcs: the owner is named by the kind-shaped prop the
// call site sets (component / system / location), which selects the API arc, the
// authorization resource, and the copy. Every row renders through the shared
// FieldControl primitive, so the language matches the rest of the console: read mode
// is a slim value scan (an override reads with an accent dot and colour), edit mode
// is a stacked cell with an explicit Override switch, and a row drills in to its
// resolution blade (kind "property-resolution", through its onOpen). Editing is
// BATCHED: the panel registers one saver with the blade edit slot, so the blade's
// Save flushes every staged property alongside the owner's core facts. The switch on
// sets, the switch off clears; required properties are validated on that Save, not
// before.

// The per-kind language: the classifier that declares the contract, and how the
// owner refers to itself in the resolution chain. Everything operator-facing about
// an arc lives here, so adding an arc is a row, not a branch.
type OwnerCopy = {
  // The owner's own noun ("component"), for prose.
  owner: string;
  // The classifier's noun ("product"), for prose.
  classifier: string;
  // The panel's right-hand hint.
  hint: string;
  // The empty state: where properties come from when there is no contract and
  // nothing is set.
  empty: string;
  // The off-contract group's subtitle.
  offContract: string;
  // The resolution chain's own-value badge.
  self: string;
  // The chain's caption, read left to right.
  chain: string;
  // What the chain says when nothing declares the property.
  undeclared: string;
  // The chain's footer, on and off contract.
  fallsBack: string;
  removes: string;
};

const OWNER_COPY: Record<PropertyOwnerKind, OwnerCopy> = {
  component: {
    owner: "component",
    classifier: "product",
    hint: "the product contract, resolved",
    empty:
      "Nothing resolves for this component yet. A component's properties come from the product it is an instance of, plus anything set directly on it.",
    offContract: "set on this component, not declared by its product",
    self: "this component",
    chain: "contract default › reported › this component; the deepest set wins",
    undeclared: "the product does not declare this property",
    fallsBack: "The product's contract declares this property, so clearing the override falls back to what was last reported, else its default.",
    removes: "Nothing declares this property, so clearing it removes the value from the component.",
  },
  system: {
    owner: "system",
    classifier: "standard",
    hint: "the standard contract, resolved",
    empty:
      "Nothing resolves for this system yet. A system's properties come from the standard it conforms to, plus anything set directly on it.",
    offContract: "set on this system, not declared by its standard",
    self: "this system",
    chain: "contract default › reported › this system; the deepest set wins",
    undeclared: "the standard does not declare this property",
    fallsBack: "The standard's contract declares this property, so clearing the override falls back to what was last reported, else its default.",
    removes: "Nothing declares this property, so clearing it removes the value from the system.",
  },
  location: {
    owner: "location",
    classifier: "location type",
    hint: "the location type contract, resolved",
    empty:
      "Nothing resolves for this location yet. A location's properties come from its location type, plus anything set directly on it.",
    offContract: "set on this location, not declared by its location type",
    self: "this location",
    chain: "contract default › this location; the deepest set wins",
    undeclared: "the location type does not declare this property",
    fallsBack:
      "The location type's contract declares this property, so clearing the override falls back to its default.",
    removes: "Nothing declares this property, so clearing it removes the value from the location.",
  },
};

// The owner props, one per kind: a call site sets exactly the one it addresses, so
// `<PropertiesPanel system={name} />` reads as what it is. Kind order is the
// resolution order, and component is the fallback so an unset panel is still a
// component panel (its historic shape).
type OwnerProps = { component?: string; system?: string; location?: string };

export function ownerOf(props: OwnerProps): PropertyOwner {
  if (props.system) return { kind: "system", name: props.system };
  if (props.location) return { kind: "location", name: props.location };
  return { kind: "component", name: props.component ?? "" };
}

export default function PropertiesPanel(
  props: OwnerProps & {
    edit?: BladeEdit;
    onOpen?: (property: string) => void;
  },
): JSX.Element {
  const me = useMe();
  const owner = createMemo(() => ownerOf(props));
  const copy = () => OWNER_COPY[owner().kind];
  // Rows are edited inline; a background window-focus refetch would rebuild them
  // and discard an in-progress edit, so this panel does not refetch on focus.
  const q = useRead(ownerPropertiesQuery, () => [owner().kind, owner().name] as const, { refetchOnFocus: false });
  // A key the owner only observes or was told (#1297) has no declared or
  // calculated value: nothing here to show or edit, so it stands in the
  // Reconciliation panel, which reads these same rows, and not in this one.
  const resolves = (p: EffectiveProperty) => p.from_contract || p.is_set || !!p.source_rule_id;
  const live = createMemo<EffectiveProperty[]>(() => (q.data ?? []).filter(resolves));
  // Each row as it stood when the person first changed it, and the ones kept on
  // screen after someone else cleared them (#4203). Both go with edit mode.
  const seen = new Map<string, EffectiveProperty>();
  const kept = new Set<string>();
  // Rows changed since a Save last stored them, and the rows whose value the
  // server is known to have lost while the person holds one (#4404).
  const unsaved = new Set<string>();
  const over = new Set<string>();
  // For a row put back to what it was opened on: had the server already lost
  // that value when it was put back?
  const asked = new Map<string, Promise<boolean>>();
  // Writes that got no answer (lib/changes), and the rows they are on.
  const unsure = createUnsure<FieldMark>();
  const unanswered = new Set<string>();
  const rows = createMemo<EffectiveProperty[]>(() => {
    const now = live();
    if (!props.edit?.editing()) return now;
    const here = new Set(now.map((p) => p.property_type_name));
    const gone = [...Object.keys(drafts), ...Object.keys(overriding)].filter((name, i, all) => {
      const was = base.get(name);
      if (here.has(name) || !was || all.indexOf(name) !== i) return false;
      if (kept.has(name) || (overriding[name] && notStored(seen.get(name)!, false))) {
        kept.add(name);
        return true;
      }
      return false;
    });
    // Nothing declares or holds it now, so it reads as the owner's own.
    return [...now, ...gone.map((name) => ({ ...seen.get(name)!, from_contract: false, is_set: false, required: false, set_value: undefined, default_value: undefined, source_rule: undefined, source_rule_id: undefined, value_origin: undefined, reconciliation: undefined }))];
  });
  // What a Save makes of a row: nothing for one left to inherit (or blank),
  // else the value as read from the box. Two rows that save alike are the same
  // (lib/follow_server).
  // Blank counts as a value only on a row that was already set here: switching
  // such a row off clears it.
  const saved = (p: EffectiveProperty, was: { on: boolean }, f: { on: boolean; draft: string }) => {
    if (!f.on || (!was.on && f.draft.trim() === "")) return null;
    if (f.draft.trim() === "") return "";
    try {
      return parseInput(p.data_type as ValueType, f.draft, p.property_type_name);
    } catch {
      return f.draft;
    }
  };
  // The value a row leaves the owner holding, null for none of its own.
  const stores = (p: EffectiveProperty, f: { on: boolean; draft: string }) =>
    f.on && f.draft.trim() !== "" ? saved(p, f, f) : null;
  // What an untouched row shows for the server's read of it.
  const shown = (p: EffectiveProperty) => ({
    on: p.required && !hasDefault(p) ? true : p.is_set,
    draft: p.required && !hasDefault(p) && isReported(p) ? "" : resolvedStr(p),
  });
  // A row the person has touched is one field, its switch and value, and it
  // follows the rule every form save does (lib/follow_server).
  type Field = { on: boolean; draft: string };
  const base = new Map<string, Field>();
  const current = (p: EffectiveProperty): Field => ({ on: overridingOf(p), draft: draftOf(p) });
  const isPutBack = (p: EffectiveProperty, now: Field): boolean => {
    const name = p.property_type_name;
    const was = base.get(name);
    return !!was && unsaved.has(name) && !!seen.get(name)!.is_set && now.on && now.draft.trim() !== "" && untouched(saved(p, was, was), saved(p, was, now));
  };
  // Asked as the value is put back, never at Save: a clear that lands after the
  // person's last typing is newer than anything of theirs, and stands (#4404).
  const askIfLost = (p: EffectiveProperty, now: Field) => {
    const name = p.property_type_name;
    asked.delete(name);
    if (!isPutBack(p, now)) return;
    const o = owner();
    const answer = ownerProperties(o.kind, o.name).then((list) => {
      const gone = !list.some((x) => x.property_type_name === name && x.is_set);
      if (gone && base.has(name)) over.add(name);
      return gone;
    });
    asked.set(name, answer);
    // Unanswered, so Save asks again.
    answer.catch(() => { if (asked.get(name) === answer) asked.delete(name); });
  };
  // The one rule for a row that is not saved (#4404): it would save differently
  // from what it was opened on, or the person typed a value over one the server
  // had lost. `holds` is whether the server still has a value of the owner's own.
  const notStored = (p: EffectiveProperty, holds = p.is_set): boolean => {
    const name = p.property_type_name;
    const was = base.get(name);
    if (!was) return false;
    const now = current(p);
    if (!untouched(saved(p, was, was), saved(p, was, now))) return true;
    return !holds && over.has(name) && now.on && now.draft.trim() !== "";
  };
  // Typed with the server's value already gone from under the row.
  const typedOver = (p: EffectiveProperty) => {
    const name = p.property_type_name;
    if (!p.is_set && seen.get(name)!.is_set) over.add(name);
  };
  // Touching a row holds what it shows, so a read cannot move it from under.
  const remember = (p: EffectiveProperty) => {
    const name = p.property_type_name;
    unsaved.add(name);
    if (base.has(name)) return;
    const was = current(p);
    base.set(name, was);
    seen.set(name, { ...p });
    setOverriding((s) => { s[name] = was.on; });
    setDrafts((s) => { s[name] = was.draft; });
  };
  // A read: a row that holds its base again is let go, and shows the server's.
  createEffect(live, (now) => {
    for (const p of now) {
      const name = p.property_type_name;
      const was = base.get(name);
      // A lost write is what the person asked for, until a Save reads it.
      if (!was || notStored(p) || unanswered.has(name)) continue;
      // Nothing new from the server: the row is left as typed.
      if (untouched(was, shown(p))) continue;
      base.delete(name);
      seen.delete(name);
      kept.delete(name);
      unsaved.delete(name);
      over.delete(name);
      setOverriding((s) => { delete s[name]; });
      setDrafts((s) => { delete s[name]; });
    }
  });
  const contract = createMemo(() => rows().filter((p) => p.from_contract));
  // A property a calc rule writes that nothing declares (#999, #1018): the
  // owner's value as the rule derived it, not one it set, so it is shown
  // apart and read-only, linked to the rule.
  const calculatedOnly = (p: EffectiveProperty) => !p.from_contract && !p.is_set && !!p.source_rule_id;
  const calculated = createMemo(() => rows().filter(calculatedOnly));
  const adhoc = createMemo(() => rows().filter((p) => !p.from_contract && !calculatedOnly(p)));
  const editing = () => props.edit?.editing() ?? false;
  // Both writes are the owner's own: setting or clearing a property is an update of
  // the component / system / location, not of the classifier's contract.
  const canWrite = () => can(me.data, owner().kind, "update");
  // Rows accept input only in edit mode and only with the update permission.
  const editable = () => editing() && canWrite();

  // Per-property staged edit state: the override switch, the draft value, a write
  // error, and a required-validation flag (set only on a submit attempt).
  const [overriding, setOverriding] = createStore<Record<string, boolean>>({});
  const [drafts, setDrafts] = createStore<Record<string, string>>({});
  const [errs, setErrs] = createStore<Record<string, string | undefined>>({});
  const [invalid, setInvalid] = createStore<Record<string, boolean>>({});

  // A row with no current value has no origin to show: where a value was only
  // observed, the origin sits beside it in Reconciliation (#2864).
  const hasValue = (p: EffectiveProperty) => p.value !== null && p.value !== undefined;
  const resolvedStr = (p: EffectiveProperty) => (p.value !== null && p.value !== undefined ? displayValue(p.value) : "");
  const hasDefault = (p: EffectiveProperty) => p.default_value !== null && p.default_value !== undefined;
  // A required property with no contract default is always overridden: there is
  // nothing to inherit, so the owner must carry the value itself. A required
  // property that HAS a default toggles like any other, because the default already
  // satisfies the requirement; forcing it on would pin a redundant override and
  // silently stop the owner following the contract's default.
  const overridingOf = (p: EffectiveProperty) =>
    p.required && !hasDefault(p) ? true : (p.property_type_name in overriding ? overriding[p.property_type_name] : p.is_set);
  // The override input seeds from the resolved value. A forced override (a
  // required property with no default) starts blank over a reading, so a Save
  // never declares a value nobody typed.
  const draftOf = (p: EffectiveProperty) => {
    if (p.property_type_name in drafts) return drafts[p.property_type_name];
    return p.required && !hasDefault(p) && isReported(p) ? "" : resolvedStr(p);
  };

  // Leaving edit mode (Cancel, or the refetch after a committed Save) discards all
  // staged state so the rows re-seed from the effective values.
  createEffect(editing, (isEditing) => {
    if (!isEditing) {
      seen.clear();
      kept.clear();
      unsaved.clear();
      over.clear();
      asked.clear();
      unsure.clear();
      unanswered.clear();
      base.clear();
      setOverriding(() => ({}));
      setDrafts(() => ({}));
      setErrs(() => ({}));
      setInvalid(() => ({}));
    }
  });

  // The Properties panel contributes one saver to the blade's Save. It validates
  // required properties first, setting the per-row invalid flag and aborting before
  // any write, so the red box appears only on a submit attempt. Then it applies: an
  // override switched on sets its value (idempotent, so a retry is safe), an
  // override switched off (or left blank) clears back to the contract default. A
  // write error aborts and keeps the blade in edit.
  const flush = async (step: Step) => {
    setInvalid(() => ({}));
    let anyInvalid = false;
    for (const p of rows()) {
      if (!p.required) continue;
      const empty = overridingOf(p) ? draftOf(p).trim() === "" : !hasDefault(p);
      if (empty) { setInvalid((s) => { s[p.property_type_name] = true; }); anyInvalid = true; }
    }
    if (anyInvalid) {
      const missing = "A required property is missing a value.";
      throw Object.assign(new Error(missing), { detail: missing });
    }

    // Thrown as it came, so its reason and its kind reach whoever reports the
    // save; a lost answer goes before a refusal, since it may have saved (#4180).
    let failed: unknown;
    setErrs(() => ({}));
    const { kind, name } = owner();
    // A row changed back to what it was opened on sends nothing, unless the
    // server has since lost that value. Only the server knows, so it is asked
    // where the answer would matter.
    // What the save was pressed with, taken before anything is awaited: leaving
    // the edit meanwhile empties the rows' own state.
    const pressed = rows().map((p) => ({
      p,
      sent: current(p),
      was: base.get(p.property_type_name),
      changed: notStored(p),
      holds: !!p.is_set,
    }));
    const waits = rows().filter((p) => !unanswered.has(p.property_type_name) && isPutBack(p, current(p))).map((p) => {
      if (!asked.has(p.property_type_name)) askIfLost(p, current(p));
      return [p.property_type_name, asked.get(p.property_type_name)!] as const;
    });
    // A save with no answer is read again before anything is compared with it
    // (lib/changes); a read that fails stops the Save.
    const got = await unsure.settle(() => ownerProperties(kind, name));
    for (const m of got?.marks ?? []) {
      const row = pressed.find((r) => r.p.property_type_name === m.field);
      unanswered.delete(m.field);
      // Not a row this person has in hand, so nothing is asked of it.
      if (!row?.was) continue;
      const now = got!.now.find((x) => x.property_type_name === m.field);
      const stored = now?.is_set ? now.set_value : null;
      const wants = stores(row.p, row.sent);
      const from = baseline(m, stored, wants);
      row.changed = !untouched(from, wants);
      row.holds = stored !== null;
      row.was = from === null ? { on: false, draft: "" } : { on: true, draft: displayValue(from) };
      over.delete(m.field);
      if (base.has(m.field)) {
        base.set(m.field, row.was);
        seen.set(m.field, { ...seen.get(m.field)!, is_set: row.holds });
      }
    }
    const lost = new Set<string>();
    // A check that cannot be read is its own row's failure (#4518).
    const unread = new Map<string, unknown>();
    for (const [n, gone] of waits) {
      try {
        if (await gone) lost.add(n);
      } catch (e) {
        unread.set(n, e);
      }
    }
    for (const { p, sent, was, changed, holds } of pressed) {
      const property = p.property_type_name;
      const fail = (e: unknown) => {
        const msg = describeError(e);
        setErrs((s) => { s[property] = msg; });
        if (!failed || (e instanceof NoAnswerError && e.mayHaveLanded)) failed = e;
      };
      if (!changed && !lost.has(property)) {
        if (unread.has(property)) fail(unread.get(property));
        continue;
      }
      const send = async (write: () => Promise<unknown>, value: unknown) => {
        try {
          await step(unsure.sent({ field: property, sent: value, was: holds && was ? stores(p, was) : null }, write()));
        } catch (e) {
          if (e instanceof NoAnswerError) unanswered.add(property);
          throw e;
        }
      };
      try {
        if (!sent.on || sent.draft.trim() === "") {
          // Inherit: clear a declared value. An unset property is a no-op.
          if (holds) await send(() => clearOwnerProperty(kind, name, property), null);
        } else {
          const value = parseInput(p.data_type as ValueType, sent.draft, property);
          await send(() => setOwnerProperty(kind, name, property, value), value);
        }
        // Gone when the edit was left: there is no row state to move on.
        if (base.has(property)) {
          base.set(property, sent);
          seen.set(property, { ...seen.get(property)!, is_set: sent.on && sent.draft.trim() !== "" });
        }
        unsaved.delete(property);
        over.delete(property);
      } catch (e) {
        fail(e);
      }
    }
    await revalidated(ownerPropertiesKeys(owner().kind, owner().name));
    if (failed) throw failed;
  };
  const off = props.edit?.onSave(flush, () => rows().some((p) => notStored(p)));
  onCleanup(() => off?.());

  // One row: the shared control, plus this property's write error when the last
  // flush could not commit it.
  const propRow = (p: () => EffectiveProperty, first: () => boolean) => (
    <div data-property={p().property_type_name}>
      <FieldControl
        label={entityLabel({ name: p().property_type_name, label: p().label })}
        dataType={p().data_type as ValueType}
        resolved={resolvedStr(p())}
        isSet={p().is_set}
        inheritedAs={isReported(p()) ? "reported" : undefined}
        required={p().required}
        editing={editable()}
        overriding={overridingOf(p())}
        draft={draftOf(p())}
        invalid={invalid[p().property_type_name]}
        canToggle={canWrite()}
        canRevert={canWrite()}
        onToggle={(on) => {
          remember(p());
          // As typing does: on again over a value the server has lost (#4404).
          if (on) typedOver(p());
          setOverriding((s) => { s[p().property_type_name] = on; });
          // A yes or no switch reads "false" when blank, so Override on stores
          // the false it shows (#4404).
          const draft = on && p().data_type === "bool" && draftOf(p()).trim() === "" ? "false" : draftOf(p());
          if (draft !== draftOf(p())) setDrafts((s) => { s[p().property_type_name] = draft; });
          askIfLost(p(), { on, draft });
        }}
        // Typing pins the switch on, so a row someone else clears keeps its input.
        onInput={(v) => { remember(p()); typedOver(p()); setOverriding((s) => { s[p().property_type_name] = true; }); setDrafts((s) => { s[p().property_type_name] = v; }); askIfLost(p(), { on: true, draft: v }); }}
        onDrillIn={props.onOpen ? () => props.onOpen?.(p().property_type_name) : undefined}
        first={first()}
        aside={hasValue(p()) ? <ValueOrigin quiet noRule origin={p().value_origin} /> : undefined}
      />
      <Show when={p().source_rule_id && !p().is_set}>
        <div class="px-3 pb-2 text-[11px] text-faint">
          calculated <CalcRuleLink name={p().source_rule!} id={p().source_rule_id!} />
        </div>
      </Show>
      <Show when={errs[p().property_type_name]}>
        <div class="px-3 pb-2 text-[11px] text-error">{errs[p().property_type_name]}</div>
      </Show>
    </div>
  );

  return (
    <div class="flex flex-col gap-2">
      <div class="flex items-baseline justify-between gap-2">
        <span class="eyebrow">Properties</span>
        <span class="shrink-0 text-[10.5px] text-faint">{copy().hint}</span>
      </div>
      <Show when={q.error}>
        <LoadFailed what="properties" error={q.error} retrying={q.isFetching} onRetry={() => q.refetch()} />
      </Show>
      {/* The empty line is the claim that nothing resolves: it never shows
          while the owner has rows the Reconciliation table above lists from
          this same read (#2439). */}
      <Show when={!q.isLoading && !q.error && !rows().length && !(q.data ?? []).length}>
        <p class="text-sm text-faint">{copy().empty}</p>
      </Show>
      <Show when={contract().length}>
        <div class="overflow-hidden rounded-box border border-base-300">
          <For each={contract()} keyed={(p) => p.property_type_name}>{(p, i) => propRow(p, () => i() === 0)}</For>
        </div>
      </Show>
      {/* Off-contract values are the owner's own, so they group apart behind a
          dashed border: nothing declares them, and clearing one removes it. */}
      <Show when={calculated().length}>
        <div class="flex flex-col gap-1" role="group" aria-label="Calculated properties">
          <div class="flex items-baseline gap-2">
            <span class="text-[10.5px] font-semibold uppercase tracking-wide text-faint">Calculated</span>
            <span class="text-[10.5px] text-faint">Derived by a calc rule; change the rule, not the value.</span>
          </div>
          <div class="overflow-hidden rounded-box border border-base-300">
            <For each={calculated()} keyed={(p) => p.property_type_name}>
              {(p, i) => (
                <div data-property={p().property_type_name} class={["flex items-baseline gap-2 px-3 py-2 text-sm", { "border-t border-base-300": i() > 0 }]}>
                  <span class="text-base-content/70">{entityLabel({ name: p().property_type_name, label: p().label })}</span>
                  <span class="font-data text-[12px]">{resolvedStr(p())}</span>
                  <span class="ml-auto flex items-baseline gap-1.5"><CalcRuleLink name={p().source_rule!} id={p().source_rule_id!} /><Show when={hasValue(p())}><ValueOrigin quiet noRule origin={p().value_origin} /></Show></span>
                </div>
              )}
            </For>
          </div>
        </div>
      </Show>
      <Show when={adhoc().length}>
        <div class="flex flex-col gap-1" role="group" aria-label="Off contract properties">
          <div class="flex items-baseline gap-2">
            <span class="text-[10.5px] font-semibold uppercase tracking-wide text-faint">Off contract</span>
            <span class="text-[10.5px] text-faint">{copy().offContract}</span>
          </div>
          <div class="overflow-hidden rounded-box border border-dashed border-base-300">
            <For each={adhoc()} keyed={(p) => p.property_type_name}>{(p, i) => propRow(p, () => i() === 0)}</For>
          </div>
        </div>
      </Show>
    </div>
  );
}

// Whether a row stands at what was last observed (#3343): a contract property
// the owner has not set, that no calc rule writes and something has read.
const isReported = (p: EffectiveProperty) =>
  p.from_contract && !p.is_set && !p.source_rule_id && p.reconciliation?.is != null;

// The blade id encodes the owner (kind and name) and the property name, so the
// blade body can re-resolve the property from the id alone (blades carry only
// { kind, id }). The property name is the catalog key, which the drill-in surfaces
// (the row shows the label); no owner kind, owner name, or property name
// contains a space.
export const ownerPropertyBladeId = (owner: PropertyOwner, property: string): string =>
  `${owner.kind} ${owner.name} ${property}`;

// The component-shaped shorthand, for the component call sites.
export const propertyBladeId = (component: string, property: string): string =>
  ownerPropertyBladeId({ kind: "component", name: component }, property);

function splitPropertyBladeId(id: string): { owner: PropertyOwner; property: string } {
  const [kind, name, ...rest] = id.split(" ");
  // An unknown kind reads as a component, so a malformed id degrades to the
  // historic shape rather than rendering an undefined vocabulary.
  const known = kind in OWNER_COPY ? (kind as PropertyOwnerKind) : "component";
  return { owner: { kind: known, name: name ?? "" }, property: rest.join(" ") };
}

// propertyResolutionBlade renders one property's resolution on the shared blade
// stack. It re-resolves the effective properties for the owner encoded in the id
// and picks out the named property, so it renders from the id alone across a
// refetch (the shared-stack contract).
export const propertyResolutionBlade: BladeDef = {
  Title: (p) => <PropertyBladeTitle id={p.id} />,
  Body: (p) => <PropertyResolutionBody id={p.id} />,
};

function usePropertyOf(id: () => string) {
  const parts = createMemo(() => splitPropertyBladeId(id()));
  const q = useRead(ownerPropertiesQuery, () => [parts().owner.kind, parts().owner.name] as const, { refetchOnFocus: false });
  const property = createMemo<EffectiveProperty | undefined>(() =>
    (q.data ?? []).find((p) => p.property_type_name === parts().property),
  );
  return { key: () => parts().property, kind: () => parts().owner.kind, property };
}

function PropertyBladeTitle(p: { id: string }): JSX.Element {
  const { key, property } = usePropertyOf(() => p.id);
  // An effective property names its type in property_type_name rather than in
  // `name`, so it is mapped onto the triad here rather than hand-rolling the
  // heading rule. Falls back to the raw key until it resolves (or if it is gone).
  const row = () => {
    const r = property();
    return r ? { name: r.property_type_name, label: r.label } : undefined;
  };
  return <BladeTitle row={row} fallback={key()} />;
}

function PropertyResolutionBody(p: { id: string }): JSX.Element {
  const { kind, property } = usePropertyOf(() => p.id);
  return (
    <Show
      when={property()}
      fallback={<p class="text-sm text-faint">This property is no longer on the {OWNER_COPY[kind()].owner}.</p>}
    >
      {(prop) => <PropertyResolutionDetail kind={kind()} property={prop()} />}
    </Show>
  );
}

// PropertyResolutionDetail is the blade content: the key/type meta line, then the
// deepest-wins resolution chain (the classifier contract's default, then this
// owner). It reuses the field drill-in's row language (a tier badge, the value, a
// winner check) so the two read as siblings. An off-contract property has no
// contract step to shadow: its only step is the owner itself.
function PropertyResolutionDetail(props: { kind: PropertyOwnerKind; property: EffectiveProperty }): JSX.Element {
  const p = () => props.property;
  const copy = () => OWNER_COPY[props.kind];
  const isSet = () => p().is_set;
  const onContract = () => p().from_contract;
  const hasDefault = () => p().default_value !== null && p().default_value !== undefined;
  const reported = () => isReported(p());
  const fromDefault = () => !isSet() && !reported();
  return (
    <div class="flex flex-col gap-5">
      <ValueOriginLine origin={p().value_origin} />
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-faint">
        <span>key <span class="font-data text-base-content/70">{p().property_type_name}</span></span>
        <span>type <span class="font-data text-base-content/70">{p().data_type}</span></span>
        <span class="badge badge-sm badge-ghost">{onContract() ? "on contract" : "off contract"}</span>
      </div>

      <div class="flex flex-col gap-1.5">
        <span class="eyebrow">Resolution</span>
        <p class="text-[11px] text-faint">{copy().chain}</p>
        <div class="overflow-hidden rounded-box border border-base-300">
          {/* The contract default: shadowed (struck, dim) once the owner overrides
              it, and absent entirely for an off-contract property. */}
          <Show
            when={onContract()}
            fallback={
              <div class="flex items-center gap-2 px-3 py-2">
                <span class="badge badge-ghost badge-sm shrink-0">no contract</span>
                <span class="min-w-0 flex-1 text-sm text-faint">{copy().undeclared}</span>
              </div>
            }
          >
            <div class="flex items-center gap-2 px-3 py-2">
              <span class={["badge badge-sm shrink-0", { "badge-primary": fromDefault(), "badge-ghost": !fromDefault() }]}>contract default</span>
              <span class={["min-w-0 flex-1 truncate font-data text-sm", { "text-faint line-through": isSet() }]}>
                {hasDefault() ? displayValue(p().default_value) : "—"}
              </span>
              <Show when={fromDefault()}><span class="shrink-0 text-primary"><Check size={14} /></span></Show>
            </div>
          </Show>
          {/* What was last read stands in front of the default (#3343). */}
          <Show when={reported()}>
            <div class="flex items-center gap-2 border-t border-base-300 px-3 py-2">
              <span class="badge badge-primary badge-sm shrink-0">reported</span>
              <span class="min-w-0 flex-1 truncate font-data text-sm">{displayValue(p().value)}</span>
              <span class="shrink-0 text-primary"><Check size={14} /></span>
            </div>
          </Show>
          {/* This owner: the winner whenever it declares a value of its own. */}
          <div class="flex items-center gap-2 border-t border-base-300 px-3 py-2">
            <span class={["badge badge-sm shrink-0", { "badge-primary": isSet(), "badge-ghost": !isSet() }]}>{copy().self}</span>
            <span class={["min-w-0 flex-1 truncate font-data text-sm", { "text-faint": !isSet() }]}>
              {isSet() ? displayValue(p().set_value) : "not set"}
            </span>
            <Show when={isSet()}><span class="shrink-0 text-primary"><Check size={14} /></span></Show>
          </div>
        </div>
        <p class="text-[11px] text-faint">
          <Show when={onContract()} fallback={copy().removes}>{copy().fallsBack}</Show>
        </p>
      </div>
    </div>
  );
}

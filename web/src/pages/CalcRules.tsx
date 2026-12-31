import { bindingsQuery } from "../lib/rule_bindings";
import { For, Show, createContext, createMemo, createSignal, createUniqueId, useContext } from "solid-js";
import { createUnsure, fieldMarks, hasChanges, rebase, type FieldMark } from "../lib/changes";
import { SAVED_REST, tellCreatedBeforeTyping } from "../lib/late_typing";
import { useDrawerDraft } from "../lib/drawerdraft";
import type { JSX } from "@solidjs/web";
import { createStore } from "solid-js";

import { revalidate } from "@solidjs/router";
import { revalidated, setRead, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import CatalogRef, { KeyRef } from "../components/CatalogRef";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import KeyPicker from "../components/KeyPicker";
import ExpressionField from "../components/ExpressionField";
import ExpressionNotes from "../components/ExpressionNotes";
import Button from "../components/Button";
import { identityColumn } from "../components/IdentityCell";
import { Ban, Pencil, Plus, RotateCcw, Save, X } from "../components/icons";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { useMe, can, canFleet } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError, fmtTime, rel } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { propertiesQuery, PROPERTY_DATA_TYPES, type PropertyDataType, createProperty } from "../lib/properties";
import { metricTypesQuery, createMetricType } from "../lib/metric_types";
import {
  type CalcDraft,
  type CalcOwnerState,
  type CalcRule,
  type OwnerKind,
  calcRulesQuery,
  boundInputs,
  calcStateQuery,
  calcStarters,
  createCalcBody,
  createCalcRule,
  deleteCalcRule,
  draftFromCalcRule,
  draftFields,
  emptyCalcDraft,
  hasErrors,
  hiddenWords,
  inputKeyLabel,
  liveWords,
  previewCalcBody,
  previewCalcRule,
  listCalcRules,
  renameCalcRule,
  ruleFields,
  updateCalcBody,
  updateCalcRule,
  validateCalcDraft,
  withInputKey,
  calcOwnerHref,
  calcRowId,
  findCalcRow,
} from "../lib/calc_rules";
import { confirmDelete } from "../lib/confirm";
import Tooltip from "../components/ui/Tooltip";
import Truncate from "../components/ui/Truncate";
import { catalogAddress } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import RuleBindings from "../components/RuleBindings";
import TierFilter from "../components/TierFilter";
import type { Chip } from "../lib/predicate";
import RulePreview, { pointBody } from "../components/RulePreview";
import { fromCalcPreview } from "../lib/rule_preview";
import { withBase } from "../lib/base";
import { createFormSave, whenGone } from "../lib/leave_guard";

// Calc rules (Catalog > Actions > Calc rules, #999, #1018; epic #525): the
// calc rule catalog, a sibling of Rules and Severity in the catalog's Actions
// group, as each catalog there is its own page. A calc rule derives one
// output key on each owner where it is bound (a component, or a system from
// its slot-bound members) by an expression over its inputs, each bound by an
// alias as the list of its current values; the server's tick computes it and
// writes the result as a calculated sample. Each row reads its reduce (the
// expression, as code) and its live counts (owners computed, pending, without
// inputs, failing, over the owners the caller may read); a row opens a blade
// with the state per owner, in the server's order; New and Edit open the one
// form in a Drawer: the inputs (a key, its alias pre-filled), the expression
// editor with starters, and a preview that computes the draft now
// without saving. Writing a rule needs an all-scope grant (canFleet), as for
// event rules.

export const CALC_HINTS = {
  owner:
    "What the rule derives a value on: each component, or each system, reading the system's slot-bound members (the components assigned to its slots). It computes where it is bound. Fixed when the rule is created.",
  inputs:
    "The keys the rule reads, each by an alias its expression uses: picking a key fills the alias from its name, and you may shorten it (t, call, people). A key is a property or a metric, held by its id, so renaming it changes nothing here; health is never an input.",
  instance:
    "Read one instance of the key: outlet 3 of a PDU's outlet-state is instance 3, and the alias is that one value alone. Leave it empty to read every instance. One key may be read at two instances, each its own input.",
  reduce:
    "An expression over the inputs' aliases. Each alias is the list of the input's current values: one per instance on a component (one value when it has one), every member's on a system. Fold a list with max, min, avg, sum, len, majority, any or all; on a system, members is one record per member, each with value.<alias> and has.<alias>.",
  output:
    "The property or metric the rule writes, on each owner, as a calculated sample naming the rule. Not one a collection writes, and not one another enabled rule writes; its type is the type the reduce must yield.",
  state:
    "What the rule last did on each owner you can read: the value it wrote, what it found no value of, the members it skipped, and whether the owner is waiting for the next tick (about a second).",
  previewSaved:
    "Computes the rule now, without writing anything: at the point you pick, else on the owners its bindings reach that you can read. For each, the value it would write and whether that differs from what the owner holds.",
  preview:
    "Computes this draft now on the owners you can read, with the same reduce the server runs, without saving or writing anything: the value it would write, and whether that differs from what the owner holds.",
  enabled: "A disabled rule computes nothing and keeps nothing pending; its last values stay on its owners. Enabling it recomputes every owner it is bound to.",
  official: "Official rules ship with Omniglass and update with it, so they are read-only. Author your own beside them.",
  name:
    "A lowercase kebab name, e.g. busy-flag: the address an operator types and a link carries. Renaming it breaks bookmarks and external references; inside the platform nothing moves, and past samples keep the name they were written under.",
  binding:
    "A calc rule is its output's one writer: two writers would mix their values on an owner by whichever came last, so a key another enabled rule writes, or one a collection writes, is refused.",
  noMembers: "This system has no slot-bound members, so the rule writes nothing: the last value it wrote stays, unsupported, until a member returns.",
} as const;

const LIST_POLL_MS = 10_000;
const DETAIL_POLL_MS = 5_000;

function originBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

// writesCell is the key a rule writes, its tier and lane beneath.
function writesCell(r: CalcRule): JSX.Element {
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <Tooltip as="span" class="block max-w-full truncate font-data text-[12px]" content={r.output_key}>{r.output_key}</Tooltip>
      <span class="truncate text-[11px] text-faint"><span>{r.owner_kind}</span>{" · "}{r.output_lane}</span>
    </span>
  );
}

function inputsCell(r: CalcRule): JSX.Element {
  return (
    <Tooltip as="span" tabIndex={0} class="flex min-w-0 flex-col leading-snug" content={r.inputs.map((i) => `${i.alias} = ${inputKeyLabel(i)}`).join(", ")}>
      <For each={r.inputs.slice(0, 2)}>
        {(i) => (
          <span class="truncate text-[12px]">
            <span class="font-data text-faint">{i.alias}</span> <span class="font-data">{inputKeyLabel(i)}</span>
          </span>
        )}
      </For>
      <Show when={r.inputs.length > 2}>
        <span class="text-[11px] text-faint">and {r.inputs.length - 2} more</span>
      </Show>
    </Tooltip>
  );
}

function ReduceCell(p: { rule: CalcRule }): JSX.Element {
  return (
    <Show
      when={!p.rule.calc_error}
      fallback={
        <Tooltip as="span" tabIndex={0} data-calc-error={p.rule.name} class="text-[12px] leading-snug text-error" content={p.rule.calc_error!.message}>
          reduce does not compile
        </Tooltip>
      }
    >
      <Truncate as="code" class="font-data text-[12px]" text={p.rule.reduce.expr} />
    </Show>
  );
}

// The live state at a glance, from the counts on the list row: computed owners
// in the success hue, pending in info, owners it wrote nothing for in warning,
// failing owners in error; a disabled rule says so first.
function CalcLive(p: { rule: CalcRule }): JSX.Element {
  const r = () => p.rule;
  const me = useMe();
  // The counts are of the owners the reader may read, so a number, and "nothing
  // yet", are given only to one who may read them all (#4100).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const say = (n: number, word: string) => (counted() ? `${n} ${word}` : word);
  return (
    <Tooltip as="span" tabIndex={0} class="inline-flex flex-wrap items-center gap-1" data-live={r().name} content={counted() ? liveWords(r()) : undefined}>
      <Show when={!r().enabled}>
        <span class="badge badge-ghost badge-sm">disabled</span>
      </Show>
      <Show when={r().owners_computed > 0}>
        <span class="badge badge-soft badge-success badge-sm whitespace-nowrap tabular-nums">{say(r().owners_computed, "computed")}</span>
      </Show>
      <Show when={r().owners_pending > 0}>
        <span class="badge badge-soft badge-info badge-sm whitespace-nowrap tabular-nums">{say(r().owners_pending, "pending")}</span>
      </Show>
      <Show when={r().owners_unsupported > 0}>
        <span class="badge badge-soft badge-warning badge-sm whitespace-nowrap tabular-nums">{say(r().owners_unsupported, "without inputs")}</span>
      </Show>
      <Show when={r().owners_failed > 0}>
        <span class="badge badge-soft badge-error badge-sm whitespace-nowrap tabular-nums">{say(r().owners_failed, "failing")}</span>
      </Show>
      <Show when={counted() && r().enabled && r().owners_computed + r().owners_pending + r().owners_unsupported + r().owners_failed === 0}>
        <span class="text-[12px] text-faint">nothing yet</span>
      </Show>
    </Tooltip>
  );
}

type CalcUi = { openEdit: (id: string) => void };
const CalcUiContext = createContext<CalcUi | null>(null);

export default function CalcRules(): JSX.Element {
  const me = useMe();
  const rules = useRead(calcRulesQuery, undefined, { refetchInterval: LIST_POLL_MS });
  const rows = () => (rules.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const canCreate = () => canFleet(me.data, "rule", "create");
  const blades = createBladeController();
  const [editing, setEditing] = createSignal<string | null>(null);
  // The filter's chips, which the tier control reads and sets too.
  const [chips, setChips] = createSignal<Chip[]>([]);
  // The edit drawer holds its rule by uuid, so a rename leaves it open. Every
  // other address here is a row address (calcRowId): a component rule and a
  // system rule may share a name, and each opens its own tier.
  const editRow = () => rules.data?.find((r) => r.id === editing());
  const backToBlade = (id: string) => {
    setEditing(null);
    blades.push({ kind: "calc-rule", id });
  };
  // A link names a calc rule through the list's drawer address (/calc-rules?open=<name
  // or uuid>, drawerHref): a calculated value on a component or a system points at the
  // rule that derived it. The older ?rule= still opens.

  const columns: FlatColumn<CalcRule>[] = [
    identityColumn<CalcRule>(),
    // The tier rides under what a rule writes ("system · metric"), and the
    // All / Component / System control above filters by it (#3329).
    { key: "inputs", label: "Reads", width: "132px", sortVal: (r) => r.inputs[0]?.key ?? "", cell: inputsCell },
    { key: "reduce", label: "Reduce", width: "100px", cell: (r) => <ReduceCell rule={r} /> },
    { key: "output", label: "Writes", width: "130px", sortVal: (r) => `${r.owner_kind} ${r.output_key}`, cell: writesCell },
    { key: "live", label: "Live", width: "120px", cell: (r) => <CalcLive rule={r} /> },
    { key: "official", label: "Origin", width: "75px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
  ];

  return (
    <CalcUiContext value={{ openEdit: (id) => { blades.close(); setEditing(id); } }}>
      <div class="flex min-h-full flex-col gap-4">
        <FlatList<CalcRule>
          config={{
            entity: { name: "calc rule", plural: "calc rules" },
            // The columns hold their widths, Name taking the rest above its floor.
            fixedLayout: true,
            rows,
            loading: () => rules.isPending,
            error: () => rules.error,
            filterKeys: [
              { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
              { key: "tier", type: "string", hint: "exact", get: (r) => r.owner_kind, values: () => ["component", "system"] },
              { key: "writes", type: "string", hint: "exact", get: (r) => r.output_key, values: () => [...new Set(rows().map((r) => r.output_key))] },
              { key: "enabled", type: "string", hint: "exact", get: (r) => (r.enabled ? "enabled" : "disabled"), values: () => ["enabled", "disabled"] },
            ],
            filterPlaceholder: "filter by name, output…",
            chips,
            onChips: setChips,
            columns,
            empty: "No calc rules yet. A calc rule derives a value from others: whether a component is busy from its call state and occupancy, a system's average temperature from its members.",
            rowId: calcRowId,
            rowFind: findCalcRow,
            rowAlt: (r) => r.id,
            legacyParam: "rule",
            blades: { registry: { "calc-rule": calcRuleBlade }, rootKind: "calc-rule", controller: blades },
            railExtra: () => (
              <>
                <TierFilter chips={chips} onChips={setChips} />
                <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-faint">
                  What a calc rule does
                  <InfoTip
                    label="calc rules"
                    text="A calc rule derives a value from others: it reads named inputs on each component where it is bound, or on the slot-bound members of each system where it is bound, folds them into one value, and writes it as a calculated sample of its output key, which event rules then evaluate like any other. It recomputes within about a second of an input changing. Live counts refresh every few seconds."
                  />
                </span>
              </>
            ),
            create: canCreate()
              ? { label: "New rule", can: canCreate, body: (ctx) => <CalcRuleForm mode="create" onSaved={(r) => ctx.select(r)} /> }
              : undefined,
          }}
        />
      </div>
      <Show when={editing() ? editRow() : undefined}>
        {(r) => {
          // Closed while unanswered: the late answer moves nothing (#4180).
          const gone = whenGone();
          return (
            <Drawer open={true} onClose={() => backToBlade(calcRowId(r()))} title={<span>Edit {entityLabel(r())}</span>}>
              <CalcRuleForm
                mode="edit"
                rule={r()}
                onSaved={async (saved) => {
                  await revalidated(calcRulesQuery.key);
                  if (!gone()) backToBlade(calcRowId(saved));
                }}
              />
            </Drawer>
          );
        }}
      </Show>
    </CalcUiContext>
  );
}

// useCalcLookup reads one rule from the list by its row address (a system
// rule's carries system:) or a uuid, and whether the list has loaded, so a
// blade says "not found" only once it knows.
function useCalcLookup(ref: string): { row: () => CalcRule | undefined; loaded: () => boolean } {
  const rules = useRead(calcRulesQuery);
  return { row: () => findCalcRow(rules.data, ref), loaded: () => rules.isSuccess };
}

// The title reads the row once (see Rules' RuleBladeTitle on why it is not
// inlined as a prop).
function CalcBladeTitle(p: { name: string }): JSX.Element {
  const row = useCalcLookup(p.name).row;
  return <BladeTitle row={row} fallback={p.name} />;
}

export const calcRuleBlade: BladeDef = {
  Title: (p) => <CalcBladeTitle name={p.id} />,
  Body: (p) => <CalcBladeBody name={p.id} />,
};

// The most skipped members named per key on a state row; the rest counted.
const SKIPPED_NAMES = 4;
// The owners a blade lists at first, in the server's order (failing,
// pending, missing, valued); "and N more" asks the route for the rest, up to
// its most.
const STATE_ROWS = 12;
const STATE_ALL = 1000;

function skippedByKey(ms: CalcOwnerState["skipped"]): { key: string; members: CalcOwnerState["skipped"] }[] {
  const out: { key: string; members: CalcOwnerState["skipped"] }[] = [];
  for (const m of ms) {
    const g = out.find((x) => x.key === m.key);
    if (g) g.members.push(m);
    else out.push({ key: m.key, members: [m] });
  }
  return out;
}

function stateValue(v: unknown): string {
  return v === undefined || v === null ? "" : typeof v === "string" ? v : JSON.stringify(v);
}

// StateRow is one owner's last outcome: its value and when, or why it wrote
// nothing (missing inputs, no members, an error), the members it skipped (named
// when readable, counted when not), and whether it is pending.
function StateRow(p: { o: CalcOwnerState }): JSX.Element {
  const href = () => calcOwnerHref(p.o.owner_kind, p.o.owner_id);
  return (
    <li class="flex flex-col gap-1 px-3 py-2 text-sm" data-owner={p.o.owner}>
      <span class="flex items-baseline gap-2">
        <a href={withBase(href())} class="truncate font-medium hover:underline">{p.o.owner}</a>
        <Show when={p.o.value !== undefined && p.o.value !== null}>
          <span class="font-data text-[12px]">{stateValue(p.o.value)}</span>
        </Show>
        <span class="ml-auto flex flex-none items-center gap-2">
          <Show when={p.o.pending}>
            <Tooltip as="span" tabIndex={0} class="badge badge-soft badge-info badge-sm" content={p.o.due_at ? `due ${fmtTime(p.o.due_at)}` : "computes on the next tick"}>pending</Tooltip>
          </Show>
          <Show when={p.o.computed_at}>
            {(at) => <Tooltip as="span" tabIndex={0} class="w-16 text-right text-[11px] text-faint" content={`${fmtTime(at())}, version ${p.o.rule_version}`}>{rel(at())}</Tooltip>}
          </Show>
        </span>
      </span>
      <Show when={p.o.no_members_since}>
        {(since) => (
          <span class="inline-flex items-center gap-1 text-[11px] text-warning">
            No members since {rel(since())}: the last value stands, unsupported
            <InfoTip label="no members" text={CALC_HINTS.noMembers} />
          </span>
        )}
      </Show>
      <Show when={!p.o.no_members_since && p.o.missing.length > 0}>
        <span class="text-[11px] text-warning">No value of <span class="font-data">{p.o.missing.join(", ")}</span>: nothing written</span>
      </Show>
      <Show when={p.o.error}>
        <span class="text-[11px] text-error">{p.o.error}</span>
      </Show>
      <For each={skippedByKey(p.o.skipped)}>
        {(g) => (
          <span class="text-[11px] text-muted">
            No <span class="font-data">{g.key}</span> on:{" "}
            <For each={g.members.slice(0, SKIPPED_NAMES)}>
              {(m, i) => (
                <>
                  {i() > 0 ? ", " : ""}
                  <a href={withBase(`/components/${m.component_id}`)} class="hover:underline">{m.component}</a>
                </>
              )}
            </For>
            <Show when={g.members.length > SKIPPED_NAMES}> and {g.members.length - SKIPPED_NAMES} more</Show>
          </span>
        )}
      </For>
      <Show when={p.o.skipped_hidden > 0}>
        <span class="text-[11px] text-muted">Skipped: {hiddenWords(p.o.skipped_hidden, "member")}</span>
      </Show>
      <Show when={p.o.stale.length + p.o.stale_hidden > 0}>
        <span class="text-[11px] text-muted">
          Stale, left out:{" "}
          {p.o.stale.map((s) => `${s.component} ${s.instance}`).join(", ")}
          <Show when={p.o.stale_hidden > 0}>{p.o.stale.length ? "; " : ""}{hiddenWords(p.o.stale_hidden, "instance")}</Show>
        </span>
      </Show>
    </li>
  );
}

function CalcBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const ui = useContext(CalcUiContext) ?? undefined;
  const lookup = useCalcLookup(p.name);
  const row = lookup.row;
  const [err, setErr] = createSignal<string | null>(null);
  const ruleName = () => row()?.name ?? p.name.replace(/^system:/, "");
  const stateRef = () => ({ namespace: row()?.namespace ?? "local", name: ruleName() });
  const [stateLimit, setStateLimit] = createSignal(STATE_ROWS);
  // Asking for more keeps the owners shown until the longer answer lands.
  const state = useRead(
    calcStateQuery,
    () => { const r = row(); return r ? ([r.owner_kind, stateRef().namespace, stateRef().name, stateLimit()] as const) : false; },
    { refetchInterval: DETAIL_POLL_MS, keepPrevious: true },
  );
  // The preview's answer is about where the rule is bound, too (#4459).
  const bound = useRead(bindingsQuery, () => { const r = row(); return r ? ([r.owner_kind === "system" ? "system-calc" : "component-calc", stateRef().namespace, stateRef().name] as const) : false; });
  const canUpdate = () => canFleet(me.data, "rule", "update");
  const canDelete = () => canFleet(me.data, "rule", "delete");
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");

  async function toggleEnabled(r: CalcRule) {
    setErr(null);
    try {
      await updateCalcRule(r, { enabled: !r.enabled });
      await revalidated(calcRulesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function remove(r: CalcRule) {
    if (!(await confirmDelete({ kind: "calc rule", name: r.name, consequence: "The values it wrote stay on their owners, as history naming it." }))) return;
    setErr(null);
    try {
      await deleteCalcRule(r);
      blades.close();
      await revalidated(calcRulesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // Every rule kind's blade lays its actions out one way (#2463): Edit, then
  // Delete in the rail's destructive slot, the Disable / Enable toggle under
  // More actions, each on its own permission.
  edit.bind({
    primary: () => {
      const r = row();
      return r && !r.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(r.id) } : undefined;
    },
    destructive: () => {
      const r = row();
      if (!r || r.official || !canDelete()) return undefined;
      return { label: "Delete", tone: "danger", onClick: () => void remove(r) };
    },
    secondary: () => {
      const r = row();
      if (!r || r.official || !canUpdate()) return [];
      return [
        r.enabled
          ? { label: "Disable", icon: <Ban size={15} />, onClick: () => void toggleEnabled(r) }
          : { label: "Enable", icon: <RotateCcw size={15} />, onClick: () => void toggleEnabled(r) },
      ];
    },
    locked: () => catalogLock(row()),
  });

  return (
    <Show
      when={row()}
      fallback={
        <Show when={lookup.loaded()} fallback={<p class="text-sm text-faint">Loading…</p>}>
          <p class="text-sm text-faint">Calc rule not found.</p>
        </Show>
      }
    >
      {(r) => (
        <div class="flex flex-col gap-5">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <Show when={r().calc_error}>
            {(e) => (
              <div role="alert" data-testid="calc-error" class="alert alert-error alert-soft text-sm">
                <span>
                  The stored reduce does not compile ({e().field}{e().line ? `, line ${e().line}, column ${e().column}` : ""}):{" "}
                  <span class="font-data">{e().message}</span>. The rule computes nothing, and cannot be enabled, until it is rewritten.
                </span>
              </div>
            )}
          </Show>
          <ExpressionNotes testid="calc-warnings" notes={r().calc_warnings} where={(n) => (n.line ? `${n.field}, line ${n.line}, column ${n.column}` : n.field ?? "")} />
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} oneLine />} />
            <KVStacked label="Origin" value={<span class="inline-flex items-center gap-1.5">{originBadge(r().official)}<Show when={r().official}><InfoTip label="official rules" text={CALC_HINTS.official} /></Show></span>} />
            <KVStacked label="Derives on" value={<span class="inline-flex items-center gap-1.5"><span class="badge badge-ghost badge-sm">{r().owner_kind}</span><InfoTip label="owner kind" text={CALC_HINTS.owner} /></span>} />
            <KVStacked
              label="Status"
              value={
                <span class="inline-flex items-center gap-1.5">
                  {r().enabled ? <span class="badge badge-soft badge-success badge-sm">enabled</span> : <span class="badge badge-ghost badge-sm">disabled</span>}
                  <InfoTip label="enabled" text={CALC_HINTS.enabled} />
                </span>
              }
            />
            <KVStacked label="Version" value={<span class="tabular-nums">{r().version}</span>} />
            <KVStacked label="Writes" value={<span class="inline-flex items-center gap-1.5"><CatalogRef kind={r().output_lane === "property" ? "property" : "metric"} name={r().output_key} /><span class="text-[11px] text-faint">{r().output_lane}</span><InfoTip label="output" text={CALC_HINTS.output} /></span>} />
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>

          <BindingLine outputKey={r().output_key} ownerKind={r().owner_kind} />

          <section class="flex flex-col gap-2">
            <Eyebrow label="Reads" hint={CALC_HINTS.inputs} />
            <div class="grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1">
              <For each={r().inputs}>
                {(i) => (
                  <>
                    <code class="font-data text-[12px] text-muted">{i.alias}</code>
                    <span class="text-[12px]">
                      <KeyRef name={i.key} />
                      <Show when={i.instance}>
                        {(n) => <span class="font-data text-muted">[{n()}]</span>}
                      </Show>
                    </span>
                  </>
                )}
              </For>
            </div>
          </section>

          <section class="flex flex-col gap-2">
            <Eyebrow label="Reduce" hint={CALC_HINTS.reduce} />
            <code data-testid="calc-expr" class="break-all font-data text-[12px] text-base-content/80">{r().reduce.expr}</code>
          </section>

          <RuleBindings kind={r().owner_kind === "system" ? "system-calc" : "component-calc"} rule={{ namespace: r().namespace, name: r().name }} label={entityLabel(r())} />

          <section class="flex flex-col gap-2" aria-label="State">
            <Eyebrow
              label={`State${state.data && counted() ? ` (${state.data.total} owners, ${state.data.pending_depth} pending)` : ""}`}
              hint={CALC_HINTS.state}
            />
            <Show when={state.data} fallback={<span class="text-[12px] text-faint">{state.isError ? describeError(state.error) : "Loading…"}</span>}>
              <Show when={state.data!.owners.length > 0} fallback={<span class="text-[12px] text-faint">Nothing computed yet on an owner you can read.</span>}>
                {/* In the server's order: failing, pending, missing an input,
                    valued, each by name. */}
                <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
                  <For each={state.data!.owners} keyed={(o) => o.owner_id}>{(o) => <StateRow o={o()} />}</For>
                </ul>
                <Show when={state.data!.total > state.data!.owners.length}>
                  <Button reads
                    intent="quiet"
                    size="xs"
                    class="w-fit"
                    loading={state.isFetching && stateLimit() === STATE_ALL}
                    disabled={stateLimit() === STATE_ALL}
                    onClick={() => setStateLimit(STATE_ALL)}
                  >
                    {counted() ? `and ${state.data!.total - state.data!.owners.length} more` : "Show more"}
                  </Button>
                </Show>
              </Show>
            </Show>
          </section>

          <RulePreview
            tier={r().owner_kind}
            hint={CALC_HINTS.previewSaved}
            ready={!bound.isPending}
            resetOn={() => [calcRowId(r()), r().version, bound.data?.bindings]}
            stands={() => [calcRowId(r()), [r().version, bound.data?.bindings]]}
            placeholder={`Where it is bound, or pick ${r().owner_kind === "system" ? "a standard or system" : "a product or component"}…`}
            run={async (at) => fromCalcPreview(await previewCalcRule({ name: r().name, ...pointBody(at) }, r().owner_kind), r().owner_kind, counted(), !at)}
          />
        </div>
      )}
    </Show>
  );
}

// BindingLine states what a rule's output is bound to (#1019): the key it
// writes on each owner, and that nothing else may write it, the why a tip
// away.
function BindingLine(p: { outputKey: string; ownerKind: OwnerKind }): JSX.Element {
  return (
    <p data-testid="calc-binding" class="text-[12px] leading-relaxed text-base-content/70">
      Writes <code class="font-data text-base-content">{p.outputKey}</code> on each {p.ownerKind}. No other rule or collector may write it.{" "}
      <span class="inline-flex align-middle">
        <InfoTip label="one writer" text={CALC_HINTS.binding} />
      </span>
    </p>
  );
}

// OutputCreate registers a rule's output from its own drawer (#1019): a new
// metric (a name, a label, a unit; its values are numbers) or property (a
// name, a label, a data type), through the create route the Metrics and
// Properties pages use, its refusals shown at the fields they name.
function OutputCreate(p: { lane: "metric" | "property"; onCreated: (name: string) => void; onCancel: () => void }): JSX.Element {
  const noun = p.lane;
  const [name, setName] = createSignal("");
  const [label, setLabel] = createSignal("");
  const [unit, setUnit] = createSignal("");
  const [dataType, setDataType] = createSignal<PropertyDataType>("string");
  const [busy, setBusy] = createSignal(false);
  const [fieldErr, setFieldErr] = createSignal<Record<string, string>>({});
  const [formErr, setFormErr] = createSignal<string | null>(null);
  const id = createUniqueId();

  async function create() {
    setBusy(true);
    setFieldErr({});
    setFormErr(null);
    try {
      const lbl = label().trim() || undefined;
      if (p.lane === "metric") {
        const u = unit().trim() || undefined;
        const row = await createMetricType({ name: name().trim(), data_type: "float", ...(lbl ? { label: lbl } : {}), ...(u ? { unit: u } : {}) });
        setRead(metricTypesQuery, [], [...(await metricTypesQuery()), row]);
        void revalidate(metricTypesQuery.key);
        p.onCreated(row.name);
      } else {
        const row = await createProperty({ name: name().trim(), data_type: dataType(), ...(lbl ? { label: lbl } : {}) });
        setRead(propertiesQuery, [], [...(await propertiesQuery()), row]);
        void revalidate(propertiesQuery.key);
        p.onCreated(row.name);
      }
    } catch (e) {
      // A refusal of one field shows at it; anything else beneath them all.
      const o = e as { errors?: { location?: string; message?: string }[] } | null;
      const at: Record<string, string> = {};
      for (const fe of o?.errors ?? []) {
        const f = (fe.location ?? "").replace(/^body\./, "");
        if (fe.message && ["name", "label", "unit", "data_type"].includes(f)) at[f] = at[f] ? `${at[f]}; ${fe.message}` : fe.message;
      }
      setFieldErr(at);
      if (Object.keys(at).length === 0) setFormErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const err = (f: string) => fieldErr()[f];
  // Each field's caption is visible, and contained in its accessible name.
  const field = (f: string, labelText: string, input: JSX.Element) => (
    <div class="flex flex-col gap-0.5">
      <span class="text-[11px] text-muted" aria-hidden="true">{labelText}</span>
      {input}
      <Show when={err(f)}>{(m) => <p id={`${id}-${f}`} class="text-[11px] text-error">{labelText}: {m()}</p>}</Show>
    </div>
  );
  return (
    <div class="flex flex-col gap-2 rounded-box border border-base-300 p-2.5" role="group" aria-label={`New ${noun}`}>
      <span class="text-[11px] text-muted">
        A new {noun} for the rule to write{p.lane === "metric" ? ": its values are numbers." : "."}
      </span>
      {field("name", "Name", (
        <input
          aria-label={`New ${noun} name`}
          aria-invalid={err("name") ? "true" : undefined}
          aria-describedby={err("name") ? `${id}-name` : undefined}
          class={["input input-bordered input-sm w-full font-data", { "input-error": !!err("name") }]}
          placeholder={p.lane === "metric" ? "tcp-worst" : "in-use"}
          value={name()}
          onInput={(e) => setName(e.currentTarget.value)}
        />
      ))}
      {field("label", "Label", (
        <input
          aria-label={`New ${noun} label`}
          aria-invalid={err("label") ? "true" : undefined}
          class="input input-bordered input-sm w-full"
          placeholder={p.lane === "metric" ? "Slowest TCP connect" : "In use"}
          value={label()}
          onInput={(e) => setLabel(e.currentTarget.value)}
        />
      ))}
      <Show
        when={p.lane === "metric"}
        fallback={field("data_type", "Data type", (
          <select
            aria-label={`New ${noun} data type`}
            class="select select-bordered select-sm w-full"
            value={dataType()}
            onChange={(e) => setDataType(e.currentTarget.value as PropertyDataType)}
          >
            <For each={PROPERTY_DATA_TYPES}>{(t) => <option value={t}>{t}</option>}</For>
          </select>
        ))}
      >
        {field("unit", "Unit", (
          <input
            aria-label={`New ${noun} unit`}
            aria-invalid={err("unit") ? "true" : undefined}
            class="input input-bordered input-sm w-full font-data"
            placeholder="ms"
            value={unit()}
            onInput={(e) => setUnit(e.currentTarget.value)}
          />
        ))}
      </Show>
      <Show when={formErr()}>{(m) => <p role="alert" class="text-[11px] text-error">{m()}</p>}</Show>
      <span class="flex gap-1.5">
        <Button intent="action" size="xs" icon={Plus} loading={busy()} disabled={!name().trim()} onClick={() => void create()}>
          Create {noun}
        </Button>
        <Button reads intent="quiet" size="xs" onClick={() => p.onCancel()}>Cancel</Button>
      </span>
    </div>
  );
}

// ---- the form ----------------------------------------------------------------

// CalcRuleForm authors a calc rule, on create and edit alike, in a Drawer that
// draws its action rail. An edit may rename (#977's pattern: the PATCH first,
// the :rename last, so a refused rename leaves the rest saved); the owner kind
// is fixed at create. The form is the inputs, each a key and the alias its
// expression binds it by (filled from the key's name until edited), then the
// expression editor against the calc site (checked as it is typed, with the
// inputs and owner kind it binds; starters; a name nothing binds
// offered as a new input). Every rule is judged in TypeScript
// (lib/calc_rules, the alias rules generated from the server's) and gates
// the submit, with the expression's own verdict.
export function CalcRuleForm(p: { mode: "create" | "edit"; rule?: CalcRule; onSaved: (r: CalcRule) => void }): JSX.Element {
  const me = useMe();
  const properties = useRead(propertiesQuery);
  const metrics = useRead(metricTypesQuery);
  // The rule as the drawer opened on it, which a save compares with (#4182).
  let opened = p.rule;
  const [d, setD] = createStore<CalcDraft>(opened ? draftFromCalcRule(opened) : emptyCalcDraft());
  const [touched, setTouched] = createSignal(false);
  // Leaving the name says what is wrong with the name alone: revealing every
  // field's fault then would move the form under the pointer.
  const [nameTouched, setNameTouched] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);
  const [exprOk, setExprOk] = createSignal<boolean | undefined>(undefined);
  // The output being registered inline (#1019): a new metric or property.
  const [creating, setCreating] = createSignal<"metric" | "property" | null>(null);

  const errors = createMemo(() => validateCalcDraft(d, p.rule?.name));
  const valid = () => !hasErrors(errors()) && exprOk() === true;
  const shown = (msg: string | undefined) => (touched() ? msg : undefined);
  const nameErr = () => (touched() || nameTouched() ? errors().name : undefined);
  // An input's fault shows once the form is touched, or as soon as its alias
  // is the author's own and its key is chosen (so a refused alias says why
  // while it is typed).
  const inputErr = (i: number) => {
    const m = errors().input?.[i];
    const x = d.inputs[i];
    return touched() || (x && x.aliasEdited && x.key) ? m : undefined;
  };
  // The properties a calc rule may name: `health` is never a plain key.
  const plainProperties = createMemo(() => (properties.data ?? []).filter((x) => x.name !== "health"));
  const saves = createFormSave();
  const gone = whenGone();
  // Writes that got no answer (lib/changes).
  const unsure = createUnsure<FieldMark>();
  // The last save went through, but more was typed while it ran (#4483).
  const [late, setLate] = createSignal(false);
  const notStored = () => !!opened && (hasChanges(updateCalcBody(d, opened)) || d.name.trim() !== opened.name);
  useDrawerDraft().holds(notStored);
  useFormActions().bind({
    tell: saves.tell,
    note: () => (late() && notStored() ? SAVED_REST : undefined),
    submitLabel: p.mode === "create" ? "Create rule" : "Save rule",
    submitIcon: p.mode === "create" ? Plus : Save,
    submit: () => void submit(),
    busy,
    disabled: () => !valid(),
  });

  async function submit() {
    setTouched(true);
    if (!valid()) return;
    setBusy(true);
    setFormErr(null);
    setLate(false);
    // The fields as this save took them; what is typed from here on is not in it.
    const sent = JSON.parse(JSON.stringify(d)) as CalcDraft;
    const typedSince = () => JSON.stringify([d.ownerKind, createCalcBody(d)]) !== JSON.stringify([sent.ownerKind, createCalcBody(sent)]);
    try {
      if (p.mode === "create") {
        const saved = await createCalcRule(createCalcBody(sent), sent.ownerKind);
        await revalidated(calcRulesQuery.key);
        if (typedSince()) tellCreatedBeforeTyping(saved.name);
        p.onSaved(saved);
        return;
      }
      const to = sent.name.trim();
      // The rule as the server last named it, which the writes go to.
      let saved = opened!;
      await saves.run(async (step) => {
        // A save with no answer is read again before anything is compared with
        // it (lib/changes); a read that fails stops the Save.
        const got = await unsure.settle(async () => (await listCalcRules()).find((r) => r.id === saved.id));
        if (got) {
          if (!got.now) throw { detail: "This rule was deleted." };
          const fields = ruleFields(opened!);
          rebase(fields, draftFields(sent), got.marks, ruleFields(got.now));
          opened = { ...got.now, ...fields } as CalcRule;
          saved = got.now;
        }
        const was = opened!;
        const body = updateCalcBody(sent, was);
        // A rename alone, or nothing at all, sends no PATCH.
        if (hasChanges(body)) {
          saved = await step(unsure.sent(fieldMarks(ruleFields(was), body), updateCalcRule(saved, body)), "the rule");
          // Only what was sent moves what the next save compares with.
          const landed = Object.fromEntries(Object.entries(draftFields(sent)).filter(([k]) => k in body));
          opened = { ...was, ...landed } as CalcRule;
        }
        if (to !== was.name) {
          saved = await step(unsure.sent({ field: "name", sent: to, was: was.name }, renameCalcRule(saved, to)), "the new name");
          opened = { ...opened!, name: to };
        }
      });
      await revalidated(calcRulesQuery.key);
      // More was typed: the drawer stays, with it unsaved (#4483).
      if (!gone() && typedSince() && notStored()) return setLate(true);
      p.onSaved(saved);
    } catch (e) {
      setFormErr(saves.why(e));
      if (p.mode === "edit") await revalidated(calcRulesQuery.key);
    } finally {
      setBusy(false);
    }
  }

  // bindName gives a name the expression uses a new input of that alias,
  // and puts the focus on its key, the one thing left to choose.
  function bindName(name: string) {
    const n = d.inputs.length + 1;
    setD((s) => { s.inputs = [...d.inputs, { alias: name, key: "", aliasEdited: true }]; });
    setTimeout(() => (document.querySelector(`[aria-label="Input ${n} key"]`) as HTMLElement | null)?.focus(), 0);
  }

  const sys = () => d.ownerKind === "system";
  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>
      <FieldRow bind="label">
        <input class="input input-bordered w-full" value={d.label} placeholder="Busy" onInput={(e) => setD((s) => { s.label = e.currentTarget.value; })} />
      </FieldRow>
      <FieldRow bind="name" info={CALC_HINTS.name}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!nameErr() }]}
          aria-required="true"
          value={d.name}
          placeholder="busy-flag"
          onInput={(e) => setD((s) => { s.name = e.currentTarget.value; })}
          onBlur={() => setNameTouched(true)}
        />
        <Show when={nameErr()}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>
      </FieldRow>

      <FieldRow label="Derives on" info={CALC_HINTS.owner}>
        <select
          ref={bindSelectValue(() => d.ownerKind, () => true)}
          class="select select-bordered w-full"
          disabled={p.mode === "edit"}
          onChange={(e) => setD((s) => { Object.assign(s, { ownerKind: e.currentTarget.value as OwnerKind }); })}
        >
          <option value="component">Each component</option>
          <option value="system">Each system, from its members</option>
        </select>
      </FieldRow>

      <section class="flex flex-col gap-2" aria-label="Inputs">
        <Eyebrow label="Reads" hint={CALC_HINTS.inputs} />
        {/* The key has a row of its own: its field needs the drawer's width to
            show what to type and the key chosen (#3915). */}
        <For keyed={false} each={d.inputs}>
          {(x, i) => {
            const errId = `calc-input-${i}-err`;
            return (
              <div class="grid grid-cols-[minmax(0,6rem)_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1">
                <div class="col-span-3 flex flex-col gap-1">
                  <span class="text-[11px] text-faint">Key</span>
                  <KeyPicker
                    aria-label={`Input ${i + 1} key`}
                    metrics={metrics.data ?? []}
                    properties={plainProperties()}
                    read={[["metrics", metrics], ["properties", properties]]}
                    sampleKey={x().key}
                    onChange={(v) => setD((s) => { s.inputs = withInputKey(d.inputs, i, v); })}
                    invalid={!!inputErr(i) && !x().key}
                  />
                </div>
                <span class="inline-flex items-center gap-1 text-[11px] text-faint">Instance <Show when={i === 0}><InfoTip label="instance" text={CALC_HINTS.instance} /></Show></span>
                <span class="text-[11px] text-faint">Alias in the expression</span>
                <span />
                <input
                  aria-label={`Input ${i + 1} instance`}
                  class="input input-bordered w-full font-data text-[13px]"
                  placeholder="all"
                  spellcheck={false}
                  autocomplete="off"
                  value={x().instance ?? ""}
                  onInput={(e) => setD((s) => { Object.assign(s.inputs[i], { instance: e.currentTarget.value }); })}
                />
                <input
                  aria-label={`Input ${i + 1} alias`}
                  aria-invalid={inputErr(i) ? "true" : undefined}
                  aria-describedby={inputErr(i) ? errId : undefined}
                  class={["input input-bordered w-full font-data text-[13px]", { "input-error": !!inputErr(i) && !!x().key }]}
                  placeholder="t"
                  spellcheck={false}
                  autocomplete="off"
                  value={x().alias}
                  onInput={(e) => setD((s) => { Object.assign(s.inputs[i], { alias: e.currentTarget.value, aliasEdited: true }); })}
                />
                <span class="flex w-6 justify-center">
                  <Show when={d.inputs.length > 1}>
                    <Button reads intent="quiet" size="xs" square icon={X} label={`Remove input ${i + 1}`} onClick={() => setD((s) => { s.inputs = d.inputs.filter((_, j) => j !== i); })} />
                  </Show>
                </span>
                <Show when={inputErr(i)}>
                  {(m) => <p id={errId} class="col-span-3 -mt-0.5 text-[11px] text-error">{m()}</p>}
                </Show>
              </div>
            );
          }}
        </For>
        <Button reads intent="quiet" size="xs" class="w-fit" icon={Plus} onClick={() => setD((s) => { s.inputs = [...d.inputs, { alias: "", key: "", aliasEdited: false }]; })}>
          Add an input
        </Button>
      </section>

      <FieldRow label="Reduce" info={CALC_HINTS.reduce}>
        <ExpressionField
          site="calc"
          sampleKey={d.outputKey}
          inputs={boundInputs(d.inputs)}
          tier={d.ownerKind}
          needsKey="Choose what the rule writes to check this expression."
          label="Reduce"
          placeholder={sys() ? "avg(t), or count(members, .has.t && .value.t > 30) * 1.0" : "max(t), or any(call) || max(people) > 0"}
          value={d.expr}
          onInput={(v) => setD((s) => { s.expr = v; })}
          onCheck={(ok) => setExprOk(ok)}
          starters={calcStarters(d.ownerKind)}
          onBind={bindName}
        />
        <Show when={shown(errors().reduce)}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>
      </FieldRow>

      <FieldRow label="Writes" info={CALC_HINTS.output}>
        <KeyPicker
          aria-label="Writes"
          metrics={metrics.data ?? []}
          properties={plainProperties()}
          read={[["metrics", metrics], ["properties", properties]]}
          sampleKey={d.outputKey}
          onChange={(v) => setD((s) => { s.outputKey = v; })}
          invalid={!!shown(errors().outputKey)}
        />
        <Show when={shown(errors().outputKey)}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>
        <Show
          when={creating()}
          fallback={
            <span class="flex flex-wrap gap-1.5">
              <Show when={can(me.data, "metric_type", "create")}>
                <Button intent="quiet" size="xs" icon={Plus} onClick={() => setCreating("metric")}>New metric</Button>
              </Show>
              <Show when={can(me.data, "property_type", "create")}>
                <Button intent="quiet" size="xs" icon={Plus} onClick={() => setCreating("property")}>New property</Button>
              </Show>
            </span>
          }
        >
          {(lane) => (
            <OutputCreate
              lane={lane()}
              onCancel={() => setCreating(null)}
              onCreated={(name) => {
                setCreating(null);
                setD((s) => { s.outputKey = name; });
              }}
            />
          )}
        </Show>
        <Show when={d.outputKey}>{(k) => <BindingLine outputKey={k()} ownerKind={d.ownerKind} />}</Show>
      </FieldRow>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={d.description} onInput={(e) => setD((s) => { s.description = e.currentTarget.value; })} />
      </FieldRow>
      <FieldRow label="Enabled" info={CALC_HINTS.enabled}>
        <input type="checkbox" class="toggle toggle-sm" checked={d.enabled} onChange={(e) => setD((s) => { s.enabled = e.currentTarget.checked; })} />
      </FieldRow>

      <RulePreview
        tier={d.ownerKind}
        hint={CALC_HINTS.preview}
        ready={valid()}
        resetOn={() => [p.rule?.version, previewCalcBody(d, p.rule)]}
        stands={() => (p.rule ? [calcRowId(p.rule), p.rule.version] : undefined)}
        placeholder={p.rule ? `Where it is bound, or pick ${d.ownerKind === "system" ? "a standard or system" : "a product or component"}…` : `Every ${d.ownerKind} you can read, or pick one…`}
        run={async (at) => fromCalcPreview(await previewCalcRule({ ...previewCalcBody(d, p.rule), ...pointBody(at) }, d.ownerKind), d.ownerKind, canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read"))}
      />
    </form>
  );
}

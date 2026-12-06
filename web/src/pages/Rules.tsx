import { For, Show, createContext, createEffect, createMemo, createSignal, on, useContext, type JSX } from "solid-js";
import { createStore } from "solid-js/store";
import { A, useSearchParams } from "@solidjs/router";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import ExpressionField from "../components/ExpressionField";
import ExpressionNotes from "../components/ExpressionNotes";
import Button from "../components/Button";
import Picker, { PICKER_CLASS } from "../components/ui/Picker";
import Collapsible from "../components/ui/Collapsible";
import AlarmTimeline, { createTimelineToggles } from "../components/AlarmTimeline";
import { EVENT_TYPES_KEY, listEventTypes } from "../lib/event_types";
import SeverityBadge from "../components/SeverityBadge";
import CatalogRef from "../components/CatalogRef";
import EntityLink from "../components/EntityLink";
import ComponentTypeSelect from "../components/ComponentTypeSelect";
import { identityColumn } from "../components/IdentityCell";
import { Ban, Pencil, Plus, RotateCcw, Save, X } from "../components/icons";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { useMe, canFleet, fleetView } from "../lib/auth";
import { PRODUCTS_KEY, listProducts } from "../lib/products";
import { bindBody, bindRule, effectiveKey, listEffective } from "../lib/rule_bindings";
import { invalidateRuleReads } from "../components/RuleBindings";
import SegmentedControl from "../components/ui/SegmentedControl";
import { toast } from "../components/ui/Toast";
import { OFFICIAL_LOCK, catalogLock } from "../lib/catalog";
import { describeError, fmtTime, rel } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { useSeverity } from "../lib/severity";
import { PROPERTIES_KEY, listProperties } from "../lib/properties";
import { METRICS_KEY, listMetricTypes, type MetricRow } from "../lib/metric_types";
import { COMPONENT_TYPES_KEY, listComponentTypes } from "../lib/component_types";
import { COMPONENTS_KEY, listComponents } from "../lib/components";
import { effectiveMetrics, effectiveMetricsKey } from "../lib/component_metrics";
import { ownerProperties, ownerPropertiesKey } from "../lib/owner_properties";
import { alarmsForRuleHref } from "../lib/alarmqueue";
import { componentInstances, componentInstancesKey } from "../lib/component_instances";
import { nounWords, rowNoun } from "../lib/instance_groups";
import { componentOptions, humanizeName, placeOf, readsKeyFromParam, readsOptions, readsValue, ruleFormPrefill, type RuleFormPrefill } from "../lib/rule_form";
import { createFieldFocus, formProblems } from "../lib/form_problems";
import { previewWords, seriesLabel } from "../lib/rule_preview";
import {
  type DraftErrors,
  type EventRule,
  type RuleDraft,
  type RuleLane,
  type RuleOp,
  EVENT_RULES_KEY,
  OPS_BY_LANE,
  clearWords,
  conditionWords,
  criteriaErrorWords,
  createBody,
  createEventRule,
  defaultSeverity,
  deleteEventRule,
  draftFromRule,
  emptyDraft,
  fireWords,
  getRuleState,
  judgedWords,
  listEventRules,
  lowerShort,
  opLabel,
  previewBody,
  readValue,
  ruleStateKey,
  updateBody,
  toBuilder,
  toExpression,
  updateEventRule,
  renameEventRule,
  validateDraft,
  withLane,
} from "../lib/event_rules";
import { previewEventRule, type RulePreview } from "../lib/expressions";
import { confirmDelete } from "../lib/confirm";
import Tooltip from "../components/ui/Tooltip";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import RuleBindings from "../components/RuleBindings";

// Rules (Catalog > Actions > Rules, #921): the event rule catalog. A rule reads
// one sample key across the components it selects and raises an alarm at its
// severity when the value meets its fire criteria for the fire sustain; it
// clears on its clear criteria (or the opposite) held for the clear sustain.
// Each row shows what it reads, its criteria in words, and its live state (open
// alarms and streaks waiting out a sustain, counted on the list rows so the
// page polls one list, not a query per rule), so the list is the teaching
// surface: the official reachability rule's counts move while a simulated
// component is unplugged. Official rules are read-only. Rules read like a
// catalog, so any rule:read lists them all (the live counts cover only the
// components the caller may read); a rule's bindings may reach the whole
// fleet, so every write is judged on the caller's all-scope permissions
// (fleetView).

// The hints, written once: each is the (i) beside the field or fact it explains,
// on the form and the detail alike.
export const RULE_HINTS = {
  instance:
    "Which value of the key the rule watches, when the component has several: an outlet, a port, one row of a table its endpoint reads. Every instance judges each value on its own; naming one stores the criteria as instance == \"N\" && (...). A missing instance holds its alarm until it returns or ends.",
  reads:
    "A rule reads one sample key: a property (text, compared with is or is not) or a metric (a number, compared any way). The lane follows the catalog the key is in.",
  selector:
    "The components the preview judges the rule on: those whose type falls within a listed component type, and those listed by name; both empty previews every component. The preview binds nothing: the rule applies where it is bound, on its blade or on a product's or component's rules.",
  criteria:
    "The fire criteria open an alarm; the clear criteria close it. A rule with no clear criteria of its own clears on the opposite of its fire criteria.",
  expression:
    "An expression over the arriving sample that is true or false: value, key, instance and component (its name and type), with comparisons, and, or and a few functions. It is checked as you type against what the rule reads, and a mistake is pointed at by line and column.",
  preview:
    "Runs this draft against the last day of its key's samples, on the components you can read, without saving or writing anything: the edges it would have written and what it would hold in force now. It cannot wait out a sustain, so a sustain you typed is not in the counts; it says so when you have typed one.",
  sustain:
    "How long it must hold. A value has to keep meeting the criteria for this long before the alarm opens (or clears); one contrary sample starts the wait over. Blank acts at once.",
  severity:
    "The level the alarm is raised at. A level marked outage takes its component out; any other degrades it. None makes the rule informational: it records its events and raises no alarm.",
  events:
    "The events the rule writes: one when it fires (after the fire sustain), one when it clears (after the clear sustain), never one per sample. rule-fired and rule-cleared are the generic pair; a type of your own says what happened.",
  firings:
    "A rule is firing on a component and endpoint from the moment its fire criteria have held for the sustain until its clear criteria have. Every rule fires, informational or not; a rule with a severity also holds an alarm open beside each firing.",
  open:
    "One alarm per endpoint: a component whose two endpoints both fail carries two alarms, and one recovering clears only its own.",
  pending:
    "A streak is a component waiting out a sustain: its samples point at fire or clear, and once the streak has held for the sustain the alarm opens or clears.",
  judged:
    "When the rule last judged a sample of its key arriving from a component it watches, to within 5s. A rule whose key has stopped arriving goes quiet here while its alarms stay as they were; a disabled rule judges nothing.",
  applies:
    "Where the rule applies once saved: on this component alone, or on every component of its product. Saving binds it there; a rule bound nowhere evaluates nothing. Bind it elsewhere from its blade.",
  official: "Official rules ship with Omniglass and update with it, so they are read-only. Author your own beside them.",
  enabled: "A disabled rule evaluates nothing, and disabling it clears the alarms it holds open (each stays in its component's history). Enabling it again judges the newest samples at once.",
  message: "The alarm's message. Blank uses the rule's label, or its name.",
  name:
    "A lowercase kebab name, e.g. too-hot: the address an operator types and a link carries. Renaming it breaks bookmarks and external references by design; inside the platform nothing moves, since the rule's alarms, firings and events all hold its uuid. Past events keep the name they were written under.",
  deleted:
    "Deleted since the rule was written, so the rule matches nothing by it; the rest of what it watches still applies. Remove it to tidy the rule, or leave it: saving other changes keeps it as it is.",
} as const;

type ApplyTo = "component" | "product" | "none";

const LIST_POLL_MS = 10_000;
const DETAIL_POLL_MS = 5_000;

function originBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

// The unit a metric reads in, for the criteria words ("above 40 °C").
function useMetricUnit(): (r: EventRule) => string | undefined {
  const metrics = useQuery(() => ({ queryKey: METRICS_KEY, queryFn: listMetricTypes }));
  const byName = createMemo(() => new Map((metrics.data ?? []).map((m: MetricRow) => [m.name, m.unit])));
  return (r) => (r.sample_lane === "metric" ? byName().get(r.sample_key) || undefined : undefined);
}

function readsCell(r: EventRule, linked = false): JSX.Element {
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      {/* The drawer opens the metric or property the rule judges; a list row stays plain text, since a row click already opens this drawer. */}
      <Show when={linked} fallback={<Tooltip as="span" class="truncate font-data text-[12px]" content={r.sample_key}>{r.sample_key}</Tooltip>}>
        <CatalogRef kind={r.sample_lane === "property" ? "property" : "metric"} name={r.sample_key} />
      </Show>
      <span class="text-[11px] text-faint">{r.sample_lane}</span>
    </span>
  );
}

// alarmWords is the message a rule's alarm carries: its message, else its
// label or name (the server's ruleMessage), through the one label renderer.
function alarmWords(r: EventRule): string {
  return r.message || entityLabel(r);
}

// severityCell is a rule's level, or the quiet neutral chip an informational
// rule (no severity) wears: it raises no alarm, so there is no level to show.
function severityCell(severity: string | undefined): JSX.Element {
  return severity
    ? <SeverityBadge name={severity} />
    : <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-sm" content="Records its events and raises no alarm">informational</Tooltip>;
}

// The live state at a glance, from the counts on the list row: firings
// in the info hue, open alarms in the error hue, streaks in the warning
// hue, and a quiet "clear" when the rule holds nothing right now. A disabled
// rule says so first (disabling ended what it held). Its (i) says when it
// last judged a sample, which tells a quiet rule from one whose key has
// stopped arriving; the (i) stops its click so opening the hint does not
// open the row.
function RuleLive(p: { rule: EventRule }): JSX.Element {
  const open = () => p.rule.open_alarms;
  const pending = () => p.rule.pending_streaks;
  const firing = () => p.rule.firing;
  return (
    <span class="inline-flex flex-wrap items-center gap-1" data-live={p.rule.name}>
      <Show when={!p.rule.enabled}>
        <span class="badge badge-ghost badge-sm">disabled</span>
      </Show>
      <Show when={firing() > 0}>
        <Tooltip as="span" tabIndex={0} class="badge badge-soft badge-info badge-sm whitespace-nowrap tabular-nums" content={`${firing()} firings`}>{firing()} firing</Tooltip>
      </Show>
      <Show when={open() > 0}>
        <span class="badge badge-soft badge-error badge-sm whitespace-nowrap tabular-nums">{open()} open</span>
      </Show>
      <Show when={pending() > 0}>
        <Tooltip as="span" tabIndex={0} class="badge badge-soft badge-warning badge-sm whitespace-nowrap tabular-nums" content={`${pending()} waiting out a sustain`}>{pending()} pending</Tooltip>
      </Show>
      <Show when={p.rule.enabled && firing() === 0 && open() === 0 && pending() === 0}>
        <span class="text-[12px] text-faint">clear</span>
      </Show>
      <span class="inline-flex" onClick={(e) => e.stopPropagation()}>
        <InfoTip label={`when ${p.rule.name} last judged a sample`} text={judgedWords(p.rule.last_judged_at)} />
      </span>
    </span>
  );
}

// The page owns the edit Drawer: a blade's Edit closes the stack and opens it
// (a form never stacks over a blade), and saving or closing lands back on the
// rule's blade.
type RulesUi = { openEdit: (name: string) => void };
const RulesUiContext = createContext<RulesUi>();

export default function Rules(): JSX.Element {
  const me = useMe();
  const qc = useQueryClient();
  const rules = useQuery(() => ({ queryKey: EVENT_RULES_KEY, queryFn: listEventRules, refetchInterval: LIST_POLL_MS }));
  const rows = () => (rules.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const unit = useMetricUnit();
  const canCreate = () => canFleet(me.data, "rule", "create");
  const blades = createBladeController();
  // "Alarm on this" lands here as /event-rules?new=1&reads=<key>&component=<id>
  // (lib/rule_form): the form opens with those filled in. The intent is read
  // once and then taken off the address, so a reload or Back does not reopen it.
  const [params, setParams] = useSearchParams();
  const openNew = params.new === "1";
  const prefill = openNew ? ruleFormPrefill(params) : undefined;
  if (openNew) queueMicrotask(() => setParams({ new: undefined, reads: undefined, component: undefined }, { replace: true }));
  const [editing, setEditing] = createSignal<string | null>(null);
  const editRow = () => findCatalogRow(rules.data, editing() ?? "");
  const backToBlade = (name: string) => {
    setEditing(null);
    blades.push({ kind: "rule", id: name });
  };
  // A link names a rule through the list's drawer address (/event-rules?open=<name or
  // uuid>, drawerHref): an event row on Activity points at the rule that wrote it. The
  // older ?rule= still opens, and a uuid (an event written before a rename) resolves too.

  const columns: FlatColumn<EventRule>[] = [
    identityColumn<EventRule>(),
    { key: "reads", label: "Reads", width: "150px", sortVal: (r) => r.sample_key, cell: readsCell },
    {
      key: "criteria",
      label: "Criteria",
      width: "230px",
      cell: (r) => (
        <Show
          when={r.criteria_error}
          fallback={
            <Tooltip as="span" tabIndex={0} class="flex min-w-0 max-w-44 flex-col text-[12px] leading-snug" content={`${fireWords(r, unit(r))}, ${clearWords(r, unit(r))}`}>
              <span class="truncate">{fireWords(r, unit(r))}</span>
              <span class="truncate text-faint">{clearWords(r, unit(r))}</span>
            </Tooltip>
          }
        >
          {(e) => (
            <Tooltip as="span" tabIndex={0} data-criteria-error={r.name} class="text-[12px] leading-snug text-error" content={`${criteriaErrorWords(e())}: ${e().message}`}>
              criteria do not compile
            </Tooltip>
          )}
        </Show>
      ),
    },
    { key: "severity", label: "Severity", width: "88px", sortVal: (r) => r.severity ?? "", cell: (r) => severityCell(r.severity) },
    { key: "live", label: "Live", width: "120px", cell: (r) => <RuleLive rule={r} /> },
    { key: "official", label: "Origin", width: "84px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
  ];

  return (
    <RulesUiContext.Provider value={{ openEdit: (name) => { blades.close(); setEditing(name); } }}>
      <div class="flex min-h-full flex-col gap-4">
        <FlatList<EventRule>
          config={{
            entity: { name: "rule", plural: "rules" },
            rows,
            loading: () => rules.isPending,
            error: () => rules.error,
            filterKeys: [
              { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
              { key: "reads", type: "string", hint: "exact", get: (r) => r.sample_key, values: () => [...new Set(rows().map((r) => r.sample_key))] },
              { key: "lane", type: "string", hint: "exact", get: (r) => r.sample_lane, values: () => ["property", "metric"] },
              { key: "severity", type: "string", hint: "exact", get: (r) => r.severity ?? "informational", values: () => [...new Set(rows().map((r) => r.severity ?? "informational"))] },
              { key: "enabled", type: "string", hint: "exact", get: (r) => (r.enabled ? "enabled" : "disabled"), values: () => ["enabled", "disabled"] },
              { key: "official", type: "string", hint: "exact", get: (r) => (r.official ? "official" : "custom"), values: () => ["official", "custom"] },
            ],
            filterPlaceholder: "filter rules by name, key, severity…",
            columns,
            empty: "No rules yet.",
            rowId: (r) => catalogAddress(r),
            rowFind: findCatalogRow,
            rowAlt: (r) => r.id,
            legacyParam: "rule",
            blades: { registry: { rule: ruleBlade }, rootKind: "rule", controller: blades },
            railExtra: () => (
              <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-faint">
                What a rule does
                <InfoTip
                  label="rules"
                  text="A rule watches one property or metric on the products and components it is bound to. When the value meets its fire criteria for its sustain, it fires: it writes an event and, when it has a severity, raises an alarm. It clears the same way. A rule with no severity is informational: events only, no alarm. Live counts refresh every few seconds."
                />
              </span>
            ),
            create: canCreate()
              ? { label: "New rule", can: canCreate, openInitially: openNew, body: (ctx) => <RuleForm mode="create" prefill={prefill} onSaved={ctx.select} /> }
              : undefined,
          }}
        />
      </div>
      <Show when={editing() ? editRow() : undefined}>
        {(r) => (
          <Drawer open={true} onClose={() => backToBlade(r().name)} title={<span>Edit {entityLabel(r())}</span>}>
            <RuleForm
              mode="edit"
              rule={r()}
              onSaved={async (saved) => {
                await qc.invalidateQueries({ queryKey: EVENT_RULES_KEY });
                backToBlade(saved.name);
              }}
            />
          </Drawer>
        )}
      </Show>
    </RulesUiContext.Provider>
  );
}

function useRuleRow(name: string): () => EventRule | undefined {
  return useRuleLookup(name).row;
}

// useRuleLookup reads one rule from the list, and whether the list has loaded,
// so a blade says "not found" only once it knows (no flash on a cold load).
// The ref is the rule's name or its uuid: an event links its rule by uuid
// (#977), so a link written before a rename still opens the rule.
function useRuleLookup(ref: string): { row: () => EventRule | undefined; loaded: () => boolean } {
  const rules = useQuery(() => ({ queryKey: EVENT_RULES_KEY, queryFn: listEventRules }));
  return { row: () => findCatalogRow(rules.data, ref), loaded: () => rules.isSuccess };
}

// RuleBladeTitle reads the rule's row once. Written inline as
// `row={useRuleRow(id)}`, the JSX prop compiles to a getter that called
// useRuleRow on every read, and BladeTitle reads it inside a memo: each list
// refetch re-ran the memo, minted a fresh query observer, and that observer
// refetched at once, a request storm on /event-rules while any rule's blade
// was open.
function RuleBladeTitle(p: { name: string }): JSX.Element {
  const row = useRuleRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

export const ruleBlade: BladeDef = {
  Title: (p) => <RuleBladeTitle name={p.id} />,
  Body: (p) => <RuleBladeBody name={p.id} />,
};

// The cap on a live list in the blade: the first few rows, then a count of the
// rest, so a rule holding a whole fleet open stays a glance.
const STATE_ROWS = 8;

// StateList renders one of a rule's live lists (open alarms, pending streaks):
// each row names its component, linked by id, with where it sits (fleets reuse
// names like display-1 across locations, so a bare name is ambiguous) and the
// endpoint the row is about.
function StateList<T extends { component: string; component_id: string; instance?: string }>(p: {
  items: T[];
  empty: string;
  trailing: (item: T) => JSX.Element;
  // detail renders under an item's row when it has something open there (an
  // open alarm's timeline).
  detail?: (item: T) => JSX.Element;
}): JSX.Element {
  const components = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents }));
  const byId = createMemo(() => new Map((components.data ?? []).map((c) => [c.id, c])));
  const where = (id: string) => {
    const c = byId().get(id);
    return c?.system ?? c?.location ?? "";
  };
  const shown = () => p.items.slice(0, STATE_ROWS);
  return (
    <Show when={p.items.length > 0} fallback={<span class="text-[12px] text-faint">{p.empty}</span>}>
      <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
        <For each={shown()}>
          {(it) => (
            <li class="flex flex-col gap-1.5 px-3 py-2 text-sm">
              <span class="flex items-center gap-2">
                <span class="flex min-w-0 flex-col">
                  <span class="flex min-w-0 items-baseline gap-1.5">
                    <A href={`/components/${it.component_id}`} class="truncate font-medium hover:underline">{it.component}</A>
                    <Show when={it.instance}><span class="font-data text-[11px] text-faint">{it.instance}</span></Show>
                  </span>
                  <Show when={where(it.component_id)}>
                    <span class="truncate text-[11px] text-faint">in {where(it.component_id)}</span>
                  </Show>
                </span>
                <span class="ml-auto flex flex-none items-center gap-2">{p.trailing(it)}</span>
              </span>
              {p.detail?.(it)}
            </li>
          )}
        </For>
      </ul>
      <Show when={p.items.length > STATE_ROWS}>
        <span class="text-[12px] text-faint">and {p.items.length - STATE_ROWS} more</span>
      </Show>
    </Show>
  );
}

function RuleBladeBody(p: { name: string }): JSX.Element {
  const qc = useQueryClient();
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const ui = useContext(RulesUiContext);
  const lookup = useRuleLookup(p.name);
  const row = lookup.row;
  // An open alarm opens its timeline in place, as on the component (#950).
  const timelines = createTimelineToggles();
  const unit = useMetricUnit();
  const [err, setErr] = createSignal<string | null>(null);
  // No row, no state to read: a link naming a rule that is gone reads nothing.
  // The state reads by the rule's current name: the blade may be opened by uuid.
  const ruleName = () => row()?.name ?? p.name;
  const stateRef = () => ({ namespace: row()?.namespace ?? "local", name: ruleName() });
  const state = useQuery(() => ({
    queryKey: ruleStateKey(stateRef()),
    queryFn: () => getRuleState(stateRef()),
    refetchInterval: DETAIL_POLL_MS,
    enabled: !!row(),
  }));
  const canUpdate = () => canFleet(me.data, "rule", "update");
  const canDelete = () => canFleet(me.data, "rule", "delete");

  async function toggleEnabled(r: EventRule) {
    setErr(null);
    try {
      await updateEventRule(r, { enabled: !r.enabled });
      await qc.invalidateQueries({ queryKey: EVENT_RULES_KEY });
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function remove(r: EventRule) {
    if (!(await confirmDelete({ kind: "rule", name: r.name, consequence: "Deleting it clears the alarms it holds open; its past alarms stay in each component's history, no longer naming it." }))) return;
    setErr(null);
    try {
      await deleteEventRule(r);
      blades.close();
      await qc.invalidateQueries({ queryKey: EVENT_RULES_KEY });
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // An official row is read-only for everyone: the Edit / Delete pair greys with
  // the official sentence and nothing else binds. A custom row offers Edit (the
  // Drawer), Delete in the rail's destructive slot (#2463, where every other
  // blade's Delete sits) and the Disable / Enable toggle under More actions,
  // each on its own permission; a caller holding none sees the pair greyed with
  // what it needs.
  edit.bind({
    primary: () => {
      const r = row();
      return r && !r.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(r.name) } : undefined;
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
    locked: () => {
      const r = row();
      if (!r) return null;
      if (r.official) return OFFICIAL_LOCK;
      // Only when the primary Edit is not bound (BladeStack refuses the pair).
      return canUpdate() ? null : catalogLock(r, fleetView(me.data), "rule");
    },
  });

  return (
    <Show
      when={row()}
      fallback={
        <Show when={lookup.loaded()} fallback={<p class="text-sm text-faint">Loading…</p>}>
          <p class="text-sm text-faint">Rule not found.</p>
        </Show>
      }
    >
      {(r) => (
        <div class="flex flex-col gap-5">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked
              label="Origin"
              value={
                <span class="inline-flex items-center gap-1.5">
                  {originBadge(r().official)}
                  <Show when={r().official}><InfoTip label="official rules" text={RULE_HINTS.official} /></Show>
                </span>
              }
            />
            <KVStacked
              label="Severity"
              value={
                <span class="inline-flex items-center gap-1.5">
                  {/* The level named once, by its pill; the link beside it opens it. */}
                  {severityCell(r().severity)}
                  <InfoTip label="severity" text={RULE_HINTS.severity} />
                  <Show when={r().severity}>
                    {(sev) => <span class="text-[11px]"><EntityLink kind="severity_level" entity={{ name: sev(), label: "Open level" }} /></span>}
                  </Show>
                  <A href="/severity-levels" class="link text-[11px] text-faint hover:text-base-content">All levels</A>
                </span>
              }
            />
            <KVStacked
              label="Status"
              value={
                <span class="inline-flex items-center gap-1.5">
                  {r().enabled
                    ? <span class="badge badge-soft badge-success badge-sm">enabled</span>
                    : <span class="badge badge-ghost badge-sm">disabled</span>}
                  <InfoTip label="enabled" text={RULE_HINTS.enabled} />
                </span>
              }
            />
            <KVStacked
              label="Last judged"
              value={
                <span class="inline-flex items-center gap-1.5">
                  <Show
                    when={state.data?.last_judged_at ?? r().last_judged_at}
                    fallback={<span class="text-faint" data-testid="rule-judged">never</span>}
                  >
                    {(at) => <Tooltip as="span" tabIndex={0} class="tabular-nums" data-testid="rule-judged" content={fmtTime(at())}>{rel(at())}</Tooltip>}
                  </Show>
                  <InfoTip label="last judged" text={RULE_HINTS.judged} />
                </span>
              }
            />
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>

          <section class="flex flex-col gap-2">
            <Eyebrow label="Reads" hint={RULE_HINTS.reads} />
            <div>{readsCell(r(), true)}</div>
          </section>

          <section class="flex flex-col gap-2">
            <Eyebrow label="Criteria" hint={RULE_HINTS.criteria} />
            <Show when={r().criteria_error}>
              {(e) => (
                <div role="alert" data-testid="rule-criteria-error" class="alert alert-error alert-soft text-sm">
                  <span>
                    The criteria do not compile ({criteriaErrorWords(e())}): <span class="font-data">{e().message}</span>. The rule
                    holds, judging nothing, until they are rewritten.
                  </span>
                </div>
              )}
            </Show>
            <ExpressionNotes
              testid="rule-criteria-warnings"
              notes={r().criteria_warnings}
              where={(n) => criteriaErrorWords(n as NonNullable<EventRule["criteria_error"]>)}
            />
            <div class="grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1 text-sm">
              <span class="text-[12px] text-faint">Fires</span>
              <span data-testid="rule-fire">{fireWords(r(), unit(r()))}</span>
              <span class="text-[12px] text-faint">Clears</span>
              <span data-testid="rule-clear">{clearWords(r(), unit(r()))}</span>
            </div>
            <Collapsible title="Show expression" class="text-[12px]" triggerClass="group flex cursor-pointer items-center gap-1 rounded-field text-left text-[12px] text-muted hover:text-base-content focus:outline-none focus-visible:ring-1 focus-visible:ring-primary/60">
              <div class="grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1 pt-1">
                <span class="text-[12px] text-faint">Fire</span>
                <code data-testid="rule-fire-expr" class="break-all font-data text-[12px] text-base-content/80">{r().fire_criteria.expr}</code>
                <span class="text-[12px] text-faint">Clear</span>
                <code data-testid="rule-clear-expr" class="break-all font-data text-[12px] text-base-content/80">
                  {r().clear_criteria?.expr ?? `!(${r().fire_criteria.expr})`}
                </code>
              </div>
            </Collapsible>
            <Show when={r().message}>
              <KVStacked label="Message" value={<span class="text-base-content/80">{r().message}</span>} />
            </Show>
          </section>

          <section class="flex flex-col gap-2" aria-label="Events it writes">
            <Eyebrow label="Writes" hint={RULE_HINTS.events} />
            <div class="grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1 text-sm">
              <span class="text-[12px] text-faint">Starts</span>
              <span data-testid="rule-fire-type"><CatalogRef kind="event_type" name={r().fire_event_type} /></span>
              <span class="text-[12px] text-faint">Ends</span>
              <span data-testid="rule-clear-type">
                {r().clear_event_type ? <CatalogRef kind="event_type" name={r().clear_event_type} /> : <span class="text-faint">no clear event</span>}
              </span>
            </div>
          </section>

          <RuleBindings kind="component-event" rule={{ namespace: r().namespace, name: r().name }} label={entityLabel(r())} />

          <section class="flex flex-col gap-2" aria-label="Firing">
            <Eyebrow
              label={`Firing${state.data ? ` (${state.data.firings.length})` : ""}`}
              hint={RULE_HINTS.firings}
            />
            <Show when={state.data} fallback={<span class="text-[12px] text-faint">Loading…</span>}>
              <StateList
                items={state.data!.firings}
                empty="Not firing anywhere."
                trailing={(k) => (
                  <Tooltip as="span" tabIndex={0} class="w-20 text-right text-[11px] text-faint" content={fmtTime(k.since)}>since {rel(k.since)}</Tooltip>
                )}
              />
            </Show>
          </section>

          <section class="flex flex-col gap-2" aria-label="Open alarms">
            <Eyebrow
              label={`Open alarms${state.data ? ` (${state.data.open.length})` : ""}`}
              hint={RULE_HINTS.open}
              right={<A href={alarmsForRuleHref(r().name)} class="link text-[11px] text-muted hover:text-base-content">See them on the alarms page</A>}
            />
            <Show when={state.data} fallback={<span class="text-[12px] text-faint">Loading…</span>}>
              <StateList
                items={state.data!.open}
                empty="No open alarms."
                trailing={(a) => (
                  <>
                    <SeverityBadge name={a.severity} size="xs" />
                    <Tooltip as="span" tabIndex={0} class="w-16 text-right text-[11px] text-faint" content={fmtTime(a.raised_at)}>{rel(a.raised_at)}</Tooltip>
                    {timelines.button(a.alarm_id, alarmWords(r()))}
                  </>
                )}
                detail={(a) => (
                  <Show when={timelines.isOpen(a.alarm_id)}>
                    <AlarmTimeline component={a.component_id} alarmId={a.alarm_id} id={timelines.panelId(a.alarm_id)} label={timelines.label(alarmWords(r()))} />
                  </Show>
                )}
              />
            </Show>
          </section>

          <section class="flex flex-col gap-2" aria-label="Pending streaks">
            <Eyebrow
              label={`Waiting out a sustain${state.data ? ` (${state.data.pending.length})` : ""}`}
              hint={RULE_HINTS.pending}
            />
            <Show when={state.data}>
              <StateList
                items={state.data!.pending}
                empty="No streak pending."
                trailing={(s) => (
                  <>
                    <span class={`badge badge-sm ${s.pending === "fire" ? "badge-soft badge-warning" : "badge-soft badge-success"}`}>
                      {s.pending === "fire" ? "to fire" : "to clear"}
                    </span>
                    <Tooltip as="span" tabIndex={0} class="w-24 text-right text-[11px] text-faint" content={`since ${fmtTime(s.since)}`}>held {rel(s.since).replace(/ ago$/, "")}</Tooltip>
                  </>
                )}
              />
            </Show>
          </section>
        </div>
      )}
    </Show>
  );
}

// ---- the form ----------------------------------------------------------------

// DeletedMark rides a selector chip whose entry no longer exists: the word, and
// the (i) saying what that means for the rule.
function DeletedMark(p: { what: string }): JSX.Element {
  return (
    <span class="inline-flex items-center gap-0.5 text-[10px] italic">
      deleted
      <InfoTip label={`deleted ${p.what}`} text={RULE_HINTS.deleted} />
    </span>
  );
}

// RuleForm authors a rule, on create and on edit alike; a Drawer hosts it and
// draws its action rail. An edit may rename (#977), on the entity forms' save
// model: the PATCH first, the :rename LAST, so a refused rename (a taken name)
// leaves the rest saved and says why. The sample key picker spans
// both catalogs and its lane decides the comparisons and the value's type;
// every rule is judged in TypeScript (lib/event_rules), shown beside its field
// once the field is touched, and gates the submit.
// What each field is called where a submit names it, in the order the form shows
// them (lib/form_problems reads both).
const FORM_ORDER = ["name", "sampleKey", "fireValue", "fireExpr", "fireSustain", "clearValue", "clearExpr", "clearSustain", "fireEventType"] as const;
const FORM_LABELS: Record<(typeof FORM_ORDER)[number], string> = {
  name: "Name", sampleKey: "Reads", fireValue: "Fires when it reads", fireExpr: "Fires when", fireSustain: "For at least",
  clearValue: "Clears when it reads", clearExpr: "Clears when", clearSustain: "Clears after at least", fireEventType: "Fire event type",
};

export function RuleForm(p: { mode: "create" | "edit"; rule?: EventRule; prefill?: RuleFormPrefill; onSaved: (r: EventRule) => void }): JSX.Element {
  const qc = useQueryClient();
  const severity = useSeverity();
  const properties = useQuery(() => ({ queryKey: PROPERTIES_KEY, queryFn: listProperties }));
  const metrics = useQuery(() => ({ queryKey: METRICS_KEY, queryFn: listMetricTypes }));
  const componentTypes = useQuery(() => ({ queryKey: COMPONENT_TYPES_KEY, queryFn: listComponentTypes }));
  const components = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents }));
  const eventTypes = useQuery(() => ({ queryKey: EVENT_TYPES_KEY, queryFn: listEventTypes }));
  const products = useQuery(() => ({ queryKey: PRODUCTS_KEY, queryFn: listProducts, enabled: !!p.prefill?.component }));
  // Where a rule started from a component ("Alarm on this") applies once
  // saved (#3257): on that component, on every component of its product, or
  // nowhere yet. Saving binds it there in the same flow.
  const startedOn = createMemo(() => (p.mode === "create" && p.prefill?.component ? (components.data ?? []).find((c) => c.id === p.prefill!.component) : undefined));
  // By the component's product uuid: a builtin and a local product may share a name.
  const startedProduct = createMemo(() => (products.data ?? []).find((x) => x.id === startedOn()?.product_id));
  // Which the caller may bind at, the server says: each point's effective
  // read carries its actions, the checks a bind there takes.
  const hereCaps = useQuery(() => ({
    queryKey: effectiveKey("component-event", "component", startedOn()?.id ?? ""),
    queryFn: () => listEffective("component-event", { kind: "component", id: startedOn()!.id }),
    enabled: !!startedOn(),
  }));
  const productCaps = useQuery(() => ({
    queryKey: effectiveKey("component-event", "product", startedProduct()?.id ?? ""),
    queryFn: () => listEffective("component-event", { kind: "product", id: startedProduct()!.id, namespace: startedProduct()!.namespace }),
    enabled: !!startedProduct(),
  }));
  const applyChoices = createMemo(() => {
    const c = startedOn();
    if (!c) return [];
    const out: { value: ApplyTo; label: string }[] = [];
    if (hereCaps.data?.actions.includes("bind")) out.push({ value: "component", label: "This component" });
    const pr = startedProduct();
    if (pr && productCaps.data?.actions.includes("bind")) out.push({ value: "product", label: `Every ${entityLabel(pr)}` });
    out.push({ value: "none", label: "Bind later" });
    return out;
  });
  const [applyTo, setApplyTo] = createSignal<ApplyTo | null>(null);
  const applied = (): ApplyTo => applyTo() ?? applyChoices()[0]?.value ?? "none";
  const [d, setD] = createStore<RuleDraft>(
    p.rule ? draftFromRule(p.rule) : { ...emptyDraft(), components: p.prefill?.component ? [p.prefill.component] : [] },
  );
  const focus = createFieldFocus();
  let formEl: HTMLFormElement | undefined;
  // The expression editors render a fragment, so no ref reaches them: each is found
  // by the label that names its editor.
  const editorFor = (label: string) => () =>
    [...(formEl?.querySelectorAll<HTMLElement>('[role="textbox"]') ?? [])].find(
      (el) => document.getElementById(el.getAttribute("aria-labelledby") ?? "")?.textContent === label,
    );
  focus.registerFinder("fireExpr", editorFor("Fires when"));
  focus.registerFinder("clearExpr", editorFor("Clears when"));
  // The label follows the name until the operator writes one of their own, so a
  // rule saved without thinking about it still reads as words, not as an identifier.
  const [labelTouched, setLabelTouched] = createSignal(p.mode === "edit");
  // Whether the author picked a severity, None included: the create default
  // fills in only until they do.
  const [severityChosen, setSeverityChosen] = createSignal(false);
  const [touched, setTouched] = createStore<Record<string, boolean>>({});
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  // A new rule starts at the catalog's default level once the levels land,
  // until its author picks one (None included). An edit never fills one in:
  // an informational rule (no severity) stays informational unless its author
  // picks a level.
  createEffect(() => {
    if (p.mode === "create" && !severityChosen() && !d.severity) {
      const s = defaultSeverity(severity().levels);
      if (s) setD("severity", s);
    }
  });

  const draftErrors = createMemo<DraftErrors>(() => validateDraft(d, p.rule?.name));
  // The server's check of each criterion written as an expression (undefined
  // until a check answers): a source that does not compile refuses the submit.
  const [exprOk, setExprOk] = createStore<{ fire?: boolean; clear?: boolean }>({});
  // A side written as an expression must have compiled: pending or failed
  // checks both hold the save.
  const exprBad = () =>
    (d.fireExpr !== null && exprOk.fire !== true) || (d.clearMode === "custom" && d.clearExpr !== null && exprOk.clear !== true);
  const exprWords = (ok: boolean | undefined) => (ok === false ? "The expression does not compile: see the note under it." : "The expression is still being checked.");
  // The draft's own errors, and the expression sides the server has not passed:
  // one record, so the submit names every gap and the fields show theirs.
  const errors = createMemo<DraftErrors>(() => {
    const e = { ...draftErrors() };
    if (d.fireExpr !== null && !e.fireExpr && exprOk.fire !== true) e.fireExpr = exprWords(exprOk.fire);
    if (d.clearMode === "custom" && d.clearExpr !== null && !e.clearExpr && exprOk.clear !== true) e.clearExpr = exprWords(exprOk.clear);
    return e;
  });
  const problems = createMemo(() => formProblems(errors(), FORM_ORDER, FORM_LABELS));
  const valid = () => problems().length === 0;
  const shown = (k: keyof DraftErrors) => (touched[k] ? errors()[k] : undefined);
  const touch = (k: keyof DraftErrors) => setTouched(k, true);

  const componentById = createMemo(() => new Map((components.data ?? []).map((c) => [c.id, c])));
  // When the rule watches exactly one component, that component's own metrics
  // and properties head the Reads list: the question is usually about them.
  const watched = createMemo(() => (d.components.length === 1 ? componentById().get(d.components[0]) : undefined));
  // Both read by id (#2909, ADR-0062): a component's name is unique only
  // within its location, and two of the same name answer 409.
  const ownMetrics = useQuery(() => ({ queryKey: effectiveMetricsKey(watched()?.id ?? ""), queryFn: () => effectiveMetrics(watched()!.id), enabled: !!watched() }));
  const ownProperties = useQuery(() => ({ queryKey: ownerPropertiesKey("component", watched()?.id ?? ""), queryFn: () => ownerProperties("component", watched()!.id), enabled: !!watched() }));
  const readsChoices = createMemo(() => {
    const keys = [
      ...(ownMetrics.data ?? []).map((m) => readsValue("metric", m.metric_type_name)),
      ...(ownProperties.data ?? []).map((x) => readsValue("property", x.property_type_name)),
    ];
    const w = watched();
    return readsOptions({ metrics: metrics.data ?? [], properties: properties.data ?? [], onComponent: w && keys.length ? { label: entityLabel(w), keys } : undefined });
  });
  // The watched component's instances of the key (#2889): the rule may name
  // one, its criteria then wrapped in it. A rule already on an instance the
  // read no longer lists keeps it as a choice.
  const ownInstances = useQuery(() => ({
    // By id: a component's name is unique only within its location.
    queryKey: componentInstancesKey(watched()?.id ?? "", d.sampleKey),
    queryFn: () => componentInstances(watched()!.id, d.sampleKey),
    enabled: !!watched() && !!d.sampleKey,
  }));
  const instanceKey = createMemo(() => (ownInstances.data ?? []).find((x) => x.key === d.sampleKey && x.lane === d.lane));
  // The field says the read's row noun (#2889): an Outlet, a Port, else an Instance.
  const instanceWords = createMemo(() => nounWords(instanceKey() ? rowNoun(instanceKey()!) : ""));
  const instanceChoices = createMemo(() => {
    const k = instanceKey();
    const out = (k?.instances ?? []).filter((i) => i.instance !== "").map((i) => ({ value: i.instance, label: i.presence === "missing" ? `${i.instance} (missing)` : i.instance }));
    if (d.instance && !out.some((o) => o.value === d.instance)) out.push({ value: d.instance, label: d.instance });
    return out;
  });
  const componentChoices = createMemo(() => componentOptions((components.data ?? []).filter((c) => !d.components.includes(c.id))));
  const readsMeta = createMemo(() => (d.lane === "metric" ? metrics.data?.find((m) => m.name === d.sampleKey) : properties.data?.find((x) => x.name === d.sampleKey)));
  const readsLabel = () => (readsMeta() ? entityLabel(readsMeta()!) : d.sampleKey);
  const readsUnit = () => (d.lane === "metric" ? metrics.data?.find((m) => m.name === d.sampleKey)?.unit || undefined : undefined);
  // A selector entry the catalogs no longer hold (deleted after the rule was
  // written) is judged only once its list has landed, so nothing reads as
  // deleted while loading.
  const typeNames = createMemo(() => (componentTypes.data ? new Set(componentTypes.data.map((t) => t.name)) : undefined));
  const typeGone = (t: string) => !!typeNames() && !typeNames()!.has(t);
  const componentGone = (id: string) => !!components.data && !componentById().has(id);
  const keyValue = () => (d.sampleKey ? `${d.lane}:${d.sampleKey}` : "");
  // A property's data type types its value (a bool property compares true or
  // false), which is how the builder's comparison lowers.
  const dataType = () => (d.lane === "property" ? properties.data?.find((x) => x.name === d.sampleKey)?.data_type : undefined);
  const lowered = (side: "fire" | "clear") =>
    side === "fire"
      ? lowerShort(d.fireOp, readValue(d.fireValue, d.lane).value, d.lane, dataType())
      : lowerShort(d.clearOp, readValue(d.clearValue, d.lane).value, d.lane, dataType());
  const setMode = (side: "fire" | "clear", expression: boolean) => {
    setExprOk(side, undefined);
    const next = expression ? toExpression(d, side, dataType()) : toBuilder(d, side);
    setD({ fireExpr: next.fireExpr, fireOp: next.fireOp, fireValue: next.fireValue, fireKept: next.fireKept,
      clearExpr: next.clearExpr, clearOp: next.clearOp, clearValue: next.clearValue, clearKept: next.clearKept });
  };
  const ModeToggle = (q: { side: "fire" | "clear" }) => (
    <label class="-mt-2 inline-flex w-fit cursor-pointer items-center gap-2 text-[12px] text-base-content/70">
      <input
        type="checkbox"
        class="toggle toggle-xs"
        aria-label={`Write the ${q.side} criteria as an expression`}
        checked={(q.side === "fire" ? d.fireExpr : d.clearExpr) !== null}
        onChange={(e) => setMode(q.side, e.currentTarget.checked)}
      />
      Write as an expression
    </label>
  );
  const Lowered = (q: { side: "fire" | "clear" }) => (
    <Show when={lowered(q.side)}>
      {(x) => (
        <span class="text-[11px] text-faint">
          Stored as <code data-testid={`${q.side}-lowered`} class="font-data text-base-content/70">{x()}</code>
        </span>
      )}
    </Show>
  );

  // "Alarm on this" names the key bare (?reads=temperature-c): the catalogs say
  // which lane it is once they have loaded.
  let readsPending = !!p.prefill?.reads;
  createEffect(() => {
    if (!readsPending || !metrics.data || !properties.data) return;
    readsPending = false;
    const v = readsKeyFromParam(p.prefill!.reads!, { metrics: metrics.data, properties: properties.data });
    if (v) pickKey(v);
  });

  function pickKey(v: string) {
    touch("sampleKey");
    const sep = v.indexOf(":");
    if (sep < 0) return;
    // Another key's instances are its own: a named one does not carry over.
    const key = v.slice(sep + 1);
    setD(withLane({ ...d, componentTypes: [...d.componentTypes], components: [...d.components], instance: key === d.sampleKey ? d.instance : "" }, key, v.slice(0, sep) as RuleLane));
  }

  const actions = useFormActions();
  actions.bind({
    submitLabel: p.mode === "create" ? "Create rule" : "Save rule",
    submitIcon: p.mode === "create" ? Plus : Save,
    submit: () => void submit(),
    busy,
    // The bar owns the missing-field rule (#2440): it names each gap beside
    // the actions and focuses the first; the fields show their own messages.
    problems,
    problemsAction: p.mode === "create" ? "create the rule" : "save the rule",
    focusField: (k) => focus.focus(k),
    onAttempt: () => {
      for (const k of Object.keys(errors())) touch(k as keyof DraftErrors);
    },
  });

  async function submit() {
    // The bar checks first (actions.trigger); this is only the backstop.
    if (!valid()) return;
    setBusy(true);
    setFormErr(null);
    try {
      if (p.mode === "create") {
        const saved = await createEventRule(createBody(d, dataType()));
        const where = applied();
        const target = where === "component" ? startedOn()?.id : where === "product" ? startedProduct()?.id : undefined;
        if (where !== "none" && target) {
          try {
            await bindRule("component-event", saved, bindBody(where, target));
            await invalidateRuleReads(qc);
          } catch (e) {
            toast.error("Saved the rule, but it is bound nowhere yet", { body: () => `${describeError(e)} Bind it from its blade.` });
          }
        }
        await qc.invalidateQueries({ queryKey: EVENT_RULES_KEY });
        p.onSaved(saved);
        return;
      }
      const was = p.rule!;
      const to = d.name.trim();
      const body = updateBody(d, was, dataType());
      let saved = was;
      // A rename alone sends no PATCH: there is nothing else to write.
      if (to === was.name || Object.keys(body).length > 0) saved = await updateEventRule(was, body);
      if (to !== was.name) saved = await renameEventRule(was, to);
      await qc.invalidateQueries({ queryKey: EVENT_RULES_KEY });
      p.onSaved(saved);
    } catch (e) {
      setFormErr(describeError(e));
      // A PATCH that landed before a refused rename is saved: show it.
      if (p.mode === "edit") await qc.invalidateQueries({ queryKey: EVENT_RULES_KEY });
    } finally {
      setBusy(false);
    }
  }

  const err = (k: keyof DraftErrors) => (
    <Show when={shown(k)}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>
  );

  const OpSelect = (q: { value: RuleOp; onChange: (op: RuleOp) => void; label: string }) => (
    <select
      aria-label={q.label}
      ref={bindSelectValue(() => q.value, () => d.lane)}
      class="select select-bordered w-40 flex-none"
      onChange={(e) => q.onChange(e.currentTarget.value as RuleOp)}
    >
      <For each={OPS_BY_LANE[d.lane]}>{(op) => <option value={op}>{opLabel(op, d.lane)}</option>}</For>
    </select>
  );

  return (
    <form ref={formEl} class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); actions.trigger(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>
      <FieldRow bind="name" info={RULE_HINTS.name}>
        <input
          ref={focus.register("name")}
          class="input input-bordered w-full font-data"
          classList={{ "input-error": !!shown("name") }}
          aria-required="true"
          value={d.name}
          placeholder="too-hot"
          onInput={(e) => {
            setD("name", e.currentTarget.value);
            if (!labelTouched()) setD("label", humanizeName(e.currentTarget.value));
            touch("name");
          }}
        />
        {err("name")}
      </FieldRow>
      <FieldRow bind="label">
        <input
          class="input input-bordered w-full"
          value={d.label}
          placeholder="Too hot"
          onInput={(e) => { setLabelTouched(true); setD("label", e.currentTarget.value); }}
        />
      </FieldRow>

      <FieldRow label="Reads" info={RULE_HINTS.reads}>
        <div ref={focus.register("sampleKey")}>
          <Picker
            options={readsChoices()}
            value={keyValue() || null}
            onChange={(v) => { if (v) pickKey(v); }}
            placeholder="Type to find a metric or property…"
            aria-required="true"
            class={`${PICKER_CLASS}${shown("sampleKey") ? " input-error" : ""}`}
          />
        </div>
        {err("sampleKey")}
      </FieldRow>

      <Show when={applyChoices().length > 1}>
        <FieldRow label="Applies to" info={RULE_HINTS.applies}>
          <SegmentedControl
            label="Applies to"
            data-testid="rule-applies-to"
            options={applyChoices()}
            value={applied()}
            onChange={(v) => setApplyTo(v as ApplyTo)}
          />
        </FieldRow>
      </Show>

      <Show
        when={d.fireExpr !== null}
        fallback={
          <FieldRow label="Fires when it reads" info={RULE_HINTS.criteria}>
            <div class="flex gap-2">
              <OpSelect label="Fire comparison" value={d.fireOp} onChange={(op) => setD("fireOp", op)} />
              <input
                ref={focus.register("fireValue")}
                aria-label="Fire value"
                class="input input-bordered min-w-0 flex-1 font-data"
                classList={{ "input-error": !!shown("fireValue") }}
                inputmode={d.lane === "metric" ? "decimal" : "text"}
                placeholder={d.lane === "metric" ? "40" : "down"}
                value={d.fireValue}
                onInput={(e) => { setD("fireValue", e.currentTarget.value); touch("fireValue"); }}
              />
            </div>
            {err("fireValue")}
            <Lowered side="fire" />
          </FieldRow>
        }
      >
        <FieldRow label="Fires when" info={RULE_HINTS.expression}>
          <ExpressionField
            site="criteria"
            sampleKey={d.sampleKey}
            label="Fire expression"
            placeholder={'value == "down"'}
            value={d.fireExpr ?? ""}
            onInput={(v) => { setD("fireExpr", v); touch("fireExpr"); }}
            onCheck={(ok) => setExprOk("fire", ok)}
          />
          {err("fireExpr")}
        </FieldRow>
      </Show>
      <ModeToggle side="fire" />
      <FieldRow label="For at least" info={RULE_HINTS.sustain}>
        <input
          ref={focus.register("fireSustain")}
          class="input input-bordered w-full font-data"
          classList={{ "input-error": !!shown("fireSustain") }}
          placeholder="15s"
          value={d.fireSustain}
          onInput={(e) => { setD("fireSustain", e.currentTarget.value); touch("fireSustain"); }}
        />
        {err("fireSustain")}
      </FieldRow>

      <FieldRow label="Clears" info={RULE_HINTS.criteria}>
        <select
          ref={bindSelectValue(() => d.clearMode, () => true)}
          class="select select-bordered w-full"
          onChange={(e) => setD("clearMode", e.currentTarget.value as RuleDraft["clearMode"])}
        >
          <option value="opposite">On the opposite of the fire criteria</option>
          <option value="custom">On criteria of its own</option>
        </select>
      </FieldRow>
      <Show when={d.clearMode === "custom"}>
        <Show
          when={d.clearExpr !== null}
          fallback={
            <FieldRow label="Clears when it reads">
              <div class="flex gap-2">
                <OpSelect label="Clear comparison" value={d.clearOp} onChange={(op) => setD("clearOp", op)} />
                <input
                  ref={focus.register("clearValue")}
                  aria-label="Clear value"
                  class="input input-bordered min-w-0 flex-1 font-data"
                  classList={{ "input-error": !!shown("clearValue") }}
                  inputmode={d.lane === "metric" ? "decimal" : "text"}
                  placeholder={d.lane === "metric" ? "35" : "up"}
                  value={d.clearValue}
                  onInput={(e) => { setD("clearValue", e.currentTarget.value); touch("clearValue"); }}
                />
              </div>
              {err("clearValue")}
              <Lowered side="clear" />
            </FieldRow>
          }
        >
          <FieldRow label="Clears when" info={RULE_HINTS.expression}>
            <ExpressionField
              site="criteria"
              sampleKey={d.sampleKey}
              label="Clear expression"
              placeholder={'value == "up"'}
              value={d.clearExpr ?? ""}
              onInput={(v) => { setD("clearExpr", v); touch("clearExpr"); }}
              onCheck={(ok) => setExprOk("clear", ok)}
            />
            {err("clearExpr")}
          </FieldRow>
        </Show>
        <ModeToggle side="clear" />
      </Show>
      <FieldRow label="Clears after at least" info={RULE_HINTS.sustain}>
        <input
          ref={focus.register("clearSustain")}
          class="input input-bordered w-full font-data"
          classList={{ "input-error": !!shown("clearSustain") }}
          placeholder="0s"
          value={d.clearSustain}
          onInput={(e) => { setD("clearSustain", e.currentTarget.value); touch("clearSustain"); }}
        />
        {err("clearSustain")}
      </FieldRow>

      <FieldRow label="Severity" info={RULE_HINTS.severity}>
        <select
          ref={bindSelectValue(() => d.severity, () => severity().levels)}
          class="select select-bordered w-full"
          onChange={(e) => { setSeverityChosen(true); setD("severity", e.currentTarget.value); }}
        >
          <For each={[...severity().levels].reverse()}>
            {(l) => <option value={l.name}>{entityLabel(l)}{l.outage ? " (outage)" : ""}</option>}
          </For>
          <option value="">None (informational)</option>
        </select>
      </FieldRow>

      <FieldRow label="Fire event type" info={RULE_HINTS.events}>
        <select
          ref={(el) => { focus.register("fireEventType")(el); bindSelectValue(() => d.fireEventType, () => eventTypes.data)(el); }}
          class="select select-bordered w-full font-data"
          classList={{ "select-error": !!shown("fireEventType") }}
          onChange={(e) => { setD("fireEventType", e.currentTarget.value); touch("fireEventType"); }}
        >
          <For each={eventTypes.data ?? []}>{(t) => <option value={t.name}>{t.name}</option>}</For>
        </select>
        {err("fireEventType")}
      </FieldRow>
      <FieldRow label="Clear event type" info={RULE_HINTS.events}>
        <select
          ref={bindSelectValue(() => d.clearEventType, () => eventTypes.data)}
          class="select select-bordered w-full font-data"
          onChange={(e) => setD("clearEventType", e.currentTarget.value)}
        >
          <For each={eventTypes.data ?? []}>{(t) => <option value={t.name}>{t.name}</option>}</For>
          <option value="">No clear event</option>
        </select>
      </FieldRow>

      <FieldRow label="Preview on component types" info={RULE_HINTS.selector}>
        <ComponentTypeSelect
          types={componentTypes.data ?? []}
          value=""
          emptyLabel={d.componentTypes.length ? "Add another component type…" : "Add a component type…"}
          onChange={(v) => { if (v && !d.componentTypes.includes(v)) setD("componentTypes", [...d.componentTypes, v]); }}
        />
      </FieldRow>
      <FieldRow label="Preview on components" hint="Labels repeat across a fleet; each option shows where the component sits.">
        <Picker
          options={componentChoices()}
          value={null}
          onChange={(v) => { if (v && !d.components.includes(v)) setD("components", [...d.components, v]); }}
          placeholder={d.components.length ? "Add another component…" : "Type to find a component…"}
        />
      </FieldRow>
      <div class="-mt-2 flex flex-wrap items-center gap-1.5" aria-label="Selected">
        <Show when={d.componentTypes.length + d.components.length > 0} fallback={<span class="text-[12px] text-faint">Every component</span>}>
          <For each={d.componentTypes}>
            {(t) => (
              <span class="badge badge-ghost badge-sm gap-1 font-data" classList={{ "text-faint": typeGone(t) }}>
                {t}
                <Show when={typeGone(t)}><DeletedMark what={`component type ${t}`} /></Show>
                <button type="button" class="opacity-60 hover:opacity-100" aria-label={`Stop watching ${t}`} onClick={() => setD("componentTypes", d.componentTypes.filter((x) => x !== t))}>
                  <X size={11} />
                </button>
              </span>
            )}
          </For>
          <For each={d.components}>
            {(id) => (
              <span class="badge badge-outline badge-sm gap-1" classList={{ "badge-ghost font-data text-faint": componentGone(id) }}>
                {componentById().get(id) ? entityLabel(componentById().get(id)!) : id}
                <Show when={componentById().get(id)}>{(c) => <span class="text-[10px] font-normal text-faint">{placeOf(c())}</span>}</Show>
                <Show when={componentGone(id)}><DeletedMark what={`component ${id}`} /></Show>
                <button type="button" class="opacity-60 hover:opacity-100" aria-label={`Stop watching ${componentById().get(id)?.name ?? id}`} onClick={() => setD("components", d.components.filter((x) => x !== id))}>
                  <X size={11} />
                </button>
              </span>
            )}
          </For>
        </Show>
      </div>

      <Show when={instanceChoices().length > 0}>
        <FieldRow label={instanceWords().title} info={RULE_HINTS.instance}>
          <select
            ref={bindSelectValue(() => d.instance, () => instanceChoices())}
            class="select select-bordered w-full font-data"
            onChange={(e) => setD("instance", e.currentTarget.value)}
          >
            <option value="">Every {instanceWords().one}</option>
            <For each={instanceChoices()}>{(o) => <option value={o.value}>{o.label}</option>}</For>
          </select>
        </FieldRow>
      </Show>
      <FieldRow label="Message" info={RULE_HINTS.message}>
        <input class="input input-bordered w-full" value={d.message} placeholder={d.name ? entityLabel(d) : "Too hot"} onInput={(e) => setD("message", e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={d.description} onInput={(e) => setD("description", e.currentTarget.value)} />
      </FieldRow>
      <FieldRow label="Enabled" info={RULE_HINTS.enabled}>
        <input type="checkbox" class="toggle toggle-sm" checked={d.enabled} onChange={(e) => setD("enabled", e.currentTarget.checked)} />
      </FieldRow>

      <RulePreviewPanel
        draft={d}
        dataType={dataType()}
        ready={!!d.sampleKey && !errors().fireValue && !errors().fireExpr && !errors().clearValue && !errors().clearExpr && !exprBad()}
        reads={readsLabel()}
        condition={conditionWords(d, readsLabel(), readsUnit(), instanceKey() ? rowNoun(instanceKey()!) : "")}
        whereIs={(id) => { const c = componentById().get(id); return c ? placeOf(c) : ""; }}
      />
    </form>
  );
}

// RulePreviewPanel runs the draft as a candidate rule against the last day of
// its key's samples (POST /event-rules:preview, #959). It answers in words that
// match what was typed (lib/rule_preview): what the rule would have done, the
// series it would hold in force now (owner and metric, with where each sits)
// and the edges it would have written. It writes nothing, and the server
// judges each sample alone, so a sustain the operator typed is named as not
// applied rather than left to a footnote that contradicts the form.
function RulePreviewPanel(p: {
  draft: RuleDraft;
  dataType?: string;
  ready: boolean;
  reads: string;
  condition: string;
  whereIs: (componentId: string) => string;
}): JSX.Element {
  const [result, setResult] = createSignal<RulePreview | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [failed, setFailed] = createSignal<string | null>(null);
  let section: HTMLElement | undefined;
  // An answer is to the draft it was asked about: once that changes, it goes.
  createEffect(on(() => JSON.stringify(previewBody(p.draft, p.dataType)), () => setResult(null), { defer: true }));
  async function run() {
    setBusy(true);
    setFailed(null);
    try {
      setResult(await previewEventRule(previewBody(p.draft, p.dataType)));
      // The answer lands at the foot of a long drawer: bring the panel up so
      // it is read, not scrolled for.
      section?.scrollIntoView?.({ block: "start", behavior: "smooth" });
    } catch (e) {
      setResult(null);
      setFailed(describeError(e));
    } finally {
      setBusy(false);
    }
  }
  const SeriesName = (q: { s: { component: string; component_id: string; instance?: string } }) => (
    <span data-testid="preview-series" class="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
      <A href={`/components/${q.s.component_id}`} class="link link-hover">{q.s.component}</A>
      <span class="text-muted">· {p.reads}</span>
      <Show when={q.s.instance}><span class="font-data text-muted">{q.s.instance}</span></Show>
      <Show when={p.whereIs(q.s.component_id)}><span class="text-[11px] text-faint">in {p.whereIs(q.s.component_id)}</span></Show>
    </span>
  );
  return (
    <section ref={section} aria-label="Preview" class="flex flex-col gap-2 border-t border-base-300 pt-3">
      <Eyebrow
        label="Preview"
        hint={RULE_HINTS.preview}
        right={
          <Button intent="quiet" size="xs" loading={busy()} disabled={!p.ready} onClick={() => void run()}>
            Preview
          </Button>
        }
      />
      <Show when={failed()}>{(m) => <div role="alert" class="alert alert-error alert-soft text-sm"><span>{m()}</span></div>}</Show>
      <Show when={result()}>
        {(r) => {
          const words = () =>
            previewWords(r(), { reads: p.reads, condition: p.condition, fireSustain: p.draft.fireSustain, clearSustain: p.draft.clearSustain });
          return (
            <div data-testid="preview-result" class="flex flex-col gap-2 text-sm">
              <p data-testid="preview-sentence" class="text-sm">{words().sentence}</p>
              <Show when={words().sustain}>
                {(w) => <div data-testid="preview-sustain" class="alert alert-info alert-soft text-[12px]"><span>{w()}</span></div>}
              </Show>
              <Show when={words().cap}>
                {(w) => <div data-testid="preview-truncated" class="alert alert-warning alert-soft text-[12px]"><span>{w()}</span></div>}
              </Show>
              <Show when={words().unknown}>
                {(w) => <span data-testid="preview-unknown" class="text-[11px] text-muted">{w()}</span>}
              </Show>
              <Eyebrow label={`In force now (${r().in_force_now?.length ?? 0})`} />
              <Show when={(r().in_force_now ?? []).length > 0} fallback={<span class="text-[12px] text-faint">Nothing in force.</span>}>
                <ul class="flex flex-col gap-0.5">
                  <For each={r().in_force_now ?? []}>
                    {(s) => (
                      <li class="flex items-center gap-2 text-[12px]">
                        <SeriesName s={s} />
                        <span class="ml-auto flex-none text-[11px] text-faint">
                          {s.since ? <Tooltip as="span" tabIndex={0} content={fmtTime(s.since)}>since {rel(s.since)}</Tooltip> : "since before the window"}
                        </span>
                      </li>
                    )}
                  </For>
                </ul>
              </Show>
              <Eyebrow label={`Edges in the last ${r().window === "24h0m0s" ? "24h" : r().window} (${r().edges?.length ?? 0})`} />
              <Show when={(r().edges ?? []).length > 0} fallback={<span class="text-[12px] text-faint">No edge.</span>}>
                <ul class="flex max-h-48 flex-col gap-0.5 overflow-y-auto">
                  <For each={r().edges ?? []}>
                    {(e) => (
                      <li data-testid="preview-edge" class="flex items-center gap-2 text-[12px]">
                        <span class={`badge badge-sm ${e.kind === "fire" ? "badge-soft badge-warning" : "badge-soft badge-success"}`}>{e.kind}</span>
                        <Tooltip as="span" class="min-w-0 truncate" content={seriesLabel(e, p.reads)}>{e.component}</Tooltip>
                        <Show when={e.instance}><span class="font-data text-muted">{e.instance}</span></Show>
                        <Tooltip as="span" tabIndex={0} class="ml-auto flex-none text-[11px] text-faint" content={fmtTime(e.at)}>{rel(e.at)}</Tooltip>
                      </li>
                    )}
                  </For>
                </ul>
              </Show>
            </div>
          );
        }}
      </Show>
    </section>
  );
}

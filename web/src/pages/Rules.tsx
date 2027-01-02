import CorrelationUses from "../components/CorrelationUses";
import { For, Show, createEffect, createMemo, createSignal, untrack, useContext } from "solid-js";
import { hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { RULE_FIELD_LABELS } from "../lib/rule_words";
import SeverityOptions from "../components/SeverityOptions";
import { createStore } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import ExpressionField from "../components/ExpressionField";
import ExpressionNotes from "../components/ExpressionNotes";
import KeyPicker from "../components/KeyPicker";
import Collapsible from "../components/ui/Collapsible";
import AlarmTimeline, { createTimelineToggles } from "../components/AlarmTimeline";
import { eventTypesQuery } from "../lib/event_types";
import SeverityBadge from "../components/SeverityBadge";
import CatalogRef from "../components/CatalogRef";
import EntityLink from "../components/EntityLink";
import { identityColumn } from "../components/IdentityCell";
import { Ban, Pencil, Plus, RotateCcw, Save } from "../components/icons";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { useMe, canFleet } from "../lib/auth";
import { productsQuery } from "../lib/products";
import { bindBody, bindingsQuery, effectiveQuery } from "../lib/rule_bindings";
import { invalidateRuleReads } from "../components/RuleBindings";
import SegmentedControl from "../components/ui/SegmentedControl";
import { catalogLock } from "../lib/catalog";
import { describeError, fmtTime, rel } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { useSeverity } from "../lib/severity";
import { propertiesQuery } from "../lib/properties";
import { metricTypesQuery, type MetricRow } from "../lib/metric_types";
import { componentsQuery } from "../lib/components";
import { effectiveMetricsQuery } from "../lib/component_metrics";
import { ownerPropertiesQuery } from "../lib/owner_properties";
import { alarmsForRuleHref } from "../lib/alarmqueue";
import { componentInstancesQuery } from "../lib/component_instances";
import { nounWords, rowNoun } from "../lib/instance_groups";
import { humanizeName, placeOf, readsKeyFromParam, readsValue, ruleFormPrefill, type RuleFormPrefill } from "../lib/rule_form";
import { createFieldFocus, formProblems } from "../lib/form_problems";
import { fromEventPreview } from "../lib/rule_preview";
import { evaluatedAs } from "../lib/rule_preview";
import RulePreview, { pointBody, RULE_MOVED } from "../components/RulePreview";
import { RulesUiContext } from "../lib/rules_ui";
import { SystemEventRuleForm, systemEventRuleBlade } from "../components/SystemEventRule";
import RuleSeverity from "../components/RuleSeverity";
import {
  isSystemAddress,
  systemEventRulesQuery,
  readsSummary,
  systemAddressOf,
  systemEventRuleRowId,
  type SystemEventRule,
} from "../lib/system_event_rules";
import Truncate from "../components/ui/Truncate";
import { previewEventRule } from "../lib/expressions";
import {
  type DraftErrors,
  type EventRule,
  type RuleDraft,
  type RuleLane,
  type RuleOp,
  EVENT_RULES_KEY,
  OPS_BY_LANE,
  clearWords,
  criteriaErrorWords,
  createBody,
  createEventRule,
  defaultSeverity,
  deleteEventRule,
  draftFromRule,
  instancesApart,
  writtenAs,
  opWas,
  emptyDraft,
  fireWords,
  judgedWords,
  eventRulesQuery,
  ruleStateQuery,
  listEventRules,
  opLabel,
  previewBody,
  changedBody, ruleUnits,
  toBuilder,
  toExpression,
  updateEventRule,
  renameEventRule,
  validateDraft,
  withLane,
} from "../lib/event_rules";
import { confirmDelete } from "../lib/confirm";
import Tooltip from "../components/ui/Tooltip";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import RuleBindings from "../components/RuleBindings";
import TierFilter from "../components/TierFilter";
import type { Chip } from "../lib/predicate";
import { withBase } from "../lib/base";
import { createFormSave, whenGone } from "../lib/leave_guard";
import { SAVED_REST, tellCreatedBeforeTyping } from "../lib/late_typing";
import { changedKeys, followServer, typedSince, unsavedIn } from "../lib/follow_server";
import { useDrawerDraft } from "../lib/drawerdraft";
import { toast } from "../components/ui/Toast";
import LoadFailed from "../components/LoadFailed";

// Event rules (Catalog > Event rules, #921): both event rule catalogs on one
// page (#3329, architect ruling), as Calc rules serves both calc tiers. A row's
// tier says which: a component rule (below) or a system event rule, an
// evaluation over a standard's slots together (components/SystemEventRule),
// whose row shows its slots where a component rule's shows its key, and whose
// blade shares the bindings panel, the preview and the edit drawer. A
// component rule reads
// one sample key on each component where it is bound and raises an alarm at its
// severity when the value meets its fire criteria for the fire sustain; it
// clears on its clear criteria (or the opposite) held for the clear sustain.
// Each row shows what it reads, its criteria in words, and its live state (open
// alarms and streaks waiting out a sustain, counted on the list rows so the
// page polls one list, not a query per rule), so the list is the teaching
// surface: the official reachability rule's counts move while a simulated
// component is unplugged. Official rules are read-only. Rules read like a
// catalog, so any rule:read lists them all (the live counts cover only the
// components the caller may read); a rule's bindings may reach the whole
// fleet, so every write is evaluated on the caller's all-scope permissions
// (canFleet).

// The hints, written once: each is the (i) beside the field or fact it explains,
// on the form and the detail alike.
export const RULE_HINTS = {
  instance:
    "Which value of the key the rule watches, when the component has several: an outlet, a port, one row of a table its endpoint reads. Every instance judges each value on its own; naming one stores the criteria as instance == \"N\" && (...). A missing instance holds its alarm until it returns or ends.",
  reads:
    "A rule reads one sample key: a property (text, compared with is or is not) or a metric (a number, compared any way). The lane follows the catalog the key is in.",
  previewAt:
    "Where the preview evaluates the draft: every component built from a product, or one component. Left empty, a saved rule is evaluated where it is bound and a new one on every component you can read. The preview binds nothing: the rule applies where it is bound, on its blade or on a product's or component's rules.",
  criteria:
    "The fire criteria open an alarm; the clear criteria close it. A rule with no clear criteria of its own clears on the opposite of its fire criteria.",
  expression:
    "An expression over the arriving sample that is true or false: value, key, instance and component (its name and type), with comparisons, and, or and a few functions. It is checked as you type against what the rule reads, and a mistake is pointed at by line and column.",
  previewSaved:
    "Runs the rule against the last day of its key's samples without writing anything: at the product or component you pick, else on the components its bindings reach that you can read. For each, the transitions it would have written and what it would hold in force now. It cannot wait out a sustain, so its counts are the most it would have done.",
  preview:
    "Runs this draft against the last day of its key's samples, on the components you can read, without saving or writing anything: the transitions it would have written and what it would hold in force now. It cannot wait out a sustain, so a sustain you typed is not in the counts; it says so when you have typed one.",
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
    "When the rule last evaluated a sample, to within 5s. It moves when a value changes, or when a streak, a window, an age or a variable makes the rule evaluate. A key that keeps arriving at the same value leaves it where it was, so an old time does not mean the key stopped. A disabled rule evaluates nothing.",
  applies:
    "Where the rule applies once saved: on this component alone, or on every component of its product. Saving binds it there in the same write; a rule bound nowhere evaluates nothing. Bind it elsewhere from its blade.",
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
  const metrics = useRead(metricTypesQuery);
  const byName = createMemo(() => new Map((metrics.data ?? []).map((m: MetricRow) => [m.name, m.unit])));
  return (r) => (r.sample_lane === "metric" ? byName().get(r.sample_key) || undefined : undefined);
}

// tier, on a list row, names the rule's tier ahead of its lane: the list
// carries no column of its own for it (#3329), so the identifier keeps its room.
function readsCell(r: EventRule, linked = false, tier?: string): JSX.Element {
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      {/* The drawer opens the metric or property the rule judges; a list row stays plain text, since a row click already opens this drawer. */}
      <Show when={linked} fallback={<Tooltip as="span" class="block max-w-full truncate font-data text-[12px]" content={r.sample_key}>{r.sample_key}</Tooltip>}>
        <CatalogRef kind={r.sample_lane === "property" ? "property" : "metric"} name={r.sample_key} />
      </Show>
      <span class="truncate text-[11px] text-faint"><Show when={tier}>{(t) => <><span>{t()}</span>{" · "}</>}</Show>{r.sample_lane}</span>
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
  return <RuleSeverity severity={severity} />;
}

// The live state at a glance, from the counts the server puts on either
// tier's row (one rendering, #3329): firings in the info hue, open alarms in
// the error hue, streaks in the warning hue, and a quiet "clear" when the
// rule holds nothing right now, to a reader of everything. A disabled rule says so first (disabling
// ended what it held). A component rule's (i) says when it last evaluated a
// sample. That moves only on a changed value (or a streak, window, age or variable),
// so an old time is not proof the key stopped arriving;
// the (i) stops its click so opening the hint does not open the row.
function RuleLive(p: { rule: Row }): JSX.Element {
  const me = useMe();
  // The counts hold only what the reader may read, so a number is given only to
  // one who may read it all (#4100).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const say = (n: number, word: string) => (counted() ? `${n} ${word}` : word);
  const open = () => p.rule.open_alarms ?? 0;
  const pending = () => p.rule.pending_streaks ?? 0;
  const firing = () => p.rule.firing ?? 0;
  return (
    <span class="inline-flex flex-wrap items-center gap-1" data-live={p.rule.name}>
      <Show when={!p.rule.enabled}>
        <span class="badge badge-ghost badge-sm">disabled</span>
      </Show>
      <Show when={firing() > 0}>
        <Tooltip as="span" tabIndex={0} class="badge badge-soft badge-info badge-sm whitespace-nowrap tabular-nums" content={say(firing(), counted() ? "firings" : "firing")}>{say(firing(), "firing")}</Tooltip>
      </Show>
      <Show when={open() > 0}>
        <span class="badge badge-soft badge-error badge-sm whitespace-nowrap tabular-nums">{say(open(), "open")}</span>
      </Show>
      <Show when={pending() > 0}>
        <Tooltip as="span" tabIndex={0} class="badge badge-soft badge-warning badge-sm whitespace-nowrap tabular-nums" content={say(pending(), "waiting out a sustain")}>{say(pending(), "pending")}</Tooltip>
      </Show>
      <Show when={counted() && p.rule.enabled && firing() === 0 && open() === 0 && pending() === 0}>
        <span class="text-[12px] text-faint">clear</span>
      </Show>
      <Show when={p.rule.tier === "component" ? p.rule : undefined}>
        {(c) => (
          <span class="inline-flex" onClick={(e) => e.stopPropagation()}>
            <InfoTip label={`when ${c().name} last evaluated a sample`} text={judgedWords(c().last_judged_at)} />
          </span>
        )}
      </Show>
    </span>
  );
}

// The page owns the edit Drawer: a blade's Edit closes the stack and opens it
// (a form never stacks over a blade), and saving or closing lands back on the
// rule's blade.

// A row of either tier, tagged with it.
type Row = (EventRule & { tier: "component" }) | (SystemEventRule & { tier: "system" });

const rowIdOf = (r: Row) => (r.tier === "system" ? systemEventRuleRowId(r) : catalogAddress(r));

// findRow reads a row address: system:<address> names the system tier; any
// other names a component rule, else (a uuid) either tier.
function findRow(rows: Row[], id: string): Row | undefined {
  const sys = rows.filter((r) => r.tier === "system");
  if (isSystemAddress(id)) return findCatalogRow(sys, systemAddressOf(id));
  return findCatalogRow(rows.filter((r) => r.tier === "component"), id) ?? sys.find((r) => r.id === id);
}

// A system rule's slots, the keys on each a hover away: a fleet's reads run
// long, and the slots are what a standard must declare.
function slotsCell(r: SystemEventRule): JSX.Element {
  const none = "whole system";
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <Tooltip as="span" tabIndex={0} class="block max-w-full truncate font-data text-[12px]" content={readsSummary(r) || none}>
        {(r.slots ?? []).join(", ") || none}
      </Tooltip>
      <span class="truncate text-[11px] text-faint"><span>system</span>{" · "}{(r.slots ?? []).length === 0 ? "reads its members" : (r.slots ?? []).length === 1 ? "slot" : "slots"}</span>
    </span>
  );
}

const SYSTEM_TIER_HINT =
  "A system event rule evaluates a system as a whole: it reads its slots, the components in them and the ones in none, and what they report, and, on every system it is bound to, writes its events on the system and, with a severity, opens the system's alarm.";

export default function Rules(): JSX.Element {
  const me = useMe();
  const rules = useRead(eventRulesQuery, undefined, { refetchInterval: LIST_POLL_MS });
  const systemRules = useRead(systemEventRulesQuery, undefined, { refetchInterval: LIST_POLL_MS });
  const all = createMemo<Row[]>(() => [
    ...(rules.data ?? []).map((r) => ({ ...r, tier: "component" as const })),
    ...(systemRules.data ?? []).map((r) => ({ ...r, tier: "system" as const })),
  ]);
  const rows = () => all().slice().sort((a, b) => a.name.localeCompare(b.name) || a.tier.localeCompare(b.tier));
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
  // The filter's chips, which the tier control reads and sets too.
  const [chips, setChips] = createSignal<Chip[]>([]);
  const editRow = () => findRow(all(), editing() ?? "");
  // The row being edited is gone: someone else deleted it. Say so, since the
  // drawer closes with it.
  createEffect(() => (editing() ? editRow() : undefined), (now, was) => {
    if (!was || now || !editing()) return;
    setEditing(null);
    toast({ tone: "error", title: `${entityLabel(was)} was deleted. Your changes were not saved.` });
  });
  const backToBlade = (r: Row) => {
    setEditing(null);
    blades.push({ kind: r.tier === "system" ? "system-event-rule" : "rule", id: rowIdOf(r) });
  };
  // A link names a rule through the list's drawer address (/event-rules?open=<name or
  // uuid>, drawerHref): an event row on Activity points at the rule that wrote it. The
  // older ?rule= still opens, and a uuid (an event written before a rename) resolves too.
  // A system event rule's address carries its tier (system:<namespace>/<name>).

  const columns: FlatColumn<Row>[] = [
    identityColumn<Row>(),
    // The tier rides under what a rule reads ("component · metric", "system ·
    // slot"), and the All / Component / System control above filters by it.
    { key: "reads", label: "Reads", width: "140px", sortVal: (r) => `${r.tier} ${r.tier === "system" ? (r.slots ?? []).join(",") : r.sample_key}`, cell: (r) => (r.tier === "system" ? slotsCell(r) : readsCell(r, false, "component")) },
    {
      key: "criteria",
      label: "Criteria",
      width: "140px",
      cell: (r) => (r.tier === "system"
        ? (
          <Show
            when={r.criteria_error}
            fallback={<Truncate as="code" class="block max-w-full font-data text-[12px]" text={r.fire_criteria.expr} />}
          >
            {(e) => (
              <Tooltip as="span" tabIndex={0} data-criteria-error={r.name} class="text-[12px] leading-snug text-error" content={e().message}>
                criteria do not compile
              </Tooltip>
            )}
          </Show>
        )
        : (
          <Show
            when={r.criteria_error}
            fallback={
              <Tooltip as="span" tabIndex={0} class="flex min-w-0 max-w-full flex-col text-[12px] leading-snug" content={`${fireWords(r, unit(r))}, ${clearWords(r, unit(r))}`}>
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
        )),
    },
    { key: "severity", label: "Severity", width: "86px", sortVal: (r) => r.severity ?? "", cell: (r) => severityCell(r.severity) },
    {
      key: "live", label: "Live", width: "116px",
      cell: (r) => <RuleLive rule={r} />,
    },
    { key: "official", label: "Origin", width: "75px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
  ];

  return (
    // Held by uuid, so a rename by someone else does not close the drawer.
    <RulesUiContext value={{ openEdit: (id) => { blades.close(); setEditing(findRow(all(), id)?.id ?? id); } }}>
      <div class="flex min-h-full flex-col gap-4">
        {/* The list decides once, at its first render, whether a link opens the create form, so it waits for who is signed in. */}
        <Show when={!me.isPending}>
        <FlatList<Row>
          config={{
            entity: { name: "event rule", plural: "event rules" },
            // Two tiers' cells differ in shape (a key, or a standard's slots):
            // the columns hold their widths so neither tier's widest cell
            // pushes the live state and origin out of the list.
            fixedLayout: true,
            rows,
            loading: () => rules.isPending || systemRules.isPending,
            error: () => rules.error ?? systemRules.error,
            filterKeys: [
              { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
              { key: "tier", type: "string", hint: "exact", get: (r) => r.tier, values: () => ["component", "system"] },
              { key: "reads", type: "string", hint: "exact", get: (r) => (r.tier === "system" ? "" : r.sample_key), values: () => [...new Set(rows().flatMap((r) => (r.tier === "system" ? [] : [r.sample_key])))] },
              { key: "slot", type: "string", hint: "exact", get: (r) => (r.tier === "system" ? (r.slots ?? []).join(" ") : ""), values: () => [...new Set(rows().flatMap((r) => (r.tier === "system" ? r.slots ?? [] : [])))].sort() },
              { key: "lane", type: "string", hint: "exact", get: (r) => (r.tier === "system" ? "" : r.sample_lane), values: () => ["property", "metric"] },
              { key: "severity", type: "string", hint: "exact", get: (r) => r.severity ?? "informational", values: () => [...new Set(rows().map((r) => r.severity ?? "informational"))] },
              { key: "enabled", type: "string", hint: "exact", get: (r) => (r.enabled ? "enabled" : "disabled"), values: () => ["enabled", "disabled"] },
              { key: "official", type: "string", hint: "exact", get: (r) => (r.official ? "official" : "custom"), values: () => ["official", "custom"] },
            ],
            filterPlaceholder: "filter by name, key, slot, severity…",
            chips,
            onChips: setChips,
            columns,
            empty: "No event rules yet.",
            rowId: rowIdOf,
            rowFind: findRow,
            rowAlt: (r) => r.id,
            legacyParam: "rule",
            blades: {
              registry: { rule: ruleBlade, "system-event-rule": systemEventRuleBlade },
              rootKind: "rule",
              rowKind: (r) => (r.tier === "system" ? "system-event-rule" : "rule"),
              controller: blades,
            },
            railExtra: () => (
              <>
                <TierFilter chips={chips} onChips={setChips} />
                <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-faint">
                  What an event rule does
                  <InfoTip
                    label="event rules"
                    text={`A component rule watches one property or metric on the products and components it is bound to. When the value meets its fire criteria for its sustain, it fires: it writes an event and, when it has a severity, raises an alarm. It clears the same way. A rule with no severity is informational: events only, no alarm. ${SYSTEM_TIER_HINT} Live counts refresh every few seconds.`}
                  />
                </span>
              </>
            ),
            create: canCreate()
              ? { label: "New rule", can: canCreate, openInitially: openNew, body: (ctx) => <NewRule prefill={prefill} onSaved={ctx.select} /> }
              : undefined,
          }}
        />
        </Show>
      </div>
      <Show when={editing() ? editRow() : undefined}>
        {(r) => {
          // Closed while unanswered: the late answer moves nothing (#4180).
          const gone = whenGone();
          return (
            <Drawer open={true} onClose={() => backToBlade(r())} title={<span>Edit {entityLabel(r())}</span>}>
              {/* The form is built once and fed the live row: built from the
                  row, each read of the rules would empty it (#4239). */}
              <Show
                when={r().tier === "system"}
                fallback={
                  <RuleForm
                    mode="edit"
                    rule={r() as EventRule}
                    onSaved={(saved) => { if (!gone()) backToBlade({ ...saved, tier: "component" }); }}
                  />
                }
              >
                <SystemEventRuleForm
                  mode="edit"
                  rule={r() as SystemEventRule}
                  onSaved={(saved) => { if (!gone()) backToBlade({ ...saved, tier: "system" }); }}
                />
              </Show>
            </Drawer>
          );
        }}
      </Show>
    </RulesUiContext>
  );
}

// NewRule is the create drawer: the tier first (a component rule reads one key
// on the components it is bound to; a system rule evaluates a standard's slots
// together), then that tier's form. "Alarm on this" opens it on components.
function NewRule(p: { prefill?: RuleFormPrefill; onSaved: (r: Row) => void }): JSX.Element {
  const [tier, setTier] = createSignal<Row["tier"]>("component");
  return (
    <div class="flex flex-col gap-3">
      <Show when={!p.prefill}>
        <SegmentedControl
          label="Applies to"
          showLabel
          options={[{ value: "component", label: "On components" }, { value: "system", label: "On systems" }]}
          value={tier()}
          onChange={(v) => setTier(v as Row["tier"])}
        />
      </Show>
      <Show
        when={tier() === "system"}
        fallback={<RuleForm mode="create" prefill={p.prefill} onSaved={(r) => p.onSaved({ ...r, tier: "component" })} />}
      >
        <SystemEventRuleForm mode="create" onSaved={(r) => p.onSaved({ ...r, tier: "system" })} />
      </Show>
    </div>
  );
}

function useRuleRow(name: string): () => EventRule | undefined {
  return useRuleLookup(name).row;
}

// useRuleLookup reads one rule from the list, and whether the list has loaded,
// so a blade says "not found" only once it knows (no flash on a cold load).
// The ref is the rule's name or its uuid: an event links its rule by uuid
// (#977), so a link written before a rename still opens the rule.
function useRuleLookup(ref: string) {
  const rules = useRead(eventRulesQuery);
  return { row: (): EventRule | undefined => findCatalogRow(rules.data, ref), loaded: () => rules.isSuccess, rules };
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
  const components = useRead(componentsQuery);
  const byId = createMemo(() => new Map((components.data ?? []).map((c) => [c.id, c])));
  const where = (id: string) => {
    const c = byId().get(id);
    return c?.system ?? c?.location ?? "";
  };
  const me = useMe();
  // The rows the reader may read, so the rest is numbered only for one who
  // may read them all (#4100).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const shown = () => p.items.slice(0, STATE_ROWS);
  // An alarm row is its alarm; a streak row is its component and instance.
  const rowKey = (it: T) => `${"alarm_id" in it ? String(it.alarm_id) : ""}|${it.component_id}|${it.instance ?? ""}`;
  return (
    <Show when={p.items.length > 0} fallback={<span class="text-[12px] text-faint">{p.empty}</span>}>
      <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
        <For each={shown()} keyed={rowKey}>
          {(it) => (
            <li class="flex flex-col gap-1.5 px-3 py-2 text-sm">
              <span class="flex items-center gap-2">
                <span class="flex min-w-0 flex-col">
                  <span class="flex min-w-0 items-baseline gap-1.5">
                    <a href={withBase(`/components/${it().component_id}`)} class="truncate font-medium hover:underline">{it().component}</a>
                    <Show when={it().instance}><span class="font-data text-[11px] text-faint">{it().instance}</span></Show>
                  </span>
                  <Show when={where(it().component_id)}>
                    <span class="truncate text-[11px] text-faint">in {where(it().component_id)}</span>
                  </Show>
                </span>
                <span class="ml-auto flex flex-none items-center gap-2">{p.trailing(it())}</span>
              </span>
              {p.detail?.(it())}
            </li>
          )}
        </For>
      </ul>
      <Show when={p.items.length > STATE_ROWS}>
        <span class="text-[12px] text-faint">and {counted() ? `${p.items.length - STATE_ROWS} ` : ""}more</span>
      </Show>
    </Show>
  );
}

function RuleBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const ui = useContext(RulesUiContext) ?? undefined;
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
  const state = useRead(ruleStateQuery, () => row() && ([stateRef().namespace, stateRef().name] as const), { refetchInterval: DETAIL_POLL_MS });
  // The preview's answer is about where the rule is bound, too (#4459).
  const bound = useRead(bindingsQuery, () => !!row() && (["component-event", stateRef().namespace, stateRef().name] as const));
  const canUpdate = () => canFleet(me.data, "rule", "update");
  const canDelete = () => canFleet(me.data, "rule", "delete");
  // The lists hold only what the reader may read, so only for who may read it
  // all does a number head one (#4100) or an empty one say there are none (#4137).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");

  async function toggleEnabled(r: EventRule) {
    setErr(null);
    try {
      await updateEventRule(r, { enabled: !r.enabled });
      await revalidated(EVENT_RULES_KEY);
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
      await revalidated(EVENT_RULES_KEY);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // An official row is read-only for everyone: the footer says so and nothing else
  // binds. A custom row offers Edit (the
  // Drawer), Delete in the rail's destructive slot (#2463, where every other
  // blade's Delete sits) and the Disable / Enable toggle under More actions,
  // each only for a caller who may use it.
  edit.bind({
    primary: () => {
      const r = row();
      return r && !r.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(catalogAddress(r)) } : undefined;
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
        <Show when={!lookup.rules.error} fallback={<LoadFailed what="this rule" error={lookup.rules.error} retrying={lookup.rules.isFetching} onRetry={() => lookup.rules.refetch()} />}>
          <Show when={lookup.loaded()} fallback={<p class="text-sm text-faint">Loading…</p>}>
            <p class="text-sm text-faint">Rule not found.</p>
          </Show>
        </Show>
      }
    >
      {(r) => (
        <div class="flex flex-col gap-5">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} oneLine />} />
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
                  <a href={withBase("/severity-levels")} class="link text-[11px] text-faint hover:text-base-content">All levels</a>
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
              label="Last evaluated"
              value={
                <span class="inline-flex items-center gap-1.5">
                  <Show
                    when={state.data?.last_judged_at ?? r().last_judged_at}
                    fallback={<span class="text-faint" data-testid="rule-judged">never</span>}
                  >
                    {(at) => <Tooltip as="span" tabIndex={0} class="tabular-nums" data-testid="rule-judged" content={fmtTime(at())}>{rel(at())}</Tooltip>}
                  </Show>
                  <InfoTip label="last evaluated" text={RULE_HINTS.judged} />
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

          {/* Only a rule with a severity raises an alarm to link. */}
          <Show when={r().severity}><CorrelationUses sampleKey={r().sample_key} /></Show>

          <Show when={state.error && !state.data}>
            <LoadFailed what="what this rule is doing" error={state.error} retrying={state.isFetching} onRetry={() => state.refetch()} />
          </Show>
          <section class="flex flex-col gap-2" aria-label="Firing">
            <Eyebrow
              label={`Firing${state.data && counted() ? ` (${state.data.firings.length})` : ""}`}
              hint={RULE_HINTS.firings}
            />
            <Show when={state.data} fallback={<Show when={!state.error}><span class="text-[12px] text-faint">Loading…</span></Show>}>
              <StateList
                items={state.data!.firings}
                empty={counted() ? "Not firing anywhere." : "Nothing you can see is firing."}
                trailing={(k) => (
                  <Tooltip as="span" tabIndex={0} class="w-20 text-right text-[11px] text-faint" content={fmtTime(k.since)}>since {rel(k.since)}</Tooltip>
                )}
              />
            </Show>
          </section>

          <section class="flex flex-col gap-2" aria-label="Open alarms">
            <Eyebrow
              label={`Open alarms${state.data && counted() ? ` (${state.data.open.length})` : ""}`}
              hint={RULE_HINTS.open}
              right={<a href={withBase(alarmsForRuleHref(r().name))} class="link text-[11px] text-muted hover:text-base-content">See them on the alarms page</a>}
            />
            <Show when={state.data} fallback={<Show when={!state.error}><span class="text-[12px] text-faint">Loading…</span></Show>}>
              <StateList
                items={state.data!.open}
                empty={counted() ? "No open alarms." : "No open alarms you can see."}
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
              label={`Waiting out a sustain${state.data && counted() ? ` (${state.data.pending.length})` : ""}`}
              hint={RULE_HINTS.pending}
            />
            <Show when={state.data}>
              <StateList
                items={state.data!.pending}
                empty={counted() ? "No streak pending." : "No streak pending you can see."}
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

          <RulePreview
            tier="component"
            hint={RULE_HINTS.previewSaved}
            pointHint={RULE_HINTS.previewAt}
            ready={!bound.isPending}
            resetOn={() => [catalogAddress(r()), evaluatedAs(r()), bound.data?.bindings]}
            stands={() => [catalogAddress(r()), [evaluatedAs(r()), bound.data?.bindings]]}
            placeholder="Where it is bound, or pick a product or component…"
            run={async (at) => {
              const answer = fromEventPreview(await previewEventRule({ name: r().name, ...pointBody(at) }), {
              reads: r().sample_key, fireSustain: r().fire_sustain, clearSustain: r().clear_sustain, all: counted(),
            });
              // It is the server's rule that was asked, so the page must be
              // showing that one (#4459).
              const now = (await listEventRules()).find((x) => x.id === r().id);
              if (now && evaluatedAs(now) !== evaluatedAs(r())) {
                await revalidated(EVENT_RULES_KEY);
                throw RULE_MOVED;
              }
              return answer;
            }}
          />
        </div>
      )}
    </Show>
  );
}

// ---- the form ----------------------------------------------------------------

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
  name: "Name", sampleKey: "Reads", fireValue: "Fires when it reads", fireExpr: RULE_FIELD_LABELS.fireCriteria, fireSustain: RULE_FIELD_LABELS.fireSustain,
  clearValue: "Clears when it reads", clearExpr: RULE_FIELD_LABELS.clearCriteria, clearSustain: RULE_FIELD_LABELS.clearSustain, fireEventType: "Fire event type",
};

export function RuleForm(p: { mode: "create" | "edit"; rule?: EventRule; prefill?: RuleFormPrefill; onSaved: (r: EventRule) => void }): JSX.Element {
  const severity = useSeverity();
  const properties = useRead(propertiesQuery);
  const metrics = useRead(metricTypesQuery);
  const components = useRead(componentsQuery);
  const eventTypes = useRead(eventTypesQuery);
  // What a preview reaches is only what the reader may read (#4137).
  const me = useMe();
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const products = useRead(productsQuery);
  // Where a rule started from a component ("Alarm on this") applies once
  // saved (#3257): on that component, on every component of its product, or
  // nowhere yet. Saving binds it there in the same flow.
  const startedOn = createMemo(() => (p.mode === "create" && p.prefill?.component ? (components.data ?? []).find((c) => c.id === p.prefill!.component) : undefined));
  // By the component's product uuid: a builtin and a local product may share a name.
  const startedProduct = createMemo(() => (products.data ?? []).find((x) => x.id === startedOn()?.product_id));
  // Which the caller may bind at, the server says: each point's effective
  // read carries its actions, the checks a bind there takes.
  const hereCaps = useRead(effectiveQuery, () => {
    const c = startedOn();
    return c && (["component-event", "component", c.id] as const);
  });
  const productCaps = useRead(effectiveQuery, () => {
    const pr = startedProduct();
    return pr && (["component-event", "product", pr.id, pr.namespace] as const);
  });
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
    untrack<RuleDraft>(() => (p.rule ? draftFromRule(p.rule) : { ...emptyDraft(), previewAt: p.prefill?.component ? { kind: "component", id: p.prefill.component } : null })),
  );
  // The preview's point is where to look, not part of the rule, so picking one
  // neither counts as typing nor is lost when the rule is read again.
  const load = (next: RuleDraft) => setD((s) => { Object.assign(s, { ...next, previewAt: s.previewAt }); });
  const form = followServer({
    row: () => p.rule,
    fieldsOf: (r): RuleDraft => ({ ...draftFromRule(r), previewAt: null }),
    units: () => ruleUnits(dataType()),
    draft: () => ({ ...d, previewAt: null }),
    load,
  });
  const notStored = () => !!form.base && unsavedIn(form.base, { ...d, previewAt: null }, ruleUnits(dataType()));
  // The drawer asks before it closes over that, a menu choice or a value typed
  // back to what it opened on included (#4404).
  useDrawerDraft().holds(notStored);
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
  createEffect(
    () => (p.mode === "create" && !severityChosen() && !d.severity ? defaultSeverity(severity().levels) : undefined),
    (level) => {
      if (level) setD((s) => { s.severity = level; });
    },
  );

  const draftErrors = createMemo<DraftErrors>(() => validateDraft(d, form.base?.name));
  // The server's check of each criterion written as an expression (undefined
  // until a check answers): a source that does not compile refuses the submit.
  const [exprOk, setExprOk] = createStore<{ fire?: boolean; clear?: boolean }>({});
  // A side written as an expression must have compiled: pending or failed
  // checks both hold the save.
  const exprBad = () =>
    (d.fireExpr !== null && exprOk.fire !== true) || (d.clearMode === "custom" && d.clearExpr !== null && exprOk.clear !== true);
  const exprWords = (ok: boolean | undefined) => (ok === false ? "The expression does not compile: see the note above." : "The expression is still being checked.");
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
  const touch = (k: keyof DraftErrors) => setTouched((s) => { s[k] = true; });

  const componentById = createMemo(() => new Map((components.data ?? []).map((c) => [c.id, c])));
  // When the rule watches exactly one component, that component's own metrics
  // and properties head the Reads list: the question is usually about them.
  const watched = createMemo(() => (d.previewAt?.kind === "component" ? componentById().get(d.previewAt.id) : undefined));
  // Both read by id (#2909, ADR-0062): a component's name is unique only
  // within its location, and two of the same name answer 409.
  const ownMetrics = useRead(effectiveMetricsQuery, () => watched() && ([watched()!.id] as const));
  const ownProperties = useRead(ownerPropertiesQuery, () => watched() && (["component", watched()!.id] as const));
  const onComponent = createMemo(() => {
    const keys = [
      ...(ownMetrics.data ?? []).map((m) => readsValue("metric", m.metric_type_name)),
      ...(ownProperties.data ?? []).map((x) => readsValue("property", x.property_type_name)),
    ];
    const w = watched();
    return w && keys.length ? { label: entityLabel(w), keys } : undefined;
  });
  // The watched component's instances of the key (#2889): the rule may name
  // one, its criteria then wrapped in it. A rule already on an instance the
  // read no longer lists keeps it as a choice.
  const ownInstances = useRead(componentInstancesQuery, () => (watched() && d.sampleKey ? ([watched()!.id, d.sampleKey] as const) : undefined));
  const instanceKey = createMemo(() => (ownInstances.data ?? []).find((x) => x.key === d.sampleKey && x.lane === d.lane));
  // The field says the read's row noun (#2889): an Outlet, a Port, else an Instance.
  const instanceWords = createMemo(() => nounWords(instanceKey() ? rowNoun(instanceKey()!) : ""));
  const instanceChoices = createMemo(() => {
    const k = instanceKey();
    const out = (k?.instances ?? []).filter((i) => i.instance !== "").map((i) => ({ value: i.instance, label: i.presence === "missing" ? `${i.instance} (missing)` : i.instance }));
    if (d.instance && !out.some((o) => o.value === d.instance)) out.push({ value: d.instance, label: d.instance });
    return out;
  });
  const pointValue = () => (d.previewAt ? `${d.previewAt.kind}:${d.previewAt.id}` : null);
  const setPoint = (v: string | null) => {
    if (!v) return setD((s) => { s.previewAt = null; });
    const [kind, id] = v.split(":") as ["product" | "component", string];
    setD((s) => { s.previewAt = { kind, id }; });
  };
  const readsMeta = createMemo(() => (d.lane === "metric" ? metrics.data?.find((m) => m.name === d.sampleKey) : properties.data?.find((x) => x.name === d.sampleKey)));
  const readsLabel = () => (readsMeta() ? entityLabel(readsMeta()!) : d.sampleKey);
  // A property's data type types its value (a bool property compares true or
  // false), which is how the builder's comparison lowers.
  const dataType = () => (d.lane === "property" ? properties.data?.find((x) => x.name === d.sampleKey)?.data_type : undefined);
  // What a preview asks, the rule it asks about, and the sustains its answer
  // is worded with: a memo, so a read that changes none of them keeps the answer.
  const previewAsked = createMemo(() => JSON.stringify([p.rule && evaluatedAs(p.rule), previewBody({ ...d, previewAt: null }, dataType(), p.rule), d.fireSustain, d.clearSustain]));
  const lowered = (side: "fire" | "clear") => writtenAs(d, side, dataType());
  const setMode = (side: "fire" | "clear", expression: boolean) => {
    setExprOk((s) => { s[side] = undefined; });
    const next = expression ? toExpression(d, side, dataType()) : toBuilder(d, side);
    setD((s) => { Object.assign(s, { fireExpr: next.fireExpr, fireOp: next.fireOp, fireValue: next.fireValue, fireKept: next.fireKept,
      clearExpr: next.clearExpr, clearOp: next.clearOp, clearValue: next.clearValue, clearKept: next.clearKept }); });
  };
  const apart = createMemo(() => instancesApart(d, instanceWords().one));
  const Was = (q: { side: "fire" | "clear" }) => (
    <Show when={opWas(d, q.side)}>{(op) => <span data-testid={`${q.side}-was`} class="text-[11px] text-warning">Was "{op()}", which this reading cannot compare.</span>}</Show>
  );
  const About = (q: { side: "fire" | "clear" }) => (
    <Show when={apart()?.[q.side]}>{(words) => <span data-testid={`${q.side}-about`} class="text-[11px] text-faint">{words()}</span>}</Show>
  );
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
  createEffect(
    () => (readsPending && metrics.data && properties.data ? { metrics: metrics.data, properties: properties.data } : undefined),
    (catalogs) => {
      if (!catalogs || !readsPending) return;
      readsPending = false;
      const v = readsKeyFromParam(p.prefill!.reads!, catalogs);
      if (v) pickKey(v);
    },
  );

  function pickKey(v: string) {
    touch("sampleKey");
    const sep = v.indexOf(":");
    if (sep < 0) return;
    const key = v.slice(sep + 1);
    setD((s) => { Object.assign(s, withLane({ ...d }, key, v.slice(0, sep) as RuleLane)); });
  }

  const actions = useFormActions();
  const saves = createFormSave();
  const gone = whenGone();
  // The last save went through, but more was typed while it ran (#4404).
  const [late, setLate] = createSignal(false);
  actions.bind({
    tell: saves.tell,
    note: () => (late() && notStored() ? SAVED_REST : undefined),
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
    setLate(false);
    try {
      // The fields as this save took them; what is typed from here on is not in it.
      const sent: RuleDraft = { ...d, previewAt: null };
      if (p.mode === "create") {
        const picked = applyTo();
        // The create names where it applies, so the rule and its binding are
        // one write (#3333): a point the server refuses leaves no rule.
        const where = applied();
        const target = where === "component" ? startedOn()?.id : where === "product" ? startedProduct()?.id : undefined;
        const saved = await createEventRule({ ...createBody(d, dataType()), ...(where !== "none" && target ? bindBody(where, target) : {}) });
        if (where !== "none" && target) await invalidateRuleReads();
        await revalidated(EVENT_RULES_KEY);
        if (typedSince(sent, sent, { ...d, previewAt: null }, ruleUnits(dataType())) || applyTo() !== picked) tellCreatedBeforeTyping(saved.name);
        p.onSaved(saved);
        return;
      }
      const base = form.base!;
      const to = sent.name.trim();
      const body = changedBody(sent, base, dataType(), "save");
      const inPatch = changedKeys(base, sent, ruleUnits(dataType())).filter((k) => k !== "name");
      // The writes go to the rule's name as it is now: someone else may have
      // renamed it.
      let saved = p.rule!;
      // A rename alone, or nothing at all, sends no PATCH.
      await saves.run(async (step) => {
        if (hasChanges(body)) {
          saved = await step(updateEventRule(saved, body));
          form.landed(sent, inPatch);
        }
        if (to !== base.name) {
          saved = await step(renameEventRule(saved, to));
          form.landed(sent, ["name"]);
        }
      });
      await revalidated(EVENT_RULES_KEY);
      // More was typed: the drawer stays, with it unsaved (#4404).
      if (!gone() && notStored()) return setLate(true);
      p.onSaved(saved);
    } catch (e) {
      setFormErr(describeError(e));
      // A PATCH that landed before a refused rename is saved: show it.
      if (p.mode === "edit") await revalidated(EVENT_RULES_KEY);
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
          class={["input input-bordered w-full font-data", { "input-error": !!shown("name") }]}
          aria-required="true"
          value={d.name}
          placeholder="too-hot"
          onInput={(e) => {
            setD((s) => { s.name = e.currentTarget.value; });
            if (!labelTouched()) setD((s) => { s.label = humanizeName(e.currentTarget.value); });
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
          onInput={(e) => { setLabelTouched(true); setD((s) => { s.label = e.currentTarget.value; }); }}
        />
      </FieldRow>

      <FieldRow label="Reads" info={RULE_HINTS.reads}>
        <div ref={focus.register("sampleKey")}>
          <KeyPicker
            metrics={metrics.data ?? []}
            properties={properties.data ?? []}
            read={[["metrics", metrics], ["properties", properties]]}
            onComponent={onComponent()}
            sampleKey={d.sampleKey}
            lane={d.lane}
            onChange={(key, lane) => pickKey(readsValue(lane, key))}
            invalid={!!shown("sampleKey")}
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
              <OpSelect label="Fire comparison" value={d.fireOp} onChange={(op) => setD((s) => { s.fireOp = op; })} />
              <input
                ref={focus.register("fireValue")}
                aria-label="Fire value"
                class={["input input-bordered min-w-0 flex-1 font-data", { "input-error": !!shown("fireValue") }]}
                inputmode={d.lane === "metric" ? "decimal" : "text"}
                placeholder={d.lane === "metric" ? "40" : "down"}
                value={d.fireValue}
                onInput={(e) => { setD((s) => { s.fireValue = e.currentTarget.value; }); touch("fireValue"); }}
              />
            </div>
            {err("fireValue")}
            <Was side="fire" />
            <Lowered side="fire" />
            <About side="fire" />
          </FieldRow>
        }
      >
        <FieldRow label={RULE_FIELD_LABELS.fireCriteria} info={RULE_HINTS.expression}>
          <ExpressionField
            site="criteria"
            sampleKey={d.sampleKey}
            label="Fire expression"
            placeholder={'value == "down"'}
            value={d.fireExpr ?? ""}
            onInput={(v) => { setD((s) => { s.fireExpr = v; }); touch("fireExpr"); }}
            onCheck={(ok) => setExprOk((s) => { s.fire = ok; })}
          />
          {err("fireExpr")}
          <About side="fire" />
        </FieldRow>
      </Show>
      <ModeToggle side="fire" />
      <FieldRow label={RULE_FIELD_LABELS.fireSustain} info={RULE_HINTS.sustain}>
        <input
          ref={focus.register("fireSustain")}
          class={["input input-bordered w-full font-data", { "input-error": !!shown("fireSustain") }]}
          placeholder="15s"
          value={d.fireSustain}
          onInput={(e) => { setD((s) => { s.fireSustain = e.currentTarget.value; }); touch("fireSustain"); }}
        />
        {err("fireSustain")}
      </FieldRow>

      <FieldRow label="Clears" info={RULE_HINTS.criteria}>
        <select
          ref={bindSelectValue(() => d.clearMode, () => true)}
          class="select select-bordered w-full"
          onChange={(e) => setD((s) => { s.clearMode = e.currentTarget.value as RuleDraft["clearMode"]; })}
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
                <OpSelect label="Clear comparison" value={d.clearOp} onChange={(op) => setD((s) => { s.clearOp = op; })} />
                <input
                  ref={focus.register("clearValue")}
                  aria-label="Clear value"
                  class={["input input-bordered min-w-0 flex-1 font-data", { "input-error": !!shown("clearValue") }]}
                  inputmode={d.lane === "metric" ? "decimal" : "text"}
                  placeholder={d.lane === "metric" ? "35" : "up"}
                  value={d.clearValue}
                  onInput={(e) => { setD((s) => { s.clearValue = e.currentTarget.value; }); touch("clearValue"); }}
                />
              </div>
              {err("clearValue")}
              <Was side="clear" />
              <Lowered side="clear" />
              <About side="clear" />
            </FieldRow>
          }
        >
          <FieldRow label={RULE_FIELD_LABELS.clearCriteria} info={RULE_HINTS.expression}>
            <ExpressionField
              site="criteria"
              sampleKey={d.sampleKey}
              label="Clear expression"
              placeholder={'value == "up"'}
              value={d.clearExpr ?? ""}
              onInput={(v) => { setD((s) => { s.clearExpr = v; }); touch("clearExpr"); }}
              onCheck={(ok) => setExprOk((s) => { s.clear = ok; })}
            />
            {err("clearExpr")}
            <About side="clear" />
          </FieldRow>
        </Show>
        <ModeToggle side="clear" />
      </Show>
      <FieldRow label={RULE_FIELD_LABELS.clearSustain} info={RULE_HINTS.sustain}>
        <input
          ref={focus.register("clearSustain")}
          class={["input input-bordered w-full font-data", { "input-error": !!shown("clearSustain") }]}
          placeholder="0s"
          value={d.clearSustain}
          onInput={(e) => { setD((s) => { s.clearSustain = e.currentTarget.value; }); touch("clearSustain"); }}
        />
        {err("clearSustain")}
      </FieldRow>

      <FieldRow label={RULE_FIELD_LABELS.severity} info={RULE_HINTS.severity}>
        <select
          ref={bindSelectValue(() => d.severity, () => severity().levels)}
          class="select select-bordered w-full"
          onChange={(e) => { setSeverityChosen(true); setD((s) => { s.severity = e.currentTarget.value; }); }}
        >
          <SeverityOptions />
        </select>
      </FieldRow>

      <FieldRow label="Fire event type" read={[["event types", eventTypes]]} info={RULE_HINTS.events}>
        <select
          ref={[focus.register("fireEventType"), bindSelectValue(() => d.fireEventType, () => eventTypes.data)]}
          class={["select select-bordered w-full font-data", { "select-error": !!shown("fireEventType") }]}
          onChange={(e) => { setD((s) => { s.fireEventType = e.currentTarget.value; }); touch("fireEventType"); }}
        >
          <For each={eventTypes.data ?? []}>{(t) => <option value={t.name}>{t.name}</option>}</For>
        </select>
        {err("fireEventType")}
      </FieldRow>
      <FieldRow label="Clear event type" read={[["event types", eventTypes]]} info={RULE_HINTS.events}>
        <select
          ref={bindSelectValue(() => d.clearEventType, () => eventTypes.data)}
          class="select select-bordered w-full font-data"
          onChange={(e) => setD((s) => { s.clearEventType = e.currentTarget.value; })}
        >
          <For each={eventTypes.data ?? []}>{(t) => <option value={t.name}>{t.name}</option>}</For>
          <option value="">No clear event</option>
        </select>
      </FieldRow>

      <Show when={instanceChoices().length > 0}>
        <FieldRow label={instanceWords().title} info={RULE_HINTS.instance}>
          <select
            ref={bindSelectValue(() => d.instance, () => instanceChoices())}
            class="select select-bordered w-full font-data"
            onChange={(e) => setD((s) => { s.instance = e.currentTarget.value; })}
          >
            <option value="">Every {instanceWords().one}</option>
            <For each={instanceChoices()}>{(o) => <option value={o.value}>{o.label}</option>}</For>
          </select>
        </FieldRow>
      </Show>
      <FieldRow label="Message" info={RULE_HINTS.message}>
        <input class="input input-bordered w-full" value={d.message} placeholder={d.name ? entityLabel(d) : "Too hot"} onInput={(e) => setD((s) => { s.message = e.currentTarget.value; })} />
      </FieldRow>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={d.description} onInput={(e) => setD((s) => { s.description = e.currentTarget.value; })} />
      </FieldRow>
      <FieldRow label="Enabled" info={RULE_HINTS.enabled}>
        <input type="checkbox" class="toggle toggle-sm" checked={d.enabled} onChange={(e) => setD((s) => { s.enabled = e.currentTarget.checked; })} />
      </FieldRow>

      <RulePreview
        tier="component"
        hint={RULE_HINTS.preview}
        pointHint={RULE_HINTS.previewAt}
        ready={!!d.sampleKey && !errors().fireValue && !errors().fireExpr && !errors().clearValue && !errors().clearExpr && !exprBad()}
        resetOn={previewAsked}
        stands={() => (p.rule ? [p.rule.id, evaluatedAs(p.rule)] : undefined)}
        point={pointValue()}
        onPoint={setPoint}
        placeholder={p.rule ? "Where it is bound, or pick a product or component…" : "Every component, or pick a product or component…"}
        run={async () => {
          // Read again first: a save writes over what the server has now, which
          // the page may not have read yet. A read that fails shows no preview.
          const id = p.rule?.id;
          const now = id ? (await listEventRules()).find((r) => r.id === id) : undefined;
          if (id && !now) throw { detail: "This rule was deleted." };
          const answer = fromEventPreview(await previewEventRule(previewBody(d, dataType(), now, form.base)), {
            reads: readsLabel(), fireSustain: d.fireSustain, clearSustain: d.clearSustain, all: counted(),
            where: (id) => { const c = componentById().get(id); return c ? placeOf(c) : ""; },
          });
          // The answer is about the rule as it was just read; the page must be
          // showing that one (#4459).
          if (now && p.rule && evaluatedAs(now) !== evaluatedAs(p.rule)) {
            await revalidated(EVENT_RULES_KEY);
            throw RULE_MOVED;
          }
          return answer;
        }}
      />
    </form>
  );
}

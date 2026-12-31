import { bindingsQuery } from "../lib/rule_bindings";
import RuleSeverity from "./RuleSeverity";
import { hasChanges } from "../lib/changes";
import { changedKeys, followServer, typedSince, unsavedIn, type Units } from "../lib/follow_server";
import { useDrawerDraft } from "../lib/drawerdraft";
import { RULE_FIELD_LABELS } from "../lib/rule_words";
import SeverityOptions from "./SeverityOptions";
import { For, Show, createMemo, createSignal, untrack, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";

import { revalidated, useRead } from "../lib/read";
import BladeTitle from "./BladeTitle";
import FieldRow from "./FieldRow";
import KVStacked from "./KVStacked";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import CatalogKey from "./CatalogKey";
import CatalogRef from "./CatalogRef";
import ExpressionNotes from "./ExpressionNotes";
import SeverityBadge from "./SeverityBadge";
import Tooltip from "./ui/Tooltip";
import RuleBindings, { invalidateRuleReads } from "./RuleBindings";
import { Ban, Pencil, Plus, RotateCcw, Save } from "./icons";
import { DRAFT_UNITS, ErrorLine, changedSpec, draftOf, specOf, type RuleDraft } from "./SystemEventRuleDraft";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { useMe, canFleet } from "../lib/auth";
import { catalogLock } from "../lib/catalog";
import { describeError, fmtTime, rel } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import { RulesUiContext } from "../lib/rules_ui";
import { evaluatedAs } from "../lib/rule_preview";
import RulePreview, { type PreviewPoint, RULE_MOVED } from "./RulePreview";
import { fromSystemEventPreview } from "../lib/rule_preview";
import { confirmDelete } from "../lib/confirm";
import { entityNameError } from "../lib/names";
import { alarmsForRuleHref } from "../lib/alarmqueue";
import { eventTypesQuery } from "../lib/event_types";
import { hiddenWords } from "../lib/calc_rules";
import {
  SYSTEM_EVENT_RULES_KEY,
  systemEventRulesQuery,
  systemRuleStateQuery,
  createSystemEventRule,
  deleteSystemEventRule,
  renameSystemEventRule,
  systemAddressOf,
  listSystemEventRules,
  previewSystemEventRule,
  systemEventRuleHref,
  systemEventRuleRowId,
  updateSystemEventRule,
  type SystemEventRule,
  type SystemPreviewPoint,
  type SystemRuleFiring,
} from "../lib/system_event_rules";
import { withBase } from "../lib/base";
import { createFormSave, whenGone } from "../lib/leave_guard";
import LoadFailed from "./LoadFailed";
import { SAVED_REST, tellCreatedBeforeTyping } from "../lib/late_typing";

// A system event rule's own parts on the Event rules page (#3329), which lists
// both tiers as Calc rules does: its blade (its criteria over a standard's
// slots, the bindings panel every rule kind carries, the one preview) and its
// form. A rule reads the members filling the slots it names
// (slot.display["power-state"]) and, where a binding puts it (a standard,
// every system built to it, or one system), writes its events on the system
// and, with a severity, opens the system's alarm. Writing a rule takes rule:*
// on an all-scope grant; an official rule is read-only, overridden per
// binding.

export const SYSTEM_RULE_HINTS = {
  page: "A system event rule evaluates a system as a whole: it reads its slots, the components in them and the ones in none, and what they report, and, on every system it is bound to, writes its events on the system and, with a severity, opens the system's alarm, naming the slots and members it evaluated.",
  criteria: "Criteria can read: one slot's member by its exact key name, slot.display[\"power-state\"] (the rule then runs once for each member), one instance of it, slot.core[\"selected-source\"][\"out1\"], and the slot's declarations, slot.display.expected_input. The slot as a whole: slot.display.members, .quorum, .satisfying (members that work: no open alarm that means outage, and, for a service, still listing the system) and .healthy (those of them with no open alarm that means degraded). The lists slots (each with .name, .quorum, .satisfying, .healthy and .members), members (every component, child system and service in the system) and unslotted (the ones in no slot), where each member has .name, .slot, .alarm_effect (outage, degraded or none), .product_kind (device, app or service), .presence (for a service in a slot, live, missing or unknown) and its values as m[\"key\"]. The system's own values: system[\"key\"]. A rule cannot read health. A rule that names a slot whose member has not reported a key it reads neither fires nor clears.",
  sustain: "How long the criteria must hold before the rule fires (or clears); one contrary reading starts the wait over. 0s acts at once.",
  severity: "The level the system's alarm opens at while the rule is fired. Events only writes its events and opens no alarm.",
  official: "Shipped with Omniglass and updated with it: read-only here. Override it where it is bound instead.",
  previewDraft: "Evaluates this draft as the systems read now, writing nothing: at the standard or system you pick, else, for a saved rule, on the systems its bindings reach. For each way its slots are filled (or, for a rule that reads only the lists, for the whole system) it shows what each member reports and whether the draft would fire, clear or hold.",
  preview: "Evaluates the rule as the systems read now, writing nothing: at the standard or system you pick, else on the systems its bindings reach. For each way its slots are filled (or, for a rule that reads only the lists, for the whole system) it shows what each member reports and whether the rule would fire, clear or hold.",
  unbound: "A new rule is bound nowhere, so it evaluates nothing until a binding on its blade puts it on a standard or a system. An edit applies wherever the rule is bound.",
  explains: "Rules whose alarms this rule's alarm explains on a slot and member both name: their alarms then read as caused by it, and their notifications are held while they do.",
  events: "The events the rule writes on the system: one when it fires (after the fire sustain), one when it clears (after the clear sustain). rule-fired and rule-cleared are the generic pair; a type of your own says what happened.",
  firings: "A rule is firing on a system, for the members filling the slots it reads (or, for a rule that reads only the lists, for the whole system), from the moment its fire criteria have held for the sustain until its clear criteria have. Every rule fires; one with a severity also holds the system's alarm open beside each firing.",
  open: "The system alarms the rule holds open: the members named are the ones behind the alarm, with the slot each fills, or \"not in a slot\".",
  pending: "A streak is a system waiting out a sustain: what its members report points at fire or clear, and once the streak has held for the sustain the rule fires or clears.",
  version: "Each edit of the rule counts up its version, and the rule evaluates again in place: what it holds stays until the new criteria say otherwise.",
  name: "A lowercase kebab name, e.g. no-picture-main-display: the address an operator types and a link carries. Renaming it breaks bookmarks and external references by design; inside the platform nothing moves, since the rule's firings, alarms and events hold its uuid.",
} as const;

// The criteria's field and position, in words: "fire criteria, line 1, column 5".
const criteriaWhere = (e: { field?: string; line?: number; column?: number }) =>
  `${e.field === "clear_criteria" ? "clear criteria" : "fire criteria"}${e.line ? `, line ${e.line}, column ${e.column}` : ""}`;

export function originBadge(official: boolean): JSX.Element {
  return official ? <span class="badge badge-ghost badge-sm">official</span> : <span class="badge badge-outline badge-sm">custom</span>;
}


export function statusCell(r: SystemEventRule): JSX.Element {
  return r.enabled ? <span class="badge badge-healthy badge-sm">enabled</span> : <span class="badge badge-ghost badge-sm">disabled</span>;
}

// useRuleLookup reads one rule by its row address, system:<namespace>/<name>
// or a uuid, and whether the list has loaded.
function useRuleLookup(ref: string) {
  const rules = useRead(systemEventRulesQuery);
  return { row: (): SystemEventRule | undefined => findCatalogRow(rules.data, systemAddressOf(ref)), loaded: () => rules.isSuccess, rules };
}

function RuleBladeTitle(p: { address: string }): JSX.Element {
  const row = useRuleLookup(p.address).row;
  return <BladeTitle row={row} fallback={p.address} />;
}

export const systemEventRuleBlade: BladeDef = {
  Title: (p) => <RuleBladeTitle address={p.id} />,
  Body: (p) => <RuleBladeBody address={p.id} />,
};

// A rule's writes close or raise system alarms: the health and the queue
// read them, so both refresh with the lists.
function useRefresh() {
  return () => Promise.all([
    revalidated([SYSTEM_EVENT_RULES_KEY]),
    invalidateRuleReads(),
  ]);
}

function RuleBladeBody(p: { address: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const ui = useContext(RulesUiContext) ?? undefined;
  const refresh = useRefresh();
  const lookup = useRuleLookup(p.address);
  const row = lookup.row;
  const [err, setErr] = createSignal<string | null>(null);
  // The rule's live state, as a component rule's blade reads it: by the
  // rule's current name, since the blade may be opened by uuid. It follows
  // the list the page already refreshes: the row's counts are in its key, so
  // a firing, an alarm or a streak that starts or ends reads again, on no
  // timer of its own.
  const stateRef = () => ({ namespace: row()?.namespace ?? "local", name: row()?.name ?? systemAddressOf(p.address) });
  const counts = () => [row()?.firing ?? 0, row()?.open_alarms ?? 0, row()?.pending_streaks ?? 0, row()?.version ?? 0] as const;
  const state = useRead(systemRuleStateQuery, () => !!row() && ([stateRef().namespace, stateRef().name, ...counts()] as const), { keepPrevious: true });
  // The preview's answer is about where the rule is bound, too (#4459).
  const bound = useRead(bindingsQuery, () => !!row() && (["system-event", stateRef().namespace, stateRef().name] as const));
  const canUpdate = () => canFleet(me.data, "rule", "update");
  const canDelete = () => canFleet(me.data, "rule", "delete");
  // The lists hold only what the reader may read, so only for who may read it
  // all does a number head one (#4100) or an empty one say there are none (#4137).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");

  async function toggleEnabled(r: SystemEventRule) {
    setErr(null);
    try {
      await updateSystemEventRule(r, { enabled: !r.enabled });
      await refresh();
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function remove(r: SystemEventRule) {
    if (!(await confirmDelete({ kind: "system event rule", name: r.name, consequence: "What it holds ends first: its firings, each with its clear event, and its open alarms. Its bindings go with it." }))) return;
    setErr(null);
    try {
      await deleteSystemEventRule(r);
      blades.close();
      await refresh();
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
      return r && !r.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(systemEventRuleRowId(r)) } : undefined;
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
            <p class="text-sm text-faint">System event rule not found.</p>
          </Show>
        </Show>
      }
    >
      {(r) => (
        <div class="flex flex-col gap-5" data-testid="system-event-rule-blade">
          <ErrorLine message={err()} />
          <Show when={r().criteria_error}>
            {(e) => (
              <div role="alert" data-testid="system-rule-criteria-error" class="alert alert-error alert-soft text-sm">
                <span>
                  The criteria do not compile ({e().field === "clear_criteria" ? "clear criteria" : "fire criteria"}{e().line ? `, line ${e().line}, column ${e().column}` : ""}):{" "}
                  <span class="font-data">{e().message}</span>. The rule evaluates nothing until they are rewritten.
                </span>
              </div>
            )}
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} oneLine />} />
            <KVStacked label="Origin" value={<span class="inline-flex items-center gap-1.5">{originBadge(r().official)}<Show when={r().official}><InfoTip label="official rules" text={SYSTEM_RULE_HINTS.official} /></Show></span>} />
            <KVStacked label="Status" value={statusCell(r())} />
            <KVStacked label="Severity" value={<span class="inline-flex items-center gap-1.5"><RuleSeverity severity={r().severity} /><InfoTip label="severity" text={SYSTEM_RULE_HINTS.severity} /></span>} />
            <KVStacked label="Fires after" value={<span class="font-data text-[12px]">{r().fire_sustain === "0s" ? "at once" : r().fire_sustain}</span>} />
            <KVStacked label="Clears after" value={<span class="font-data text-[12px]">{r().clear_sustain === "0s" ? "at once" : r().clear_sustain}</span>} />
            <KVStacked label="Slots" value={<span data-testid="system-rule-slots" class={["text-[12px]", { "font-data": (r().slots ?? []).length > 0 }]}>{(r().slots ?? []).join(", ") || "the whole system"}</span>} />
            <KVStacked label="Version" value={<span class="inline-flex items-center gap-1.5"><span class="tabular-nums" data-testid="system-rule-version">{r().version}</span><InfoTip label="version" text={SYSTEM_RULE_HINTS.version} /></span>} />
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>

          <section class="flex flex-col gap-2">
            <Eyebrow label="Criteria" hint={SYSTEM_RULE_HINTS.criteria} />
            <ExpressionNotes testid="system-rule-criteria-warnings" notes={r().criteria_warnings} where={criteriaWhere} />
            <div class="grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1 text-sm">
              <span class="text-[12px] text-faint">Fires when</span>
              <code data-testid="system-rule-fire" class="break-all font-data text-[12px] text-base-content/80">{r().fire_criteria.expr}</code>
              <span class="text-[12px] text-faint">Clears when</span>
              <Show when={r().clear_criteria?.expr} fallback={<span class="text-[12px] text-faint">the opposite of fires when</span>}>
                {(c) => <code class="break-all font-data text-[12px] text-base-content/80">{c()}</code>}
              </Show>
            </div>
          </section>

          <Show when={(r().explains ?? []).length > 0}>
            <section class="flex flex-col gap-2">
              <Eyebrow label="Explains" hint={SYSTEM_RULE_HINTS.explains} />
              <span class="flex flex-wrap gap-1.5">
                <For each={r().explains}>{(x) => <a href={withBase(systemEventRuleHref(x))} class="badge badge-outline badge-sm font-data">{x}</a>}</For>
              </span>
            </section>
          </Show>

          <section class="flex flex-col gap-2" aria-label="Events it writes">
            <Eyebrow label="Writes" hint={SYSTEM_RULE_HINTS.events} />
            <div class="grid grid-cols-[auto_1fr] items-baseline gap-x-3 gap-y-1 text-sm">
              <span class="text-[12px] text-faint">Starts</span>
              <span data-testid="system-rule-fire-type"><CatalogRef kind="event_type" name={r().fire_event_type} /></span>
              <span class="text-[12px] text-faint">Ends</span>
              <span data-testid="system-rule-clear-type">
                {r().clear_event_type ? <CatalogRef kind="event_type" name={r().clear_event_type} /> : <span class="text-faint">no clear event</span>}
              </span>
            </div>
          </section>

          <RuleBindings kind="system-event" rule={{ namespace: r().namespace, name: r().name }} label={entityLabel(r())} />

          <Show when={state.error && !state.data}>
            <LoadFailed what="what this rule is doing" error={state.error} retrying={state.isFetching} onRetry={() => state.refetch()} />
          </Show>
          <section class="flex flex-col gap-2" aria-label="Firing">
            <Eyebrow label={`Firing${state.data && counted() ? ` (${state.data.firings.length})` : ""}`} hint={SYSTEM_RULE_HINTS.firings} />
            <Show when={state.data} fallback={<Show when={!state.error}><span class="text-[12px] text-faint">Loading…</span></Show>}>
              <SystemStateList
                items={state.data!.firings}
                empty={counted() ? "Not firing anywhere." : "Nothing you can see is firing."}
                trailing={(k) => <Tooltip as="span" tabIndex={0} class="w-20 text-right text-[11px] text-faint" content={fmtTime(k.since)}>since {rel(k.since)}</Tooltip>}
              />
            </Show>
          </section>

          <section class="flex flex-col gap-2" aria-label="Open alarms">
            <Eyebrow
              label={`Open alarms${state.data && counted() ? ` (${state.data.open.length})` : ""}`}
              hint={SYSTEM_RULE_HINTS.open}
              right={<a href={withBase(alarmsForRuleHref(r().name))} class="link text-[11px] text-muted hover:text-base-content">See them on the alarms page</a>}
            />
            <Show when={state.data} fallback={<Show when={!state.error}><span class="text-[12px] text-faint">Loading…</span></Show>}>
              <SystemStateList
                items={state.data!.open}
                empty={counted() ? "No open alarms." : "No open alarms you can see."}
                trailing={(a) => (
                  <>
                    <SeverityBadge name={a.severity} size="xs" />
                    <Tooltip as="span" tabIndex={0} class="w-16 text-right text-[11px] text-faint" content={fmtTime(a.raised_at)}>{rel(a.raised_at)}</Tooltip>
                  </>
                )}
              />
            </Show>
          </section>

          <section class="flex flex-col gap-2" aria-label="Pending streaks">
            <Eyebrow label={`Waiting out a sustain${state.data && counted() ? ` (${state.data.pending.length})` : ""}`} hint={SYSTEM_RULE_HINTS.pending} />
            <Show when={state.data}>
              <SystemStateList
                items={state.data!.pending}
                empty={counted() ? "No streak pending." : "No streak pending you can see."}
                trailing={(x) => (
                  <>
                    <span class={`badge badge-sm ${x.pending === "fire" ? "badge-soft badge-warning" : "badge-soft badge-success"}`}>
                      {x.pending === "fire" ? "to fire" : "to clear"}
                    </span>
                    <Tooltip as="span" tabIndex={0} class="w-24 text-right text-[11px] text-faint" content={`since ${fmtTime(x.since)}`}>held {rel(x.since).replace(/ ago$/, "")}</Tooltip>
                  </>
                )}
              />
            </Show>
          </section>

          <RulePreview
            tier="system"
            hint={SYSTEM_RULE_HINTS.preview}
            ready={!bound.isPending}
            resetOn={() => [catalogAddress(r()), evaluatedAs(r()), bound.data?.bindings]}
            stands={() => [catalogAddress(r()), [evaluatedAs(r()), bound.data?.bindings]]}
            placeholder="Where it is bound, or pick a standard or system…"
            run={async (at) => {
              const answer = fromSystemEventPreview(await previewSystemEventRule(r(), asSystemPoint(at)), { atPoint: !!at, all: counted() });
              // It is the server's rule that was asked, so the page must be
              // showing that one (#4459).
              const now = (await listSystemEventRules()).find((x) => x.id === r().id);
              if (now && evaluatedAs(now) !== evaluatedAs(r())) {
                await revalidated(SYSTEM_EVENT_RULES_KEY);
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

// The cap on a live list in the blade, as on a component rule's: the first
// few rows, then a count of the rest.
const STATE_ROWS = 8;

// One system can hold several of a rule's entries, one for each slot or fill, so
// an entry is known by its system and what it names there.
const memberKey = (m: SystemRuleFiring["members"][number]): string => `${m.slot}:${m.component_id ?? m.system_id ?? ""}`;
const stateKey = (it: Pick<SystemRuleFiring, "system_id" | "members">): string => [it.system_id, ...it.members.map(memberKey)].join("|");

// SystemStateList renders one of a rule's live lists, the system rule's form
// of the component blade's: each row names its system, linked, and under it
// the slots the rule reads with the member filling each, linked. A slot with no
// member to name stands alone, and a member the caller may not read is counted rather than named.
function SystemStateList<T extends Pick<SystemRuleFiring, "system" | "system_id" | "members" | "members_hidden">>(p: {
  items: T[];
  empty: string;
  trailing: (item: T) => JSX.Element;
}): JSX.Element {
  const me = useMe();
  // The rows the reader may read, so the rest is numbered only for one who
  // may read them all (#4100).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const shown = () => p.items.slice(0, STATE_ROWS);
  return (
    <Show when={p.items.length > 0} fallback={<span class="text-[12px] text-faint">{p.empty}</span>}>
      <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
        <For each={shown()} keyed={stateKey}>
          {(it) => (
            <li class="flex flex-col gap-1.5 px-3 py-2 text-sm">
              <span class="flex items-center gap-2">
                <span class="flex min-w-0 flex-col">
                  <a href={withBase(`/systems/${it().system_id}`)} class="truncate font-medium hover:underline">{it().system}</a>
                  <span class="truncate text-[11px] text-faint">
                    <For each={it().members} keyed={memberKey}>
                      {(m, i) => (
                        <>
                          {i() > 0 ? ", " : ""}
                          <span class="font-data">{m().slot}</span>
                          <Show when={m().component_id || m().system_id}>
                            {" "}
                            <a href={withBase(m().system_id ? `/systems/${m().system_id}` : `/components/${m().component_id}`)} class="hover:underline">{m().system ?? m().component}</a>
                          </Show>
                        </>
                      )}
                    </For>
                    <Show when={it().members_hidden > 0}>
                      {it().members.length > 0 ? "; " : ""}
                      {hiddenWords(it().members_hidden, "member")}
                    </Show>
                  </span>
                </span>
                <span class="ml-auto flex flex-none items-center gap-2">{p.trailing(it())}</span>
              </span>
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

const asSystemPoint = (at: PreviewPoint | null): SystemPreviewPoint | null => (at ? { kind: at.kind as SystemPreviewPoint["kind"], ref: at.ref } : null);

// SystemEventRuleForm writes a rule, on the component rule form's model: a
// create names it and writes it bound nowhere (a binding on its blade says
// where it evaluates); an edit sends only the fields changed, so every
// standard and system it is bound to reads them, and may rename it, the
// PATCH first and the :rename last, so a refused rename (a taken name)
// leaves the rest saved and says why.
export function SystemEventRuleForm(p: { mode: "create" | "edit"; rule?: SystemEventRule; onSaved: (r: SystemEventRule) => void | Promise<void> }): JSX.Element {
  const refresh = useRefresh();
  const eventTypes = useRead(eventTypesQuery);
  const others = useRead(systemEventRulesQuery);
  // What a preview reaches is only what the reader may read (#4137).
  const me = useMe();
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const fieldsOf = (r?: SystemEventRule) => ({
    name: r?.name ?? "",
    ...draftOf(r),
    fireType: r?.fire_event_type ?? "rule-fired",
    clearType: r ? (r.clear_event_type ?? "") : "rule-cleared",
    // Their order means nothing, so they are held sorted.
    explains: [...(r?.explains ?? [])].sort(),
  });
  type Fields = ReturnType<typeof fieldsOf>;
  // The draft's own units, and the fields this form adds to it.
  const UNITS: Units<Fields> = [...(DRAFT_UNITS as Units<Fields>), { keys: ["name"], sent: (f) => f.name.trim() }];
  const first = untrack(() => fieldsOf(p.rule));
  const [name, setName] = createSignal(first.name);
  const [draft, setDraft] = createSignal<RuleDraft>(draftOf(untrack(() => p.rule)));
  const [fireType, setFireType] = createSignal(first.fireType);
  const [clearType, setClearType] = createSignal(first.clearType);
  const [explains, setExplains] = createSignal<string[]>(first.explains);
  const held = (): Fields => ({ name: name(), ...draft(), fireType: fireType(), clearType: clearType(), explains: explains() });
  const form = followServer({
    row: () => p.rule,
    fieldsOf,
    units: () => UNITS,
    draft: held,
    load: ({ name, fireType, clearType, explains, ...rule }) => {
      setName(name);
      setDraft(rule);
      setFireType(fireType);
      setClearType(clearType);
      setExplains(explains);
    },
  });
  const notStored = () => !!form.base && unsavedIn(form.base, held(), UNITS);
  useDrawerDraft().holds(notStored);
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const nameErr = () => (name().trim() !== form.base?.name ? entityNameError(name().trim()) : undefined);
  // The rules this one may explain: every other system event rule.
  // The ones it explains lead, so what is chosen shows without a scroll.
  const chosenAtOpen = new Set(p.rule?.explains ?? []);
  const explainable = createMemo(() => (others.data ?? []).filter((r) => r.name !== p.rule?.name)
    .sort((a, b) => Number(chosenAtOpen.has(b.name)) - Number(chosenAtOpen.has(a.name)) || entityLabel(a).localeCompare(entityLabel(b))));
  const toggleExplains = (n: string, on: boolean) => setExplains(on ? [...explains().filter((x) => x !== n), n].sort() : explains().filter((x) => x !== n));

  const saves = createFormSave();
  const gone = whenGone();
  // The last save went through, but more was typed while it ran (#4404).
  const [late, setLate] = createSignal(false);
  useFormActions().bind({
    tell: saves.tell,
    note: () => (late() && notStored() ? SAVED_REST : undefined),
    submitLabel: p.mode === "create" ? "Create rule" : "Save rule",
    submitIcon: p.mode === "create" ? Plus : Save,
    submit: () => void submit(),
    busy,
  });

  async function submit() {
    // The fields as this save took them; what is typed from here on is not in it.
    const sent = held();
    const written = specOf(sent);
    const to = name().trim();
    if (!to || nameErr()) return setErr(nameErr() ?? "A rule needs a name.");
    if (typeof written === "string") return setErr(written);
    const spec = { ...written, fire_event_type: sent.fireType, clear_event_type: sent.clearType, explains: sent.explains };
    setBusy(true);
    setErr(null);
    setLate(false);
    try {
      if (p.mode === "create") {
        const saved = await createSystemEventRule(to, spec);
        await refresh();
        if (typedSince(sent, sent, held(), UNITS)) tellCreatedBeforeTyping(saved.name);
        await p.onSaved(saved);
        return;
      }
      const base = form.base!;
      const changed: Partial<typeof spec> = changedSpec(base, sent, written);
      const differs = new Set(changedKeys(base, sent, UNITS));
      if (differs.has("fireType")) changed.fire_event_type = spec.fire_event_type;
      if (differs.has("clearType")) changed.clear_event_type = spec.clear_event_type;
      if (differs.has("explains")) changed.explains = spec.explains;
      const inPatch = [...differs].filter((k) => k !== "name");
      // The writes go to the rule's name as it is now: someone else may have
      // renamed it.
      let saved = p.rule!;
      // A rename alone, or nothing at all, sends no PATCH.
      await saves.run(async (step) => {
        if (hasChanges(changed)) {
          saved = await step(updateSystemEventRule(saved, changed));
          form.landed(sent, inPatch);
        }
        if (to !== base.name) {
          saved = await step(renameSystemEventRule(saved, to));
          form.landed(sent, ["name"]);
        }
      });
      await refresh();
      // More was typed: the drawer stays, with it unsaved (#4404).
      if (!gone() && notStored()) return setLate(true);
      await p.onSaved(saved);
    } catch (e) {
      setErr(describeError(e));
      // A PATCH that landed before a refused rename is saved: show it.
      if (p.mode === "edit") await revalidated(SYSTEM_EVENT_RULES_KEY);
    } finally {
      setBusy(false);
    }
  }

  const set = (k: keyof RuleDraft) => (e: { currentTarget: { value: string } }) => setDraft({ ...draft(), [k]: e.currentTarget.value });
  return (
    <form class="flex flex-col gap-3" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <FieldRow bind="name" info={p.mode === "create" ? SYSTEM_RULE_HINTS.unbound : SYSTEM_RULE_HINTS.name} hint={(name() && nameErr()) || undefined}>
        <input class="input input-bordered w-full font-data" placeholder="no-picture-main-display" value={name()} onInput={(e) => setName(e.currentTarget.value)} />
      </FieldRow>
      <FieldRow bind="label">
        <input class="input input-bordered w-full" placeholder="No picture on the display" value={draft().label} onInput={set("label")} />
      </FieldRow>
      <FieldRow label={RULE_FIELD_LABELS.fireCriteria} info={SYSTEM_RULE_HINTS.criteria}>
        <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={3} placeholder={'slot.display["power-state"] == "on"'} value={draft().fire} onInput={set("fire")} />
      </FieldRow>
      {/* The component rule form's order: each criteria, then how long it must hold. */}
      <FieldRow label={RULE_FIELD_LABELS.fireSustain} info={SYSTEM_RULE_HINTS.sustain}>
        <input class="input input-bordered w-full font-data" placeholder="30s" value={draft().fireSustain} onInput={set("fireSustain")} />
      </FieldRow>
      <FieldRow label={RULE_FIELD_LABELS.clearCriteria} hint="Empty clears when fire no longer holds.">
        <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} value={draft().clear} onInput={set("clear")} />
      </FieldRow>
      <FieldRow label={RULE_FIELD_LABELS.clearSustain} info={SYSTEM_RULE_HINTS.sustain}>
        <input class="input input-bordered w-full font-data" placeholder="0s" value={draft().clearSustain} onInput={set("clearSustain")} />
      </FieldRow>
      <FieldRow label={RULE_FIELD_LABELS.severity} info={SYSTEM_RULE_HINTS.severity}>
        <select class="select select-bordered w-full" value={draft().severity} onChange={set("severity")}>
          <SeverityOptions selected={draft().severity} />
        </select>
      </FieldRow>
      <FieldRow label="Fire event type" info={SYSTEM_RULE_HINTS.events}>
        <select
          ref={bindSelectValue(fireType, () => eventTypes.data)}
          class="select select-bordered w-full font-data"
          onChange={(e) => setFireType(e.currentTarget.value)}
        >
          <For each={eventTypes.data ?? []} keyed={(t) => t.name}>{(t) => <option value={t().name}>{t().name}</option>}</For>
        </select>
      </FieldRow>
      <FieldRow label="Clear event type" info={SYSTEM_RULE_HINTS.events}>
        <select
          ref={bindSelectValue(clearType, () => eventTypes.data)}
          class="select select-bordered w-full font-data"
          onChange={(e) => setClearType(e.currentTarget.value)}
        >
          <For each={eventTypes.data ?? []} keyed={(t) => t.name}>{(t) => <option value={t().name}>{t().name}</option>}</For>
          <option value="">No clear event</option>
        </select>
      </FieldRow>
      <Show when={explainable().length > 0}>
        <fieldset class="flex flex-col gap-1.5">
          <legend class="mb-1 inline-flex items-center gap-1.5 text-[12px] text-muted">
            Explains <InfoTip label="explains" text={SYSTEM_RULE_HINTS.explains} />
          </legend>
          <div class="flex max-h-40 flex-col gap-1 overflow-y-auto rounded-box border border-base-300 px-3 py-2">
            <For each={explainable()} keyed={(o) => o.name}>
              {(o) => (
                <label class="flex min-w-0 cursor-pointer items-center gap-2 text-sm">
                  <input
                    type="checkbox"
                    class="checkbox checkbox-xs"
                    aria-label={entityLabel(o())}
                    checked={explains().includes(o().name)}
                    onChange={(e) => toggleExplains(o().name, e.currentTarget.checked)}
                  />
                  <span class="min-w-0 flex-1 truncate">{entityLabel(o())}</span>
                </label>
              )}
            </For>
          </div>
        </fieldset>
      </Show>
      <FieldRow label="Message" hint="Empty uses the label.">
        <input class="input input-bordered w-full" value={draft().message} onInput={set("message")} />
      </FieldRow>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={draft().description} onInput={set("description")} />
      </FieldRow>
      <ErrorLine message={err()} />
      <RulePreview
        tier="system"
        hint={SYSTEM_RULE_HINTS.previewDraft}
        ready={!!draft().fire.trim()}
        resetOn={() => [p.rule && evaluatedAs(p.rule), draft().fire, draft().clear]}
        stands={() => (p.rule ? [p.rule.id ?? "", evaluatedAs(p.rule)] : undefined)}
        placeholder={p.rule ? "Where it is bound, or pick a standard or system…" : "Pick a standard or system…"}
        run={async (at) => {
          // Read again first: a save writes over what the server has now, which
          // the page may not have read yet. A read that fails shows no preview.
          const id = p.rule?.id;
          const now = id ? (await listSystemEventRules()).find((r) => r.id === id) : undefined;
          if (id && !now) throw { detail: "This rule was deleted." };
          const answer = fromSystemEventPreview(
            await previewSystemEventRule(now, asSystemPoint(at), { fire: draft().fire, clear: draft().clear }, form.base),
            { atPoint: !!at, all: counted() },
          );
          // The answer is about the rule as it was just read; the page must be
          // showing that one (#4459).
          if (now && p.rule && evaluatedAs(now) !== evaluatedAs(p.rule)) {
            await revalidated(SYSTEM_EVENT_RULES_KEY);
            throw RULE_MOVED;
          }
          return answer;
        }}
      />
    </form>
  );
}

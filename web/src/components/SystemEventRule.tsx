import { For, Show, createSignal, useContext, type JSX } from "solid-js";
import { A } from "@solidjs/router";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import BladeTitle from "./BladeTitle";
import FieldRow from "./FieldRow";
import KVStacked from "./KVStacked";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import CatalogKey from "./CatalogKey";
import SeverityBadge from "./SeverityBadge";
import RuleBindings, { invalidateRuleReads } from "./RuleBindings";
import { Pencil, Plus, Save, Trash } from "./icons";
import { ErrorLine, draftOf, specOf, type RuleDraft } from "./SystemEventRuleDraft";
import { useSeverity } from "../lib/severity";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { useMe, canFleet, fleetView } from "../lib/auth";
import { OFFICIAL_LOCK, catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import { RulesUiContext } from "../lib/rules_ui";
import RulePreview, { type PreviewPoint } from "./RulePreview";
import { fromSystemEventPreview } from "../lib/rule_preview";
import { confirmDelete } from "../lib/confirm";
import { entityNameError } from "../lib/names";
import { changedFields } from "../lib/standard_rules";
import { SYSTEM_HEALTH_PREFIX } from "../lib/health";
import { FLEET_ALARMS_PREFIX } from "../lib/alarms";
import {
  SYSTEM_EVENT_RULES_KEY,
  createSystemEventRule,
  deleteSystemEventRule,
  listSystemEventRules,
  systemAddressOf,
  previewSystemEventRule,
  systemEventRuleHref,
  systemEventRuleRowId,
  updateSystemEventRule,
  type SystemEventRule,
  type SystemPreviewPoint,
} from "../lib/system_event_rules";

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
  page: "A system event rule evaluates a system's slots together: it reads what the members filling them report and, on every system it is bound to, writes its events on the system and, with a severity, opens the system's alarm, naming the slots and members it evaluated.",
  criteria: "Criteria read a slot's member by its exact key name, slot.display[\"power-state\"], one instance of it, slot.core[\"selected-source\"][\"out1\"], and the slot's declarations, slot.display.expected_input. A rule whose slot is empty, or whose member has not reported a key it reads, neither fires nor clears.",
  sustain: "How long the criteria must hold before the rule fires (or clears); one contrary reading starts the wait over. 0s acts at once.",
  severity: "The level the system's alarm opens at while the rule is fired. Events only writes its events and opens no alarm.",
  official: "Shipped with Omniglass and updated with it: read-only here. Override it where it is bound instead.",
  previewDraft: "Evaluates this draft as the systems read now, writing nothing: at the standard or system you pick, else, for a saved rule, on the systems its bindings reach. For each way its slots are filled it shows what each member reports and whether the draft would fire, clear or hold.",
  preview: "Evaluates the rule as the systems read now, writing nothing: at the standard or system you pick, else on the systems its bindings reach. For each way its slots are filled it shows what each member reports and whether the rule would fire, clear or hold.",
  unbound: "A new rule is bound nowhere, so it evaluates nothing until a binding on its blade puts it on a standard or a system. An edit applies wherever the rule is bound.",
  explains: "Rules whose alarms this rule's alarm explains on a slot and member both name: their alarms become its consequences, their notifications held while they are.",
} as const;

export function originBadge(official: boolean): JSX.Element {
  return official ? <span class="badge badge-ghost badge-sm">official</span> : <span class="badge badge-outline badge-sm">custom</span>;
}

export function systemSeverityCell(r: SystemEventRule): JSX.Element {
  return (
    <Show when={r.severity} fallback={<span class="text-[12px] text-faint">events only</span>}>
      {(s) => <SeverityBadge name={s()} size="xs" />}
    </Show>
  );
}

export function statusCell(r: SystemEventRule): JSX.Element {
  return r.enabled ? <span class="badge badge-healthy badge-sm">enabled</span> : <span class="badge badge-ghost badge-sm">disabled</span>;
}

// useRuleLookup reads one rule by its row address, system:<namespace>/<name>
// or a uuid, and whether the list has loaded.
function useRuleLookup(ref: string): { row: () => SystemEventRule | undefined; loaded: () => boolean } {
  const rules = useQuery(() => ({ queryKey: SYSTEM_EVENT_RULES_KEY, queryFn: listSystemEventRules }));
  return { row: () => findCatalogRow(rules.data, systemAddressOf(ref)), loaded: () => rules.isSuccess };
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
  const qc = useQueryClient();
  return () => Promise.all([
    qc.invalidateQueries({ queryKey: SYSTEM_EVENT_RULES_KEY }),
    invalidateRuleReads(qc),
    qc.invalidateQueries({ queryKey: [...SYSTEM_HEALTH_PREFIX] }),
    qc.invalidateQueries({ queryKey: [...FLEET_ALARMS_PREFIX] }),
  ]);
}

function RuleBladeBody(p: { address: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const ui = useContext(RulesUiContext);
  const refresh = useRefresh();
  const lookup = useRuleLookup(p.address);
  const row = lookup.row;
  const [err, setErr] = createSignal<string | null>(null);
  const canUpdate = () => canFleet(me.data, "rule", "update");
  const canDelete = () => canFleet(me.data, "rule", "delete");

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

  edit.bind({
    primary: () => {
      const r = row();
      return r && !r.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(systemEventRuleRowId(r)) } : undefined;
    },
    destructive: () => {
      const r = row();
      if (!r || r.official || !canUpdate()) return undefined;
      return r.enabled ? { label: "Disable", tone: "warn", onClick: () => void toggleEnabled(r) } : { label: "Enable", tone: "ok", onClick: () => void toggleEnabled(r) };
    },
    secondary: () => {
      const r = row();
      if (!r || r.official || !canDelete()) return [];
      return [{ label: "Delete", icon: <Trash size={15} />, tone: "danger", onClick: () => void remove(r) }];
    },
    locked: () => {
      const r = row();
      if (!r) return null;
      if (r.official) return OFFICIAL_LOCK;
      return canUpdate() ? null : catalogLock(r, fleetView(me.data), "rule");
    },
  });

  return (
    <Show
      when={row()}
      fallback={
        <Show when={lookup.loaded()} fallback={<p class="text-sm text-faint">Loading…</p>}>
          <p class="text-sm text-faint">System event rule not found.</p>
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
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="Origin" value={<span class="inline-flex items-center gap-1.5">{originBadge(r().official)}<Show when={r().official}><InfoTip label="official rules" text={SYSTEM_RULE_HINTS.official} /></Show></span>} />
            <KVStacked label="Status" value={statusCell(r())} />
            <KVStacked label="Severity" value={<span class="inline-flex items-center gap-1.5">{systemSeverityCell(r())}<InfoTip label="severity" text={SYSTEM_RULE_HINTS.severity} /></span>} />
            <KVStacked label="Fires after" value={<span class="font-data text-[12px]">{r().fire_sustain === "0s" ? "at once" : r().fire_sustain}</span>} />
            <KVStacked label="Clears after" value={<span class="font-data text-[12px]">{r().clear_sustain === "0s" ? "at once" : r().clear_sustain}</span>} />
            <KVStacked label="Writes" value={<span class="font-data text-[12px]">{r().fire_event_type}{r().clear_event_type ? `, ${r().clear_event_type}` : ""}</span>} />
            <KVStacked label="Slots" value={<span class="font-data text-[12px]">{(r().slots ?? []).join(", ") || "none"}</span>} />
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>

          <section class="flex flex-col gap-2">
            <Eyebrow label="Criteria" hint={SYSTEM_RULE_HINTS.criteria} />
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
                <For each={r().explains}>{(x) => <A href={systemEventRuleHref(x)} class="badge badge-outline badge-sm font-data">{x}</A>}</For>
              </span>
            </section>
          </Show>

          <RuleBindings kind="system-event" rule={{ namespace: r().namespace, name: r().name }} label={entityLabel(r())} />

          <RulePreview
            tier="system"
            hint={SYSTEM_RULE_HINTS.preview}
            resetOn={() => catalogAddress(r())}
            placeholder="Where it is bound, or pick a standard or system…"
            run={async (at) => fromSystemEventPreview(await previewSystemEventRule(r().name, asSystemPoint(at)), { atPoint: !!at })}
          />
        </div>
      )}
    </Show>
  );
}

const asSystemPoint = (at: PreviewPoint | null): SystemPreviewPoint | null => (at ? { kind: at.kind as SystemPreviewPoint["kind"], ref: at.ref } : null);

// SystemEventRuleForm writes a rule: a create names it and writes it bound
// nowhere (a binding on its blade says where it evaluates); an edit sends only
// the fields changed, so every standard and system it is bound to reads them.
export function SystemEventRuleForm(p: { mode: "create" | "edit"; rule?: SystemEventRule; onSaved: (r: SystemEventRule) => void | Promise<void> }): JSX.Element {
  const refresh = useRefresh();
  const [name, setName] = createSignal(p.rule?.name ?? "");
  const [draft, setDraft] = createSignal<RuleDraft>(draftOf(p.rule));
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const nameErr = () => (p.mode === "create" ? entityNameError(name().trim()) : undefined);

  useFormActions().bind({
    submitLabel: p.mode === "create" ? "Create rule" : "Save rule",
    submitIcon: p.mode === "create" ? Plus : Save,
    submit: () => void submit(),
    busy,
  });

  async function submit() {
    const spec = specOf(draft());
    if (p.mode === "create" && (!name().trim() || nameErr())) return setErr(nameErr() ?? "A rule needs a name.");
    if (typeof spec === "string") return setErr(spec);
    setBusy(true);
    setErr(null);
    try {
      const saved = p.mode === "create"
        ? await createSystemEventRule(name().trim(), spec)
        : await updateSystemEventRule(p.rule!, changedFields(spec, p.rule!));
      await refresh();
      await p.onSaved(saved);
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const scale = useSeverity();
  const set = (k: keyof RuleDraft) => (e: { currentTarget: { value: string } }) => setDraft({ ...draft(), [k]: e.currentTarget.value });
  return (
    <form class="flex flex-col gap-3" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={p.mode === "create"}>
        <FieldRow bind="name" info={SYSTEM_RULE_HINTS.unbound} hint={(name() && nameErr()) || undefined}>
          <input class="input input-bordered w-full font-data" placeholder="no-picture-main-display" value={name()} onInput={(e) => setName(e.currentTarget.value)} />
        </FieldRow>
      </Show>
      <FieldRow bind="label">
        <input class="input input-bordered w-full" placeholder="No picture on the display" value={draft().label} onInput={set("label")} />
      </FieldRow>
      <FieldRow label="Fires when" info={SYSTEM_RULE_HINTS.criteria}>
        <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={3} placeholder={'slot.display["power-state"] == "on"'} value={draft().fire} onInput={set("fire")} />
      </FieldRow>
      <FieldRow label="Clears when" hint="Empty clears when fire no longer holds.">
        <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} value={draft().clear} onInput={set("clear")} />
      </FieldRow>
      <div class="grid grid-cols-2 gap-3">
        <FieldRow label="Fire after" info={SYSTEM_RULE_HINTS.sustain}>
          <input class="input input-bordered w-full font-data" placeholder="30s" value={draft().fireSustain} onInput={set("fireSustain")} />
        </FieldRow>
        <FieldRow label="Clear after">
          <input class="input input-bordered w-full font-data" placeholder="0s" value={draft().clearSustain} onInput={set("clearSustain")} />
        </FieldRow>
      </div>
      <FieldRow label="Severity" info={SYSTEM_RULE_HINTS.severity}>
        <select class="select select-bordered w-full" value={draft().severity} onChange={set("severity")}>
          <option value="" selected={!draft().severity}>Events only (no alarm)</option>
          <For each={scale().levels}>{(l) => <option value={l.name} selected={l.name === draft().severity}>{entityLabel(l)}</option>}</For>
        </select>
      </FieldRow>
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
        resetOn={() => `${draft().fire}\u0000${draft().clear}`}
        placeholder={p.rule ? "Where it is bound, or pick a standard or system…" : "Pick a standard or system…"}
        run={async (at) => fromSystemEventPreview(
          await previewSystemEventRule(p.rule?.name, asSystemPoint(at), { fire: draft().fire, clear: draft().clear }),
          { atPoint: !!at },
        )}
      />
    </form>
  );
}

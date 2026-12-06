import { For, Show, createContext, createMemo, createSignal, useContext, type JSX } from "solid-js";
import { A } from "@solidjs/router";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import Button from "../components/Button";
import CatalogKey from "../components/CatalogKey";
import SeverityBadge from "../components/SeverityBadge";
import RuleBindings, { invalidateRuleReads } from "../components/RuleBindings";
import Picker, { type PickerOption } from "../components/ui/Picker";
import Tooltip from "../components/ui/Tooltip";
import { identityColumn } from "../components/IdentityCell";
import { Pencil, Plus, Save, Trash, X } from "../components/icons";
import { ErrorLine, draftOf, specOf, type RuleDraft } from "../components/SystemEventRuleDraft";
import { useSeverity } from "../lib/severity";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { useMe, canFleet, fleetView } from "../lib/auth";
import { OFFICIAL_LOCK, catalogLock } from "../lib/catalog";
import { describeError } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import { confirmDelete } from "../lib/confirm";
import { entityNameError } from "../lib/names";
import { changedFields, fillOutcome, readingWords } from "../lib/standard_rules";
import { STANDARDS_KEY, listStandards } from "../lib/standards";
import { SYSTEMS_KEY, listSystems } from "../lib/systems";
import { SYSTEM_HEALTH_PREFIX } from "../lib/health";
import { FLEET_ALARMS_PREFIX } from "../lib/alarms";
import {
  SYSTEM_EVENT_RULES_KEY,
  createSystemEventRule,
  deleteSystemEventRule,
  listSystemEventRules,
  previewSystemEventRule,
  readsSummary,
  systemEventRuleHref,
  updateSystemEventRule,
  type SystemEventRule,
  type SystemPreviewPoint,
} from "../lib/system_event_rules";

// The System event rules page (#3329): the catalog of evaluations over a
// standard's slots together, a page of its own as the component event rules
// and both calc tiers have. A rule reads the members filling the slots it
// names (slot.display["power-state"]) and, where a binding puts it (a standard,
// every system built to it, or one system), writes its events on the system
// and, with a severity, opens the system's alarm. The list reads like a
// catalog; a rule's blade states its criteria, its bindings (RuleBindings, the
// same panel every rule kind's blade carries) and a preview at a point or at
// its bindings, writing nothing. Writing a rule takes rule:* on an all-scope
// grant; an official rule is read-only, overridden per binding.

const HINTS = {
  page: "A system event rule evaluates a system's slots together: it reads what the members filling them report and, on every system it is bound to, writes its events on the system and, with a severity, opens the system's alarm, naming the slots and members it evaluated.",
  criteria: "Criteria read a slot's member by its exact key name, slot.display[\"power-state\"], one instance of it, slot.core[\"selected-source\"][\"out1\"], and the slot's declarations, slot.display.expected_input. A rule whose slot is empty, or whose member has not reported a key it reads, neither fires nor clears.",
  sustain: "How long the criteria must hold before the rule fires (or clears); one contrary reading starts the wait over. 0s acts at once.",
  severity: "The level the system's alarm opens at while the rule is fired. Events only writes its events and opens no alarm.",
  official: "Shipped with Omniglass and updated with it: read-only here. Override it where it is bound instead.",
  preview: "Evaluates the rule as the systems read now, writing nothing: at the standard or system you pick, else on the systems its bindings reach. For each way its slots are filled it shows what each member reports and whether the rule would fire, clear or hold.",
  unbound: "A new rule is bound nowhere, so it evaluates nothing until a binding on its blade puts it on a standard or a system. An edit applies wherever the rule is bound.",
  explains: "Rules whose alarms this rule's alarm explains on a slot and member both name: their alarms become its consequences, their notifications held while they are.",
} as const;

function originBadge(official: boolean): JSX.Element {
  return official ? <span class="badge badge-ghost badge-sm">official</span> : <span class="badge badge-outline badge-sm">custom</span>;
}

function severityCell(r: SystemEventRule): JSX.Element {
  return (
    <Show when={r.severity} fallback={<span class="text-[12px] text-faint">events only</span>}>
      {(s) => <SeverityBadge name={s()} size="xs" />}
    </Show>
  );
}

function statusCell(r: SystemEventRule): JSX.Element {
  return r.enabled ? <span class="badge badge-healthy badge-sm">enabled</span> : <span class="badge badge-ghost badge-sm">disabled</span>;
}

type PageUi = { openEdit: (address: string) => void };
const PageUiContext = createContext<PageUi>();

export default function SystemEventRules(): JSX.Element {
  const me = useMe();
  const qc = useQueryClient();
  const rules = useQuery(() => ({ queryKey: SYSTEM_EVENT_RULES_KEY, queryFn: listSystemEventRules }));
  const rows = () => (rules.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const canCreate = () => canFleet(me.data, "rule", "create");
  const blades = createBladeController();
  const [editing, setEditing] = createSignal<string | null>(null);
  const editRow = () => findCatalogRow(rules.data, editing() ?? "");
  const backToBlade = (address: string) => {
    setEditing(null);
    blades.push({ kind: "system-event-rule", id: address });
  };

  const columns: FlatColumn<SystemEventRule>[] = [
    identityColumn<SystemEventRule>(),
    // The slots it reads, the keys on each a hover away: a fleet's reads run
    // long, and the slots are what a standard must declare.
    {
      key: "reads", label: "Slots", width: "180px", sortVal: (r) => (r.slots ?? []).join(","),
      cell: (r) => (
        <Tooltip as="span" tabIndex={0} class="block max-w-[11rem] truncate font-data text-[12px]" content={readsSummary(r) || "no slot"}>
          {(r.slots ?? []).join(", ") || "no slot"}
        </Tooltip>
      ),
    },
    { key: "severity", label: "Severity", width: "110px", sortVal: (r) => r.severity ?? "", cell: severityCell },
    { key: "status", label: "Status", width: "90px", sortVal: (r) => String(r.enabled), cell: statusCell },
    { key: "official", label: "Origin", width: "84px", sortVal: (r) => String(r.official), cell: (r) => originBadge(r.official) },
  ];

  return (
    <PageUiContext.Provider value={{ openEdit: (address) => { blades.close(); setEditing(address); } }}>
      <div class="flex min-h-full flex-col gap-4">
        <FlatList<SystemEventRule>
          config={{
            entity: { name: "system event rule", plural: "system event rules" },
            rows,
            loading: () => rules.isPending,
            error: () => rules.error,
            filterKeys: [
              { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
              { key: "slot", type: "string", hint: "exact", get: (r) => (r.slots ?? []).join(" "), values: () => [...new Set(rows().flatMap((r) => r.slots ?? []))].sort() },
              { key: "enabled", type: "string", hint: "exact", get: (r) => (r.enabled ? "enabled" : "disabled"), values: () => ["enabled", "disabled"] },
            ],
            filterPlaceholder: "filter system event rules by name, slot…",
            columns,
            empty: "No system event rules yet. A system event rule evaluates a system's slots together, such as a display that is on, on its expected input and showing no picture, and opens the system's alarm while it holds.",
            rowId: (r) => catalogAddress(r),
            rowFind: findCatalogRow,
            rowAlt: (r) => r.id,
            blades: { registry: { "system-event-rule": systemEventRuleBlade }, rootKind: "system-event-rule", controller: blades },
            railExtra: () => (
              <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-faint">
                What a system event rule does
                <InfoTip label="system event rules" text={HINTS.page} />
              </span>
            ),
            create: canCreate()
              ? { label: "New rule", can: canCreate, body: (ctx) => <SystemEventRuleForm mode="create" onSaved={(r) => ctx.select(r)} /> }
              : undefined,
          }}
        />
      </div>
      <Show when={editing() ? editRow() : undefined}>
        {(r) => (
          <Drawer open={true} onClose={() => backToBlade(catalogAddress(r()))} title={<span>Edit {entityLabel(r())}</span>}>
            <SystemEventRuleForm
              mode="edit"
              rule={r()}
              onSaved={async (saved) => {
                await qc.invalidateQueries({ queryKey: SYSTEM_EVENT_RULES_KEY });
                backToBlade(catalogAddress(saved));
              }}
            />
          </Drawer>
        )}
      </Show>
    </PageUiContext.Provider>
  );
}

function useRuleLookup(ref: string): { row: () => SystemEventRule | undefined; loaded: () => boolean } {
  const rules = useQuery(() => ({ queryKey: SYSTEM_EVENT_RULES_KEY, queryFn: listSystemEventRules }));
  return { row: () => findCatalogRow(rules.data, ref), loaded: () => rules.isSuccess };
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
  const ui = useContext(PageUiContext);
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
      return r && !r.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(catalogAddress(r)) } : undefined;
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
            <KVStacked label="Origin" value={<span class="inline-flex items-center gap-1.5">{originBadge(r().official)}<Show when={r().official}><InfoTip label="official rules" text={HINTS.official} /></Show></span>} />
            <KVStacked label="Status" value={statusCell(r())} />
            <KVStacked label="Severity" value={<span class="inline-flex items-center gap-1.5">{severityCell(r())}<InfoTip label="severity" text={HINTS.severity} /></span>} />
            <KVStacked label="Fires after" value={<span class="font-data text-[12px]">{r().fire_sustain === "0s" ? "at once" : r().fire_sustain}</span>} />
            <KVStacked label="Clears after" value={<span class="font-data text-[12px]">{r().clear_sustain === "0s" ? "at once" : r().clear_sustain}</span>} />
            <KVStacked label="Writes" value={<span class="font-data text-[12px]">{r().fire_event_type}{r().clear_event_type ? `, ${r().clear_event_type}` : ""}</span>} />
            <KVStacked label="Slots" value={<span class="font-data text-[12px]">{(r().slots ?? []).join(", ") || "none"}</span>} />
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>

          <section class="flex flex-col gap-2">
            <Eyebrow label="Criteria" hint={HINTS.criteria} />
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
              <Eyebrow label="Explains" hint={HINTS.explains} />
              <span class="flex flex-wrap gap-1.5">
                <For each={r().explains}>{(x) => <A href={systemEventRuleHref(x)} class="badge badge-outline badge-sm font-data">{x}</A>}</For>
              </span>
            </section>
          </Show>

          <RuleBindings kind="system-event" rule={{ namespace: r().namespace, name: r().name }} label={entityLabel(r())} />

          <RulePreview rule={r()} />
        </div>
      )}
    </Show>
  );
}

const VERDICT_CLASS: Record<string, string> = { fire: "badge-soft badge-error", clear: "badge-healthy", hold: "badge-ghost" };

// RulePreview is the preview every rule kind takes (#3329), on the blade: at
// a standard or a system picked, else where the rule is bound.
function RulePreview(p: { rule: SystemEventRule }): JSX.Element {
  const standards = useQuery(() => ({ queryKey: STANDARDS_KEY, queryFn: listStandards }));
  const systems = useQuery(() => ({ queryKey: SYSTEMS_KEY, queryFn: listSystems }));
  const [at, setAt] = createSignal<SystemPreviewPoint | null>(null);
  const [asked, setAsked] = createSignal(false);
  const choices = createMemo<PickerOption[]>(() => [
    ...[...(standards.data ?? [])].sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)))
      .map((s) => ({ value: `standard:${s.id}`, label: entityLabel(s), detail: "every system built to it", group: "Standards" })),
    ...[...(systems.data ?? [])].filter((s) => !!s.standard_id || !!s.standard).sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)))
      .map((s) => ({ value: `system:${s.path || s.name}`, label: entityLabel(s), detail: s.path || s.name, group: "Systems" })),
  ]);
  const value = () => {
    const a = at();
    return a ? `${a.kind}:${a.ref}` : null;
  };
  const pick = (v: string | null) => {
    setAsked(false);
    if (!v) return setAt(null);
    const i = v.indexOf(":");
    setAt({ kind: v.slice(0, i) as SystemPreviewPoint["kind"], ref: v.slice(i + 1) });
  };
  const preview = useQuery(() => ({
    queryKey: [...SYSTEM_EVENT_RULES_KEY, "preview", p.rule.namespace, p.rule.name, value() ?? ""],
    queryFn: () => previewSystemEventRule(p.rule.name, at()),
    enabled: asked(),
    staleTime: 0,
  }));
  let section: HTMLElement | undefined;
  // The answer lands at the foot of a long blade: bring it up to be read.
  async function run() {
    setAsked(true);
    await preview.refetch();
    section?.scrollIntoView?.({ block: "start", behavior: "smooth" });
  }
  return (
    <section ref={section} aria-label="Preview" class="flex flex-col gap-2 border-t border-base-300 pt-3">
      <Eyebrow
        label="Preview"
        hint={HINTS.preview}
        right={<Button intent="quiet" size="xs" loading={preview.isFetching} onClick={() => void run()}>Preview</Button>}
      />
      <FieldRow label="Preview at">
        <div class="flex items-center gap-1.5">
          <div class="min-w-0 flex-1">
            <Picker options={choices()} value={value()} onChange={pick} aria-label="Preview at" placeholder="Where it is bound, or pick a standard or system…" />
          </div>
          <Show when={at()}>
            <Button square size="xs" icon={X} label="Clear the preview point" title="Clear" onClick={() => pick(null)} />
          </Show>
        </div>
      </FieldRow>
      <Show when={preview.error}><ErrorLine message={describeError(preview.error)} /></Show>
      <Show when={asked() && preview.data}>
        {(d) => (
          <div data-testid="system-rule-preview" class="flex flex-col gap-2 text-sm">
            <span class="text-[12px] text-muted">
              {d().owners_total === 0
                ? at() ? "No system there you can read is built to a standard." : "It is bound nowhere you can read, so it evaluates nothing. Pick a standard or system to preview it there."
                : `Evaluated ${d().owners_judged} of ${d().owners_total} ${d().owners_total === 1 ? "system" : "systems"}${d().truncated ? `, the rest past the cap of ${d().owner_cap}` : ""}.`}
            </span>
            <div class="divide-y divide-base-300 rounded-box border border-base-300">
              <For each={d().owners}>
                {(o) => (
                  <div data-testid="system-rule-preview-owner" class="flex flex-col px-3 py-2">
                    <span class="flex items-baseline gap-2 text-sm">
                      <A href={`/systems/${o.owner_id}`} class="link link-hover font-medium">{o.owner}</A>
                      <span class="text-[11px] text-faint">{o.bound ? "bound here" : "not bound here: the rule's own fields"}</span>
                    </span>
                    <Show when={o.error}>{(e) => <span class="text-xs text-warning">Does not evaluate here: {e()}</span>}</Show>
                    <div class="divide-y divide-base-300/60">
                      <For each={o.fills ?? []}>
                        {(b) => (
                          <div data-testid="rule-fill" class="flex flex-col items-start gap-1 py-1.5 text-xs">
                            <span class={`badge badge-xs h-auto min-h-4 whitespace-normal ${b.error ? "badge-soft badge-warning" : b.applies ? VERDICT_CLASS[b.would] ?? "badge-ghost" : "badge-ghost"}`}>{fillOutcome(b)}</span>
                            <For each={b.slots ?? []}>
                              {(s) => (
                                <span class="font-data">
                                  {s.slot}: <span class="text-base-content/80">{s.component || "no member in reach"}</span>
                                  <Show when={readingWords(s)}>{(w) => <span class="text-muted"> ({w()})</span>}</Show>
                                </span>
                              )}
                            </For>
                          </div>
                        )}
                      </For>
                    </div>
                  </div>
                )}
              </For>
            </div>
          </div>
        )}
      </Show>
    </section>
  );
}

// SystemEventRuleForm writes a rule: a create names it and writes it bound
// nowhere (a binding on its blade says where it evaluates); an edit sends only
// the fields changed, so every standard and system it is bound to reads them.
function SystemEventRuleForm(p: { mode: "create" | "edit"; rule?: SystemEventRule; onSaved: (r: SystemEventRule) => void | Promise<void> }): JSX.Element {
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
        <FieldRow bind="name" info={HINTS.unbound} hint={(name() && nameErr()) || undefined}>
          <input class="input input-bordered w-full font-data" placeholder="no-picture-main-display" value={name()} onInput={(e) => setName(e.currentTarget.value)} />
        </FieldRow>
      </Show>
      <FieldRow bind="label">
        <input class="input input-bordered w-full" placeholder="No picture on the display" value={draft().label} onInput={set("label")} />
      </FieldRow>
      <FieldRow label="Fires when" info={HINTS.criteria}>
        <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={3} placeholder={'slot.display["power-state"] == "on"'} value={draft().fire} onInput={set("fire")} />
      </FieldRow>
      <FieldRow label="Clears when" hint="Empty clears when fire no longer holds.">
        <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} value={draft().clear} onInput={set("clear")} />
      </FieldRow>
      <div class="grid grid-cols-2 gap-3">
        <FieldRow label="Fire after" info={HINTS.sustain}>
          <input class="input input-bordered w-full font-data" placeholder="30s" value={draft().fireSustain} onInput={set("fireSustain")} />
        </FieldRow>
        <FieldRow label="Clear after">
          <input class="input input-bordered w-full font-data" placeholder="0s" value={draft().clearSustain} onInput={set("clearSustain")} />
        </FieldRow>
      </div>
      <FieldRow label="Severity" info={HINTS.severity}>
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
    </form>
  );
}

import { For, Show, createEffect, createMemo, createSignal, useContext, type JSX } from "solid-js";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import Button from "./Button";
import SeverityBadge from "./SeverityBadge";
import Picker, { type PickerOption } from "./ui/Picker";
import Tooltip from "./ui/Tooltip";
import { Check, Pencil, Plus, Trash, X } from "./icons";
import {
  catalogRuleKey,
  changedFields,
  createStandardRule,
  getCatalogRule,
  setEnabledHere,
  fillOutcome,
  listStandardRules,
  previewStandardRules,
  readingWords,
  readsWords,
  ruleLabel,
  standardRulesKey,
  unbindStandardRule,
  updateStandardRule,
  type StandardRule,
  type StandardRuleFill,
  type StandardRuleSpec,
} from "../lib/standard_rules";
import { SYSTEMS_KEY, listSystems } from "../lib/systems";
import { SYSTEM_HEALTH_PREFIX } from "../lib/health";
import { FLEET_ALARMS_PREFIX } from "../lib/alarms";
import { useSeverity } from "../lib/severity";
import { entityLabel } from "../lib/entities";
import { useMe, can } from "../lib/auth";
import { BladeEditContext } from "../lib/blades";
import { describeError } from "../lib/format";
import { confirmAction } from "../lib/confirm";

// StandardRulesPanel (#3211, #3253) is the standard blade's Rules panel: the
// system event rules bound to the standard, evaluations over its slots
// together (#3200). Each rule reads keys on the members filling its slots and,
// evaluated on every conforming system at once, raises its alarm on the
// system, naming the slots and members it evaluated. The panel lists them as
// the standard's binding makes them (label, severity, enabled, the keys each
// reads, a rule that no longer compiles here as a warning), previews them
// against one conforming system as it reads now (what each member reports and
// whether each rule would fire, clear or hold there, or why it does not
// apply), and lets an author add one (a catalog rule bound to the standard),
// edit one (the catalog rule, so every standard bound to it reads the edit)
// or remove one (unbinding it from this standard). Binding overrides are
// authored on the rule (#3257).
//
// It is a sibling of SlotEditor and follows its conventions: writes are
// immediate, the controls render only while the hosting blade is in edit
// mode, and an official standard's rules are read-only. The preview is a read
// (standard:read) and is offered in either mode.

type Draft = {
  label: string;
  fire: string;
  clear: string;
  fireSustain: string;
  clearSustain: string;
  severity: string;
  message: string;
  description: string;
};

const draftOf = (r?: StandardRule): Draft => ({
  label: r?.label ?? "",
  fire: r?.fire_criteria ?? "",
  clear: r?.clear_criteria ?? "",
  fireSustain: String(r?.fire_sustain_seconds ?? 0),
  clearSustain: String(r?.clear_sustain_seconds ?? 0),
  severity: r?.severity ?? "",
  message: r?.message ?? "",
  description: r?.description ?? "",
});

const seconds = (v: string): number | null => {
  const t = v.trim();
  if (t === "") return 0;
  const n = Number(t);
  return Number.isInteger(n) && n >= 0 ? n : null;
};

// specOf checks a draft and turns it into the body: a refusal reads as one
// sentence, before any write.
export function specOf(d: Draft): StandardRuleSpec | string {
  if (!d.fire.trim()) return "A rule needs fire criteria.";
  const fs = seconds(d.fireSustain);
  const cs = seconds(d.clearSustain);
  if (fs === null || cs === null) return "A sustain is a whole number of seconds, 0 or more.";
  return {
    label: d.label.trim(),
    description: d.description.trim(),
    fire_criteria: d.fire.trim(),
    clear_criteria: d.clear.trim(),
    fire_sustain_seconds: fs,
    clear_sustain_seconds: cs,
    severity: d.severity,
    message: d.message.trim(),
  };
}

function ErrorLine(p: { message: string | null }): JSX.Element {
  return (
    <Show when={p.message}>
      <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{p.message}</span></div>
    </Show>
  );
}

// RuleDraftFields is the form a rule's edit and the add row share. `who`
// names the rule in each control's accessible name.
function RuleDraftFields(p: { draft: Draft; onDraft: (d: Draft) => void; who: string; actions: JSX.Element }): JSX.Element {
  const scale = useSeverity();
  const set = (k: keyof Draft) => (e: { currentTarget: { value: string } }) => p.onDraft({ ...p.draft, [k]: e.currentTarget.value });
  return (
    <div class="flex flex-col gap-1.5">
      <input class="input input-bordered input-sm w-full" placeholder="Label, e.g. No picture on the display" aria-label={`Label for ${p.who}`} value={p.draft.label} onInput={set("label")} />
      <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} placeholder={'Fires when, e.g. slot.display["power"] == "on"'} aria-label={`Fire criteria for ${p.who}`} value={p.draft.fire} onInput={set("fire")} />
      <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} placeholder="Clears when (empty: when fire no longer holds)" aria-label={`Clear criteria for ${p.who}`} value={p.draft.clear} onInput={set("clear")} />
      <div class="flex flex-wrap items-center gap-1.5">
        <select class="select select-bordered select-sm w-36" aria-label={`Severity for ${p.who}`} value={p.draft.severity} onChange={set("severity")}>
          <option value="" selected={!p.draft.severity}>Events only (no alarm)</option>
          <For each={scale().levels}>{(l) => <option value={l.name} selected={l.name === p.draft.severity}>{entityLabel(l)}</option>}</For>
        </select>
        <label class="flex items-center gap-1 text-[11px] text-faint">
          fire after
          <input class="input input-bordered input-sm w-16 tnum" inputmode="numeric" aria-label={`Fire sustain seconds for ${p.who}`} value={p.draft.fireSustain} onInput={set("fireSustain")} />s
        </label>
        <label class="flex items-center gap-1 text-[11px] text-faint">
          clear after
          <input class="input input-bordered input-sm w-16 tnum" inputmode="numeric" aria-label={`Clear sustain seconds for ${p.who}`} value={p.draft.clearSustain} onInput={set("clearSustain")} />s
        </label>
        <span class="ml-auto flex items-center gap-1">{p.actions}</span>
      </div>
      <input class="input input-bordered input-sm w-full" placeholder="Alarm message (empty: the label)" aria-label={`Message for ${p.who}`} value={p.draft.message} onInput={set("message")} />
    </div>
  );
}

function RuleEditForm(p: { std: { namespace: string; id: string }; rule: StandardRule; onWritten: () => Promise<unknown>; onClose: () => void }): JSX.Element {
  // The edit starts from the rule as the catalog holds it, never the values a
  // binding overrides here, and sends only what the author changed.
  const catalog = useQuery(() => ({
    queryKey: catalogRuleKey(p.rule.rule_namespace, p.rule.name),
    queryFn: () => getCatalogRule(p.rule),
    staleTime: 0,
  }));
  const [draft, setDraft] = createSignal<Draft | null>(null);
  createEffect(() => {
    const c = catalog.data;
    if (c && draft() === null) setDraft(draftOf(c as unknown as StandardRule));
  });
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  async function save() {
    const d = draft();
    const c = catalog.data;
    if (!d || !c) return;
    const spec = specOf(d);
    if (typeof spec === "string") { setErr(spec); return; }
    const changed = changedFields(spec, c);
    setBusy(true);
    setErr(null);
    try {
      if (Object.keys(changed).length) await updateStandardRule(p.rule, changed);
      await p.onWritten();
      p.onClose();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div class="flex flex-col gap-1.5">
      <Show when={catalog.error}><ErrorLine message={describeError(catalog.error)} /></Show>
      <Show when={draft()}>
        {(d) => (
          <RuleDraftFields
            draft={d()}
            onDraft={setDraft}
            who={p.rule.name}
            actions={
              <>
                <Button square size="xs" intent="action" icon={Check} label={`Save ${p.rule.name}`} title="Save" disabled={busy()} onClick={() => void save()} />
                <Button square size="xs" icon={X} label="Cancel rule edit" title="Cancel" onClick={p.onClose} />
              </>
            }
          />
        )}
      </Show>
      <ErrorLine message={err()} />
    </div>
  );
}

function RuleAddRow(p: { std: { namespace: string; id: string }; onWritten: () => Promise<unknown> }): JSX.Element {
  const [name, setName] = createSignal("");
  const [draft, setDraft] = createSignal(draftOf());
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const reset = () => { setName(""); setDraft(draftOf()); setErr(null); };
  async function add() {
    const n = name().trim();
    if (!n) return;
    const spec = specOf(draft());
    if (typeof spec === "string") { setErr(spec); return; }
    setBusy(true);
    setErr(null);
    try {
      await createStandardRule(p.std, n, spec);
      await p.onWritten();
      reset();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div class="flex flex-col gap-1.5 rounded-box border border-dashed border-base-300 p-2.5">
      <input class="input input-bordered input-sm w-full font-data" placeholder="Add a rule: name it, e.g. no-picture…" aria-label="New rule name" value={name()} onInput={(e) => setName(e.currentTarget.value)} />
      <Show when={name().trim()}>
        <RuleDraftFields
          draft={draft()}
          onDraft={setDraft}
          who="the new rule"
          actions={
            <>
              <Button square size="xs" intent="action" icon={Plus} label="Add rule" title="Add" disabled={busy()} onClick={() => void add()} />
              <Button square size="xs" icon={X} label="Cancel new rule" title="Cancel" onClick={reset} />
            </>
          }
        />
      </Show>
      <ErrorLine message={err()} />
    </div>
  );
}

const VERDICT_CLASS: Record<string, string> = {
  fire: "badge-soft badge-error",
  clear: "badge-healthy",
  hold: "badge-ghost",
};

function FillRow(p: { b: StandardRuleFill }): JSX.Element {
  const tone = () => (p.b.error ? "badge-soft badge-warning" : p.b.applies ? VERDICT_CLASS[p.b.would] ?? "badge-ghost" : "badge-ghost");
  return (
    <div data-testid="rule-fill" class="flex flex-col items-start gap-1 py-1.5 text-xs">
      {/* The outcome first, the answer the preview is asked for; the
          members and their readings under it, at the row's full width. */}
      <span class={`badge badge-xs h-auto min-h-4 whitespace-normal ${tone()}`}>{fillOutcome(p.b)}</span>
      <div class="flex min-w-0 flex-col gap-0.5">
        <For each={p.b.slots ?? []}>
          {(s) => (
            <span class="font-data">
              {s.slot}: <span class="text-base-content/80">{s.component || "no member in reach"}</span>
              <Show when={readingWords(s)}>{(w) => <span class="text-muted"> ({w()})</span>}</Show>
            </span>
          )}
        </For>
      </div>
    </div>
  );
}

export default function StandardRulesPanel(props: { namespace: string; id: string; standardId: string; official: boolean }): JSX.Element {
  const qc = useQueryClient();
  const me = useMe();
  const std = () => ({ namespace: props.namespace, id: props.id });
  const key = () => standardRulesKey(std());
  const q = useQuery(() => ({
    queryKey: key(),
    queryFn: () => listStandardRules(std()),
    // Edited inline: a focus refetch would rebuild the rows under an edit.
    refetchOnWindowFocus: false,
  }));
  const rows = createMemo(() => [...(q.data ?? [])].sort((a, b) => a.name.localeCompare(b.name)));

  const blade = useContext(BladeEditContext);
  const bladeEditing = () => !!blade?.editing();
  // Adding a rule writes the catalog and binds it to the standard; editing
  // writes the catalog rule; removing unbinds it here.
  const canAuthor = () => bladeEditing() && !props.official && can(me.data, "standard", "update") && can(me.data, "rule", "update");

  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [editing, setEditing] = createSignal<string | null>(null);
  createEffect((was: boolean | undefined) => {
    const now = bladeEditing();
    if (was && !now) { setEditing(null); setErr(null); }
    return now;
  });

  // A rule's write closes or raises system alarms: the health and the queue
  // read them, so both refresh with the list.
  const refresh = () => Promise.all([
    qc.invalidateQueries({ queryKey: key() }),
    qc.invalidateQueries({ queryKey: [...SYSTEM_HEALTH_PREFIX] }),
    qc.invalidateQueries({ queryKey: [...FLEET_ALARMS_PREFIX] }),
  ]);

  async function act(write: () => Promise<unknown>) {
    setBusy(true);
    setErr(null);
    try {
      await write();
      await refresh();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }
  async function remove(r: StandardRule) {
    if (!(await confirmAction({ title: `Remove the rule "${r.name}" from this standard?`, body: "Its open alarms on every conforming system clear first. The rule stays in the catalog.", confirmLabel: "Remove rule", tone: "danger" }))) return;
    await act(() => unbindStandardRule(std(), r));
    if (editing() === r.name) setEditing(null);
  }

  // The preview: a conforming system, chosen by the reader, evaluated as it reads now.
  const systems = useQuery(() => ({ queryKey: SYSTEMS_KEY, queryFn: listSystems }));
  const conforming = createMemo<PickerOption[]>(() =>
    (systems.data ?? [])
      .filter((s) => (s.standard_id ? s.standard_id === props.standardId : s.standard === props.id))
      .map((s) => ({ value: s.path || s.name, label: entityLabel(s), detail: s.path || s.name })),
  );
  const [system, setSystem] = createSignal<string | null>(null);
  const preview = useQuery(() => ({
    queryKey: [...key(), "preview", system() ?? "", rows().map((r) => r.name).join(",")],
    queryFn: () => previewStandardRules(rows(), system()!),
    enabled: !!system(),
    staleTime: 0,
  }));
  const labelOf = (name: string) => {
    const r = rows().find((x) => x.name === name);
    return r ? ruleLabel(r) : name;
  };

  return (
    <div class="flex flex-col gap-2" data-testid="standard-rules">
      <div class="flex items-baseline justify-between gap-2">
        <span class="eyebrow">Rules</span>
        <span class="shrink-0 text-[10.5px] text-faint">{props.official ? "official rules, read-only" : "evaluated on every conforming system"}</span>
      </div>
      <p class="text-[11px] text-faint">
        A rule evaluates a conforming system's slots together, reading what the members filling them report
        (slot.display["power"]), and raises its alarm on the system, naming the slots and members it evaluated.
      </p>

      <ErrorLine message={err()} />
      <Show when={q.error}><ErrorLine message={describeError(q.error)} /></Show>
      <Show when={!q.isLoading && !q.error && !rows().length}>
        <p class="text-sm text-faint">This standard declares no rules.</p>
      </Show>

      <Show when={rows().length}>
        <div class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={rows()}>
            {(r) => (
              <div class="flex flex-col gap-1.5 px-3 py-2" data-testid={`standard-rule-${r.name}`}>
                <div class="flex flex-wrap items-start gap-2">
                  {/* The label wraps rather than truncate: it is the rule's
                      meaning. Its name sits under it, the handle a criteria's
                      explains and the API use. */}
                  <span class="flex min-w-56 flex-1 flex-col">
                    <span class="break-words text-sm">{ruleLabel(r)}</span>
                    <Show when={r.label && r.label !== r.name}>
                      <span class="truncate font-data text-[11px] text-faint">{r.name}</span>
                    </Show>
                  </span>
                  <Show when={r.severity} fallback={<span class="badge badge-sm badge-ghost shrink-0">events only</span>}>
                    {(sev) => <SeverityBadge name={sev()} />}
                  </Show>
                  <Tooltip as="span" tabIndex={0} class={`badge badge-sm shrink-0 ${r.enabled ? "badge-healthy" : "badge-ghost"}`} content={r.enabled ? "It evaluates every conforming system" : "It evaluates nothing, and raises no alarm"}>
                    {r.enabled ? "enabled" : "disabled"}
                  </Tooltip>
                  <Show when={canAuthor()}>
                    <Button size="xs" intent="quiet" label={`${r.enabled ? "Disable" : "Enable"} ${r.name}`} title={r.enabled ? "Disable on this standard: its open alarms here clear" : "Enable on this standard"} disabled={busy()} onClick={() => void act(() => setEnabledHere(std(), r, !r.enabled))}>
                      {r.enabled ? "Disable" : "Enable"}
                    </Button>
                    <Show when={editing() !== r.name}>
                      <Button square size="xs" icon={Pencil} label={`Edit ${r.name}`} title="Edit" onClick={() => { setEditing(r.name); setErr(null); }} />
                    </Show>
                    <Button square size="xs" icon={Trash} label={`Remove ${r.name}`} title="Remove from this standard" disabled={busy()} onClick={() => void remove(r)} />
                  </Show>
                </div>
                <Show when={r.compile_error}>
                  {(e) => <div role="alert" class="alert alert-warning alert-soft py-1 text-xs"><span>Does not compile, so it evaluates nothing: {e()}</span></div>}
                </Show>
                <Show
                  when={canAuthor() && editing() === r.name}
                  fallback={
                    <div class="flex flex-col gap-0.5">
                      <Show when={(r.reads ?? []).length}>
                        <span data-testid="rule-reads" class="text-[11px] text-muted"><span class="text-[10.5px] uppercase tracking-wide text-faint">reads </span><span class="font-data">{readsWords(r.reads)}</span></span>
                      </Show>
                      <code class="font-data text-[11px] break-words text-base-content/70">{r.fire_criteria}</code>
                    </div>
                  }
                >
                  <RuleEditForm std={std()} rule={r} onWritten={refresh} onClose={() => setEditing(null)} />
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>

      <Show when={canAuthor()}>
        <RuleAddRow std={std()} onWritten={refresh} />
      </Show>

      <Show when={rows().length}>
        <div class="flex flex-col gap-1.5 pt-1">
          <span class="text-[10.5px] uppercase tracking-wide text-faint">Preview</span>
          <Picker
            options={conforming()}
            value={system()}
            onChange={setSystem}
            aria-label="Preview against system"
            placeholder="Evaluate the rules against a conforming system…"
            emptyText="No system is built to this standard."
          />
          <Show when={preview.error}><ErrorLine message={describeError(preview.error)} /></Show>
          <Show when={preview.data}>
            {(d) => (
              <div data-testid="rule-preview" class="divide-y divide-base-300 rounded-box border border-base-300">
                <For each={d()}>
                  {(pr) => (
                    <div class="flex flex-col px-3 py-2">
                      <span class="text-sm">{labelOf(pr.rule)}</span>
                      <Show when={pr.error}>{(e) => <span class="text-xs text-warning">Does not compile: {e()}</span>}</Show>
                      <div class="divide-y divide-base-300/60">
                        <For each={pr.fills}>{(b) => <FillRow b={b} />}</For>
                      </div>
                    </div>
                  )}
                </For>
              </div>
            )}
          </Show>
        </div>
      </Show>
    </div>
  );
}

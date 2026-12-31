import { changedKeys, followServer, typedSince, unsavedIn } from "../lib/follow_server";
import { whenGone } from "../lib/leave_guard";
import { SAVED_REST, madeBeforeTyping } from "../lib/late_typing";
import { For, Show, createEffect, createMemo, createSignal, onCleanup, useContext } from "solid-js";
import { hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Picker, { type PickerOption } from "./ui/Picker";
import { Check, Pencil, Plus, X } from "./icons";
import EffectiveRules from "./EffectiveRules";
import { invalidateRuleReads } from "./RuleBindings";
import {
  catalogRuleQuery,
  createStandardRule,
  fillOutcome,
  previewStandardRulesQuery,
  readingWords,
  ruleLabel,
  standardRulesKeys,
  updateStandardRule,
  type StandardRule,
  type StandardRuleFill,
} from "../lib/standard_rules";
import { systemsQuery } from "../lib/systems";
import { entityLabel } from "../lib/entities";
import { useMe, can, canFleet } from "../lib/auth";
import { effectiveQuery } from "../lib/rule_bindings";
import { DRAFT_UNITS, ErrorLine, RuleDraftFields, changedSpec, draftOf, specOf, type RuleDraft } from "./SystemEventRuleDraft";
import { BladeEditContext } from "../lib/blades";
import { describeError } from "../lib/format";

// StandardRulesPanel (#3211, #3253, #3257) is the standard blade's Rules
// panel: the system and calc rules bound to the standard, as the effective
// rules list (EffectiveRules) shows them for every entity, each field
// inherited or overridden, with overrides, binds and unbinds on the standard
// on standard:update. A system event rule evaluates a conforming system's
// slots together (#3200), reading the keys on the members filling them, and
// raises its alarm on the system. What this panel adds through the list's
// slots is the standard's own: the keys each rule reads and its criteria, a
// preview against one conforming system as it reads now (what each member
// reports and whether each rule would fire, clear or hold there, or why it
// does not apply), and catalog authoring while the hosting blade is in edit
// mode: adding a rule (a catalog rule bound to the standard in one write) and
// editing one (the catalog rule, so every standard bound to it reads the edit).
//
// It is a sibling of SlotEditor and follows its conventions: writes are
// immediate, and an official standard's rules are read-only in the catalog.
// The preview is a read (standard:read) and is offered in either mode.

// The panel's own Save would close a rule row over what it holds, so it is
// refused while a row is not saved, and leaving asks (#4404).
function useHeldRow(unsaved: () => boolean) {
  const blade = useContext(BladeEditContext) ?? undefined;
  const off = blade?.onSave(async () => {
    if (!unsaved()) return;
    const held = "A rule row here is not saved. Save or cancel it, then press Save again.";
    throw Object.assign(new Error(held), { detail: held });
  }, unsaved);
  onCleanup(() => off?.());
}

// What a form says when a save went through while more was typed (#4404).
function LateLine(p: { message: string | null }): JSX.Element {
  return <Show when={p.message}><p role="status" class="text-xs text-warning">{p.message}</p></Show>;
}

function RuleEditForm(p: { std: { namespace: string; id: string }; rule: StandardRule; onWritten: () => Promise<unknown>; onClose: () => void }): JSX.Element {
  // The edit starts from the rule as the catalog holds it, never the values a
  // binding overrides here, and sends only what the author changed.
  // Read and written by uuid: someone may rename it meanwhile.
  const catalog = useRead(catalogRuleQuery, () => [p.rule.rule_namespace, p.rule.rule_id] as const);
  const [draft, setDraft] = createSignal<RuleDraft | null>(null);
  const form = followServer({
    row: () => catalog.data,
    fieldsOf: draftOf,
    units: () => DRAFT_UNITS,
    draft: () => draft() ?? undefined,
    load: setDraft,
  });
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [late, setLate] = createSignal<string | null>(null);
  const notStored = () => !!form.base && !!draft() && unsavedIn(form.base, draft()!, DRAFT_UNITS);
  useHeldRow(notStored);
  // Cancel can close the form while its save is out.
  const gone = whenGone();
  async function save() {
    const d = draft();
    const c = form.base;
    if (!d || !c) return;
    const spec = specOf(d);
    if (typeof spec === "string") { setErr(spec); return; }
    const changed = changedSpec(c, d, spec);
    setBusy(true);
    setErr(null);
    setLate(null);
    try {
      if (hasChanges(changed)) await updateStandardRule({ rule_namespace: p.rule.rule_namespace, name: p.rule.rule_id }, changed);
      form.landed(d, changedKeys(c, d, DRAFT_UNITS));
      await p.onWritten();
      if (gone()) return;
      // More was typed: the form stays, with it unsaved (#4404).
      if (notStored()) return setLate(SAVED_REST);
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
                <Button reads square size="xs" icon={X} label="Cancel rule edit" title="Cancel" onClick={p.onClose} />
              </>
            }
          />
        )}
      </Show>
      <LateLine message={late() && notStored() ? late() : null} />
      <ErrorLine message={err()} />
    </div>
  );
}

function RuleAddRow(p: { std: { namespace: string; id: string }; onWritten: () => Promise<unknown> }): JSX.Element {
  const [name, setName] = createSignal("");
  const [draft, setDraft] = createSignal(draftOf());
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [late, setLate] = createSignal<string | null>(null);
  // Cancel empties the row while an add is out: what it holds then is not
  // text typed after Add.
  let emptied = 0;
  // Text typed for a rule is held and stays on screen with the name cleared
  // too, else a Save would drop it unseen (#4519).
  const started = () => !!name().trim() || unsavedIn(draftOf(), draft(), DRAFT_UNITS);
  useHeldRow(started);
  const reset = () => { emptied++; setName(""); setDraft(draftOf()); setErr(null); setLate(null); };
  async function add() {
    const n = name().trim();
    if (!n) return setErr("A rule needs a name.");
    const sent = draft();
    const spec = specOf(sent);
    if (typeof spec === "string") { setErr(spec); return; }
    setBusy(true);
    setErr(null);
    setLate(null);
    const at = emptied;
    try {
      await createStandardRule(p.std, n, spec);
      await p.onWritten();
      // Cancelled meanwhile: the row is already empty, or holds a new rule.
      if (emptied !== at) return;
      // More was typed: the row keeps it rather than emptying (#4404).
      if (name().trim() !== n || typedSince(sent, sent, draft(), DRAFT_UNITS)) return setLate(madeBeforeTyping(n, "was added", "Add"));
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
      <Show when={started()}>
        <RuleDraftFields
          draft={draft()}
          onDraft={setDraft}
          who="the new rule"
          actions={
            <>
              <Button square size="xs" intent="action" icon={Plus} label="Add rule" title="Add" disabled={busy()} onClick={() => void add()} />
              <Button reads square size="xs" icon={X} label="Cancel new rule" title="Cancel" onClick={reset} />
            </>
          }
        />
      </Show>
      <LateLine message={late()} />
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
              {s.slot}: <span class="text-base-content/80">{s.system || s.component || "no member in reach"}</span>
              <Show when={readingWords(s)}>{(w) => <span class="text-muted"> ({w()})</span>}</Show>
            </span>
          )}
        </For>
      </div>
    </div>
  );
}

export default function StandardRulesPanel(props: { namespace: string; id: string; standardId: string; official: boolean }): JSX.Element {
  const me = useMe();
  const std = () => ({ namespace: props.namespace, id: props.id });
  // The standard by its uuid: a builtin and a local standard of one name are
  // two entities, two reads.
  const entity = () => ({ kind: "standard" as const, id: props.standardId, namespace: props.namespace });
  // The same read the effective-rules list makes, shared through the cache:
  // the preview evaluates exactly the rows it shows.
  const q = useRead(effectiveQuery, () => ["system-event", "standard", props.standardId, props.namespace] as const, { refetchOnFocus: false });
  const rows = createMemo(() => [...(q.data?.rules ?? [])].map((r) => r.raw as StandardRule).map((r) => ({ ...r, name: r.rule })));
  // By namespace and name: a builtin and a local rule may share a name.
  const keyOf = (r: { rule_namespace: string; rule: string }) => `${r.rule_namespace}/${r.rule}`;
  const byName = createMemo(() => new Map(rows().map((r) => [keyOf(r), r])));
  const byId = createMemo(() => new Map(rows().map((r) => [r.rule_id, r])));
  const rowOf = (r: { ruleId?: string }) => byId().get(r.ruleId ?? "");

  const blade = useContext(BladeEditContext) ?? undefined;
  const bladeEditing = () => !!blade?.editing();
  // Adding a rule writes the catalog and binds it to the standard; editing
  // writes the catalog rule. Both are catalog authoring, so they wait for the
  // blade's edit mode. Overrides and binds on the standard are the effective
  // rules' own, offered where the server's read says the caller may.
  const canAuthor = () => bladeEditing() && !props.official && can(me.data, "standard", "update") && can(me.data, "rule", "update");
  // The new rule's binding reaches every system built to the standard.
  const canAdd = () => canAuthor() && can(me.data, "rule", "create") && canFleet(me.data, "system", "update");

  // The rule being edited, by uuid.
  const [editing, setEditing] = createSignal<string | null>(null);
  createEffect(bladeEditing, (now, was) => {
    if (was && !now) setEditing(null);
  });

  // A rule's write closes or raises system alarms: the health and the queue
  // read them, so both refresh with the lists.
  const refresh = () =>
    Promise.all([
      invalidateRuleReads(),
      revalidated([...standardRulesKeys(std()), catalogRuleQuery.key]),
    ]);

  // The preview: a conforming system, chosen by the reader, evaluated as it reads now.
  const systems = useRead(systemsQuery);
  const conforming = createMemo<PickerOption[]>(() =>
    (systems.data ?? [])
      .filter((s) => (s.standard_id ? s.standard_id === props.standardId : s.standard === props.id))
      .map((s) => ({ value: s.path || s.name, label: entityLabel(s), detail: s.path || s.name })),
  );
  const [system, setSystem] = createSignal<string | null>(null);
  const preview = useRead(previewStandardRulesQuery, () => !!system() && ([props.namespace, props.id, system()!, rows().map((r) => keyOf(r)).join(",")] as const));
  const labelOf = (pr: { namespace: string; rule: string }) => {
    const r = byName().get(`${pr.namespace}/${pr.rule}`);
    return r ? ruleLabel(r) : pr.rule;
  };

  const Preview = () => (
    <Show when={rows().length}>
      <div class="flex flex-col gap-1.5 pt-1">
        <span class="text-[10.5px] uppercase tracking-wide text-faint">Preview</span>
        <Picker
          options={conforming()}
          value={system()}
          onChange={setSystem}
          aria-label="Preview against system"
          read={[["systems", systems]]}
          placeholder="Evaluate the rules against a conforming system…"
          emptyText={canFleet(me.data, "system", "read") ? "No system is built to this standard." : undefined}
        />
        <Show when={preview.error}><ErrorLine message={describeError(preview.error)} /></Show>
        <Show when={preview.data}>
          {(d) => (
            <div data-testid="rule-preview" class="divide-y divide-base-300 rounded-box border border-base-300">
              <For each={d()} keyed={(pr) => `${pr.namespace}/${pr.rule}`}>
                {(pr) => (
                  <div class="flex flex-col px-3 py-2">
                    <span class="text-sm">{labelOf(pr())}</span>
                    <Show when={pr().error}>{(e) => <span class="text-xs text-warning">Does not compile: {e()}</span>}</Show>
                    <div class="divide-y divide-base-300/60">
                      <For each={pr().fills}>{(b) => <FillRow b={b} />}</For>
                    </div>
                  </div>
                )}
              </For>
            </div>
          )}
        </Show>
      </div>
    </Show>
  );

  return (
    <div class="flex flex-col gap-2" data-testid="standard-rules">
      <div class="flex items-baseline justify-between gap-2">
        <span class="eyebrow">Rules</span>
        <span class="shrink-0 text-[10.5px] text-faint">{props.official ? "official rules, read-only" : "evaluated on every conforming system"}</span>
      </div>
      <p class="text-[11px] text-faint">
        A rule reads the slots of each system built to this standard, and what the members filling them report
        (slot.display["power"]). While it holds it opens an alarm on the system, and a system's health is the worst its
        open alarms say.
      </p>
      <EffectiveRules
        entity={entity()}
        healthRules
        rowActions={(r) => (
          <Show when={r.kind === "system-event" && canAuthor() && editing() !== r.ruleId && rowOf(r)?.official === false}>
            <Button square size="xs" icon={Pencil} label={`Edit ${r.rule}`} title="Edit the rule in the catalog" onClick={() => setEditing(r.ruleId!)} />
          </Show>
        )}
        rowExtra={(r) => (
          // The criteria read once, in the rule's Fires when field; the row
          // adds only the catalog edit, while it is open.
          <Show when={r.kind === "system-event" && canAuthor() && editing() === r.ruleId && rowOf(r)}>
            {(sr) => <RuleEditForm std={std()} rule={sr()} onWritten={refresh} onClose={() => setEditing(null)} />}
          </Show>
        )}
        footer={(kind) => (
          <Show when={kind === "system-event"}>
            <Show when={canAdd()}>
              <RuleAddRow std={std()} onWritten={refresh} />
            </Show>
            <Preview />
          </Show>
        )}
      />
    </div>
  );
}

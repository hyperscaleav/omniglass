import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import SeverityOptions from "./SeverityOptions";
import Button from "./Button";
import RuleSeverity from "./RuleSeverity";
import Tooltip from "./ui/Tooltip";
import { Check, Pencil, RotateCcw, X } from "./icons";
import { useSeverity } from "../lib/severity";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { focusOnMount, returnFocus } from "../lib/inline_edit_focus";
import {
  KINDS,
  clearBody,
  fieldOrigin,
  overrideBody,
  overrideError,
  sustainText,
  type EffectiveRule,
  type EntityKind,
  type FieldKey,
  type FieldSpec,
} from "../lib/rule_bindings";

// RuleFields is the override editor (#3257): one effective rule's overridable
// fields as an entity reads them, each with its value in force here and where
// it came from, inherited (from the rule, its product or standard, or a
// transport) or overridden here. It is the same editor for every rule kind;
// the kind only decides which fields it lists and how a value is written
// (lib/rule_bindings).
//
// With canEdit, each field offers Override (a control seeded with the value in
// force) and, once overridden here, Inherit, which hands the field back. A
// write lands at once, on this entity's own binding: the host's `write` makes
// that binding when the rule only reaches here through another point. Opening a
// field puts focus in its control, and closing it puts focus back on the button
// that opened it.
export const RULE_FIELD_HINTS = {
  overrides:
    "What this rule does here, field by field. A field is inherited (from the rule, or from the product or standard it is bound through) until it is overridden here; the most specific binding wins, and an override changes this one alone.",
} as const;

export default function RuleFields(p: {
  rule: EffectiveRule;
  here: EntityKind;
  names: { rule?: string; parent?: string; transport?: string };
  canEdit: boolean;
  // Writes one field's override, or its return to inheriting, at this point.
  write: (body: Record<string, unknown>) => Promise<void>;
}): JSX.Element {
  const scale = useSeverity();
  const [editing, setEditing] = createSignal<FieldKey | null>(null);
  const [draft, setDraft] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const ruleName = () => entityLabel({ name: p.rule.rule, label: p.rule.label });
  const value = (k: FieldKey) => p.rule.values[k] ?? "";
  const origin = (k: FieldKey) => fieldOrigin(p.rule.from[k], p.here, p.names);

  // A field's first button is the one that opens or switches it.
  let list: HTMLUListElement | undefined;
  const backTo = (k: FieldKey) => returnFocus(() => list, (l) => l.querySelector<HTMLElement>(`[data-field="${k}"] button`));

  async function send(k: FieldKey, body: Record<string, unknown>) {
    setBusy(true);
    setErr(null);
    try {
      await p.write(body);
      setEditing(null);
    } catch (e) {
      setErr(describeError(e));
      return;
    } finally {
      setBusy(false);
    }
    backTo(k);
  }
  function close(k: FieldKey) {
    setEditing(null);
    setErr(null);
    backTo(k);
  }
  // On the form as a whole, so Escape works from Save and Cancel as well.
  const onKey = (k: FieldKey) => (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    // Not the blade's Escape too, which would close the whole panel.
    e.stopPropagation();
    close(k);
  };
  function begin(f: FieldSpec) {
    setErr(null);
    setDraft(value(f.key) || (f.control === "severity" ? scale().levels[0]?.name ?? "" : ""));
    setEditing(f.key);
  }
  function save(f: FieldSpec) {
    const bad = overrideError(p.rule.kind, f.key, draft());
    if (bad) { setErr(bad); return; }
    void send(f.key, overrideBody(p.rule.kind, f.key, draft()));
  }

  const toggleOffered = (k: FieldKey) => {
    const o = p.rule.from[k]?.from ?? "rule";
    return value(k) === "true" || (o !== "rule" && o !== p.here);
  };

  const Read = (q: { f: FieldSpec }) => {
    const v = () => value(q.f.key);
    switch (q.f.control) {
      case "toggle":
        return <span class={`badge badge-sm ${v() === "true" ? "badge-healthy" : "badge-ghost"}`}>{v() === "true" ? "enabled" : "disabled"}</span>;
      case "severity":
        return <RuleSeverity severity={v() || undefined} />;
      case "duration":
        return <span class="font-data">{sustainText(v())}</span>;
      default:
        return (
          <Show when={v()} fallback={<span class="text-faint">{q.f.key === "clear_criteria" ? "the opposite of fires when" : "none"}</span>}>
            <code class="break-all font-data text-base-content/80">{v()}</code>
          </Show>
        );
    }
  };

  const Control = (q: { f: FieldSpec }) => {
    const label = () => `${q.f.label} for ${p.rule.rule}`;
    switch (q.f.control) {
      case "severity":
        return (
          <select ref={focusOnMount} class="select select-bordered select-xs w-40" aria-label={label()} value={draft()} onChange={(e) => setDraft(e.currentTarget.value)}>
            <SeverityOptions selected={draft()} informational={false} />
          </select>
        );
      case "expression":
        return <textarea ref={focusOnMount} class="textarea textarea-bordered w-full font-data text-xs" rows={2} aria-label={label()} value={draft()} onInput={(e) => setDraft(e.currentTarget.value)} />;
      default:
        return (
          <input
            ref={focusOnMount}
            class="input input-bordered input-xs w-28 font-data"
            aria-label={label()}
            placeholder="30s"
            value={draft()}
            onInput={(e) => setDraft(e.currentTarget.value)}
          />
        );
    }
  };

  return (
    <div class="flex flex-col gap-1.5" data-testid={`rule-fields-${p.rule.rule}`}>
      <ul ref={list} class="@container flex flex-col divide-y divide-base-300/60">
        <For each={KINDS[p.rule.kind].fields}>
          {(f) => (
            <li class="grid grid-cols-[1fr_auto] items-baseline gap-x-3 gap-y-0.5 py-1 text-[12px] @2xl:grid-cols-[6.5rem_1fr_auto]" data-field={f.key} data-origin={origin(f.key).overridden ? "overridden" : "inherited"}>
              <span class="text-faint">{f.label}</span>
              {/* A narrow host (a catalog blade) gives the value its own line
                  under the label; a wide one (a fleet page) one row. */}
              <Show when={editing() === f.key} fallback={<span class="order-3 col-span-2 min-w-0 @2xl:order-2 @2xl:col-span-1"><Read f={f} /></span>}>
                <span onKeyDown={onKey(f.key)} class="order-3 col-span-2 flex min-w-0 flex-wrap items-center gap-1.5 @2xl:order-2 @2xl:col-span-1">
                  <Control f={f} />
                  <Button square size="xs" intent="action" icon={Check} label={`Save ${f.label} for ${p.rule.rule}`} title="Save the override" loading={busy()} onClick={() => save(f)} />
                  <Button reads square size="xs" icon={X} label={`Cancel ${f.label} for ${p.rule.rule}`} title="Cancel" onClick={() => close(f.key)} />
                </span>
              </Show>
              <span class="order-2 flex items-center justify-end gap-1 @2xl:order-3">
                <Show
                  when={origin(f.key).overridden}
                  fallback={
                    // From the rule itself is the quiet state and says nothing; a
                    // field from a product, standard or transport names it.
                    <Show when={origin(f.key).words !== "from the rule"}>
                      <Tooltip as="span" tabIndex={0} class="whitespace-nowrap text-[11px] text-faint" content={`Inherited from ${origin(f.key).source ?? "the rule"}`}>
                        inherited {origin(f.key).words}
                      </Tooltip>
                    </Show>
                  }
                >
                  <span class="badge badge-sm badge-soft badge-info whitespace-nowrap">overridden here</span>
                </Show>
                <Show when={p.canEdit && editing() !== f.key}>
                  <Show
                    when={f.control === "toggle"}
                    fallback={<Button square size="xs" icon={Pencil} label={`Override ${f.label} for ${p.rule.rule}`} title={`Override ${f.label.toLowerCase()} here`} disabled={busy()} onClick={() => begin(f)} />}
                  >
                    {/* The rule's own switch is global: a rule disabled in the
                        catalog is enabled nowhere, so only a disable inherited
                        from a product or standard can be lifted here. */}
                    <Show when={toggleOffered(f.key)}>
                    <Button
                      size="xs"
                      intent={value(f.key) === "true" ? "warn" : "ok"}
                      label={`${value(f.key) === "true" ? "Disable" : "Enable"} ${p.rule.rule} here`}
                      title={value(f.key) === "true" ? `Disable ${ruleName()} here alone` : `Enable ${ruleName()} here`}
                      disabled={busy()}
                      onClick={() => void send(f.key, overrideBody(p.rule.kind, "enabled", value(f.key) === "true" ? "false" : "true"))}
                    >
                      {value(f.key) === "true" ? "Disable here" : "Enable here"}
                    </Button>
                    </Show>
                  </Show>
                  <Show when={origin(f.key).overridden}>
                    <Button square size="xs" icon={RotateCcw} label={`Inherit ${f.label} for ${p.rule.rule}`} title="Inherit again: drop the override here" disabled={busy()} onClick={() => void send(f.key, clearBody(p.rule.kind, f.key))} />
                  </Show>
                </Show>
              </span>
            </li>
          )}
        </For>
      </ul>
      <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
    </div>
  );
}

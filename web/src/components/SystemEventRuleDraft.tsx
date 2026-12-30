import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { RULE_FIELD_LABELS } from "../lib/rule_words";
import SeverityOptions from "./SeverityOptions";
import { changedKeys, type Units } from "../lib/follow_server";
import { isDuration } from "../lib/rule_bindings";
import type { StandardRuleSpec } from "../lib/standard_rules";
import type { SystemEventRuleBody } from "../api/api.gen";

// The authoring form a system event rule is written in (#3211, #3329), shared
// by the standard's Rules panel and the Event rules page: its label,
// criteria over the slots, sustains as durations, severity (or events only)
// and message. specOf checks a draft and turns it into the fields a write
// sends; a refusal reads as one sentence, before any write.

// The rule a draft starts from: a catalog rule or a standard's effective one.
type DraftSource = Pick<SystemEventRuleBody, "fire_criteria" | "clear_criteria" | "fire_sustain" | "clear_sustain"> &
  Partial<Pick<SystemEventRuleBody, "label" | "severity" | "message" | "description">>;

export type RuleDraft = {
  label: string;
  fire: string;
  clear: string;
  fireSustain: string;
  clearSustain: string;
  severity: string;
  message: string;
  description: string;
};

export const draftOf = (r?: DraftSource): RuleDraft => ({
  label: r?.label ?? "",
  fire: r?.fire_criteria.expr ?? "",
  clear: r?.clear_criteria?.expr ?? "",
  fireSustain: r?.fire_sustain ?? "0s",
  clearSustain: r?.clear_sustain ?? "0s",
  severity: r?.severity ?? "",
  message: r?.message ?? "",
  description: r?.description ?? "",
});

// sustainOf is a sustain as typed, a Go duration ("" is at once), or null
// when it is not one.
const sustainOf = (v: string): string | null => {
  const t = v.trim();
  if (t === "" || t === "0") return "0s";
  return isDuration(t) ? t : null;
};

// How a save makes the draft's fields (lib/follow_server). The two criteria are
// one field to a read and a save.
const trimmed = (k: keyof RuleDraft) => ({ keys: [k], sent: (d: RuleDraft) => d[k].trim() });
const sustained = (k: "fireSustain" | "clearSustain") => ({ keys: [k], sent: (d: RuleDraft) => sustainOf(d[k]) ?? d[k] });
export const DRAFT_UNITS: Units<RuleDraft> = [
  { keys: ["fire", "clear"], sent: (d) => [d.fire.trim(), d.clear.trim()] },
  trimmed("label"), trimmed("description"), trimmed("message"),
  sustained("fireSustain"), sustained("clearSustain"),
];

// The write's name for each of the draft's fields.
const WIRE: Record<keyof RuleDraft, keyof StandardRuleSpec> = {
  label: "label", description: "description", message: "message", severity: "severity",
  fire: "fire_criteria", clear: "clear_criteria", fireSustain: "fire_sustain", clearSustain: "clear_sustain",
};

// changedSpec is the part of a checked draft a save sends.
export function changedSpec(base: RuleDraft, d: RuleDraft, spec: StandardRuleSpec): Partial<StandardRuleSpec> {
  // The form may hold more than the draft (a name, event types), so those keys
  // are left to it.
  return Object.fromEntries(changedKeys(base, d, DRAFT_UNITS).filter((k) => k in WIRE).map((k) => [WIRE[k], spec[WIRE[k]]]));
}

// specOf checks a draft and turns it into the body: a refusal reads as one
// sentence, before any write.
export function specOf(d: RuleDraft): StandardRuleSpec | string {
  if (!d.fire.trim()) return "A rule needs fire criteria.";
  const fs = sustainOf(d.fireSustain);
  const cs = sustainOf(d.clearSustain);
  if (fs === null || cs === null) return "A sustain is a duration, e.g. 30s or 5m.";
  return {
    label: d.label.trim(),
    description: d.description.trim(),
    fire_criteria: d.fire.trim(),
    clear_criteria: d.clear.trim(),
    fire_sustain: fs,
    clear_sustain: cs,
    severity: d.severity,
    message: d.message.trim(),
  };
}

export function ErrorLine(p: { message: string | null }): JSX.Element {
  return (
    <Show when={p.message}>
      <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{p.message}</span></div>
    </Show>
  );
}

// RuleDraftFields is the form a rule's edit and the add row share. `who`
// names the rule in each control's accessible name.
export function RuleDraftFields(p: { draft: RuleDraft; onDraft: (d: RuleDraft) => void; who: string; actions: JSX.Element }): JSX.Element {
  const set = (k: keyof RuleDraft) => (e: { currentTarget: { value: string } }) => p.onDraft({ ...p.draft, [k]: e.currentTarget.value });
  return (
    <div class="flex flex-col gap-1.5">
      <input class="input input-bordered input-sm w-full" placeholder="Label, e.g. No picture on the display" aria-label={`Label for ${p.who}`} value={p.draft.label} onInput={set("label")} />
      <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} placeholder={'Fires when, e.g. slot.display["power"] == "on"'} aria-label={`Fire criteria for ${p.who}`} value={p.draft.fire} onInput={set("fire")} />
      <textarea class="textarea textarea-bordered w-full font-data text-xs" rows={2} placeholder="Clears when (empty: when fire no longer holds)" aria-label={`Clear criteria for ${p.who}`} value={p.draft.clear} onInput={set("clear")} />
      <div class="flex flex-wrap items-center gap-1.5">
        <select class="select select-bordered select-sm w-36" aria-label={`Severity for ${p.who}`} value={p.draft.severity} onChange={set("severity")}>
          <SeverityOptions selected={p.draft.severity} />
        </select>
        <label class="flex items-center gap-1 text-[11px] text-faint">
          {RULE_FIELD_LABELS.fireSustain.toLowerCase()}
          <input class="input input-bordered input-sm w-20 font-data" placeholder="30s" aria-label={`Fire sustain for ${p.who}`} value={p.draft.fireSustain} onInput={set("fireSustain")} />
        </label>
        <label class="flex items-center gap-1 text-[11px] text-faint">
          {RULE_FIELD_LABELS.clearSustain.toLowerCase()}
          <input class="input input-bordered input-sm w-20 font-data" placeholder="30s" aria-label={`Clear sustain for ${p.who}`} value={p.draft.clearSustain} onInput={set("clearSustain")} />
        </label>
        <span class="ml-auto flex items-center gap-1">{p.actions}</span>
      </div>
      <input class="input input-bordered input-sm w-full" placeholder="Alarm message (empty: the label)" aria-label={`Message for ${p.who}`} value={p.draft.message} onInput={set("message")} />
    </div>
  );
}


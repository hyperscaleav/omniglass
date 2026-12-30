import { describe, it, expect } from "vitest";
import { changedKeys, readFields, type Units } from "./follow_server";
import { changedBody, draftFromRule, ruleUnits, type EventRule, type RuleDraft } from "./event_rules";
import { DRAFT_UNITS, changedSpec, draftOf, specOf, type RuleDraft as SlotDraft } from "../components/SystemEventRuleDraft";

// Walks every field of each rule form: a read holds what was typed if and only
// if a save would send it. A field the form holds and a save leaves out is the
// page showing one rule and the store holding another.

// What a person can leave in a box: a new value, the old one with a space, the
// old one written another way, or a switch flipped.
const typings = (was: unknown): unknown[] => {
  if (typeof was === "boolean") return [!was];
  if (typeof was === "string") return [`${was} `, `${was}x`, "", "85", "0", "0s", `${was}.00`, "custom", "opposite"];
  return ["value == 1", null];
};

function walk<D extends object>(name: string, bases: [string, D][], units: Units<D>, sends: (d: D, base: D) => boolean) {
  describe(name, () => {
    for (const [which, base] of bases) {
      // The broken flags are the server's word, not something a person types.
      for (const key of (Object.keys(base) as (keyof D)[]).filter((k) => !String(k).endsWith("Broken"))) {
        it(`${which}: ${String(key)} is held on a read only if a save sends it`, () => {
          for (const value of typings(base[key])) {
            const draft = { ...base, [key]: value };
            // Someone else changes every field.
            const server = Object.fromEntries(Object.entries(base).map(([k, v]) => [k, typeof v === "boolean" ? !v : `theirs-${k}`])) as D;
            // Held: the read did not move the base to the server's value.
            const held = readFields(base, draft, server, units).base[key] !== server[key];
            expect({ value, held }).toEqual({ value, held: sends(draft, base) });
          }
        });
      }
    }
  });
}

const stored = {
  name: "hot", sample_key: "temperature-c", sample_lane: "metric", fire_criteria: { expr: "value > 90.0" },
  fire_sustain: "1m0s", clear_sustain: "30s", severity: "average", fire_event_type: "rule-fired", enabled: true,
} as unknown as EventRule;
const bare = { ...draftFromRule(stored), previewAt: null } as RuleDraft;
const cleared = { ...draftFromRule({ ...stored, clear_criteria: { expr: "value < 35.0" } } as EventRule), previewAt: null } as RuleDraft;
walk<RuleDraft>("an event rule", [["no clear", bare], ["a clear of its own", cleared]], ruleUnits(), (d, base) =>
  d.name.trim() !== base.name || Object.keys(changedBody(d, base, undefined, "save")).length > 0);

const slot = draftOf({ label: "L", fire_criteria: { expr: "a == 1" }, clear_criteria: { expr: "a == 0" }, fire_sustain: "30s", clear_sustain: "0s", severity: "high" } as Parameters<typeof draftOf>[0]);
walk<SlotDraft>("a system event rule and a standard's", [["a rule", slot]], DRAFT_UNITS, (d, base) => {
  const spec = specOf(d);
  // A draft a save refuses is still the person's: it is held.
  return typeof spec === "string" ? changedKeys(base, d, DRAFT_UNITS).length > 0 : Object.keys(changedSpec(base, d, spec)).length > 0;
});

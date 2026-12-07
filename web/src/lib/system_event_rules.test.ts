import { describe, it, expect } from "vitest";
import { systemPreviewBody, type SystemEventRule } from "./system_event_rules";

const dark = {
  name: "dark", namespace: "local",
  fire_criteria: { expr: 'slot.projection["signal-state"] == "absent"' },
  clear_criteria: { expr: 'slot.projection["signal-state"] == "present"' },
} as unknown as SystemEventRule;

describe("a system rule's preview body", () => {
  it("sends a new rule's criteria, and an edit's only where it changed them (#3333)", () => {
    const fire = 'slot.projection["signal-state"] != "present"';
    expect(systemPreviewBody(undefined, { kind: "standard", ref: "classroom" }, { fire, clear: "" })).toEqual({
      standard: "classroom", fire_criteria: { expr: fire },
    });
    // An untouched edit form sends no criteria, so each system evaluates by
    // what its bindings put in force there, overrides included.
    const untouched = { fire: dark.fire_criteria.expr, clear: dark.clear_criteria?.expr ?? "" };
    expect(systemPreviewBody(dark, null, untouched)).toEqual({ name: "dark" });
    expect(systemPreviewBody(dark, null, { ...untouched, fire })).toEqual({ name: "dark", fire_criteria: { expr: fire } });
    expect(systemPreviewBody(dark, null, { ...untouched, clear: fire })).toEqual({ name: "dark", clear_criteria: { expr: fire } });
  });

  it("sends clear_negates when the draft empties a saved clear, as the save does", () => {
    const untouched = { fire: dark.fire_criteria.expr, clear: dark.clear_criteria?.expr ?? "" };
    expect(systemPreviewBody(dark, null, { ...untouched, clear: "  " })).toEqual({ name: "dark", clear_negates: true });
    // A rule with no saved clear, or a new rule, sends nothing for an empty one.
    const opposite = { ...dark, clear_criteria: undefined } as SystemEventRule;
    expect(systemPreviewBody(opposite, null, { ...untouched, clear: "" })).toEqual({ name: "dark" });
    expect(systemPreviewBody(undefined, null, { ...untouched, clear: "" })).not.toHaveProperty("clear_negates");
  });
});

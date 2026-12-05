import { describe, expect, it } from "vitest";
import { bindingVerdict, readingWords, readsWords, ruleLabel } from "./standard_rules";

describe("standard rules in words (#3211)", () => {
  it("reads a rule by its label, else its name", () => {
    expect(ruleLabel({ name: "no-picture", label: "No picture" })).toBe("No picture");
    expect(ruleLabel({ name: "no-picture", label: "" })).toBe("no-picture");
  });
  it("lists the keys a rule reads, slot by slot", () => {
    expect(readsWords([{ slot: "display", key: "power" }, { slot: "source", key: "signal" }, { slot: "display", key: "input" }])).toBe("display: power, input; source: signal");
    expect(readsWords(null)).toBe("");
  });
  it("says what a binding would do, or why the rule does not apply", () => {
    expect(bindingVerdict({ applies: true, would: "fire" })).toBe("would fire");
    expect(bindingVerdict({ applies: false, would: "hold", missing: "slot source has no member" })).toBe("not applicable: slot source has no member");
    expect(bindingVerdict({ applies: true, would: "hold", error: "no such key" })).toBe("error: no such key");
  });
  it("words a slot's reading, an instanced key one value per instance", () => {
    expect(readingWords({ slot: "display", values: { power: "on" }, instances: { "input-signal": { hdmi1: "true" } }, expected_input: "hdmi1" }))
      .toBe("power = on, input-signal[hdmi1] = true, expected_input = hdmi1");
  });
});

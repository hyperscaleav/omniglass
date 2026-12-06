import { describe, it, expect } from "vitest";
import { uuidFor } from "./testids";
import {
  KINDS,
  ENTITIES,
  bindBody,
  bindingFor,
  bindingWords,
  clearBody,
  fieldOrigin,
  normalizeBinding,
  normalizeEffective,
  overrideBody,
  overriddenHere,
  overrideError,
  viaWords,
} from "./rule_bindings";

// The rule binding model in the console (#3257): one set of pure helpers that
// every rule kind configures. Four kinds, one shape: a binding names a point
// and carries overrides; an effective rule says, field by field, where its
// value came from.

describe("the kinds and entities", () => {
  it("binds component rules to products and components, system rules to standards and systems", () => {
    expect(KINDS["component-event"].points).toEqual(["product", "component"]);
    expect(KINDS["component-calc"].points).toEqual(["product", "component"]);
    expect(KINDS["system-event"].points).toEqual(["standard", "system"]);
    expect(KINDS["system-calc"].points).toEqual(["standard", "system"]);
  });

  it("lists each entity's rule kinds, event rules first", () => {
    expect(ENTITIES.product.kinds).toEqual(["component-event", "component-calc"]);
    expect(ENTITIES.component.kinds).toEqual(["component-event", "component-calc"]);
    expect(ENTITIES.standard.kinds).toEqual(["system-event", "system-calc"]);
    expect(ENTITIES.system.kinds).toEqual(["system-event", "system-calc"]);
  });

  it("overrides the same fields at both tiers of a family", () => {
    const keys = (k: keyof typeof KINDS) => KINDS[k].fields.map((f) => f.key);
    expect(keys("component-event")).toEqual(keys("system-event"));
    expect(keys("component-event")).toEqual(["enabled", "severity", "fire_criteria", "fire_sustain", "clear_criteria", "clear_sustain"]);
    expect(keys("component-calc")).toEqual(["enabled", "reduce"]);
    expect(keys("system-calc")).toEqual(["enabled", "reduce"]);
  });
});

describe("normalizeEffective", () => {
  it("reads a component event rule's values as text, with each field's origin", () => {
    const e = normalizeEffective("component-event", {
      rule: "too-hot", rule_namespace: "local", sample_key: "temperature-c", enabled: true, severity: "high",
      fire_criteria: { expr: "value > 40" }, fire_sustain: "30s", clear_sustain: "0s",
      fields: { severity: { from: "component", binding_id: uuidFor("b1") }, enabled: { from: "rule" } },
      bound_via: ["product", "component"],
    });
    expect(e.values).toMatchObject({ enabled: "true", severity: "high", fire_criteria: "value > 40", fire_sustain: "30s", clear_sustain: "0s", clear_criteria: "" });
    expect(e.from.severity).toEqual({ from: "component", bindingId: uuidFor("b1") });
    expect(e.from.fire_criteria).toEqual({ from: "rule" });
    expect(e.subject).toBe("temperature-c");
    expect(e.boundVia).toEqual(["product", "component"]);
  });

  it("reads a system event rule's sustains as seconds and keeps its label and problem", () => {
    const e = normalizeEffective("system-event", {
      rule: "no-picture", rule_namespace: "local", label: "No picture", enabled: false, fire_criteria: "x", fire_sustain_seconds: 30,
      clear_sustain_seconds: 0, compile_error: "slot gone", fields: {}, bound_via: ["standard"], official: false, reads: [], explains: [], fire_event_type: "rule-fired",
    });
    expect(e.values).toMatchObject({ enabled: "false", fire_sustain: "30", clear_sustain: "0", severity: "" });
    expect(e.label).toBe("No picture");
    expect(e.problem).toBe("slot gone");
  });

  it("reads a calc rule's reduce and names the key it writes", () => {
    const e = normalizeEffective("component-calc", {
      rule: "tcp-worst", rule_namespace: "local", output_key: "tcp-worst", enabled: true, reduce: { expr: "max(tcp)" },
      fields: { reduce: { from: "product", binding_id: "p1" } }, bound_via: ["product"], calc_error: { field: "reduce", message: "bad" },
    });
    expect(e.values).toEqual({ enabled: "true", reduce: "max(tcp)" });
    expect(e.subject).toBe("tcp-worst");
    expect(e.problem).toBe("bad");
  });
});

describe("normalizeBinding", () => {
  it("reads an event rule binding's point, name and set overrides", () => {
    const b = normalizeBinding("component-event", {
      id: uuidFor("b1"), rule: "too-hot", rule_namespace: "local", point: "component", component: "display-1", address: "component:display-1",
      official: false, overrides: { severity: "high", fire_sustain: "1m0s", fire_criteria: { expr: "value > 50" } }, created_at: "", updated_at: "",
    });
    expect(b).toMatchObject({ id: uuidFor("b1"), point: "component", name: "display-1", official: false });
    expect(b.overrides).toEqual({ severity: "high", fire_sustain: "1m0s", fire_criteria: "value > 50" });
  });

  it("reads a system binding's standard and its seconds", () => {
    const b = normalizeBinding("system-event", {
      id: uuidFor("b2"), rule: "r", rule_namespace: "local", point: "standard", standard: "meeting-room", address: "standard:meeting-room",
      overrides: { enabled: false, clear_sustain_seconds: 60 }, created_at: "", updated_at: "",
    });
    expect(b).toMatchObject({ point: "standard", name: "meeting-room", official: false });
    expect(b.overrides).toEqual({ enabled: "false", clear_sustain: "60" });
  });

  it("reads a calc binding's point name and reduce", () => {
    const b = normalizeBinding("system-calc", {
      id: uuidFor("b3"), rule: "r", rule_namespace: "local", point: "system", point_name: "boardroom", address: "system:boardroom",
      overrides: { reduce: { expr: "sum(x)" } }, created_at: "", updated_at: "",
    });
    expect(b).toMatchObject({ point: "system", name: "boardroom" });
    expect(b.overrides).toEqual({ reduce: "sum(x)" });
  });
});

describe("fieldOrigin", () => {
  it("says a field set at the entity's own point is overridden here", () => {
    expect(fieldOrigin({ from: "component", bindingId: "b" }, "component", {})).toEqual({ overridden: true, words: "overridden here" });
  });

  it("names the rule a field inherits from", () => {
    expect(fieldOrigin({ from: "rule" }, "component", { rule: "too-hot" })).toEqual({ overridden: false, words: "from the rule", source: "rule too-hot" });
  });

  it("names the product or standard a field inherits from", () => {
    expect(fieldOrigin({ from: "product" }, "component", { parent: "Kestrel VRoom" })).toEqual({ overridden: false, words: "from its product", source: "product Kestrel VRoom" });
    expect(fieldOrigin({ from: "standard" }, "system", { parent: "Meeting room" })).toEqual({ overridden: false, words: "from its standard", source: "standard Meeting room" });
  });

  it("names the transport a probe rule's field comes from", () => {
    expect(fieldOrigin({ from: "transport" }, "component", { transport: "tcp" })).toEqual({ overridden: false, words: "from transport tcp", source: "transport tcp" });
  });

  it("reads an unknown origin as the rule's own value", () => {
    expect(fieldOrigin(undefined, "product", {})).toMatchObject({ overridden: false, words: "from the rule" });
  });
});

describe("overrideBody and clearBody", () => {
  it("writes each component event field in its wire shape", () => {
    expect(overrideBody("component-event", "enabled", "false")).toEqual({ enabled: false });
    expect(overrideBody("component-event", "severity", "high")).toEqual({ severity: "high" });
    expect(overrideBody("component-event", "fire_criteria", " value > 3 ")).toEqual({ fire_criteria: { expr: "value > 3" } });
    expect(overrideBody("component-event", "fire_sustain", "30s")).toEqual({ fire_sustain: "30s" });
  });

  it("writes a system event rule's criteria as text and its sustains as seconds", () => {
    expect(overrideBody("system-event", "clear_criteria", "a == 1")).toEqual({ clear_criteria: "a == 1" });
    expect(overrideBody("system-event", "fire_sustain", "45")).toEqual({ fire_sustain_seconds: 45 });
  });

  it("writes a calc reduce as an expression", () => {
    expect(overrideBody("component-calc", "reduce", "max(x)")).toEqual({ reduce: { expr: "max(x)" } });
  });

  it("inherits again with null, or an empty object for an expression object", () => {
    expect(clearBody("component-event", "severity")).toEqual({ severity: null });
    expect(clearBody("component-event", "fire_criteria")).toEqual({ fire_criteria: {} });
    expect(clearBody("system-event", "fire_criteria")).toEqual({ fire_criteria: null });
    expect(clearBody("system-event", "clear_sustain")).toEqual({ clear_sustain_seconds: null });
    expect(clearBody("system-calc", "reduce")).toEqual({ reduce: {} });
    expect(clearBody("component-calc", "enabled")).toEqual({ enabled: null });
  });
});

describe("overrideError", () => {
  it("takes a Go duration for a component sustain and whole seconds for a system one", () => {
    expect(overrideError("component-event", "fire_sustain", "30s")).toBeUndefined();
    expect(overrideError("component-event", "fire_sustain", "30")).toMatch(/duration/);
    expect(overrideError("system-event", "fire_sustain", "30")).toBeUndefined();
    expect(overrideError("system-event", "fire_sustain", "1.5")).toMatch(/whole number/);
  });

  it("needs an expression and a severity to say something", () => {
    expect(overrideError("component-calc", "reduce", "  ")).toMatch(/expression/);
    expect(overrideError("component-event", "severity", "")).toMatch(/level/);
  });
});

describe("bindBody", () => {
  it("names the point the binding is made on", () => {
    expect(bindBody("product", "builtin/kestrel")).toEqual({ product: "builtin/kestrel" });
    expect(bindBody("component", "c-uuid")).toEqual({ component: "c-uuid" });
    expect(bindBody("standard", "local/meeting-room")).toEqual({ standard: "local/meeting-room" });
    expect(bindBody("system", "s-uuid", { severity: "high" })).toEqual({ system: "s-uuid", severity: "high" });
  });
});

describe("bindingFor", () => {
  const bs = [
    { id: uuidFor("1"), address: "product:kestrel", point: "product" as const, name: "kestrel", official: true, overrides: {} },
    { id: uuidFor("2"), address: "component:display-1", point: "component" as const, name: "display-1", official: false, overrides: {} },
  ];
  it("finds the binding at the entity's own point by its name", () => {
    expect(bindingFor(bs, "component", ["display-1"])?.id).toBe(uuidFor("2"));
    expect(bindingFor(bs, "product", ["kestrel", "builtin/kestrel"])?.id).toBe(uuidFor("1"));
    expect(bindingFor(bs, "component", ["display-2"])).toBeUndefined();
  });
});

describe("words", () => {
  it("says how a rule reaches an entity", () => {
    expect(viaWords(["component"], "component")).toBe("bound here");
    expect(viaWords(["product"], "component")).toBe("through its product");
    expect(viaWords(["product", "component"], "component")).toBe("bound here and through its product");
    expect(viaWords(["transport:tcp"], "component")).toBe("through transport tcp");
    expect(viaWords(["standard"], "system")).toBe("through its standard");
    expect(viaWords(["product"], "product")).toBe("bound here");
  });

  it("summarizes a binding's overrides, or says it inherits everything", () => {
    expect(bindingWords("component-event", {})).toBe("inherits every field");
    expect(bindingWords("component-event", { enabled: "false" })).toBe("disabled here");
    expect(bindingWords("component-event", { severity: "high", fire_sustain: "1m0s" })).toBe("severity high, fire after 1m0s");
    expect(bindingWords("system-event", { clear_sustain: "60" })).toBe("clear after 60s");
    expect(bindingWords("component-calc", { reduce: "max(x)" })).toBe("reduce max(x)");
  });

  it("counts the fields overridden at a point", () => {
    expect(overriddenHere({ enabled: { from: "rule" }, severity: { from: "component" }, fire_sustain: { from: "component" } }, "component")).toBe(2);
  });
});

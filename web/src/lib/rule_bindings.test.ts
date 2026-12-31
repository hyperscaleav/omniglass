import { describe, it, expect } from "vitest";
import { uuidFor } from "./testids";
import {
  KINDS,
  ENTITIES,
  bindBody,
  bindingWords,
  boundNowhereWords,
  clearBody,
  fieldOrigin,
  normalizeBinding,
  normalizeEffective,
  overrideBody,
  overriddenHere,
  overrideError,
  sustainText,
  viaWords,
} from "./rule_bindings";

// The rule binding model in the console (#3257): one set of pure helpers that
// every rule kind configures. Four kinds, one shape: a binding names a point
// and carries overrides; an effective rule says, field by field, where its
// value came from.

describe("the kinds and entities", () => {
  it("binds component rules to products and components, an event rule to a transport too, system rules to standards and systems", () => {
    expect(KINDS["component-event"].points).toEqual(["product", "component", "transport"]);
    expect(KINDS["component-calc"].points).toEqual(["product", "component"]);
    expect(KINDS["system-event"].points).toEqual(["standard", "system"]);
    expect(KINDS["system-calc"].points).toEqual(["standard", "system"]);
  });

  it("lists each entity's rule kinds, event rules first", () => {
    expect(ENTITIES.product.kinds).toEqual(["component-event", "component-calc"]);
    expect(ENTITIES.component.kinds).toEqual(["component-event", "component-calc"]);
    expect(ENTITIES.standard.kinds).toEqual(["system-event", "system-calc"]);
    expect(ENTITIES.system.kinds).toEqual(["system-event", "system-calc"]);
    expect(ENTITIES.transport.kinds).toEqual(["component-event"]);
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
  it("names the binding at the entity read by its id, and whether it ships", () => {
    const e = normalizeEffective("component-calc", {
      rule: "r", rule_namespace: "local", output_key: "k", enabled: true, reduce: { expr: "max(x)" }, fields: {}, bound_via: ["component"],
      here_binding_id: uuidFor("here"), here_binding_official: true,
    });
    expect(e).toMatchObject({ hereId: uuidFor("here"), hereOfficial: true });
  });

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
    expect(e.hereId).toBeUndefined();
    expect(e.subject).toBe("temperature-c");
    expect(e.boundVia).toEqual(["product", "component"]);
  });

  it("reads a system event rule in the component's shape, keeping its label and problem", () => {
    const e = normalizeEffective("system-event", {
      rule: "no-picture", rule_id: uuidFor("ser"), rule_namespace: "local", label: "No picture", enabled: false, fire_criteria: { expr: "x" }, fire_sustain: "30s",
      clear_sustain: "0s", criteria_error: { message: "slot gone" }, fields: {}, bound_via: ["standard"], official: false, reads: [], explains: [], fire_event_type: "rule-fired",
    });
    expect(e.values).toMatchObject({ enabled: "false", fire_criteria: "x", fire_sustain: "30s", clear_sustain: "0s", severity: "" });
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
  it("reads an event rule bindings view row: the point by uuid and name, its overrides and the caller's actions", () => {
    const b = normalizeBinding({ actions: ["update", "delete"], binding: {
      id: uuidFor("b1"), rule: "too-hot", rule_namespace: "local", point: "component", component: "display-1", point_id: uuidFor("display-1"), point_name: "display-1",
      address: "component:display-1", official: false,
      overrides: { severity: "high", fire_sustain: "1m0s", fire_criteria: { expr: "value > 50" } }, created_at: "", updated_at: "",
    } });
    expect(b).toMatchObject({ id: uuidFor("b1"), point: "component", pointId: uuidFor("display-1"), name: "display-1", official: false, actions: ["update", "delete"] });
    expect(b.overrides).toEqual({ severity: "high", fire_sustain: "1m0s", fire_criteria: "value > 50" });
  });

  it("reads a system binding's standard and its overrides in the one shape", () => {
    const b = normalizeBinding({ actions: [], binding: {
      id: uuidFor("b2"), rule: "r", rule_namespace: "local", point: "standard", standard: "meeting-room", point_id: uuidFor("std"), point_name: "meeting-room",
      address: "standard:meeting-room", official: true, overrides: { enabled: false, clear_sustain: "1m0s", fire_criteria: { expr: "x" } }, created_at: "", updated_at: "",
    } });
    // Every kind's binding says whether it shipped (#3329), a system one too.
    expect(b).toMatchObject({ point: "standard", pointId: uuidFor("std"), name: "meeting-room", official: true, actions: [] });
    expect(b.overrides).toEqual({ enabled: "false", clear_sustain: "1m0s", fire_criteria: "x" });
  });

  it("reads a calc binding's point and reduce", () => {
    const b = normalizeBinding({ actions: ["update", "delete"], binding: {
      id: uuidFor("b3"), rule: "r", rule_namespace: "local", point: "system", point_name: "boardroom", point_id: uuidFor("sys"), address: "system:boardroom",
      official: true, overrides: { reduce: { expr: "sum(x)" } }, created_at: "", updated_at: "",
    } });
    expect(b).toMatchObject({ point: "system", pointId: uuidFor("sys"), name: "boardroom", official: true });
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

  it("names a field set where the rule is bound to every system", () => {
    expect(fieldOrigin({ from: "platform" }, "standard", {})).toEqual({ overridden: false, words: "from every system", source: "the binding to every system" });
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

  it("writes a system event rule's fields in the same shape as a component's (#3329)", () => {
    expect(overrideBody("system-event", "clear_criteria", "a == 1")).toEqual({ clear_criteria: { expr: "a == 1" } });
    expect(overrideBody("system-event", "fire_sustain", "45s")).toEqual({ fire_sustain: "45s" });
  });

  it("writes a calc reduce as an expression", () => {
    expect(overrideBody("component-calc", "reduce", "max(x)")).toEqual({ reduce: { expr: "max(x)" } });
  });

  it("inherits again with null, or an empty object for an expression object", () => {
    expect(clearBody("component-event", "severity")).toEqual({ severity: null });
    expect(clearBody("component-event", "fire_criteria")).toEqual({ fire_criteria: {} });
    expect(clearBody("system-event", "fire_criteria")).toEqual({ fire_criteria: {} });
    expect(clearBody("system-event", "clear_sustain")).toEqual({ clear_sustain: null });
    expect(clearBody("system-calc", "reduce")).toEqual({ reduce: {} });
    expect(clearBody("component-calc", "enabled")).toEqual({ enabled: null });
  });
});

describe("overrideError", () => {
  it("takes a Go duration for a sustain on either event kind", () => {
    expect(overrideError("component-event", "fire_sustain", "30s")).toBeUndefined();
    expect(overrideError("component-event", "fire_sustain", "30")).toMatch(/duration/);
    expect(overrideError("system-event", "fire_sustain", "1m30s")).toBeUndefined();
    expect(overrideError("system-event", "fire_sustain", "30")).toMatch(/duration/);
  });

  it("needs an expression and a severity to say something", () => {
    expect(overrideError("component-calc", "reduce", "  ")).toMatch(/expression/);
    expect(overrideError("component-event", "severity", "")).toMatch(/level/);
  });
});

describe("bindBody", () => {
  it("names the point the binding is made on, by uuid", () => {
    expect(bindBody("product", uuidFor("kestrel"))).toEqual({ product: uuidFor("kestrel") });
    expect(bindBody("component", "c-uuid")).toEqual({ component: "c-uuid" });
    // A transport is named, not a row: the code registry the binary ships.
    expect(bindBody("transport", "icmp")).toEqual({ transport: "icmp" });
    expect(bindBody("standard", uuidFor("meeting-room"))).toEqual({ standard: uuidFor("meeting-room") });
    expect(bindBody("system", "s-uuid", { severity: "high" })).toEqual({ system: "s-uuid", severity: "high" });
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
    // The rules that ship are bound once, to every system (#3645).
    expect(viaWords(["platform"], "standard")).toBe("bound to every system");
    expect(viaWords(["platform", "standard"], "standard")).toBe("bound here and to every system");
  });

  it("summarizes a binding's overrides, and says nothing for one that overrides none", () => {
    expect(bindingWords({})).toBe("");
    expect(bindingWords({ enabled: "false" })).toBe("disabled here");
    expect(bindingWords({ severity: "high", fire_sustain: "1m0s" })).toBe("severity high, fire after 1m0s");
    expect(bindingWords({ clear_sustain: "1m0s" })).toBe("clear after 1m0s");
    expect(bindingWords({ reduce: "max(x)" })).toBe("reduce max(x)");
  });

  it("says a sustain as written, nothing at all at once", () => {
    expect(sustainText("1m0s")).toBe("1m0s");
    expect(sustainText("0")).toBe("at once");
    expect(sustainText("0s")).toBe("at once");
  });

  it("says a rule bound nowhere in its kind's points, from the entity table", () => {
    expect(boundNowhereWords("component-event")).toBe("Bound nowhere, so it evaluates nothing. Bind it to a product to cover every component built from it, to a transport to cover every component with an endpoint on it, or to one component.");
    expect(boundNowhereWords("component-calc")).toBe("Bound nowhere, so it evaluates nothing. Bind it to a product to cover every component built from it, or to one component.");
    expect(boundNowhereWords("system-calc")).toBe("Bound nowhere, so it evaluates nothing. Bind it to a standard to cover every system built to it, or to one system.");
  });

  it("words each entity's empty state and bind choice from its row", () => {
    expect(ENTITIES.product.empty("calc rule")).toBe("No calc rule is bound to this product. Bind one to evaluate it on every component built from it.");
    expect(ENTITIES.system.empty("system event rule")).toBe("No system event rule applies here. Bind one to evaluate it on this system alone.");
    expect([ENTITIES.product.choice, ENTITIES.component.choice, ENTITIES.standard.choice, ENTITIES.system.choice, ENTITIES.transport.choice]).toEqual(["A product", "One component", "A standard", "One system", "A transport"]);
  });

  it("links every kind's rule to its catalog page, a system event rule's too (#3329)", () => {
    expect(KINDS["component-event"].page).toBe("event_rule");
    expect(KINDS["component-calc"].page).toBe("calc_rule");
    expect(KINDS["system-calc"].page).toBe("system_calc_rule");
    expect(KINDS["system-event"].page).toBe("system_event_rule");
  });

  it("counts the fields overridden at a point", () => {
    expect(overriddenHere({ enabled: { from: "rule" }, severity: { from: "component" }, fire_sustain: { from: "component" } }, "component")).toBe(2);
  });
});

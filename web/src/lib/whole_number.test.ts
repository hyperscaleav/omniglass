import { describe, expect, it } from "vitest";
import { parseInput, valueError } from "./variables";
import { validateField, constraintFor } from "./settingsValidation";
import { readControl } from "./command_form";
import { readCommandValue } from "./commands";
import { readValue, shortForm } from "./event_rules";
import { readSettleWindow } from "./command_types";
import { validateLevelDraft } from "./severity";
import { whatIfErrors } from "./capacity";
import { overrideBody } from "./system_slots";
import { buildSpec } from "../components/SlotEditor";
import { parsePrecision } from "../pages/Metrics";

// #4386: the browser holds whole numbers exactly only up to
// 9007199254740991. A larger one changes as it is read, so every place that
// turns typed text into a number refuses it and names the limit.

const LIMIT = /9007199254740991/;
const BIG = ["9007199254740992", "9007199254740993", "99999999999999999999", "-9007199254740993", "+9007199254740993", "0009007199254740993", "  9007199254740993  ", "1e20", "1e400"];
const FINE = ["0", "-0", "5", "+5", "007", " 30 ", "1.0", "1e3", "1.5e1", "9007199254740991", "-9007199254740991"];
// Each rounds to a whole number as it is read.
const ROUNDS = ["1.0000000000000000001", "2.9999999999999999", "1e-400"];

// What parseInput throws carries its words as the detail a form shows.
const refusal = (run: () => unknown): string => {
  try {
    run();
  } catch (e) {
    return (e as { detail?: string }).detail ?? `no detail: ${String(e)}`;
  }
  return "accepted";
};

describe("a whole number field", () => {
  it.each(BIG)("refuses %j and names the limit", (text) => {
    expect(valueError("int", text)).toMatch(LIMIT);
    expect(refusal(() => parseInput("int", text))).toMatch(LIMIT);
  });

  it.each(FINE)("takes %j", (text) => {
    expect(valueError("int", text)).toBeNull();
    expect(parseInput("int", text)).toBe(Number(text));
  });

  it.each(ROUNDS)("refuses %j, which is not a whole number", (text) => {
    expect(valueError("int", text)).toBe("Type a whole number, like 30.");
    expect(refusal(() => parseInput("int", text))).toBe("Type a whole number, like 30.");
  });

  it("leaves a decimal field alone", () => {
    expect(parseInput("float", "1e20")).toBe(1e20);
    expect(parseInput("float", "0.1")).toBe(0.1);
  });
});

describe("a number inside a JSON value", () => {
  it.each([
    "9007199254740993",
    '{"a":9007199254740993}',
    '{"a":-9007199254740993}',
    "[1, 2, 99999999999999999999]",
    '{"a":{"b":[1e20]}}',
    '{"a\\"b": 9007199254740993}',
    '["\\\\", 9007199254740993]',
    "9007199254740993.5",
  ])("is refused in %s", (text) => {
    expect(valueError("json", text)).toMatch(LIMIT);
    expect(refusal(() => parseInput("json", text))).toMatch(LIMIT);
  });

  it.each([
    "0.1",
    '{"a":9007199254740991,"b":-9007199254740991,"c":0.1,"d":1.5e3,"e":1e-7}',
    '{"serial":"99999999999999999999"}',
    '{"99999999999999999999": 1}',
    '["a \\" 9007199254740993", "\\\\"]',
  ])("is not found in %s", (text) => {
    expect(valueError("json", text)).toBeNull();
    expect(parseInput("json", text)).toEqual(JSON.parse(text));
  });

  it("is judged in a long string without trouble", () => {
    expect(valueError("json", JSON.stringify({ a: 'x\\"'.repeat(200_000) }))).toBeNull();
  });

  it("says bad JSON is bad JSON", () => {
    expect(refusal(() => parseInput("json", "{bad"))).toMatch(/not valid JSON/);
  });
});

describe("every other place that takes a whole number", () => {
  const big = "9007199254740993";

  it("a setting", () => {
    expect(validateField({ type: "integer" }, big)).toMatch(LIMIT);
    expect(validateField({ type: "integer" }, "1.0000000000000000001")).toBe("must be a whole number");
    expect(validateField({ type: "integer", maximum: 10 }, "7")).toBeNull();
  });

  it("a map setting", () => {
    const c = constraintFor("capacity", "plan_limit");
    expect(validateField(c, `{"a":${big}}`)).toMatch(LIMIT);
    expect(validateField(c, `{"a":"${big}"}`)).toBeNull();
  });

  it("a command argument", () => {
    const whole = { field: "value", label: "Value", required: true, kind: "number" as const, integer: true };
    expect(readControl(whole, big).error).toMatch(LIMIT);
    expect(readControl(whole, "1.0000000000000000001").error).toBe("Enter a whole number.");
    expect(readControl(whole, "12").value).toBe(12);
    expect(readCommandValue(big, "property").error).toMatch(LIMIT);
    expect(readCommandValue("0.1", "property").value).toBe(0.1);
    expect(readCommandValue(`"${big}"`, "property").value).toBe(big);
  });

  it("a rule's criteria", () => {
    expect(readValue(big, "metric").error).toMatch(LIMIT);
    expect(readValue(`-${big}`, "metric").error).toMatch(LIMIT);
    expect(readValue(big, "property")).toEqual({ value: big, error: null });
  });

  it("a stored criterion with a large number stays an expression, so it is not rewritten", () => {
    expect(shortForm({ expr: "value > 9007199254740993.0" })).toBeNull();
    expect(shortForm({ expr: "value == 99999999999999999999" })).toBeNull();
    expect(shortForm({ expr: "value > 40.0" })?.value).toBe(40);
    expect(shortForm({ expr: 'value == "99999999999999999999"' })?.value).toBe("99999999999999999999");
  });

  it("a settle window", () => {
    expect(readSettleWindow(big, true).error).toMatch(LIMIT);
    expect(readSettleWindow("30", true).seconds).toBe(30);
  });

  it("a severity rank", () => {
    const draft = { name: "x", label: "", color: "red" as const, effect: "none" as const, rank: big };
    expect(validateLevelDraft(draft as Parameters<typeof validateLevelDraft>[0], []).rank).toMatch(LIMIT);
  });

  it("a capacity count", () => {
    const e = whatIfErrors({ rows: [{ type: "a", count: big }], standards: big, drivers: big, basis: "current" } as unknown as Parameters<typeof whatIfErrors>[0]);
    expect(e.systems).toMatch(LIMIT);
    expect(e.standards).toMatch(LIMIT);
    expect(e.drivers).toMatch(LIMIT);
  });

  it("a slot's quorum override", () => {
    expect(overrideBody("quorum", big)).toMatch(LIMIT);
    expect(overrideBody("quorum", "1.0000000000000000001")).toMatch(/whole number/);
    expect(overrideBody("quorum", "2")).toEqual({ quorum: 2 });
  });

  it("a slot's quorum and capacity", () => {
    const draft = (quorum: string, capacity: string) =>
      ({ holds: "components", quorum, capacity, display: "", acceptedStandards: [], acceptedTypes: [], acceptedProducts: [] }) as unknown as Parameters<typeof buildSpec>[0];
    expect(buildSpec(draft(big, ""))).toMatch(LIMIT);
    expect(buildSpec(draft("1", big))).toMatch(LIMIT);
    expect(buildSpec(draft("1.0000000000000000001", ""))).toMatch(/not a whole number/);
  });

  it("a metric's precision", () => {
    expect(parsePrecision(big)).toEqual({ ok: false, error: expect.stringMatching(LIMIT) });
    expect(parsePrecision("2")).toEqual({ ok: true, value: 2 });
  });
});

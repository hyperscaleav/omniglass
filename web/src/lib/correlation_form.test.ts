import { describe, expect, it } from "vitest";
import { createCorrelationBody, correlationDraftErrors, correlationDraftFrom, emptyCorrelationDraft, linePort, updateCorrelationBody, type CorrelationDraft, type CorrelationRule, type Line } from "./correlation_rules";
import { addLine, boxWords, effectChoice, eventOptions, lineProblem, portWord, neverMatches, removeLine, sameAs, sentence, sentenceText, setRoot, setType } from "./correlation_form";
import type { EventRule } from "./event_rules";
import type { SeverityLevel } from "./severity";

// The two-box form a correlation rule is written in (#3759): the events offered,
// what each box and line says, what is saved, and what could never match.
const rule = (sample_key: string, label: string, severity?: string, description?: string): EventRule =>
  ({ id: label, name: label.toLowerCase().replaceAll(" ", "-"), label, sample_key, severity, description, official: true, namespace: "builtin" }) as EventRule;
const levels = [{ name: "high", health_effect: "outage" }, { name: "average", health_effect: "degraded" }] as SeverityLevel[];

const rules = [
  rule("endpoint-reachable", "Reachability lost", "high", "It stopped answering."),
  rule("link-state", "Port link down", "average"),
  rule("tray-level", "Paper tray empty", "average", "The tray has no paper."),
  rule("tray-level", "Paper jam", "high"),
  rule("uptime", "Restarted"),
];
const types = [{ name: "door-opened", label: "Door opened", description: "Somebody opened the door." }];
const events = eventOptions(rules, types);
const known = { events, rules, levels };

const line = (value: string, over: Partial<Line> = {}): Line => ({ value, effect: "", ...over });
const draft = (over: Partial<CorrelationDraft> = {}): CorrelationDraft => ({ ...emptyCorrelationDraft(), ...over });
const power = draft({ upper: [line("endpoint-reachable"), line("tray-level")], lower: [line("endpoint-reachable")], protocols: ["ac_power"] });

describe("the events offered", () => {
  it("names one value read by several event rules by each of them", () => {
    const tray = events.find((e) => e.value === "tray-level")!;
    expect(tray.label).toBe("Paper jam or Paper tray empty");
    // Neither rule's words describe the other's, so the line says neither.
    expect(tray.description).toBe("");
    expect(tray.rules).toEqual([
      { label: "Paper jam", description: "" },
      { label: "Paper tray empty", description: "The tray has no paper." },
    ]);
  });

  it("offers alarms and event types, and no event rule that raises nothing", () => {
    expect(events.map((e) => [e.label, e.alarm])).toEqual([
      ["Door opened", false],
      ["Paper jam or Paper tray empty", true],
      ["Port link down", true],
      ["Reachability lost", true],
    ]);
  });
});

describe("what is saved", () => {
  const body = (d: CorrelationDraft) => {
    const { event, related_event, relationship } = createCorrelationBody(d);
    return { event, related_event, relationship };
  };

  it("sends a list for each side, the upstream box as related_event", () => {
    expect(body(power)).toEqual({
      related_event: [{ sample_key: "endpoint-reachable" }, { sample_key: "tray-level" }],
      event: [{ sample_key: "endpoint-reachable" }],
      relationship: { side: "upstream", protocols: ["ac_power"] },
    });
  });

  // The root alarm is downstream: the boxes keep their places and the two
  // names swap, with the port kept on the upstream box's own events.
  it("swaps the two when the root alarm is downstream, and says what that needs", () => {
    const d = draft({ upper: [line("link-state")], lower: [line("endpoint-reachable", { effect: "outage" })], protocols: ["network"], root: "lower" });
    expect(body(d)).toEqual({
      event: [{ sample_key: "link-state", same_port: true }],
      related_event: [{ sample_key: "endpoint-reachable", alarm_effect: "outage", caused: true }],
      relationship: { side: "downstream", protocols: ["network"] },
    });
  });

  it("puts same_port on the upstream event it is about, and lets it be turned off", () => {
    const d = draft({ upper: [line("link-state"), line("endpoint-reachable")], lower: [line("endpoint-reachable")], protocols: ["network"] });
    expect(body(d).related_event).toEqual([{ sample_key: "link-state", same_port: true }, { sample_key: "endpoint-reachable" }]);
    const off = { ...d, upper: [line("link-state", { samePort: false })] };
    expect(body(off).related_event).toEqual([{ sample_key: "link-state" }]);
  });

  it("names an event type, and no connection for the same system", () => {
    const d = draft({ type: "related_to", upper: [line("type:door-opened", { effect: "outage" })], lower: [line("link-state")], sameSystem: true });
    expect(body(d)).toEqual({
      related_event: [{ event_type: "door-opened" }],
      event: [{ sample_key: "link-state" }],
      relationship: { side: "same_system" },
    });
  });

  it("reads a saved rule back into the same two boxes, and changes nothing", () => {
    const saved: CorrelationRule = {
      id: "1", name: "port", namespace: "local", official: false, enabled: false, type: "caused_by", time_limit: "1h30m0s", created_at: "", updated_at: "",
      event: [{ sample_key: "link-state", same_port: true }],
      related_event: [{ sample_key: "endpoint-reachable", alarm_effect: "outage", caused: true }],
      relationship: { side: "downstream", protocols: ["network"] },
    };
    const d = correlationDraftFrom(saved);
    expect([d.upper.map((l) => l.value), d.lower.map((l) => l.value), d.root, d.timeLimit]).toEqual([["link-state"], ["endpoint-reachable"], "lower", "90m"]);
    expect(updateCorrelationBody(d, saved)).toEqual({});
    expect(updateCorrelationBody({ ...d, lower: [...d.lower, line("tray-level")] }, saved)).toEqual({
      related_event: [{ sample_key: "endpoint-reachable", alarm_effect: "outage", caused: true }, { sample_key: "tray-level", caused: true }],
    });
  });

  it("asks for an event in each box and a connection", () => {
    expect(Object.keys(correlationDraftErrors(draft()))).toEqual(["name", "upper", "lower", "protocols"]);
    expect(correlationDraftErrors(draft({ name: "x", upper: [line("a")], lower: [line("b")], protocols: ["host"], timeLimit: "m" })).timeLimit).toBeTruthy();
    expect(correlationDraftErrors(draft({ name: "x", type: "related_to", upper: [line("a")], lower: [line("b")], sameSystem: true }))).toEqual({});
  });
});

describe("changing the boxes", () => {
  it("adds an event once, and removes it", () => {
    const d = addLine(addLine(draft(), "upper", "link-state"), "upper", "link-state");
    expect(d.upper).toEqual([line("link-state")]);
    expect(removeLine(d, "upper", "link-state").upper).toEqual([]);
  });

  it("leaves the same system when the type turns to Caused by", () => {
    const d = setType(draft({ type: "related_to", sameSystem: true }), "caused_by");
    expect([d.type, d.sameSystem]).toEqual(["caused_by", false]);
  });

  it("moves the root alarm", () => {
    expect(setRoot(power, "lower").root).toBe("lower");
  });
});

describe("a line", () => {
  it("offers the port only for an event about one, by the connection's word for it", () => {
    const d = draft({ protocols: ["network"] });
    expect(portWord(line("link-state"), d)).toBe("port");
    expect(portWord(line("endpoint-reachable"), d)).toBe("");
    expect(portWord(line("outlet-state"), draft({ protocols: ["ac_power"] }))).toBe("outlet");
    expect(linePort(d, line("link-state"))).toBe(true);
    expect(linePort(d, line("link-state", { samePort: false }))).toBe(false);
  });

  it("offers Outage only where the event can also just degrade", () => {
    expect(effectChoice(line("tray-level"), known)).toBe(true);
    expect(effectChoice(line("endpoint-reachable"), known)).toBe(false);
    expect(effectChoice(line("endpoint-reachable", { effect: "outage" }), known)).toBe(true);
  });

  const why = (d: CorrelationDraft, box: "upper" | "lower", i = 0) => lineProblem(d, box, d[box][i]!, known);

  it("says nothing of a line that can match", () => {
    expect(why(power, "upper")).toBeUndefined();
    expect(why(power, "lower")).toBeUndefined();
  });

  it("says an event type can't be Caused by, and offers Related to", () => {
    const d = { ...power, upper: [line("type:door-opened")] };
    const p = why(d, "upper")!;
    expect(p.message).toContain("raises no alarm");
    expect(p.fix!.apply(d).type).toBe("related_to");
  });

  it("says a value no event rule raises does nothing yet", () => {
    expect(why({ ...power, upper: [line("outlet-state")] }, "upper")!.message).toContain("does nothing yet");
  });

  it("says a downstream root needs an upstream event about a port", () => {
    const d = { ...power, protocols: ["network"], root: "lower" as const, upper: [line("endpoint-reachable")] };
    const p = why(d, "upper")!;
    expect(p.message).toContain("never match");
    expect(p.fix!.apply(d).root).toBe("upper");
    expect(why(d, "lower")).toBeUndefined();
  });

  it("says an effect the event never has can't match, and a port it is not about", () => {
    const d = { ...power, lower: [line("endpoint-reachable")], upper: [line("endpoint-reachable", { effect: "degraded" })] };
    expect(why(d, "upper")!.fix!.apply(d).upper[0]!.effect).toBe("");
    const port = { ...power, upper: [line("endpoint-reachable", { samePort: true })] };
    expect(why(port, "upper")!.fix!.apply(port).upper[0]!.samePort).toBe(false);
  });

  it("says a rule can never match when no event in a box could", () => {
    expect(neverMatches(power, known)).toBe(false);
    const bad = line("type:door-opened");
    expect(neverMatches({ ...power, upper: [bad] }, known)).toBe(true);
    // One that can is enough: a box takes any of its events.
    expect(neverMatches({ ...power, upper: [bad, ...power.upper] }, known)).toBe(false);
    // An event no rule raises yet may be raised tomorrow.
    expect(neverMatches({ ...power, upper: [line("outlet-state")] }, known)).toBe(false);
  });
});

describe("what the picture says", () => {
  const say = (d: CorrelationDraft) => sentenceText(sentence(d, events));

  it("words each box from the connection catalog", () => {
    expect(boxWords(power, "upper")).toEqual({ title: "Upstream", under: "a power source", role: "root alarm" });
    expect(boxWords(power, "lower")).toEqual({ title: "Downstream", under: "a device it powers", role: "caused alarm" });
    expect(boxWords(setRoot(power, "lower"), "upper").role).toBe("caused alarm");
    expect(boxWords({ ...power, protocols: ["ac_power", "poe"] }, "upper").under).toBe("a power source or a PoE switch");
    expect(boxWords(draft({ type: "related_to" }), "upper").role).toBe("");
    expect(boxWords(draft({ type: "related_to", sameSystem: true }), "lower")).toEqual({ title: "Same system", under: "that component or another in it", role: "" });
  });

  it("says the whole rule once both boxes and the connection are in", () => {
    expect(say(draft())).toBe("");
    expect(say(power)).toBe("Reachability lost or Paper jam or Paper tray empty on a power source is the root alarm. Reachability lost on a device it powers is grouped under it, when they are within 10 minutes.");
  });

  it("turns the sentence round for a downstream root", () => {
    const d = draft({ upper: [line("link-state")], lower: [line("endpoint-reachable")], protocols: ["network"], root: "lower" });
    expect(say(d)).toBe("Port link down on a network device is grouped under the root alarm, Reachability lost on a device on its network, on the same port, when they are within 10 minutes and the downstream alarm has a root alarm of its own.");
  });

  it("says Related to shows both, and names the expression", () => {
    const d = draft({ type: "related_to", sameSystem: true, upper: [line("type:door-opened")], lower: [line("link-state")], when: "event.product == related_event.product" });
    expect(say(d)).toBe("Door opened and Port link down show each other, on one component or two in one system, when they are within 10 minutes and the expression is true.");
  });
});

describe("a rule that already says this", () => {
  it("is found whatever order its events are in", () => {
    const saved: CorrelationRule = {
      id: "1", name: "p", namespace: "local", official: false, enabled: true, type: "caused_by", time_limit: "10m0s", created_at: "", updated_at: "",
      related_event: [{ sample_key: "tray-level" }, { sample_key: "endpoint-reachable" }],
      event: [{ sample_key: "endpoint-reachable" }],
      relationship: { side: "upstream", protocols: ["ac_power"] },
    };
    expect(sameAs(power, [saved])?.name).toBe("p");
    expect(sameAs({ ...power, timeLimit: "5m" }, [saved])).toBeUndefined();
  });
});

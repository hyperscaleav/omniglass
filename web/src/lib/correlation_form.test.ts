import { describe, expect, it } from "vitest";
import { emptyCorrelationDraft, correlationDraftFrom, createCorrelationBody, updateCorrelationBody, type CorrelationDraft, type CorrelationRule } from "./correlation_rules";
import { autoPicks, catches, connectionChoices, eventOptions, neverMatches, sameAs, sentence, sentenceText } from "./correlation_form";
import type { EventRule } from "./event_rules";
import type { SeverityLevel } from "./severity";

// The questions a correlation rule is written from (#3759): the events offered,
// the sentence, what each pick sets, and a rule that could never match.
const rule = (sample_key: string, label: string, severity?: string, description?: string): EventRule =>
  ({ id: label, name: label.toLowerCase().replaceAll(" ", "-"), label, sample_key, severity, description, official: true, namespace: "builtin" }) as EventRule;
const levels = [{ name: "high", health_effect: "outage" }, { name: "average", health_effect: "degraded" }] as SeverityLevel[];

const rules = [
  rule("endpoint-reachable", "Reachability lost", "high", "It stopped answering."),
  rule("link-state", "Port link down", "average"),
  // A customer's own, with and without a description.
  rule("tray-level", "Paper tray empty", "average", "The tray has no paper."),
  rule("toner", "Toner low", "average"),
  rule("uptime", "Restarted"),
];
const types = [{ name: "door-opened", label: "Door opened", description: "Somebody opened the door." }, { name: "badge-read" }];
const events = eventOptions(rules, types);
const known = { events, rules, levels };

const draft = (over: Partial<CorrelationDraft> = {}): CorrelationDraft => ({ ...emptyCorrelationDraft(), ...over });
const power = draft({ relatedKey: "endpoint-reachable", eventKey: "endpoint-reachable", side: "upstream", protocols: ["ac_power"] });

describe("the events offered", () => {
  it("says of each only what is stored for it", () => {
    expect(events.map((e) => [e.label, e.description, e.alarm])).toEqual([
      ["badge-read", "", false],
      ["Door opened", "Somebody opened the door.", false],
      ["Paper tray empty", "The tray has no paper.", true],
      ["Port link down", "", true],
      ["Reachability lost", "It stopped answering.", true],
      ["Toner low", "", true],
    ]);
  });
});

// Two event rules on one value are one event, which neither one's words describe.
describe("an event two event rules raise", () => {
  it("is named by both, with no description unless they share one", () => {
    const pair = [rule("checkin-age", "Outpost silent", "high", "An outpost went quiet."), rule("checkin-age", "Drawer left open", "average", "The drawer is open.")];
    expect(eventOptions(pair, [])).toEqual([{ value: "checkin-age", label: "Drawer left open, Outpost silent", description: "", alarm: true }]);
    expect(eventOptions(pair.map((r) => ({ ...r, description: "One and the same." })), [])[0]!.description).toBe("One and the same.");
  });
});

describe("the sentence", () => {
  const say = (d: CorrelationDraft, answered = true) => sentenceText(sentence(d, events, answered));

  it("builds as the questions are answered", () => {
    expect(say(draft(), false)).toBe("");
    expect(say(draft({ relatedKey: "toner" }), false)).toBe("Toner low, then …");
    expect(say(draft({ relatedKey: "toner", eventKey: "tray-level" }), false)).toBe("Toner low, then Paper tray empty …");
    expect(say(power, false)).toBe("Reachability lost on a power source, then Reachability lost on a device it powers, within 10 minutes.");
    expect(say(power)).toBe("Reachability lost on a power source, then Reachability lost on a device it powers, within 10 minutes. The first caused the second.");
    expect(say({ ...power, type: "related_to" })).toContain("Both are shown together.");
  });

  it("names either of several connections, the same system and a port", () => {
    expect(say({ ...power, protocols: ["video", "audio"] })).toContain("on a video source or an audio source, then Reachability lost on a device it sends video to or a device it sends audio to");
    expect(say({ ...power, side: "same_system", protocols: [], type: "related_to" })).toContain("Reachability lost on a device, then Reachability lost on it or on another device in the same system");
    expect(say({ ...power, eventKey: "link-state", side: "downstream", protocols: ["network"] })).toContain("Reachability lost on a device, then Port link down on the switch port it is plugged into");
  });
});

describe("where", () => {
  const offered = (d: CorrelationDraft) => connectionChoices(d).map((c) => c.value);

  it("offers the port a device is plugged into only for an event about a port", () => {
    expect(offered(power)).toEqual(["up:ac_power", "up:audio", "up:host", "up:network", "up:poe", "up:rs232_control", "up:video", "same_system"]);
    expect(offered({ ...power, eventKey: "link-state" })).toContain("down:network");
    expect(connectionChoices({ ...power, eventKey: "link-state" }).find((c) => c.value === "down:network")!.label).toBe("the switch port it is plugged into");
  });

  it("keeps what a saved rule holds that the questions would not offer", () => {
    expect(offered({ ...power, side: "downstream", protocols: ["video"], type: "related_to" })).toContain("down:video");
  });

  it("refuses the same system to an event type's other choices", () => {
    expect(offered({ ...power, eventKey: "", eventType: "door-opened" })).toContain("same_system");
  });
});

describe("what a pick sets", () => {
  const set = (d: CorrelationDraft) => autoPicks(d, known);

  it("takes the cause's effect from its severity", () => {
    expect(set(power)).toEqual({ effect: "outage", samePort: false, caused: undefined });
    expect(set({ ...power, relatedKey: "toner" }).effect).toBe("degraded");
    expect(set({ ...power, type: "related_to" }).effect).toBe("");
  });

  it("asks for the same port when the cause is about a port, as the shipped rules do", () => {
    expect(set({ ...power, relatedKey: "link-state", protocols: ["network"] })).toEqual({ effect: "", samePort: true, caused: undefined });
    expect(set({ ...power, eventKey: "link-state", side: "downstream", protocols: ["network"] })).toEqual({ effect: "outage", samePort: true, caused: true });
  });
});

describe("a rule that could never match", () => {
  const said = (d: CorrelationDraft) => neverMatches(d, known).map((p) => p.message);

  it("is called out with its fix", () => {
    const d = { ...power, relatedKey: "link-state", protocols: ["network"], samePort: true, effect: "outage" };
    const [problem] = neverMatches(d, known);
    expect(problem!.message).toBe("Port link down never causes an outage, so this would never match.");
    expect(neverMatches({ ...d, ...problem!.fix!.patch }, known)).toEqual([]);
  });

  it("covers a port asked for where there is none", () => {
    expect(said({ ...power, samePort: true })).toEqual(["Reachability lost is not about a port, so Same port would never match."]);
    expect(said(power)).toEqual([]);
  });

  it("says so of an event no event rule raises", () => {
    expect(said({ ...power, relatedKey: "signal-state" })).toEqual(["No event rule raises signal-state yet, so the rule does nothing yet."]);
  });
});

describe("what it would catch", () => {
  it("is said from the rule's own picks", () => {
    const { yes, no } = catches({ ...power, effect: "outage" }, events);
    expect(yes).toEqual(["Reachability lost on a device it powers, within 10 minutes of Reachability lost on its power source"]);
    expect(no).toEqual(["The two more than 10 minutes apart", "Two devices not joined that way", "Reachability lost on the power source that only degrades it"]);
  });
});

describe("a rule that already says this", () => {
  const rules = [{ ...power, name: "fed", effect: "outage" }].map((d) => ({
    id: "1", name: "upstream-power-lost", label: "Upstream power lost", namespace: "builtin", official: true, enabled: true, type: "caused_by", time_limit: "10m0s", created_at: "", updated_at: "",
    event: { sample_key: d.eventKey }, related_event: { sample_key: d.relatedKey, alarm_effect: "outage" }, relationship: { side: "upstream", protocols: d.protocols },
  })) as CorrelationRule[];

  it("is named, and no other", () => {
    expect(sameAs({ ...power, effect: "outage" }, rules)?.label).toBe("Upstream power lost");
    expect(sameAs({ ...power, effect: "outage", timeLimit: "600s" }, rules)?.label).toBe("Upstream power lost");
    expect(sameAs({ ...power, effect: "outage", timeLimit: "1h" }, rules)).toBeUndefined();
    expect(sameAs({ ...power, effect: "outage", protocols: ["network"] }, rules)).toBeUndefined();
  });
});

describe("a rule written through the API", () => {
  const odd: CorrelationRule = {
    id: "1", name: "odd", namespace: "local", official: false, enabled: false, type: "related_to", time_limit: "90m0s", created_at: "", updated_at: "",
    event: { event_type: "door-opened" }, related_event: { sample_key: "toner", caused: true, alarm_effect: "outage" },
    relationship: { side: "downstream", protocols: ["video", "host"], same_port: true }, when: "true",
  };

  it("opens and saves with nothing lost", () => {
    const d = correlationDraftFrom(odd);
    expect(updateCorrelationBody(d, odd)).toEqual({});
    expect(createCorrelationBody(d)).toMatchObject({ related_event: odd.related_event, relationship: odd.relationship, event: odd.event, when: "true" });
  });
});

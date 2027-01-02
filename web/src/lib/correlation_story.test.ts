import { describe, expect, it } from "vitest";
import {
  addEvent,
  autoName,
  chosen,
  followWhere,
  freeName,
  linesOf,
  offered,
  pickRelation,
  removeEvent,
  retype,
  dropRelation,
  triggerBox,
  triggerWhere,
  pictureExamples,
  previewFacts,
  whyNothing,
} from "./correlation_story";
import { createCorrelationBody, emptyCorrelationDraft, type CorrelationDraft } from "./correlation_rules";
import { eventOptions } from "./correlation_form";
import type { EventRule } from "./event_rules";
import { uuidFor } from "./testids";

// The form is told from the event that sets things off (#3759): the trigger,
// which the API calls related_event today, then what follows it.
const rule = (sample_key: string, label: string, severity = "high"): EventRule =>
  ({ id: uuidFor(label), name: label, label, sample_key, severity, official: true, namespace: "builtin" }) as EventRule;
const events = eventOptions([rule("endpoint-reachable", "Reachability lost"), rule("link-state", "Port link down"), rule("recorder-state", "Recorder failed")], []);

const draft = (over: Partial<CorrelationDraft> = {}): CorrelationDraft => ({ ...emptyCorrelationDraft(), ...over });
const started = addEvent(addEvent(draft(), "trigger", "endpoint-reachable"), "follow", "recorder-state");
const values = (d: CorrelationDraft, part: "trigger" | "follow") => linesOf(d, part).map((l) => l.value);

describe("the trigger comes first", () => {
  it("saves the trigger as related_event and what follows as event", () => {
    const body = createCorrelationBody({ ...pickRelation(started, "ac_power"), name: "n" });
    expect(body.related_event).toEqual([{ sample_key: "endpoint-reachable" }]);
    expect(body.event).toEqual([{ sample_key: "recorder-state" }]);
    expect(body.relationship).toEqual({ side: "upstream", protocols: ["ac_power"] });
  });

  it("keeps each side's events when the switch port relationship turns the ends around", () => {
    const d = pickRelation(addEvent(addEvent(draft(), "trigger", "endpoint-reachable"), "follow", "link-state"), "port:network");
    expect(triggerBox(d)).toBe("lower");
    expect(values(d, "trigger")).toEqual(["endpoint-reachable"]);
    expect(values(d, "follow")).toEqual(["link-state"]);
    const body = createCorrelationBody(d);
    expect(body.relationship).toEqual({ side: "downstream", protocols: ["network"] });
    expect(body.related_event).toEqual([{ sample_key: "endpoint-reachable", caused: true }]);
    expect(body.event).toEqual([{ sample_key: "link-state", same_port: true }]);
    // And back again.
    const back = pickRelation(d, "ac_power");
    expect([values(back, "trigger"), values(back, "follow"), triggerBox(back)]).toEqual([["endpoint-reachable"], ["link-state"], "upper"]);
  });

  it("adds and removes events on their own side", () => {
    expect(values(addEvent(started, "follow", "link-state"), "follow")).toEqual(["recorder-state", "link-state"]);
    expect(values(removeEvent(started, "trigger", "endpoint-reachable"), "trigger")).toEqual([]);
  });
});

describe("the relationship", () => {
  it("joins cables, and takes the port and the system one alone", () => {
    const both = pickRelation(pickRelation(started, "ac_power"), "network");
    expect(chosen(both).map((r) => r.label)).toEqual(["AC power", "Network"]);
    expect(offered(both).map((r) => r.key)).toEqual(["power", "audio", "rs232_control", "video"]);
    expect(chosen(pickRelation(both, "host")).map((r) => r.key)).toEqual(["host"]);
    expect(offered(pickRelation(started, "host"))).toEqual([]);
    expect(chosen(dropRelation(both, "ac_power")).map((r) => r.key)).toEqual(["network"]);
  });

  it("offers same system to Related to only", () => {
    expect(offered(started).some((r) => r.key === "same")).toBe(false);
    const related = retype(started, "related_to");
    expect(offered(related).some((r) => r.key === "same")).toBe(true);
    expect(offered(related).some((r) => r.key.startsWith("port:"))).toBe(false);
    const same = pickRelation(related, "same");
    expect([same.sameSystem, same.protocols, values(same, "trigger")]).toEqual([true, [], ["endpoint-reachable"]]);
    // Causes drops it and keeps the events.
    const back = retype(same, "caused_by");
    expect([back.sameSystem, chosen(back), values(back, "follow")]).toEqual([false, [], ["recorder-state"]]);
  });

  it("says where each side is, in the connection catalog's words", () => {
    const d = pickRelation(pickRelation(started, "ac_power"), "network");
    expect(triggerWhere(d)).toBe("any power source or network device");
    expect(followWhere(d)).toBe("any device it powers or any device on its network");
    const port = pickRelation(started, "port:network");
    expect([triggerWhere(port), followWhere(port)]).toEqual(["any component", "the switch port it is plugged into"]);
    const same = pickRelation(retype(started, "related_to"), "same");
    expect([triggerWhere(same), followWhere(same)]).toEqual(["any component or system", "anything in the same system"]);
    expect([triggerWhere(started), followWhere(started)]).toEqual(["", ""]);
  });
});

describe("the name filled in", () => {
  it("says the trigger and where", () => {
    expect(autoName(pickRelation(started, "ac_power"), events)).toBe("Reachability lost on a power source");
    expect(autoName(pickRelation(retype(started, "related_to"), "video"), events)).toBe("Reachability lost and recorder failed");
    expect(autoName(started, events)).toBe("");
  });

  it("is made into a name nothing holds", () => {
    expect(freeName("Reachability lost on a power source", [])).toBe("reachability-lost-on-a-power-source");
    expect(freeName("A b", ["a-b", "a-b-2"])).toBe("a-b-3");
  });
});

describe("the picture's example", () => {
  const moved = (kid: string, top: string, message = "Reachability lost", label = "") => ({ component: uuidFor(kid), name: kid, label, message, under: uuidFor(top), underName: top, underLabel: "", underAlarm: uuidFor(`al-${top}`) });

  it("is made of the moves the server's preview made, and nothing else", () => {
    expect(pictureExamples([])).toEqual([]);
    const got = pictureExamples([moved("amp", "pdu-2"), moved("display", "pdu-1", "Lamp out", "Main Display"), moved("codec", "pdu-1"), moved("codec", "pdu-1")]);
    expect(got.map((x) => [x.name, x.alarm, x.kids.map((k) => [k.label || k.name, k.events])])).toEqual([
      ["pdu-1", uuidFor("al-pdu-1"), [["codec", ["Reachability lost"]], ["Main Display", ["Lamp out"]]]],
      ["pdu-2", uuidFor("al-pdu-2"), [["amp", ["Reachability lost"]]]],
    ]);
  });

});

const end = (id: string) => ({ alarm_id: id, component: id, component_id: id });
const move = (id: string, change: string, to?: string) => ({ alarm_id: id, component: id, component_id: id, message: "m", change, to: to ? end(to) : undefined });
const outcome = (over: object = {}) => ({ evaluated: 0, not_saved: 0, grouped: 0, apart: 0, moved: 0, relinked: 0, alarms: [], ...over });
const answer = (open: object = {}, closed: object = {}, over: object = {}) => ({ open_alarms: outcome(open), closed_alarms: outcome(closed), ...over }) as never;

describe("the preview", () => {
  it("counts what would roll up and names what the expression leaves out", () => {
    const with_ = answer({ grouped: 1, alarms: [move("a", "grouped", "pdu")] }, { grouped: 3 });
    const without = answer({ grouped: 2, alarms: [move("a", "grouped", "pdu"), move("b", "grouped", "pdu")] });
    const got = previewFacts(with_, without);
    expect([got.rollUp, got.apart, got.week]).toEqual([1, 0, 3]);
    expect(got.leftOut.map((m) => m.alarm_id)).toEqual(["b"]);
    expect(previewFacts(with_).leftOut).toEqual([]);
  });

  it("says why nothing matches, from what is known", () => {
    const d = pickRelation(started, "ac_power");
    const base = { draft: d, events, answer: answer(), open: [] as { component: string; key: string; rolledUp?: boolean }[] };
    expect(whyNothing(base)).toBe("No open Reachability lost alarm.");
    const trigger = { component: "a", key: "endpoint-reachable" };
    expect(whyNothing({ ...base, open: [trigger] })).toBe("No open Recorder failed alarm.");
    const both = [trigger, { component: "b", key: "recorder-state" }];
    expect(whyNothing({ ...base, open: [trigger, { ...both[1]!, rolledUp: true }] })).toBe("The open Recorder failed alarms are already rolled up.");
    expect(whyNothing({ ...base, open: both })).toBe("No two of them are joined by AC power and 10 minutes apart or less.");
    // Some are under another already: they may well be joined, so it isn't said they aren't.
    expect(whyNothing({ ...base, open: [...both, { ...both[1]!, rolledUp: true }] })).toBe("1 open Recorder failed alarm is already rolled up. No other would move.");
    // The switch port rule also needs the device taken down by something else.
    const port = pickRelation(started, "port:network");
    expect(whyNothing({ ...base, draft: port, open: both })).toBe("No two of them fit: the device must be taken down by something else first.");
    // With an expression, it may be the expression that left them all out.
    expect(whyNothing({ ...base, draft: { ...d, when: "false" }, open: both })).toBe("No two of them are joined by AC power and 10 minutes apart or less, with the expression true.");
    expect(whyNothing({ ...base, open: both, answer: answer({ not_saved: 2 }) })).toBe("2 alarms were not checked: a value the expression reads wasn't saved when they opened.");
    // Open alarms not all read: nothing is said about which exist.
    expect(whyNothing({ ...base, open: undefined })).toBe("No open alarm would move.");
  });
});

describe("the power relationship", () => {
  const causes = { ...emptyCorrelationDraft(), type: "caused_by" as const };
  it("is one pick for the outlet and for PoE", () => {
    const words = offered(causes).map((r) => r.label);
    expect(words).toContain("Power");
    expect(words).not.toContain("AC power");
    expect(words).not.toContain("PoE");
    const got = pickRelation(causes, "power");
    expect(got.protocols).toEqual(["ac_power", "poe"]);
    expect(chosen(got).map((r) => r.label)).toEqual(["Power"]);
    expect([triggerWhere(got), followWhere(got)]).toEqual(["any power source", "any device it powers"]);
    expect(offered(got).map((r) => r.label)).not.toContain("Power");
    expect(dropRelation(got, "power").protocols).toEqual([]);
  });
  it("keeps its own word for a rule that holds only one of the two", () => {
    expect(chosen({ ...causes, protocols: ["ac_power"] }).map((r) => r.label)).toEqual(["AC power"]);
    // Picking Power widens it, and nothing is listed twice.
    expect(pickRelation({ ...causes, protocols: ["ac_power"] }, "power").protocols).toEqual(["ac_power", "poe"]);
  });
});

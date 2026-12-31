import { describe, it, expect } from "vitest";
import {
  COMMANDS_IDLE_POLL_MS,
  askedText,
  askedWait,
  COMMANDS_IN_FLIGHT_POLL_MS,
  boundCommandTypes,
  commandSteps,
  commandsPollMs,
  intendedText,
  observedText,
  offsetWords,
  PHASE_WORDS,
  phaseBadge,
  phaseHint,
  readCommandValue,
  durationWords,
  settleRows,
  windowWords,
  type Command,
} from "./commands";
import type { Endpoint } from "./endpoints";
import { uuidFor } from "./testids";
import type { Driver } from "./drivers";

// A command as the API answers it, issued and still queued.
function command(over: Partial<Command> = {}): Command {
  return {
    id: 7,
    component: "videobar-1",
    component_id: "c-1",
    command_type: "set-volume",
    intended: 42 as unknown as Command["intended"],
    target_kind: "metric",
    target: "volume",
    status: "issued",
    phase: "queued",
    settle_mode: "reply",
    settle_window_seconds: 15,
    deadline: "2026-10-25T10:00:15Z",
    issued_at: "2026-10-25T10:00:00Z",
    endpoint: "wss",
    endpoint_id: "e-1",
    outpost: "edge-hq",
    driver: "kestrel-ws",
    issuer: "dev",
    issuer_id: "p-1",
    ...over,
  } as Command;
}

describe("commandsPollMs", () => {
  it("polls quickly while anything is in flight, at rest otherwise", () => {
    expect(commandsPollMs([command(), command({ status: "settled", phase: "settled" })])).toBe(COMMANDS_IN_FLIGHT_POLL_MS);
    expect(commandsPollMs([command({ status: "failed", phase: "failed" })])).toBe(COMMANDS_IDLE_POLL_MS);
    expect(commandsPollMs(undefined)).toBe(COMMANDS_IDLE_POLL_MS);
  });
});

describe("phaseBadge", () => {
  it("reads in flight as work, settled as healthy, failed as error, timed out as warning", () => {
    expect(phaseBadge("queued")).toContain("badge-info");
    expect(phaseBadge("awaiting-observation")).toContain("badge-info");
    expect(phaseBadge("settled")).toBe("badge-healthy");
    expect(phaseBadge("failed")).toContain("badge-error");
    expect(phaseBadge("timed-out")).toContain("badge-warning");
    expect(phaseBadge("sent-not-confirmed")).toContain("badge-warning");
  });
});

describe("intendedText and observedText", () => {
  it("renders a string by its text and anything else as JSON", () => {
    expect(intendedText(command())).toBe("42");
    expect(intendedText(command({ intended: "hdmi3" as unknown as Command["intended"] }))).toBe("hdmi3");
    expect(intendedText(command({ intended: undefined }))).toBe("");
    expect(observedText(command({ observed: { value: "hdmi3" as unknown as Command["intended"], at: "2026-10-25T10:00:02Z" } }))).toBe("hdmi3");
    expect(observedText(command())).toBe("");
  });
});

describe("phaseHint", () => {
  it("says where an in-flight command waits, naming its outpost and target", () => {
    expect(phaseHint(command())).toMatch(/queue for outpost edge-hq/);
    expect(phaseHint(command({ phase: "awaiting-reply" }))).toMatch(/reply settles it/);
    expect(phaseHint(command({ phase: "delivered", settle_mode: "observation" }))).toMatch(/next observation of volume/);
    expect(phaseHint(command({ phase: "awaiting-observation" }))).toMatch(/reads 42/);
  });
  it("words a delivered fire-and-forget command as waiting on its outpost's report, never an observation", () => {
    const hint = phaseHint(command({ phase: "delivered", settle_mode: "none", target_kind: undefined, target: undefined }));
    expect(hint).toMatch(/report/);
    expect(hint).not.toMatch(/observation/);
  });
  it("names the delivery window, not the settle window, when a fire-and-forget command times out", () => {
    const hint = phaseHint(command({ status: "timed-out", phase: "timed-out", settle_mode: "none", reason: "delivered to outpost edge-hq, which sent no report" }));
    expect(hint).toMatch(/delivery window/);
    expect(hint).not.toMatch(/settle window/);
    expect(hint).toMatch(/sent no report/);
  });
  it("never words sent, not confirmed as a failure", () => {
    const c = command({ status: "sent-not-confirmed", phase: "sent-not-confirmed", reason: "the component accepted it" });
    expect(PHASE_WORDS[c.phase]).toBe("sent, not confirmed");
    expect(phaseHint(c)).toMatch(/may have taken effect.*accepted/);
    expect(commandsPollMs([c])).toBe(COMMANDS_IDLE_POLL_MS);
    expect(commandSteps(c).at(-1)?.label).toBe("Sent, not confirmed");
  });
  it("carries the reason once terminal", () => {
    expect(phaseHint(command({ status: "timed-out", phase: "timed-out", reason: "queued for outpost edge-dark" }))).toMatch(/edge-dark/);
  });
});

describe("commandSteps", () => {
  it("walks issued, delivered, answered and the outcome, stamping what is reached", () => {
    const steps = commandSteps(command({ phase: "awaiting-reply", delivered_at: "2026-10-25T10:00:01Z" }));
    expect(steps.map((s) => s.key)).toEqual(["issued", "delivered", "executed", "terminal"]);
    expect(steps.map((s) => s.reached)).toEqual([true, true, false, false]);
    expect(steps[1].label).toBe("Delivered to edge-hq");
    expect(steps[3].label).toMatch(/settles, fails or times out/i);
  });
  it("anchors a redelivered command's delivered step on the first delivery and notes the last", () => {
    const steps = commandSteps(
      command({
        status: "failed",
        phase: "failed",
        issued_at: "2026-10-25T10:00:00Z",
        first_delivered_at: "2026-10-25T10:00:06Z",
        delivered_at: "2026-10-25T10:00:47Z",
        executed_at: "2026-10-25T10:00:50Z",
        settled_at: "2026-10-25T10:00:16Z",
        delivery_count: 2,
      }),
    );
    expect(steps[1].at).toBe("2026-10-25T10:00:06Z");
    expect(steps[1].note).toBe("delivered 2 times, last +47s");
    expect(steps[2].at).toBe("2026-10-25T10:00:16Z");
    expect(steps[2].note).toBe("reported +50s, after it settled");
    const ats = steps.filter((s) => s.reached).map((s) => new Date(s.at!).getTime());
    expect(ats).toEqual([...ats].sort((a, b) => a - b));
  });
  it("notes a redelivery on the delivered step: how many times, and when the last came", () => {
    const steps = commandSteps(
      command({
        phase: "awaiting-reply",
        first_delivered_at: "2026-10-25T10:00:02Z",
        delivered_at: "2026-10-25T10:01:05Z",
        delivery_count: 3,
      }),
    );
    expect(steps[1]).toMatchObject({ at: "2026-10-25T10:00:02Z", note: "delivered 3 times, last +1m 5s" });
  });
  it("leaves a single delivery, or none, unnoted", () => {
    expect(commandSteps(command({ delivered_at: "2026-10-25T10:00:01Z", first_delivered_at: "2026-10-25T10:00:01Z", delivery_count: 1 }))[1].note).toBeUndefined();
    expect(commandSteps(command({ delivery_count: 0 }))[1].note).toBeUndefined();
  });
  it("names the outcome once terminal", () => {
    const steps = commandSteps(command({ status: "timed-out", phase: "timed-out", settled_at: "2026-10-25T10:00:20Z" }));
    expect(steps[3]).toMatchObject({ label: "Timed out", reached: true, at: "2026-10-25T10:00:20Z" });
  });
  it("skips the wire for a command no endpoint carries", () => {
    expect(commandSteps(command({ endpoint: undefined })).map((s) => s.key)).toEqual(["issued", "terminal"]);
  });
  it("walks a delivered fire-and-forget command through issued, delivered, carried out and its outcome", () => {
    const steps = commandSteps(command({ settle_mode: "none", phase: "delivered", delivered_at: "2026-10-25T10:00:01Z" }));
    expect(steps.map((s) => s.key)).toEqual(["issued", "delivered", "executed", "terminal"]);
    expect(steps[2].label).toBe("Carried out");
    expect(commandSteps(command({ settle_mode: "reply" }))[2].label).toBe("Answered");
  });
});

describe("offsetWords", () => {
  it("reads each leg as an offset from the issue, finer while it is short", () => {
    const t0 = "2026-10-25T10:00:00.000Z";
    expect(offsetWords(t0, "2026-10-25T10:00:00.420Z")).toBe("+0.4s");
    expect(offsetWords(t0, "2026-10-25T10:00:15.200Z")).toBe("+15s");
    expect(offsetWords(t0, "2026-10-25T10:02:05.000Z")).toBe("+2m 5s");
    expect(offsetWords(t0, "2026-10-25T09:59:59.000Z")).toBe("+0.0s");
  });
});

describe("windowWords", () => {
  it("counts down an in-flight window, and says when it has closed", () => {
    const at = new Date("2026-10-25T10:00:05Z").getTime();
    expect(windowWords(command(), at)).toBe("window closes in 10s");
    expect(windowWords(command(), at + 20_000)).toBe("window closed, judging");
    expect(windowWords(command({ status: "settled" }), at)).toBe("");
  });
  it("calls a fire-and-forget command's window its delivery window", () => {
    const at = new Date("2026-10-25T10:00:05Z").getTime();
    expect(windowWords(command({ settle_mode: "none" }), at)).toBe("delivery window closes in 10s");
    expect(windowWords(command({ settle_mode: "none" }), at + 20_000)).toBe("delivery window closed, judging");
  });
});

describe("durationWords", () => {
  it("reads seconds under a minute, then minutes with the seconds left", () => {
    expect(durationWords(45)).toBe("45s");
    expect(durationWords(600)).toBe("10m");
    expect(durationWords(90)).toBe("1m 30s");
  });
});

describe("settleRows", () => {
  it("reads a value-setting command's settle mode and settle window as they are", () => {
    const rows = settleRows(command({ settle_mode: "reply", settle_window_seconds: 15 }));
    expect(rows.settlesFrom.value).toBe("reply");
    expect(rows.window).toMatchObject({ label: "Window", value: "15s" });
  });
  it("reads a fire-and-forget command by its outpost's report and its delivery window", () => {
    const issued = "2026-10-25T10:00:00.000Z";
    const rows = settleRows(command({ settle_mode: "none", settle_window_seconds: 0, issued_at: issued, deadline: "2026-10-25T10:10:00.000Z" }));
    expect(rows.settlesFrom.value).toBe("its outpost's report");
    expect(rows.window).toMatchObject({ label: "Delivery window", value: "10m" });
  });
});

describe("boundCommandTypes", () => {
  it("offers the types its endpoints' drivers bind, once each, sorted", () => {
    const endpoints = [
      { id: uuidFor("cmd-e1"), name: "wss", transport: "wss", component_id: "c-1", driver: "kestrel-ws" },
      { id: uuidFor("cmd-e2"), name: "https", transport: "https", component_id: "c-1", driver: "kestrel-api" },
      { id: uuidFor("cmd-e3"), name: "icmp", transport: "icmp", component_id: "c-1" },
      { id: uuidFor("cmd-e4"), name: "https", transport: "https", component_id: "c-2", driver: "boreal-edge-web" },
    ] as Endpoint[];
    const drivers = [
      { id: uuidFor("cmd-d1"), name: "kestrel-ws", label: "", official: true, spec: { version: 1, transport: "wss", commands: [{ command_type: "set-volume", request: {} }, { command_type: "set-mute", request: {} }] } },
      { id: uuidFor("cmd-d2"), name: "kestrel-api", label: "", official: true, spec: { version: 1, transport: "https", commands: [{ command_type: "set-volume", request: {} }, { command_type: "set-power", request: {} }] } },
      { id: uuidFor("cmd-d3"), name: "boreal-edge-web", label: "", official: true, spec: { version: 1, transport: "http", commands: [{ command_type: "set-input", request: {} }] } },
    ] as Driver[];
    expect(boundCommandTypes("c-1", endpoints, drivers)).toEqual(["set-mute", "set-power", "set-volume"]);
    expect(boundCommandTypes("c-9", endpoints, drivers)).toEqual([]);
  });
});

describe("readCommandValue", () => {
  it("takes a number for a metric, refusing anything else", () => {
    expect(readCommandValue("42", "metric")).toEqual({ value: 42 });
    expect(readCommandValue(" 4.5 ", "metric")).toEqual({ value: 4.5 });
    expect(readCommandValue("loud", "metric").error).toMatch(/number/);
    expect(readCommandValue("", "metric").error).toMatch(/number to set/);
  });
  it("takes a JSON scalar or the text for a property", () => {
    expect(readCommandValue("hdmi3", "property")).toEqual({ value: "hdmi3" });
    expect(readCommandValue("true", "property")).toEqual({ value: true });
    expect(readCommandValue('{"a":1}', "property")).toEqual({ value: '{"a":1}' });
    expect(readCommandValue("  ", "property").error).toMatch(/value to set/);
  });
  it("takes nothing for a fire-and-forget command", () => {
    expect(readCommandValue("ignored", undefined)).toEqual({});
  });
});

// The architect's ruling of 2026-11-30 on #2915: a command whose type carries
// its value in a param reads as what was asked, the value param's given value
// and the instance by its row noun, so a reboot is not read as "to on".
describe("askedText", () => {
  const outlet = { value_param: "state", instance_param: "outlet" };
  it("reads a reboot as asked: the value given, then the instance by its row noun", () => {
    expect(askedText({ params: { outlet: 1, state: "reboot" } }, outlet, "outlet")).toBe("reboot, outlet 1");
  });
  it("names the instance by the instance param when no row noun is known", () => {
    expect(askedText({ params: { outlet: 3, state: "off" } }, outlet, "")).toBe("off, outlet 3");
  });
  it("reads a value param alone when the type has no instance param", () => {
    expect(askedText({ params: { level: "high" } }, { value_param: "level" })).toBe("high");
  });
  it("is empty for a type with no value param, or a command whose params lack it", () => {
    expect(askedText({ params: { outlet: 1 } }, {}, "outlet")).toBe("");
    expect(askedText({ params: { outlet: 1 } }, outlet, "outlet")).toBe("");
    expect(askedText({ params: { outlet: 1, state: "on" } }, undefined)).toBe("");
  });
});

// The architect's ruling of 2026-11-30 on #2915: the phase tooltip of a
// command whose value param maps to a cycle says that cycle in its own terms,
// not the value it intends; a plain command keeps its words.
describe("askedWait", () => {
  const setOutlet = {
    value_param: "state",
    instance_param: "outlet",
    value_map: { reboot: { intended: "on", through: "off", settle_after_seconds: 10 } },
  };
  it("words a mapped value's cycle: the instance seen through, then the intended after its delay", () => {
    expect(askedWait({ params: { outlet: 1, state: "reboot" } }, setOutlet, "outlet")).toBe("outlet 1 off, then on after 10 s");
  });
  it("is empty for a value the map does not name, so its tooltip keeps its own words", () => {
    expect(askedWait({ params: { outlet: 2, state: "off" } }, setOutlet, "outlet")).toBe("");
  });
  it("is empty for a type with no value param, or a value param with no map", () => {
    expect(askedWait({ params: { level: 1 } }, {}, "")).toBe("");
    expect(askedWait({ params: { level: 0.4 } }, { value_param: "level" }, "")).toBe("");
  });
  it("takes the type's own delay when the mapped value names none, as the server does", () => {
    const own = { ...setOutlet, settle_after_seconds: 20, value_map: { reboot: { intended: "on", through: "off" } } };
    expect(askedWait({ params: { outlet: 1, state: "reboot" } }, own, "outlet")).toBe("outlet 1 off, then on after 20 s");
  });
  it("feeds the awaiting-observation tooltip, a plain command keeping its words", () => {
    const c = command({ phase: "awaiting-observation" });
    expect(phaseHint(c, "outlet 1 off, then on after 10 s")).toBe("Waiting to see outlet 1 off, then on after 10 s before its settle window closes.");
    expect(phaseHint(c)).toMatch(/reads 42/);
  });
});

// A power cycle names the outlet or port the server chose (#3753).
describe("a power cycle in words", () => {
  const via = { component: "rack-pdu", relationship_type: "connection" as const };
  const power = { command_type: "power-cycle", via, params: { outlet: 4 } as unknown as Record<string, unknown> };
  const poe = { command_type: "poe-cycle", via, params: { port: "ge3" } as unknown as Record<string, unknown> };

  it("leaves an install's own type of the same name in its own words", () => {
    expect(askedText({ command_type: "power-cycle", params: {} }, undefined)).toBe("");
  });

  it("reads as its outlet or port", () => {
    expect(askedText(power, undefined)).toBe("outlet 4");
    expect(askedText(poe, undefined)).toBe("port ge3");
  });

  it("waits to see off, then on", () => {
    expect(askedWait(power, undefined)).toBe("outlet 4 off, then on");
    expect(askedWait(poe, undefined)).toBe("port ge3 off, then on");
  });
});

// The server leaves the number out for a reader who may not open the PDU.
describe("a power cycle through a closed end", () => {
  it("reads as the outlet or the port, unnumbered", () => {
    const via = { component: "rack-pdu", relationship_type: "connection" as const };
    expect(askedText({ command_type: "power-cycle", via }, undefined)).toBe("the outlet");
    expect(askedWait({ command_type: "poe-cycle", via }, undefined)).toBe("the port off, then on");
  });
});

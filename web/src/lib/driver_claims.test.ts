import { describe, expect, it } from "vitest";
import { emitLabel, listenerClaim } from "./drivers";

// The driver spec menu's wording (#2904): a nameless emit reads by its kind,
// and a listener's line says what it claims on the transport it rides, never
// printing a rule it does not have.

describe("emitLabel", () => {
  it("is the emit's name when it has one", () => {
    expect(emitLabel({ name: "video-input" })).toBe("video-input");
  });
  it("reads a nameless log emit as a log line", () => {
    expect(emitLabel({ log: {}, message: { value: "x" } })).toBe("log line");
  });
  it("is never empty", () => {
    expect(emitLabel({})).toBe("emit");
  });
});

describe("listenerClaim", () => {
  it("claims lines by prefix or regex on a line transport", () => {
    expect(listenerClaim("tcp", { prefix: "EVT " })).toBe('claims lines starting "EVT "');
    expect(listenerClaim("telnet", { regex: "^A" })).toBe("claims lines matching ^A");
  });
  it("calls a websocket's units frames and reads its field", () => {
    expect(listenerClaim("websocket", { field: { path: "path", equals: "v" } })).toBe('claims frames whose path equals "v"');
    expect(listenerClaim("wss", { field: { path: "type", regex: "^s" } })).toBe("claims frames whose type matches ^s");
  });
  it("names an event and a header on an http push or stream", () => {
    expect(listenerClaim("http", { event: "log" })).toBe('claims messages of event "log"');
    expect(listenerClaim("webhook", { header: { name: "X-Event", equals: "ping" } })).toBe('claims messages whose header X-Event equals "ping"');
  });
  it("joins several rules and never prints undefined", () => {
    const text = listenerClaim("http", { event: "change", field: { path: "path", equals: "a" } });
    expect(text).toBe('claims messages of event "change" and whose path equals "a"');
    expect(listenerClaim("tcp", {})).toBe("claims what arrives");
    expect(listenerClaim("websocket", {})).not.toContain("undefined");
  });
});

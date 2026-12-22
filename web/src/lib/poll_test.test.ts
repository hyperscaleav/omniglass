import { describe, it, expect, vi, beforeEach } from "vitest";
import { awaitsProbe, classifyPollFailure, silentDevice, pollNames, readSample, runEndpointPoll, testNewComponent, testPollRefusal } from "./poll_test";

// An operator's test of an endpoint's poll (#2427): the data layer holds what
// the run answered and what each refusal means, so the component only draws.

beforeEach(() => vi.restoreAllMocks());

const problem = (status: number, detail: string) => ({ status, detail, title: "x" });

describe("runEndpointPoll", () => {
  it("posts to the poll's :run route and returns what it read", async () => {
    const body = { endpoint: "http", outpost: "edge-hq", stored: true, poll: "identity", samples: [{ name: "model-number", text: "PDU 4C", ts: "2026-11-23T14:00:00Z" }], took_ms: 2 };
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }));
    const run = await runEndpointPoll("ep-1", "identity");
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain("/api/v1/endpoints/ep-1/polls/identity:run");
    expect(run.took_ms).toBe(2);
    expect(run.samples).toHaveLength(1);
  });

  it("throws the problem the server answered, status and detail intact", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(JSON.stringify(problem(409, "the endpoint is gated")), { status: 409, headers: { "Content-Type": "application/problem+json" } }),
    );
    await expect(runEndpointPoll("ep-1", "identity")).rejects.toMatchObject({ status: 409, detail: "the endpoint is gated" });
  });
});

describe("testNewComponent", () => {
  // #3871: a test before saving runs one poll through /components:test and
  // reads its answer as a run now's.
  it("posts what the form holds, for one poll, and reads the answer as a run", async () => {
    const body = { outpost: "edge-hq", driver: "boreal-edge-snmp", target: "10.0.0.5:161", stored: false, results: [{ poll: "identity", samples: [{ name: "model-number", text: "Edge 55", ts: "2026-12-22T14:00:00Z" }], took_ms: 3 }] };
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }));
    const run = await testNewComponent({ location: "l-1", driver: "boreal-edge-snmp", inputs: { host: "10.0.0.5" } }, "identity");
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain("/api/v1/components:test");
    expect(await req.json()).toEqual({ location: "l-1", driver: "boreal-edge-snmp", inputs: { host: "10.0.0.5" }, polls: ["identity"] });
    expect(run).toEqual({ endpoint: "", outpost: "edge-hq", poll: "identity", samples: body.results[0].samples, faults: [], took_ms: 3 });
  });
});

describe("classifyPollFailure", () => {
  it("reads a test the outpost held as gated, keeping the gate's own words (#3871)", () => {
    const f = classifyPollFailure(problem(409, "the outpost held the preview, so nothing was sent: auth: the agent answered authorizationError"));
    expect(f).toMatchObject({ kind: "gated", reason: "auth: the agent answered authorizationError" });
  });
  it("names a refusal of the caller's rights and a test that could not run", () => {
    expect(classifyPollFailure(problem(403, "adding a component at lobby needs endpoint:create there"))).toMatchObject({ kind: "failed", title: "Not allowed" });
    expect(classifyPollFailure(problem(422, "no outpost is set for this location"))).toMatchObject({ kind: "failed", title: "The test could not run" });
  });
  it("reads a gate as held, keeping the gate's own words", () => {
    const f = classifyPollFailure(problem(409, "the endpoint is gated, so the poll was not sent: auth: the agent answered authorizationError for the community; fix what refused it, or retry the endpoint (retry-endpoint)"));
    expect(f.kind).toBe("gated");
    expect(f.reason).toMatch(/^auth: the agent answered authorizationError/);
  });
  it("reads a held probe reason as gated", () => {
    const f = classifyPollFailure(problem(409, "the endpoint is held, so the poll was not sent: unreachable"));
    expect(f).toMatchObject({ kind: "gated", reason: "unreachable" });
  });
  it("reads an endpoint nothing collects, and an outpost not connected, as no outpost", () => {
    const f = classifyPollFailure(problem(409, 'endpoint "http" is placed on no outpost and the server is not collecting it, so nothing can run its poll'));
    expect(f).toMatchObject({ kind: "no-outpost", title: "Nothing collects this endpoint" });
    expect(classifyPollFailure(problem(503, "the outpost is not connected, so it cannot run this now")).kind).toBe("no-outpost");
  });
  it("reads the budget, the limiter and a bare failure", () => {
    expect(classifyPollFailure(problem(504, "the outpost did not answer within the run's budget")).kind).toBe("timeout");
    expect(classifyPollFailure(problem(429, "too many on-demand runs")).kind).toBe("busy");
    expect(classifyPollFailure(problem(502, "the outpost could not run the poll: dial tcp: refused")).kind).toBe("failed");
    expect(classifyPollFailure(new Error("network down")).kind).toBe("failed");
  });
  it("a plain conflict is not a gate", () => {
    expect(classifyPollFailure(problem(409, "the poll is not on its outpost's worklist (disabled, or moved)")).kind).toBe("failed");
  });
});

describe("awaitsProbe", () => {
  it("is a gate the endpoint's own probe closed, which reopens by itself", () => {
    const probe = classifyPollFailure(problem(409, "the endpoint is gated, so the poll was not sent: outpost: the endpoint is unreachable since 2026-12-04T05:58:35Z (probe f7637d); it reopens on the probe's next up verdict"));
    expect(awaitsProbe(probe)).toBe(true);
  });
  it("is not a refused credential, a plain failure or no gate", () => {
    expect(awaitsProbe(classifyPollFailure(problem(409, "the endpoint is gated, so the poll was not sent: auth: the agent answered authorizationError")))).toBe(false);
    expect(awaitsProbe(classifyPollFailure(problem(502, "the outpost could not run the poll: connection refused")))).toBe(false);
  });
});

describe("pollNames", () => {
  it("lists the driver's polls, and none for no driver or a spec with none", () => {
    expect(pollNames({ spec: { version: 1, transport: "http", polls: [{ name: "identity" }, { name: "status" }] } } as never)).toEqual(["identity", "status"]);
    expect(pollNames(undefined)).toEqual([]);
    expect(pollNames({ spec: { version: 1, transport: "http" } } as never)).toEqual([]);
  });
});

describe("readSample", () => {
  const metric = { name: "uptime", unit: "s", precision: 0 } as never;
  it("a metric reads its number with the metric type's unit and precision", () => {
    expect(readSample({ name: "uptime", value: 538.4, ts: "t" }, metric)).toMatchObject({ name: "uptime", text: "538", unit: "s" });
    expect(readSample({ name: "temp", value: 21.456, ts: "t" }, { name: "temp", precision: 1 } as never).text).toBe("21.5");
  });
  it("a metric of no known type reads as it came", () => {
    expect(readSample({ name: "x", value: 3, ts: "t" }, undefined)).toMatchObject({ text: "3" });
  });
  it("a property reads its text, an event its message with its lane", () => {
    expect(readSample({ name: "model-number", text: "PDU 4C", ts: "t" }, undefined).text).toBe("PDU 4C");
    expect(readSample({ name: "boot", text: "started", lane: "event", ts: "t" }, undefined).lane).toBe("event");
  });
  it("a table row's sample names its instance beside its key, the way the emit is written (#2889)", () => {
    expect(readSample({ name: "outlet-state", instance: "3", text: "on", ts: "t" }, undefined).name).toBe("outlet-state[3]");
    expect(readSample({ name: "outlet-state", text: "on", ts: "t" }, undefined).name).toBe("outlet-state");
  });
});

describe("testPollRefusal", () => {
  it("names endpoint:run for a caller without it, nothing for one with it", () => {
    expect(testPollRefusal({ permissions: ["*:read"] } as never)).toMatch(/endpoint:run/);
    expect(testPollRefusal({ permissions: ["endpoint:run"] } as never)).toBeNull();
  });
});

describe("silentDevice", () => {
  const run = (samples: unknown[] | null, faults?: string[]) => ({ endpoint: "e", outpost: "o", poll: "scalars", took_ms: 5, samples, faults }) as never;
  it("reads a timeout with no samples as a device that did not answer", () => {
    const f = silentDevice(run([], ["snmp get 192.0.2.10:161: request timeout (after 0 retries): max retries exceeded"]));
    expect(f?.kind).toBe("timeout");
    expect(f?.reason).toMatch(/request timeout/);
  });
  it("reads a refused connection with no samples as a device that did not answer", () => {
    expect(silentDevice(run(null, ["recvfrom: connection refused"]))?.kind).toBe("timeout");
  });
  it("leaves a run that read samples alone, even with a timeout fault", () => {
    expect(silentDevice(run([{ name: "uptime", value: 1, ts: "t" }], ["snmp get x: request timeout"]))).toBeNull();
  });
  it("leaves a device that answered but did not match alone", () => {
    expect(silentDevice(run([], ["model-number: not found at $.model"]))).toBeNull();
    expect(silentDevice(run([]))).toBeNull();
  });
  it("leaves a parse fault alone even when the key it names reads like a network failure", () => {
    const p = "collection: driver poll x/scalars: x/scalars:";
    expect(silentDevice(run([], [`${p} emit "timeout": not found at $.timeout`]))).toBeNull();
    expect(silentDevice(run([], [`${p} emit "dial-tone" faulted on 2 of 2 records (all): not found at $.connect: x`]))).toBeNull();
    expect(silentDevice(run([], [`${p} record_key "host-unreachable": not found`]))).toBeNull();
    expect(silentDevice(run([], ["model-number: not found at $.timeout"]))).toBeNull();
  });
});

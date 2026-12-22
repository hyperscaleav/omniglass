import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import PollTest from "./PollTest";
import { type Me } from "../lib/auth";
import { type Endpoint } from "../lib/endpoints";
import { type Driver } from "../lib/drivers";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Answer, type Req } from "../testing/server";

// An operator tests an endpoint's poll from the console (#2427): one button runs
// a poll now and the result lands in place, whichever way it went. The fake
// server answers the reads and the run itself.

const epId = uuidFor("ep-pdu");
const endpoint = (over: Partial<Endpoint> = {}): Endpoint => ({ id: epId, name: "http", transport: "http", component: "power-1", outpost: "edge-hq", collected_by: "outpost", driver: "ferrite-pdu-api", ...over });
const driver = (polls: string[]): Driver =>
  ({ id: uuidFor("driver-pdu"), name: "ferrite-pdu-api", label: "Ferrite PDU", namespace: "builtin", official: true, spec: { version: 1, transport: "http", polls: polls.map((name) => ({ name, schedule: { every: "30s" }, request: {}, emits: [] })) } }) as Driver;

const operator: Me = { user: { id: "p1", kind: "person" }, permissions: ["*:read", "endpoint:run"], grants: [] };
const viewer: Me = { user: { id: "p2", kind: "person" }, permissions: ["*:read"], grants: [] };

const RUN = "POST /endpoints/{endpoint}/polls/{poll}:run";

// run answers the poll's :run route; by default it reads the poll fine.
async function mount(opts: { me?: Me | null; ep?: Endpoint; polls?: string[]; autoRun?: boolean; run?: Answer; retry?: { within: number; every: number }; onResult?: (poll: string, o: { ok: boolean }) => void } = {}) {
  const me = opts.me === undefined ? operator : opts.me;
  const server = serve({
    "/auth/me": me ?? (() => reply({ status: 401, title: "Unauthorized" }, 401)),
    "/endpoints": { endpoints: [opts.ep ?? endpoint()] },
    "/drivers": { drivers: [driver(opts.polls ?? ["identity"])] },
    "/metric-types": { metric_types: [{ name: "uptime", data_type: "int", unit: "s", precision: 0, namespace: "builtin", official: true }] },
    [RUN]: opts.run ?? ((req: Req) => json(200, run(req.params.poll))),
  });
  const view = render(() => (
    <PollTest endpoint={epId} autoRun={opts.autoRun} retryUnreachable={opts.retry} onResult={opts.onResult} />
  ));
  // A run that starts at mount may be held on purpose; the others have only reads to wait for.
  if (!opts.autoRun) await server.settle();
  return { view, server };
}

// The runs the app asked the outpost for.
const runs = (server: { calls: { method: string }[] }) => server.calls.filter((c) => c.method === "POST");

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": status === 200 ? "application/json" : "application/problem+json" } });
const run = (poll: string, over: Record<string, unknown> = {}) => ({
  endpoint: "http", component: "power-1", outpost: "edge-hq", stored: true, poll, took_ms: 3,
  samples: [
    { name: "model-number", text: "PDU 4C", ts: "2026-11-23T14:00:00Z" },
    { name: "uptime", value: 538, ts: "2026-11-23T14:00:00Z" },
  ],
  ...over,
});

describe("PollTest", () => {
  it("offers a Test per poll, and no Test all for a single poll", async () => {
    await mount();
    expect(screen.getByRole("button", { name: "Test identity" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Test all" })).toBeNull();
  });

  it("offers Test all beside several polls", async () => {
    await mount({ polls: ["identity", "status"] });
    expect(screen.getByRole("button", { name: "Test identity" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Test status" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Test all" })).toBeTruthy();
  });

  it("shows nothing to a person without endpoint:run", async () => {
    await mount({ me: viewer });
    expect(screen.queryByTestId("poll-test")).toBeNull();
    expect(screen.queryByRole("button", { name: /Test/ })).toBeNull();
  });

  it("shows nothing for an endpoint with no driver, or a driver with no polls", async () => {
    await mount({ ep: endpoint({ driver: undefined }) });
    expect(screen.queryByTestId("poll-test")).toBeNull();
  });

  it("shows nothing for a driver with no polls", async () => {
    await mount({ polls: [] });
    expect(screen.queryByTestId("poll-test")).toBeNull();
  });

  it("is pending while the outpost runs it, then shows each sample read, its unit and the round trip", async () => {
    let release!: (r: Response) => void;
    const { server } = await mount({ run: () => new Promise<Response>((res) => (release = res)) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    expect(card.getAttribute("data-state")).toBe("pending");
    expect(server.callsTo("POST", `/endpoints/${epId}/polls/identity:run`)).toHaveLength(1);
    expect((screen.getByRole("button", { name: "Test identity" }) as HTMLButtonElement).disabled).toBe(true);

    release(json(200, run("identity")));
    await waitFor(() => expect(screen.getByTestId("poll-result").getAttribute("data-state")).toBe("ok"));
    const ok = screen.getByTestId("poll-result");
    expect(within(ok).getByText("model-number")).toBeTruthy();
    expect(within(ok).getByText("PDU 4C")).toBeTruthy();
    expect(within(ok).getByText("538")).toBeTruthy();
    expect(within(ok).getByText("s")).toBeTruthy();
    expect(ok.textContent).toMatch(/2 samples/);
    expect(ok.textContent).toMatch(/3 ms/);
    expect(ok.textContent).toMatch(/edge-hq/);
  });

  it("says a poll that answered but read nothing, and lists the emits that did not locate", async () => {
    await mount({ run: () => json(200, run("identity", { samples: [], faults: ["model-number: not found at $.model"] })) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    await waitFor(() => expect(card.getAttribute("data-state")).toBe("ok"));
    expect(card.textContent).toMatch(/no samples/i);
    expect(card.textContent).toMatch(/model-number: not found at \$\.model/);
  });

  it("shows a device that never answered as a failure, and tells the host", async () => {
    const heard: { ok: boolean }[] = [];
    await mount({ run: () => json(200, run("identity", { samples: [], faults: ["snmp get 192.0.2.10:161: request timeout"] })), onResult: (_p, o) => heard.push(o) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    await waitFor(() => expect(card.getAttribute("data-state")).toBe("timeout"));
    expect(card.textContent).toMatch(/request timeout/);
    expect(card.textContent).not.toMatch(/answered, but read no samples/);
    expect(heard).toEqual([expect.objectContaining({ ok: false })]);
  });

  it("shows the gate's own reason when the endpoint is gated", async () => {
    await mount({
      run: () => json(409, { status: 409, title: "Conflict", detail: "the endpoint is gated, so the poll was not sent: auth: the agent answered authorizationError for the community; fix what refused it, or retry the endpoint (retry-endpoint)" }),
    });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    await waitFor(() => expect(card.getAttribute("data-state")).toBe("gated"));
    expect(card.textContent).toMatch(/authorizationError/);
  });

  // #3144: the add-a-component flow tests a device its simulator has only just
  // taken on, after the endpoint's probe read it down twice and closed the gate.
  // The gate reopens on the probe's next up verdict, so the one run the flow
  // makes must wait that out rather than report the stale gate as the answer.
  const probeGate = () => json(409, { status: 409, title: "Conflict", detail: "the endpoint is gated, so the poll was not sent: outpost: the endpoint is unreachable since 2026-12-04T05:58:35Z (probe f7637d); it reopens on the probe's next up verdict" });

  it("waits out a probe's unreachable gate and reads once it reopens", async () => {
    let asked = 0;
    const heard: boolean[] = [];
    const { server } = await mount({ autoRun: true, run: () => (++asked <= 2 ? probeGate() : json(200, run("identity"))), retry: { within: 2000, every: 5 }, onResult: (_p, o) => heard.push(o.ok) });
    await waitFor(() => expect(screen.getByTestId("poll-result").getAttribute("data-state")).toBe("ok"));
    expect(runs(server)).toHaveLength(3);
    expect(heard).toEqual([true]);
  });

  it("says nothing once the card is gone while it waits on the probe", async () => {
    const heard: boolean[] = [];
    const { view, server } = await mount({ autoRun: true, run: probeGate, retry: { within: 2000, every: 30 }, onResult: (_p, o) => heard.push(o.ok) });
    await waitFor(() => expect(runs(server)).toHaveLength(1), { interval: 1 });
    view.unmount();
    await new Promise((r) => setTimeout(r, 150));
    expect(runs(server)).toHaveLength(1);
    expect(heard).toEqual([]);
  });

  it("runs no later poll once the card is gone (Test all, two polls)", async () => {
    const heard: string[] = [];
    const { view, server } = await mount({ autoRun: true, run: probeGate, polls: ["identity", "status"], retry: { within: 2000, every: 30 }, onResult: (p) => heard.push(p) });
    await waitFor(() => expect(runs(server)).toHaveLength(1), { interval: 1 });
    view.unmount();
    await new Promise((r) => setTimeout(r, 150));
    expect(runs(server)).toHaveLength(1);
    expect(heard).toEqual([]);
  });

  it("says nothing when a run settles ok after the card is gone", async () => {
    let release!: (r: Response) => void;
    const heard: string[] = [];
    const { view, server } = await mount({ autoRun: true, run: () => new Promise<Response>((res) => (release = res)), polls: ["identity", "status"], onResult: (p) => heard.push(p) });
    await waitFor(() => expect(runs(server)).toHaveLength(1));
    view.unmount();
    release(json(200, run("identity")));
    await new Promise((r) => setTimeout(r, 100));
    expect(runs(server)).toHaveLength(1);
    expect(heard).toEqual([]);
  });

  it("reports the gate once the wait runs out", async () => {
    const heard: boolean[] = [];
    await mount({ autoRun: true, run: probeGate, retry: { within: 40, every: 5 }, onResult: (_p, o) => heard.push(o.ok) });
    await waitFor(() => expect(screen.getByTestId("poll-result").getAttribute("data-state")).toBe("gated"));
    expect(screen.getByTestId("poll-result").textContent).toMatch(/unreachable since/);
    expect(heard).toEqual([false]);
  });

  it("does not wait out a gate that is not a probe's (a refused credential stays refused)", async () => {
    const { server } = await mount({
      autoRun: true,
      run: () => json(409, { status: 409, title: "Conflict", detail: "the endpoint is gated, so the poll was not sent: auth: the agent answered authorizationError for the community" }),
      retry: { within: 2000, every: 5 },
    });
    await waitFor(() => expect(screen.getByTestId("poll-result").getAttribute("data-state")).toBe("gated"));
    expect(runs(server)).toHaveLength(1);
  });

  it("without the wait a probe's gate is the answer at once", async () => {
    const { server } = await mount({ autoRun: true, run: probeGate });
    await waitFor(() => expect(screen.getByTestId("poll-result").getAttribute("data-state")).toBe("gated"));
    expect(runs(server)).toHaveLength(1);
  });

  it("names a failure with its cause", async () => {
    await mount({ run: () => json(502, { status: 502, title: "Bad Gateway", detail: "the outpost could not run the poll: dial tcp 127.60.0.19:443: connection refused" }) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    await waitFor(() => expect(card.getAttribute("data-state")).toBe("failed"));
    expect(card.textContent).toMatch(/connection refused/);
  });

  it("says no outpost when the outpost is not connected", async () => {
    await mount({ run: () => json(503, { status: 503, title: "Service Unavailable", detail: "the outpost is not connected, so it cannot run this now" }) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    await waitFor(() => expect(card.getAttribute("data-state")).toBe("no-outpost"));
    expect(card.textContent).toMatch(/not connected/);
  });

  it("refuses up front, with the server's reason, for an endpoint nothing collects", async () => {
    const { server } = await mount({ ep: endpoint({ outpost: undefined, collected_by: "none", collection_note: "Server collection is off and no outpost holds this endpoint." }) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    expect(card.getAttribute("data-state")).toBe("no-outpost");
    expect(card.textContent).toMatch(/Server collection is off and no outpost holds this endpoint/);
    expect(runs(server)).toEqual([]);
  });

  it("refuses in plain words when nothing collects it and no note came", async () => {
    const { server } = await mount({ ep: endpoint({ outpost: undefined, collected_by: "none", collection_note: undefined }) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    expect(card.getAttribute("data-state")).toBe("no-outpost");
    expect(card.textContent).toMatch(/Server collection is off and no outpost holds this endpoint/);
    expect(runs(server)).toEqual([]);
  });

  it("sends the run for an endpoint the server collects", async () => {
    const { server } = await mount({ ep: endpoint({ outpost: undefined, collected_by: "server" }) });
    fireEvent.click(screen.getByRole("button", { name: "Test identity" }));
    const card = await screen.findByTestId("poll-result");
    await waitFor(() => expect(card.getAttribute("data-state")).toBe("ok"));
    expect(runs(server)).toHaveLength(1);
  });

  it("Test all runs each poll in turn and shows each result", async () => {
    const { server } = await mount({
      polls: ["identity", "status"],
      run: (req: Req) => (req.params.poll === "status" ? json(409, { status: 409, title: "Conflict", detail: "the endpoint is held, so the poll was not sent: unreachable" }) : json(200, run(req.params.poll))),
    });
    fireEvent.click(screen.getByRole("button", { name: "Test all" }));
    await waitFor(() => expect(screen.getAllByTestId("poll-result")).toHaveLength(2));
    await waitFor(() => expect(screen.getAllByTestId("poll-result").map((c) => c.getAttribute("data-state"))).toEqual(["ok", "gated"]));
    expect(runs(server)).toHaveLength(2);
  });

  // #3871: a device not saved yet. The card offers the driver's polls and
  // runs each through the preview it is handed, reading no endpoint.
  it("tests a device not saved yet through the preview it is handed, reading no endpoint", async () => {
    const asked: string[] = [];
    const server = serve({
      "/auth/me": viewer,
      "/drivers": { drivers: [driver(["identity", "status"])] },
      "/metric-types": { metric_types: [] },
    });
    render(() => (
      <PollTest
        preview={{ driver: "ferrite-pdu-api", allowed: true, run: async (poll) => { asked.push(poll); return { endpoint: "", outpost: "edge-hq", poll, samples: [{ name: "model-number", text: "PDU 4C", ts: "2026-12-22T14:00:00Z" }], took_ms: 2 }; } }}
        autoRun
      />
    ));
    await waitFor(() => expect(screen.getAllByTestId("poll-result").map((c) => c.getAttribute("data-state"))).toEqual(["ok", "ok"]));
    expect(asked).toEqual(["identity", "status"]);
    expect(server.calls.some((c) => c.path.startsWith("/endpoints"))).toBe(false);
    expect(screen.getAllByText("PDU 4C")).toHaveLength(2);
  });

  it("shows no preview to a caller it is not allowed for", async () => {
    const server = serve({ "/auth/me": operator, "/drivers": { drivers: [driver(["identity"])] }, "/metric-types": { metric_types: [] } });
    render(() => <PollTest preview={{ driver: "ferrite-pdu-api", allowed: false, run: async () => { throw new Error("not run"); } }} />);
    await server.settle();
    expect(screen.queryByTestId("poll-test")).toBeNull();
  });
});

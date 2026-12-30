import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import { createSignal } from "solid-js";
import SessionPill, { SESSION_LOOK } from "./SessionPill";
import ReachLadder from "./ReachLadder";
import SessionNotice from "./SessionNotice";
import { type Me } from "../lib/auth";
import { reachabilityQuery, STALENESS_WINDOW_MS, type ReachEndpoint } from "../lib/reachability";
import { markRetryPending } from "../lib/session";
import { useRead } from "../lib/read";
import { uuidFor } from "../lib/testids";
import { isOff, tipOf } from "../test-tip";
import { reply, serve } from "../testing/server";
import { ago, freezeClock, FROZEN_NOW } from "../testing/clock";

// The held session's surfaces (#1059): the pill (state, glyph, hue, age),
// the ladder (the layered gate, taught one rung at a time), and the notice
// (the reason, Retry gated on endpoint:retry, the path to fix the endpoint).
// The fake server answers the reads and the retry.

// The clock stands still (#3499), so every age below is exact.
freezeClock();
const now = FROZEN_NOW;
const compId = uuidFor("comp-panel");
const epId = uuidFor("ep-telnet");

const rejected = (over: Partial<ReachEndpoint> = {}): ReachEndpoint => ({
  id: epId,
  endpoint: "telnet",
  label: "Panel login",
  transport: "telnet",
  outpost: "edge-hq",
  last_seen: ago(2_000),
  reachability: { value: "up", ts: ago(60_000) },
  responsive: { value: "up", ts: ago(60_000) },
  authenticated: { value: "no", ts: ago(30_000) },
  session: { state: "rejected", ts: ago(30_000), reason: "auth: auth rejected" },
  rejection: { rung: "authenticated", class: "auth", ts: "2026-10-23T11:58:00.000Z" },
  layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(2_000) }],
  history: [],
  ...over,
});

const operator: Me = { user: { id: "p1", kind: "person" }, permissions: ["*:read", "endpoint:create", "endpoint:update", "endpoint:retry"], grants: [] };
const viewer: Me = { user: { id: "p2", kind: "person" }, permissions: ["*:read"], grants: [] };

const retried = { id: epId, name: "telnet", transport: "telnet" };

// What the API answers: who is asking, the component's reachability, and the retry.
function api(me: Me, iface: ReachEndpoint, retry: unknown = retried) {
  return serve({
    "/auth/me": me,
    "/components/{name}/reachability": { component: "panel", endpoints: [iface] },
    "/endpoints": { endpoints: [] },
    "POST /endpoints/{id}:retry": retry,
  });
}

// The component page reads the reachability the notice sits on; a retry must
// make it read again.
const Reachability = () => {
  useRead(reachabilityQuery, () => [compId] as const);
  return null;
};
const reachReads = (server: ReturnType<typeof serve>) => server.callsTo("GET", `/components/${compId}/reachability`).length;

describe("SessionPill", () => {
  it("reads each state with its own word and glyph, rejected apart from down", () => {
    expect(SESSION_LOOK.rejected.badge).not.toBe(SESSION_LOOK.down.badge);
    expect(SESSION_LOOK.rejected.icon).not.toBe(SESSION_LOOK.down.icon);
    for (const look of Object.values(SESSION_LOOK)) expect(look.badge).not.toMatch(/badge-neutral/);
    // Up is the standard green, as in the property widgets; its word tells it from healthy.
    expect(SESSION_LOOK.up.badge).toBe("badge-healthy");
    expect(SESSION_LOOK.establishing.badge).toBe("badge-soft badge-info");
    const { getByTestId } = render(() => <SessionPill iface={rejected()} now={now} />);
    const pill = getByTestId("session-pill");
    expect(pill.dataset.state).toBe("rejected");
    expect(pill.textContent).toContain("rejected");
    expect(pill.className).toContain("badge-warning");
    expect(pill.querySelector("svg")).toBeTruthy();
  });

  it("carries its age: when the state last changed", () => {
    const { getByTestId } = render(() => <SessionPill iface={rejected()} now={now} />);
    expect(getByTestId("session-age").textContent).toBe("30s ago");
  });

  it("goes grey and says what it last read once nothing has arrived for the window", async () => {
    const stale = rejected({ session: { state: "up", ts: ago(86_400_000) }, last_seen: ago(STALENESS_WINDOW_MS + 5_000) });
    const { getByTestId } = render(() => <SessionPill iface={stale} now={now} />);
    const pill = getByTestId("session-pill");
    expect(pill.dataset.state).toBe("stale");
    expect(pill.className).toContain("badge-ghost");
    expect(await tipOf(pill)).toMatch(/last read up/i);
  });

  it("renders nothing for an endpoint that never held a session", () => {
    const { queryByTestId } = render(() => <SessionPill iface={rejected({ session: undefined })} now={now} />);
    expect(queryByTestId("session-pill")).toBeNull();
  });
});

describe("ReachLadder", () => {
  it("shows each rung bottom up, the held login marked, every rung named for a screen reader", () => {
    render(() => <ReachLadder iface={rejected()} />);
    const rungs = screen.getAllByTestId("ladder-rung");
    expect(rungs.map((r) => [r.dataset.rung, r.dataset.status])).toEqual([
      ["reachable", "pass"],
      ["responsive", "pass"],
      ["authenticated", "held"],
    ]);
    expect(screen.getByRole("button", { name: /authenticated: held/i })).toBeTruthy();
  });

  it("marks a failed ping as informational while the transport rung passes", () => {
    render(() => (
      <ReachLadder
        iface={rejected({
          session: { state: "up", ts: ago(1_000) },
          rejection: undefined,
          authenticated: { value: "yes", ts: ago(1_000) },
          layers: [{ layer: "ping", check: "icmp-reachable", value: "down", ts: ago(1_000) }],
        })}
      />
    ));
    const [reach, resp] = screen.getAllByTestId("ladder-rung");
    expect([reach.dataset.status, reach.dataset.role]).toEqual(["fail", "informational"]);
    expect([resp.dataset.status, resp.dataset.role]).toEqual(["pass", "gate"]);
  });

  it("teaches the rung on keyboard focus", async () => {
    render(() => <ReachLadder iface={rejected()} />);
    const btn = screen.getByRole("button", { name: /reachable: pass/i });
    fireEvent.keyDown(document.body, { key: "Tab" });
    btn.focus();
    expect(await screen.findByText(/informational only/i)).toBeTruthy();
  });
});

async function mountNotice(iface: ReachEndpoint, me: Me = operator, onFix?: () => void, retry?: unknown) {
  const server = api(me, iface, retry);
  const utils = render(() => (
    <>
      <Reachability />
      <SessionNotice iface={iface} component={compId} now={now} onFix={onFix} fixLabel="Edit credential" />
    </>
  ));
  await server.settle();
  return { ...utils, server };
}

const retries = (server: ReturnType<typeof serve>) => server.callsTo("POST", `/endpoints/${epId}:retry`);

describe("SessionNotice", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    // A retry in hand is kept past a test; none is in hand at the start of one.
    markRetryPending(epId, { ts: "none", at: 0 });
  });

  it("says why a rejected session was refused and retries it through :retry", async () => {
    const { getByTestId, getByRole, server } = await mountNotice(rejected());
    expect(reachReads(server)).toBe(1);
    expect(getByTestId("session-reason").textContent).toBe("auth: auth rejected");
    const retry = getByRole("button", { name: /retry/i }) as HTMLButtonElement;
    expect(isOff(retry)).toBe(false);
    fireEvent.click(retry);
    await waitFor(() => expect(retries(server)).toHaveLength(1));
    expect(server.calls.filter((c) => c.method !== "GET")).toHaveLength(1);
    // The pill updates through the polled read: the retry invalidates it.
    await waitFor(() => expect(reachReads(server)).toBe(2));
    // Until the session moves, the button says the retry is in hand.
    await waitFor(() => expect(isOff(getByRole("button", { name: /retry/i }))).toBe(true));
  });

  it("greys Retry with its reason for a caller without endpoint:retry, and never calls it", async () => {
    const { getByRole, getByLabelText, server } = await mountNotice(rejected(), viewer);
    const retry = getByRole("button", { name: /retry/i }) as HTMLButtonElement;
    expect(isOff(retry)).toBe(true);
    expect(getByLabelText(/needs the endpoint:retry permission/i)).toBeTruthy();
    fireEvent.click(retry);
    // The client sends from an async hook, so give a call time to land.
    await new Promise((r) => setTimeout(r, 20));
    expect(server.calls.filter((c) => c.method !== "GET")).toEqual([]);
  });

  // The component's view shows the session on its Collection card and, once
  // opened, on the endpoint's blade: two notices for one endpoint. A retry
  // from one is in hand for both, so the other cannot stack a second redial.
  it("holds a retry for every notice of the same endpoint", async () => {
    const server = api(operator, rejected());
    render(() => (
      <>
        <SessionNotice iface={rejected()} component={compId} now={now} />
        <SessionNotice iface={rejected()} component={compId} now={now} />
      </>
    ));
    await server.settle();
    const [first, second] = screen.getAllByRole("button", { name: /retry/i }) as HTMLButtonElement[];
    fireEvent.click(first);
    await waitFor(() => expect(second.getAttribute("aria-disabled")).toBe("true"));
  });

  it("says why a retry was refused", async () => {
    const { getByRole, findByRole } = await mountNotice(rejected(), operator, undefined, () => reply({ title: "Forbidden", status: 403, detail: "endpoint:retry is not granted on this component" }, 403));
    fireEvent.click(getByRole("button", { name: /retry/i }));
    expect((await findByRole("alert")).textContent).toMatch(/not granted/);
  });

  it("offers the fix path the host passes, for an auth refusal", async () => {
    const onFix = vi.fn();
    const { getByRole } = await mountNotice(rejected(), operator, onFix);
    fireEvent.click(getByRole("button", { name: "Edit credential" }));
    expect(onFix).toHaveBeenCalledOnce();
  });

  it("explains a down session without offering a retry the outpost is already making", async () => {
    const down = rejected({ session: { state: "down", ts: ago(5_000), reason: "5 consecutive attempts failed, last: dial tcp 127.60.0.9:23: i/o timeout" }, rejection: undefined });
    const { getByTestId, queryByRole } = await mountNotice(down);
    expect(getByTestId("session-reason").textContent).toMatch(/5 consecutive attempts failed/);
    expect(queryByRole("button", { name: /retry/i })).toBeNull();
  });

  it("renders nothing for an up session", async () => {
    const { queryByTestId } = await mountNotice(rejected({ session: { state: "up", ts: ago(1_000) }, rejection: undefined }));
    expect(queryByTestId("session-notice")).toBeNull();
  });
});

// #1110: an endpoint gated by its reachability probe alone holds no session,
// and its refusal reads the same as a rejected session's: the same notice, the
// gate's reason, Retry behind endpoint:retry, and the fix path.
describe("SessionNotice for a probe's gate, no session held", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    // A retry in hand is kept past a test; none is in hand at the start of one.
    markRetryPending(epId, { ts: "none", at: 0 });
  });

  const probeGated = (transport: string, rung: "responsive" | "authenticated", cls: string, reason?: string, over: Partial<ReachEndpoint> = {}): ReachEndpoint => ({
    id: epId,
    endpoint: transport,
    label: `Panel ${transport}`,
    transport,
    outpost: "edge-hq",
    last_seen: ago(2_000),
    reachability: { value: "down", ts: ago(60_000) },
    responsive: { value: rung === "responsive" ? "down" : "up", ts: ago(60_000) },
    rejection: { rung, class: cls, ts: ago(40_000), ...(reason ? { reason } : {}) },
    layers: [{ layer: "ping", check: "icmp-reachable", value: "up", ts: ago(2_000) }],
    history: [],
    ...over,
  });

  it.each([
    ["tls", "responsive", "certificate", "certificate: the certificate failed verification: x509: certificate signed by unknown authority"],
    ["udp", "responsive", "auth", "auth: ERR 401 not authorized"],
    ["snmp", "authenticated", "auth", "auth: the agent answered authorizationError for the community"],
    ["ssh", "authenticated", "auth", "auth: the component refused the probe's credential"],
  ] as const)("says why a %s probe was refused and retries it through :retry", async (transport, rung, cls, reason) => {
    const onFix = vi.fn();
    const { getByTestId, getByRole, server } = await mountNotice(probeGated(transport, rung, cls, reason), operator, onFix, { id: epId, name: transport, transport });
    expect(getByTestId("session-notice").dataset.state).toBe("rejected");
    expect(getByTestId("session-reason").textContent).toBe(reason);
    fireEvent.click(getByRole("button", { name: "Edit credential" }));
    expect(onFix).toHaveBeenCalledOnce();
    const retry = getByRole("button", { name: /retry/i }) as HTMLButtonElement;
    expect(isOff(retry)).toBe(false);
    fireEvent.click(retry);
    await waitFor(() => expect(retries(server)).toHaveLength(1));
    expect(server.calls.filter((c) => c.method !== "GET")).toHaveLength(1);
    await waitFor(() => expect(reachReads(server)).toBe(2));
    // Until the gate moves, the button says the retry is in hand.
    await waitFor(() => expect(isOff(getByRole("button", { name: /retry/i }))).toBe(true));
  });

  it("names the class when the gate carries no reason", async () => {
    const { getByTestId } = await mountNotice(probeGated("snmp", "authenticated", "auth"));
    expect(getByTestId("session-reason").textContent).toMatch(/^auth: /);
  });

  it("greys Retry with its reason for a caller without endpoint:retry, and never calls it", async () => {
    const { getByRole, getByLabelText, getByTestId, server } = await mountNotice(probeGated("snmp", "authenticated", "auth", "auth: the agent answered authorizationError for the community"), viewer);
    // The refusal still reads, so a viewer can tell an operator what is wrong.
    expect(getByTestId("session-reason").textContent).toMatch(/authorizationError/);
    const retry = getByRole("button", { name: /retry/i }) as HTMLButtonElement;
    expect(isOff(retry)).toBe(true);
    expect(getByLabelText(/needs the endpoint:retry permission/i)).toBeTruthy();
    fireEvent.click(retry);
    await new Promise((r) => setTimeout(r, 20));
    expect(server.calls.filter((c) => c.method !== "GET")).toEqual([]);
  });

  // A retry lifts the gate; a refusal met again sets it anew, at a new time,
  // and Retry is offered again at once rather than after the wait runs out.
  it("offers Retry again as soon as the refusal is met again", async () => {
    const gated = probeGated("snmp", "authenticated", "auth", "auth: the agent answered authorizationError for the community");
    const server = api(operator, gated, { id: epId, name: "snmp", transport: "snmp" });
    const [iface, setIface] = createSignal(gated);
    render(() => (
      <>
        <Reachability />
        <SessionNotice iface={iface()} component={compId} now={now} />
      </>
    ));
    await server.settle();
    expect(reachReads(server)).toBe(1);
    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    // The retry landed, and while the gate has not moved it is in hand.
    await waitFor(() => expect(reachReads(server)).toBe(2));
    await new Promise((r) => setTimeout(r, 10));
    expect(isOff(screen.getByRole("button", { name: /retry/i }))).toBe(true);
    setIface(probeGated("snmp", "authenticated", "auth", "auth: the agent answered authorizationError for the community", { rejection: { rung: "authenticated", class: "auth", ts: ago(1_000), reason: "auth: the agent answered authorizationError for the community" } }));
    await waitFor(() => expect(isOff(screen.getByRole("button", { name: /retry/i }))).toBe(false));
  });

  it("renders nothing for a probe endpoint with no gate", async () => {
    const { queryByTestId } = await mountNotice(probeGated("snmp", "authenticated", "auth", undefined, { rejection: undefined }));
    expect(queryByTestId("session-notice")).toBeNull();
  });
});
